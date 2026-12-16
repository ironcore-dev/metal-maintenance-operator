// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/ironcore-dev/controller-utils/conditionutils"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"github.com/ironcore-dev/metal-operator/bmc"
	"github.com/ironcore-dev/metal-operator/pkg/bmcutils"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
)

const (
	bmcCertificateFinalizer = "baseboard.metal.ironcore.dev/bmccertificate"

	BMCCertConditionReady = "Ready"

	BMCCertReasonPending   = "Pending"
	BMCCertReasonCSR       = "CSRCreated"
	BMCCertReasonInstalled = "Installed"
	BMCCertReasonFailed    = "Failed"
)

// BMCCertificateReconciler reconciles a BMCCertificate object.
type BMCCertificateReconciler struct {
	client.Client
	ManagerNamespace   string
	DefaultProtocol    metalv1alpha1.ProtocolScheme
	SkipCertValidation bool
	Scheme             *runtime.Scheme
	BMCOptions         bmc.Options
	ResyncInterval     time.Duration
	Conditions         *conditionutils.Accessor
}

// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmccertificates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmccertificates/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmccertificates/finalizers,verbs=update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=bmcs,verbs=get;list;watch
// +kubebuilder:rbac:groups=certificates.k8s.io,resources=certificatesigningrequests,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=certificates.k8s.io,resources=certificatesigningrequests/approval,verbs=update
// +kubebuilder:rbac:groups=certificates.k8s.io,resources=certificatesigningrequests/status,verbs=update
// +kubebuilder:rbac:groups=certificates.k8s.io,resources=signers,resourceNames=metal.ironcore.dev/bmc-https,verbs=approve
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete

func (r *BMCCertificateReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	bmcCert := &baseboardv1alpha1.BMCCertificate{}
	if err := r.Get(ctx, req.NamespacedName, bmcCert); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Reconciling BMCCertificate")

	if !bmcCert.DeletionTimestamp.IsZero() {
		return r.delete(ctx, bmcCert)
	}
	return r.reconcile(ctx, bmcCert)
}

func (r *BMCCertificateReconciler) delete(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Deleting BMCCertificate")

	if bmcCert.Status.CertificateSigningRequestName != "" {
		csr := &certificatesv1.CertificateSigningRequest{}
		err := r.Get(ctx, client.ObjectKey{Name: bmcCert.Status.CertificateSigningRequestName}, csr)
		if err == nil {
			if delErr := r.Delete(ctx, csr); delErr != nil && !apierrors.IsNotFound(delErr) {
				return ctrl.Result{}, fmt.Errorf("failed to delete CSR %s: %w", csr.Name, delErr)
			}
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("failed to get CSR for cleanup: %w", err)
		}
	}

	if err := r.deletePrivateKeySecret(ctx, bmcCert); err != nil {
		return ctrl.Result{}, err
	}

	base := bmcCert.DeepCopy()
	bmcCertRemoveFinalizer(bmcCert, bmcCertificateFinalizer)
	if err := r.Patch(ctx, bmcCert, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to remove finalizer: %w", err)
	}

	log.V(1).Info("Deleted BMCCertificate")
	return ctrl.Result{}, nil
}

func (r *BMCCertificateReconciler) reconcile(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	if !bmcCertHasFinalizer(bmcCert, bmcCertificateFinalizer) {
		base := bmcCert.DeepCopy()
		bmcCertAddFinalizer(bmcCert, bmcCertificateFinalizer)
		if err := r.Patch(ctx, bmcCert, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to add finalizer: %w", err)
		}
		return ctrl.Result{}, nil
	}

	return r.ensureStateTransition(ctx, bmcCert)
}

func (r *BMCCertificateReconciler) ensureStateTransition(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	switch bmcCert.Status.State {
	case "", baseboardv1alpha1.BMCCertificateStatePending:
		return r.handlePendingState(ctx, bmcCert)
	case baseboardv1alpha1.BMCCertificateStateCSRCreated:
		return r.handleCSRCreatedState(ctx, bmcCert)
	case baseboardv1alpha1.BMCCertificateStateInstalling:
		return r.handleInstallingState(ctx, bmcCert)
	case baseboardv1alpha1.BMCCertificateStateResetting:
		return r.handleResettingState(ctx, bmcCert)
	case baseboardv1alpha1.BMCCertificateStateIssued:
		return r.handleIssuedState(ctx, bmcCert)
	case baseboardv1alpha1.BMCCertificateStateFailed:
		return r.handleFailedState(ctx, bmcCert)
	}

	log.V(1).Info("Unknown state found", "State", bmcCert.Status.State)
	return ctrl.Result{}, nil
}

