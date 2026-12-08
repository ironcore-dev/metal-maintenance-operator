// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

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

	bmcObj, err := r.getBMCForCert(ctx, bmcCert)
	if err != nil {
		return ctrl.Result{}, err
	}

	// If we already have a known expiry and it is not yet within the renewal window,
	// skip re-issuance and treat the cert as still valid.
	if bmcCert.Status.CertificateExpiry != nil {
		renewalDeadline := bmcCert.Status.CertificateExpiry.Add(-bmcCert.Spec.RenewalWindow.Duration)
		if time.Now().Before(renewalDeadline) {
			log.V(1).Info("Certificate not yet due for renewal, moving to Issued",
				"expiry", klog.SafePtr(bmcCert.Status.CertificateExpiry),
				"renewalDeadline", renewalDeadline)
			return ctrl.Result{RequeueAfter: 24 * time.Hour}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
				s.State = baseboardv1alpha1.BMCCertificateStateIssued
			})
		}
	}

	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions)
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

	csrBytes, err := certMgr.GenerateCSR(ctx, params)
	if err != nil {
		log.Error(err, "Failed to generate CSR", "BMC", bmcObj.Name)
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStateFailed
		})
	}

	csrName := fmt.Sprintf("bmc-%s-%d", bmcCert.Name, bmcCert.Generation)
	signerName := bmcCert.Spec.SignerName
	if signerName == "" {
		signerName = "kubernetes.io/kubelet-serving"
	}

	csr := &certificatesv1.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{Name: csrName},
		Spec: certificatesv1.CertificateSigningRequestSpec{
			Request:    csrBytes,
			SignerName: signerName,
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

	if bmcCert.Spec.AutoApprove {
		if approveErr := r.approveCSR(ctx, csrName); approveErr != nil {
			log.Error(approveErr, "Failed to auto-approve CSR", "CSR", csrName)
		}
	}

	return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateCSRCreated
		s.CertificateSigningRequestName = csrName
		s.ObservedGeneration = bmcCert.Generation
	})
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

	log.V(1).Info("Waiting for CSR to be signed", "CSR", csrName)
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

func (r *BMCCertificateReconciler) handleInstallingState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	csrName := bmcCert.Status.CertificateSigningRequestName
	csr := &certificatesv1.CertificateSigningRequest{}
	if err := r.Get(ctx, client.ObjectKey{Name: csrName}, csr); err != nil {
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

	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions)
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

	certPEM := csr.Status.Certificate
	if err := certMgr.ReplaceCertificate(ctx, string(certPEM), ""); err != nil {
		log.Error(err, "Failed to install certificate on BMC", "BMC", bmcObj.Name)
		return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
			s.State = baseboardv1alpha1.BMCCertificateStateFailed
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

	return ctrl.Result{RequeueAfter: r.ResyncInterval}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateResetting
		if expiry != nil {
			t := metav1.NewTime(*expiry)
			s.CertificateExpiry = &t
		}
	})
}

func (r *BMCCertificateReconciler) handleResettingState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	bmcObj, err := r.getBMCForCert(ctx, bmcCert)
	if err != nil {
		return ctrl.Result{}, err
	}

	annotations := bmcObj.GetAnnotations()
	if annotations != nil {
		if _, pending := annotations[metalv1alpha1.OperationAnnotation]; pending {
			log.V(1).Info("BMC reset still pending, requeueing", "BMC", bmcObj.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
	}

	log.V(1).Info("BMC reset complete, certificate is active", "BMC", bmcObj.Name)
	requeueAfter := r.requeueForExpiry(&bmcCert.Status.CertificateExpiry.Time, bmcCert.Spec.RenewalWindow.Duration)
	return ctrl.Result{RequeueAfter: requeueAfter}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStateIssued
	})
}

func (r *BMCCertificateReconciler) handleIssuedState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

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

	if bmcCert.Status.CertificateSigningRequestName != "" {
		oldCSR := &certificatesv1.CertificateSigningRequest{}
		if getErr := r.Get(ctx, client.ObjectKey{Name: bmcCert.Status.CertificateSigningRequestName}, oldCSR); getErr == nil {
			if delErr := r.Delete(ctx, oldCSR); delErr != nil && !apierrors.IsNotFound(delErr) {
				return ctrl.Result{}, fmt.Errorf("failed to delete old CSR: %w", delErr)
			}
		}
	}

	return ctrl.Result{}, r.patchStatus(ctx, bmcCert, func(s *baseboardv1alpha1.BMCCertificateStatus) {
		s.State = baseboardv1alpha1.BMCCertificateStatePending
		s.CertificateSigningRequestName = ""
	})
}

func (r *BMCCertificateReconciler) handleFailedState(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("BMCCertificate in Failed state, retrying after interval", "BMCCertificate", bmcCert.Name)
	return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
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

func (r *BMCCertificateReconciler) approveCSR(ctx context.Context, csrName string) error {
	csr := &certificatesv1.CertificateSigningRequest{}
	if err := r.Get(ctx, client.ObjectKey{Name: csrName}, csr); err != nil {
		return fmt.Errorf("failed to fetch CSR for approval: %w", err)
	}
	csr.Status.Conditions = append(csr.Status.Conditions, certificatesv1.CertificateSigningRequestCondition{
		Type:           certificatesv1.CertificateApproved,
		Status:         corev1.ConditionTrue,
		Reason:         "AutoApprovedByBMCCertificateController",
		Message:        "Auto-approved by BMCCertificate controller",
		LastUpdateTime: metav1.Now(),
	})
	if err := r.SubResource("approval").Update(ctx, csr); err != nil {
		return fmt.Errorf("failed to approve CSR %s: %w", csrName, err)
	}
	return nil
}

func (r *BMCCertificateReconciler) patchStatus(ctx context.Context, bmcCert *baseboardv1alpha1.BMCCertificate, mutate func(*baseboardv1alpha1.BMCCertificateStatus)) error {
	base := bmcCert.DeepCopy()
	mutate(&bmcCert.Status)
	bmcCert.Status.ObservedGeneration = bmcCert.Generation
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