func (r *BMCCertificateReconciler) handlePendingState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	if bmcCert.Status.State == "" {
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStatePending
		})
	}

	bmcObj, err := r.getBMCForCert(ctx, bmcCert)
	if err != nil {
		return ctrl.Result{}, err
	}

	// If we already have a known expiry and the spec generation matches what was issued,
	// and we are not yet within the renewal window, treat the cert as still valid.
	if bmcCert.Status.CertificateExpiry != nil &&
		bmcCert.Status.ObservedGeneration == bmcCert.Generation {
		renewalDeadline := bmcCert.Status.CertificateExpiry.Add(-bmcCert.Spec.RenewalWindow.Duration)
		if time.Now().Before(renewalDeadline) {
			log.V(1).Info("Certificate not yet due for renewal, moving to Issued",
				"expiry", klog.SafePtr(bmcCert.Status.CertificateExpiry),
				"renewalDeadline", renewalDeadline)
			return ctrl.Result{RequeueAfter: 24 * time.Hour}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateIssued
				s.ObservedGeneration = bmcCert.Generation
			})
		}
	}

	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions, nil)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC not available, requeueing", "BMC", bmcObj.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to create BMC client for %s: %w", bmcObj.Name, err)
	}
	defer bmcClient.Logout()

	certMgr, ok := bmcClient.(bmc.CertificateManager)
	if !ok {
		return ctrl.Result{}, fmt.Errorf("BMC client for %s does not support certificate management", bmcObj.Name)
	}

	commonName := r.resolveCommonName(bmcCert, bmcObj)
	params := r.buildCSRParameters(bmcCert, commonName)

	csrName := fmt.Sprintf("bmc-%s-%d", bmcCert.Name, bmcCert.Generation)
	var csrBytes []byte
	var keySecretName string

	// Some vendors (e.g. Fujitsu iRMC) generate the key pair locally inside the BMC client.
	// The private key is held in memory and lost when the client is discarded at the end of
	// this reconcile loop. For such vendors the client implements bmc.PrivateKeyHolder, which
	// is the same discriminator used to select the vendor-specific Redfish client. Generate
	// the key pair here instead, store the key in a Secret, and pass it back to
	// ReplaceCertificate in Installing so the installation step finds the key regardless of
	// which client instance handles it.
	//
	// If the CSR for this generation already exists (e.g. a prior status-patch failure left
	// state=Pending with the CSR and key already written), skip key regeneration: overwriting
	// the Secret would break the key/CSR pair. Instead reuse the existing CSR and advance
	// directly to CSRCreated.
	if _, isKeyHolder := certMgr.(bmc.PrivateKeyHolder); isKeyHolder {
		existingCSR := &certificatesv1.CertificateSigningRequest{}
		if getErr := r.Get(ctx, client.ObjectKey{Name: csrName}, existingCSR); getErr == nil {
			keySecretName = fmt.Sprintf("bmc-cert-%s-key", bmcCert.Name)
			log.V(1).Info("Reusing existing CSR and key for PrivateKeyHolder vendor", "CSR", csrName)
			return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateCSRCreated
				s.CertificateSigningRequestName = csrName
				s.PrivateKeySecretName = keySecretName
			})
		} else if !apierrors.IsNotFound(getErr) {
			return ctrl.Result{}, fmt.Errorf("failed to check for existing CSR %s: %w", csrName, getErr)
		}
		csrBytes, keySecretName, err = r.generateLocalCSRAndStoreKey(ctx, bmcCert, params)
		if err != nil {
			log.Error(err, "Failed to generate local CSR for Fujitsu BMC", "BMC", bmcObj.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateFailed
				now := metav1.Now()
				s.FailedAt = &now
			})
		}
	} else {
		csrBytes, err = certMgr.GenerateCSR(ctx, params)
		if err != nil {
			log.Error(err, "Failed to generate CSR", "BMC", bmcObj.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateFailed
				now := metav1.Now()
				s.FailedAt = &now
			})
		}
	}

	csr := &certificatesv1.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{Name: csrName},
		Spec: certificatesv1.CertificateSigningRequestSpec{
			Request:    csrBytes,
			SignerName: bmcCert.Spec.SignerName,
			Usages: []certificatesv1.KeyUsage{
				certificatesv1.UsageServerAuth,
				certificatesv1.UsageDigitalSignature,
				certificatesv1.UsageKeyEncipherment,
			},
		},
	}

	if createErr := r.Create(ctx, csr); createErr != nil && !apierrors.IsAlreadyExists(createErr) {
		return ctrl.Result{}, fmt.Errorf("failed to create CSR %s: %w", csrName, createErr)
	}
	log.V(1).Info("Created CertificateSigningRequest", "CSR", csrName)

	return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateCSRCreated
		s.CertificateSigningRequestName = csrName
		if keySecretName != "" {
			s.PrivateKeySecretName = keySecretName
		}
	})
}

// generateLocalCSRAndStoreKey generates an RSA key pair and CSR locally (for vendors like
// Fujitsu that require this), persists the PEM-encoded private key in a Secret, and returns
// the PEM CSR bytes and the Secret name.
func (r *BMCCertificateReconciler) generateLocalCSRAndStoreKey(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate, params bmc.CSRParameters) (csrPEM []byte, secretName string, err error) {
	bitLen := params.KeyBitLength
	if bitLen == 0 {
		bitLen = 4096
	}

	privateKey, err := rsa.GenerateKey(rand.Reader, bitLen)
	if err != nil {
		return nil, "", fmt.Errorf("failed to generate RSA key: %w", err)
	}

	subject := pkix.Name{
		CommonName:         params.CommonName,
		Organization:       nonEmptyStringSlice(params.Organization),
		OrganizationalUnit: nonEmptyStringSlice(params.OrganizationalUnit),
		Country:            nonEmptyStringSlice(params.Country),
		Province:           nonEmptyStringSlice(params.State),
		Locality:           nonEmptyStringSlice(params.City),
	}

	var dnsNames []string
	var ipAddresses []net.IP
	for _, name := range params.AlternativeNames {
		if ip := net.ParseIP(name); ip != nil {
			ipAddresses = append(ipAddresses, ip)
		} else {
			dnsNames = append(dnsNames, name)
		}
	}

	csrTemplate := &x509.CertificateRequest{
		Subject:     subject,
		DNSNames:    dnsNames,
		IPAddresses: ipAddresses,
	}

	csrDER, err := x509.CreateCertificateRequest(rand.Reader, csrTemplate, privateKey)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create CSR: %w", err)
	}

	csrPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	secretName = fmt.Sprintf("bmc-cert-%s-key", bmcCert.Name)
	if err := r.ensurePrivateKeySecret(ctx, bmcCert, secretName, keyPEM); err != nil {
		return nil, "", fmt.Errorf("failed to store private key: %w", err)
	}

	return csrPEM, secretName, nil
}

// ensurePrivateKeySecret creates or updates a Secret holding a PEM-encoded private key,
// setting a controller owner reference to bmcCert so it is not mistaken for a Secret
// owned by another resource with the same name.
func (r *BMCCertificateReconciler) ensurePrivateKeySecret(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate, name string, keyPEM []byte) error {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: r.ManagerNamespace, Name: name},
		Data:       map[string][]byte{"tls.key": keyPEM},
	}
	if err := controllerutil.SetControllerReference(bmcCert, secret, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on private key Secret %s: %w", name, err)
	}
	existing := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{Namespace: r.ManagerNamespace, Name: name}, existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, secret)
	}
	if err != nil {
		return fmt.Errorf("failed to get private key Secret %s: %w", name, err)
	}
	base := existing.DeepCopy()
	existing.Data = secret.Data
	return r.Patch(ctx, existing, client.MergeFrom(base))
}

// deletePrivateKeySecret deletes the private-key Secret associated with bmcCert.
// It first tries the name recorded in status; it also tries the deterministic fallback
// name, but only when that Secret is owned by this BMCCertificate, to avoid deleting
// a same-named Secret created by another resource.
func (r *BMCCertificateReconciler) deletePrivateKeySecret(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) error {
	names := make(map[string]struct{})
	if bmcCert.Status.PrivateKeySecretName != "" {
		names[bmcCert.Status.PrivateKeySecretName] = struct{}{}
	}
	fallback := fmt.Sprintf("bmc-cert-%s-key", bmcCert.Name)
	// Always include the fallback name when it matches the status name (already added above)
	// or when it is owned by this BMCCertificate.
	if _, already := names[fallback]; !already {
		candidate := &corev1.Secret{}
		getErr := r.Get(ctx, client.ObjectKey{Namespace: r.ManagerNamespace, Name: fallback}, candidate)
		if getErr == nil && metav1.IsControlledBy(candidate, bmcCert) {
			names[fallback] = struct{}{}
		} else if getErr != nil && !apierrors.IsNotFound(getErr) {
			return fmt.Errorf("failed to check fallback private key Secret %s: %w", fallback, getErr)
		}
	}

	for name := range names {
		keySecret := &corev1.Secret{}
		keySecret.Namespace = r.ManagerNamespace
		keySecret.Name = name
		if delErr := r.Delete(ctx, keySecret); delErr != nil && !apierrors.IsNotFound(delErr) {
			return fmt.Errorf("failed to delete private key Secret %s: %w", name, delErr)
		}
	}
	return nil
}

// nonEmptyStringSlice returns a single-element slice if s is non-empty, or nil otherwise.
func nonEmptyStringSlice(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func (r *BMCCertificateReconciler) handleCSRCreatedState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	csrName := bmcCert.Status.CertificateSigningRequestName
	if csrName == "" {
		log.V(1).Info("No CSR name in status, resetting to Pending")
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStatePending
		})
	}

	csr := &certificatesv1.CertificateSigningRequest{}
	if err := r.Get(ctx, client.ObjectKey{Name: csrName}, csr); err != nil {
		if apierrors.IsNotFound(err) {
			log.V(1).Info("CSR not found, resetting to Pending", "CSR", csrName)
			return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStatePending
				s.CertificateSigningRequestName = ""
			})
		}
		return ctrl.Result{}, fmt.Errorf("failed to get CSR %s: %w", csrName, err)
	}

	for _, cond := range csr.Status.Conditions {
		if cond.Type == certificatesv1.CertificateDenied || cond.Type == certificatesv1.CertificateFailed {
			log.V(1).Info("CSR denied or failed", "CSR", csrName, "Type", cond.Type, "Reason", cond.Reason)
			return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateFailed
			})
		}
	}

	if len(csr.Status.Certificate) > 0 {
		log.V(1).Info("CSR signed, moving to Installing", "CSR", csrName)
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStateInstalling
		})
	}

	// Auto-approve if requested and not yet approved. Retry on transient failures.
	if ptr.Deref(bmcCert.Spec.AutoApprove, false) && !isCSRApproved(csr) {
		if approveErr := r.approveCSR(ctx, csr); approveErr != nil {
			log.Error(approveErr, "Failed to auto-approve CSR, will retry", "CSR", csrName)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		log.V(1).Info("Auto-approved CSR", "CSR", csrName)
	}

	log.V(1).Info("Waiting for CSR to be signed", "CSR", csrName)
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

func (r *BMCCertificateReconciler) handleInstallingState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	csrName := bmcCert.Status.CertificateSigningRequestName
	csr := &certificatesv1.CertificateSigningRequest{}
	if err := r.Get(ctx, client.ObjectKey{Name: csrName}, csr); err != nil {
		if apierrors.IsNotFound(err) {
			// CSR was deleted while we waited for BMC availability; restart issuance.
			log.V(1).Info("CSR deleted during installation, restarting issuance", "CSR", csrName)
			return ctrl.Result{}, r.startReissuance(ctx, bmcCert)
		}
		return ctrl.Result{}, fmt.Errorf("failed to get CSR %s for installation: %w", csrName, err)
	}

	if len(csr.Status.Certificate) == 0 {
		log.V(1).Info("CSR certificate not yet populated, reverting to CSRCreated", "CSR", csrName)
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStateCSRCreated
		})
	}

	bmcObj, err := r.getBMCForCert(ctx, bmcCert)
	if err != nil {
		return ctrl.Result{}, err
	}

	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions, nil)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC not available, requeueing", "BMC", bmcObj.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to create BMC client for %s: %w", bmcObj.Name, err)
	}
	defer bmcClient.Logout()

	certMgr, ok := bmcClient.(bmc.CertificateManager)
	if !ok {
		return ctrl.Result{}, fmt.Errorf("BMC client for %s does not support certificate management", bmcObj.Name)
	}

	// Load the private key stored during CSR generation (Fujitsu and similar vendors).
	privateKeyPEM := ""
	if bmcCert.Status.PrivateKeySecretName != "" {
		keySecret := &corev1.Secret{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: r.ManagerNamespace, Name: bmcCert.Status.PrivateKeySecretName}, keySecret); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get private key Secret %s: %w", bmcCert.Status.PrivateKeySecretName, err)
		}
		privateKeyPEM = string(keySecret.Data["tls.key"])
	}

	certPEM := csr.Status.Certificate
	if err := certMgr.ReplaceCertificate(ctx, string(certPEM), privateKeyPEM); err != nil {
		log.Error(err, "Failed to install certificate on BMC", "BMC", bmcObj.Name)
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStateFailed
			now := metav1.Now()
			s.FailedAt = &now
		})
	}

	expiry, parseErr := parseCertExpiry(certPEM)
	if parseErr != nil {
		log.Error(parseErr, "Failed to parse certificate expiry")
	}

	log.V(1).Info("Installed certificate on BMC, triggering manager reset", "BMC", bmcObj.Name)

	if err := utils.IssueBMCReset(ctx, r.Client, bmcObj); err != nil {
		log.Error(err, "Failed to issue BMC reset after certificate install", "BMC", bmcObj.Name)
		// Non-fatal: cert is installed, reset just hasn't been triggered yet. Requeue and retry.
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}

	keySecretToDelete := bmcCert.Status.PrivateKeySecretName
	if patchErr := r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateResetting
		s.PrivateKeySecretName = ""
		if expiry != nil {
			t := metav1.NewTime(*expiry)
			s.CertificateExpiry = &t
		}
	}); patchErr != nil {
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, patchErr
	}

	// Delete the private key Secret only after the status patch has committed, so that a
	// retry of ReplaceCertificate or IssueBMCReset can still load the key if needed.
	if keySecretToDelete != "" {
		keySecret := &corev1.Secret{}
		keySecret.Namespace = r.ManagerNamespace
		keySecret.Name = keySecretToDelete
		if delErr := r.Delete(ctx, keySecret); delErr != nil && !apierrors.IsNotFound(delErr) {
			log.Error(delErr, "Failed to delete private key Secret after installation", "Secret", keySecretToDelete)
		}
	}

	return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
}

func (r *BMCCertificateReconciler) handleResettingState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	bmcObj, err := r.getBMCForCert(ctx, bmcCert)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Wait for the BMC to come back online and reach Enabled state after the reset.
	// OperationAnnotation is removed after requesting the reset, not after completion.
	// The BMC reaches Enabled only after a successful reconnect post-reset.
	if bmcObj.Status.State != metalv1alpha1.BMCStateEnabled {
		log.V(1).Info("Waiting for BMC to become Enabled after reset", "BMC", bmcObj.Name, "State", bmcObj.Status.State)
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}

	log.V(1).Info("BMC reset complete and Enabled, certificate is active", "BMC", bmcObj.Name)
	requeueAfter := r.requeueForExpiry(&bmcCert.Status.CertificateExpiry.Time, bmcCert.Spec.RenewalWindow.Duration)
	return ctrl.Result{RequeueAfter: requeueAfter}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateIssued
		s.ObservedGeneration = bmcCert.Generation
	})
}

func (r *BMCCertificateReconciler) handleIssuedState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	// Reissue when spec changed (e.g. commonName, dnsNames, signerName).
	if bmcCert.Status.ObservedGeneration != bmcCert.Generation {
		log.V(1).Info("Spec changed, triggering reissuance",
			"observedGeneration", bmcCert.Status.ObservedGeneration,
			"generation", bmcCert.Generation)
		return ctrl.Result{}, r.startReissuance(ctx, bmcCert)
	}

	if bmcCert.Status.CertificateExpiry == nil {
		return ctrl.Result{RequeueAfter: 24 * time.Hour}, nil
	}

	renewalDeadline := bmcCert.Status.CertificateExpiry.Add(-bmcCert.Spec.RenewalWindow.Duration)
	if time.Now().Before(renewalDeadline) {
		requeueAfter := r.requeueForExpiry(&bmcCert.Status.CertificateExpiry.Time, bmcCert.Spec.RenewalWindow.Duration)
		log.V(1).Info("Certificate is valid, requeueing near renewal deadline",
			"expiry", klog.SafePtr(bmcCert.Status.CertificateExpiry),
			"renewalDeadline", renewalDeadline,
			"requeueAfter", requeueAfter)
		return ctrl.Result{RequeueAfter: requeueAfter}, nil
	}

	log.V(1).Info("Certificate within renewal window, resetting to Pending for renewal")
	return ctrl.Result{}, r.startReissuance(ctx, bmcCert)
}

func (r *BMCCertificateReconciler) handleFailedState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("BMCCertificate in Failed state, retrying", "BMCCertificate", bmcCert.Name)

	// Enforce a minimum retry interval so that watch-triggered reconciles (which bypass
	// RequeueAfter) do not spin in a tight loop when ReplaceCertificate keeps failing.
	if bmcCert.Status.FailedAt != nil {
		if elapsed := time.Since(bmcCert.Status.FailedAt.Time); elapsed < r.ResyncInterval {
			return ctrl.Result{RequeueAfter: r.ResyncInterval - elapsed}, nil
		}
	}

	// If we have an existing signed CSR, attempt installation directly.
	if bmcCert.Status.CertificateSigningRequestName != "" {
		csr := &certificatesv1.CertificateSigningRequest{}
		err := r.Get(ctx, client.ObjectKey{Name: bmcCert.Status.CertificateSigningRequestName}, csr)
		if err == nil && len(csr.Status.Certificate) > 0 {
			log.V(1).Info("Found signed CSR, retrying installation")
			return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateInstalling
				s.FailedAt = nil
			})
		}
	}

	// Otherwise restart issuance from scratch.
	return ctrl.Result{RequeueAfter: r.ResyncInterval}, r.startReissuance(ctx, bmcCert)
}

// startReissuance cleans up the old CSR (if any), deletes any stored private key Secret,
// and resets to Pending so that a fresh issuance cycle begins.
func (r *BMCCertificateReconciler) startReissuance(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) error {
	if bmcCert.Status.CertificateSigningRequestName != "" {
		oldCSR := &certificatesv1.CertificateSigningRequest{}
		err := r.Get(ctx, client.ObjectKey{Name: bmcCert.Status.CertificateSigningRequestName}, oldCSR)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to fetch old CSR for cleanup: %w", err)
		}
		if err == nil {
			if delErr := r.Delete(ctx, oldCSR); delErr != nil && !apierrors.IsNotFound(delErr) {
				return fmt.Errorf("failed to delete old CSR: %w", delErr)
			}
		}
	}

	if err := r.deletePrivateKeySecret(ctx, bmcCert); err != nil {
		return fmt.Errorf("failed to delete private key Secret: %w", err)
	}

	return r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStatePending
		s.CertificateSigningRequestName = ""
		s.PrivateKeySecretName = ""
		s.ObservedGeneration = 0
		s.FailedAt = nil
	})
}

func (r *BMCCertificateReconciler) getBMCForCert(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (*metalv1alpha1.BMC, error) {
	if bmcCert.Spec.BMCRef == nil {
		return nil, fmt.Errorf("no BMCRef set on BMCCertificate %s", bmcCert.Name)
	}
	bmcObj := &metalv1alpha1.BMC{}
	if err := r.Get(ctx, client.ObjectKey{Name: bmcCert.Spec.BMCRef.Name}, bmcObj); err != nil {
		return nil, fmt.Errorf("failed to get BMC %s: %w", bmcCert.Spec.BMCRef.Name, err)
	}
	return bmcObj, nil
}

func (r *BMCCertificateReconciler) resolveCommonName(bmcCert *baseboardv1alpha1.BMCCertificate, bmcObj *metalv1alpha1.BMC) string {
	if bmcCert.Spec.CommonName != "" {
		return bmcCert.Spec.CommonName
	}
	if bmcObj.Spec.Hostname != nil && *bmcObj.Spec.Hostname != "" {
		return *bmcObj.Spec.Hostname
	}
	return bmcObj.Status.IP.String()
}

func (r *BMCCertificateReconciler) buildCSRParameters(bmcCert *baseboardv1alpha1.BMCCertificate, commonName string) bmc.CSRParameters {
	params := bmc.CSRParameters{
		CommonName:       commonName,
		AlternativeNames: append(append([]string{}, bmcCert.Spec.DNSNames...), bmcCert.Spec.IPAddresses...),
	}
	if bmcCert.Spec.CSRSubject != nil {
		params.Organization = bmcCert.Spec.CSRSubject.Organization
		params.OrganizationalUnit = bmcCert.Spec.CSRSubject.OrganizationalUnit
		params.Country = bmcCert.Spec.CSRSubject.Country
		params.State = bmcCert.Spec.CSRSubject.State
		params.City = bmcCert.Spec.CSRSubject.City
	}
	return params
}

func (r *BMCCertificateReconciler) approveCSR(ctx context.Context, csr *certificatesv1.CertificateSigningRequest) error {
	csrCopy := csr.DeepCopy()
	csrCopy.Status.Conditions = append(csrCopy.Status.Conditions, certificatesv1.CertificateSigningRequestCondition{
		Type:           certificatesv1.CertificateApproved,
		Status:         corev1.ConditionTrue,
		Reason:         "AutoApprovedByBMCCertificateController",
		Message:        "Auto-approved by BMCCertificate controller",
		LastUpdateTime: metav1.Now(),
	})
	if err := r.SubResource("approval").Update(ctx, csrCopy); err != nil {
		return fmt.Errorf("failed to approve CSR %s: %w", csr.Name, err)
	}
	return nil
}

// isCSRApproved returns true if the CSR already has an Approved condition.
func isCSRApproved(csr *certificatesv1.CertificateSigningRequest) bool {
	for _, cond := range csr.Status.Conditions {
		if cond.Type == certificatesv1.CertificateApproved && cond.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func (r *BMCCertificateReconciler) patchStatus(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate, mutate func(*baseboardv1alpha1.BMCCertificateStatus)) error {
	base := bmcCert.DeepCopy()
	mutate(&bmcCert.Status)
	if err := r.Status().Patch(ctx, bmcCert, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("failed to patch BMCCertificate status: %w", err)
	}
	return nil
}

func (r *BMCCertificateReconciler) requeueForExpiry(expiry *time.Time, renewalWindow time.Duration) time.Duration {
	if expiry == nil {
		return 24 * time.Hour
	}
	until := time.Until(expiry.Add(-renewalWindow))
	if until <= 0 {
		return 0
	}
	if until > 24*time.Hour {
		return 24 * time.Hour
	}
	return until
}

// enqueueBMCCertByCSR maps a changed CSR back to the BMCCertificate that owns it
// by scanning status.certificateSigningRequestName across all BMCCertificates.
func (r *BMCCertificateReconciler) enqueueBMCCertByCSR(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	csr := obj.(*certificatesv1.CertificateSigningRequest)

	bmcCertList := &baseboardv1alpha1.BMCCertificateList{}
	if err := r.List(ctx, bmcCertList); err != nil {
		log.Error(err, "Failed to list BMCCertificates")
		return nil
	}

	var requests []ctrl.Request
	for _, bmcCert := range bmcCertList.Items {
		if bmcCert.Status.CertificateSigningRequestName == csr.Name {
			requests = append(requests, ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: bmcCert.Namespace,
					Name:      bmcCert.Name,
				},
			})
		}
	}
	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *BMCCertificateReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&baseboardv1alpha1.BMCCertificate{}).
		Owns(&corev1.Secret{}).
		Watches(&certificatesv1.CertificateSigningRequest{},
			handler.EnqueueRequestsFromMapFunc(r.enqueueBMCCertByCSR)).
		Complete(r)
}

func parseCertExpiry(certPEM []byte) (*time.Time, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block from certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse certificate: %w", err)
	}
	t := cert.NotAfter
	return &t, nil
}

func bmcCertHasFinalizer(obj metav1.Object, finalizer string) bool {
	return slices.Contains(obj.GetFinalizers(), finalizer)
}

func bmcCertAddFinalizer(obj metav1.Object, finalizer string) {
	if !bmcCertHasFinalizer(obj, finalizer) {
		obj.SetFinalizers(append(obj.GetFinalizers(), finalizer))
	}
}

func bmcCertRemoveFinalizer(obj metav1.Object, finalizer string) {
	finalizers := obj.GetFinalizers()
	newFinalizers := make([]string, 0, len(finalizers))
	for _, f := range finalizers {
		if f != finalizer {
			newFinalizers = append(newFinalizers, f)
		}
	}
	obj.SetFinalizers(newFinalizers)
}
