// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/token"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const (
	conditionTypeSanitized = "maintenance.metal.ironcore.dev/sanitized"

	sanitizationForUIDLabel = "maintenance.metal.ironcore.dev/sanitization-for-uid"
)

type ServerSanitizationReconciler struct {
	client.Client
	Scheme                       *runtime.Scheme
	SanitizationNamespace        string
	SanitizationImage            string
	SanitizationTolerations      []metalv1alpha1.Toleration
	SanitizationIgnitionProvider func(
		ctx context.Context,
		server *metalv1alpha1.Server,
		sanitizationUID string,
	) ([]byte, error)
	// SigningKey is used to verify embedded tokens in existing ignition secrets.
	// When set, claims with expired tokens are deleted so reconciliation issues fresh ones.
	SigningKey  []byte
	TokenExpiry time.Duration
}

// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=serverclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete

func (r *ServerSanitizationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	server := &metalv1alpha1.Server{}
	if err := r.Get(ctx, req.NamespacedName, server); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !server.DeletionTimestamp.IsZero() {
		log.V(1).Info("Server is deleting")
		return ctrl.Result{}, nil
	}
	switch server.Status.State {
	case metalv1alpha1.ServerStateReleased:
		return r.reconcileReleased(ctx, server)
	case metalv1alpha1.ServerStateAvailable:
		return r.reconcileAvailable(ctx, server)
	default:
		return ctrl.Result{}, nil
	}
}

func (r *ServerSanitizationReconciler) reconcileReleased(ctx context.Context, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	base := server.DeepCopy()
	if addCondition(server, metav1.Condition{
		Type:    conditionTypeSanitized,
		Status:  metav1.ConditionFalse,
		Reason:  "SanitizationRequired",
		Message: "Server needs sanitization",
	}) {
		if err := r.Status().Patch(ctx, server, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("setting server %s sanitized condition: %w", server.Name, err)
		}
		return ctrl.Result{}, nil
	}

	log.V(1).Info("Sanitized condition set, releasing claim ref")
	server.Spec.ServerClaimRef = nil
	if err := r.Patch(ctx, server, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("releasing server %s claim ref: %w", server.Name, err)
	}
	return ctrl.Result{}, nil
}

func (r *ServerSanitizationReconciler) reconcileAvailable(ctx context.Context, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	switch getConditionStatus(server, conditionTypeSanitized) {
	case metav1.ConditionTrue:
		log.V(1).Info("Server is sanitized, deleting any leftover sanitization resources")
		var (
			cleanupTypes = []client.Object{&metalv1alpha1.ServerClaim{}, &corev1.Secret{}}
			errs         []error
		)
		for _, cleanupType := range cleanupTypes {
			if err := r.DeleteAllOf(ctx, cleanupType,
				client.InNamespace(r.SanitizationNamespace),
				client.MatchingLabels{sanitizationForUIDLabel: string(server.UID)},
			); err != nil {
				errs = append(errs, fmt.Errorf("cleaning up sanitization resource type %T: %w", cleanupType, err))
			}
		}
		return ctrl.Result{}, errors.Join(errs...)
	case metav1.ConditionFalse:
		// Sanitization was explicitly requested via the Released path; proceed to claim creation below.
	default:
		// Condition is Unknown: server reached Available without going through the Released sanitization
		// path (e.g. a freshly discovered server). Do not sanitize it.
		log.V(1).Info("Server has no pending sanitization request, skipping")
		return ctrl.Result{}, nil
	}

	sanitizationClaim, err := r.getOrCreateSanitizationClaim(ctx, server)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("getting or creating sanitization claim: %w", err)
	}
	if sanitizationClaim == nil {
		// Stale claim was deleted; requeue to create a fresh one.
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	_, ok := sanitizationClaim.Labels[constants.SanitizedLabel]
	if !ok {
		log.V(1).Info("Server not yet sanitized")
		return ctrl.Result{}, nil
	}

	log.V(1).Info("Claim reports sanitized, setting sanitized condition")
	base := server.DeepCopy()
	addCondition(server, metav1.Condition{
		Type:    conditionTypeSanitized,
		Status:  metav1.ConditionTrue,
		Reason:  "Sanitized",
		Message: "Server has been sanitized",
	})
	if err := r.Status().Patch(ctx, server, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("setting server %s sanitized condition: %w", server.Name, err)
	}

	log.V(1).Info("Deleting sanitization claim")
	if err := r.Delete(ctx, sanitizationClaim); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("deleting sanitization claim: %w", err)
	}
	return ctrl.Result{}, nil
}

func (r *ServerSanitizationReconciler) getOrCreateSanitizationClaim(ctx context.Context, server *metalv1alpha1.Server) (*metalv1alpha1.ServerClaim, error) {
	log := ctrl.LoggerFrom(ctx)

	serverClaimList := &metalv1alpha1.ServerClaimList{}
	if err := r.List(ctx, serverClaimList,
		client.InNamespace(r.SanitizationNamespace),
		client.MatchingLabels{sanitizationForUIDLabel: string(server.UID)},
	); err != nil {
		return nil, fmt.Errorf("listing sanitization server claims: %w", err)
	}

	var matchingClaims []metalv1alpha1.ServerClaim
	for _, claim := range serverClaimList.Items {
		if !metav1.IsControlledBy(&claim, server) {
			continue
		}

		matchingClaims = append(matchingClaims, claim)
	}
	// Sort matching claims so oldest one wins
	slices.SortFunc(matchingClaims, func(c1, c2 metalv1alpha1.ServerClaim) int {
		return c1.CreationTimestamp.Compare(c2.CreationTimestamp.Time)
	})
	if len(matchingClaims) > 0 {
		matchingClaim := &matchingClaims[0]
		sanitizationUID := matchingClaim.Name
		if len(matchingClaims) > 1 {
			go func() {
				if err := r.cleanupOutdatedSanitizationResources(ctx, server, sanitizationUID); err != nil {
					log.Error(err, "Cleaning outdated sanitization resources")
				}
			}()
		}

		// When signing is enabled, verify the embedded token is still valid.
		// If expired, delete the stale claim (and its owned secret) so the next
		// reconcile creates fresh resources with a new token.
		if len(r.SigningKey) > 0 {
			if stale, err := r.isIgnitionTokenExpired(ctx, matchingClaim); err != nil {
				log.Error(err, "Could not check ignition token expiry; reusing existing claim")
			} else if stale {
				log.Info("Sanitization token expired; deleting stale claim to trigger refresh",
					"claim", klog.KObj(matchingClaim))
				if err := r.Delete(ctx, matchingClaim); client.IgnoreNotFound(err) != nil {
					return nil, fmt.Errorf("deleting expired sanitization claim: %w", err)
				}
				// Return a not-found-style nil so reconcileAvailable retries next tick.
				return nil, nil
			}
		}

		log.V(1).Info("Found matching sanitization claim", "MatchingSanitizationClaim", klog.KObj(matchingClaim))
		return matchingClaim, nil
	}

	sanitizationUID := uuid.NewString()
	log = log.WithValues("SanitizationUID", sanitizationUID)
	log.V(1).Info("No matching sanitization claim found, creating new claim")
	var (
		ignitionSecret    *corev1.Secret
		ignitionSecretRef *corev1.LocalObjectReference
	)
	if r.SanitizationIgnitionProvider != nil {
		ignitionData, err := r.SanitizationIgnitionProvider(ctx, server, sanitizationUID)
		if err != nil {
			return nil, fmt.Errorf("getting server ignition data: %w", err)
		}

		secret := &corev1.Secret{ //nolint:modernize
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize
				Namespace: r.SanitizationNamespace,
				Name:      sanitizationUID,
				Labels: map[string]string{
					sanitizationForUIDLabel: string(server.UID),
				},
			},
			Data: map[string][]byte{
				"ignition": ignitionData,
			},
		}
		if err := r.Create(ctx, secret); err != nil {
			return nil, fmt.Errorf("creating server ignition secret: %w", err)
		}
		ignitionSecret = secret
		ignitionSecretRef = &corev1.LocalObjectReference{
			Name: ignitionSecret.Name,
		}
	}

	sanitizationClaim := &metalv1alpha1.ServerClaim{ //nolint:modernize
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize
			Namespace: r.SanitizationNamespace,
			Name:      sanitizationUID,
			Labels: map[string]string{
				sanitizationForUIDLabel: string(server.UID),
			},
		},
		Spec: metalv1alpha1.ServerClaimSpec{
			Power:             metalv1alpha1.PowerOn,
			ServerRef:         &corev1.LocalObjectReference{Name: server.Name},
			IgnitionSecretRef: ignitionSecretRef,
			Image:             r.SanitizationImage,
			Tolerations:       r.SanitizationTolerations,
		},
	}
	_ = ctrl.SetControllerReference(server, sanitizationClaim, r.Scheme)
	if err := r.Create(ctx, sanitizationClaim); err != nil {
		return nil, fmt.Errorf("creating sanitization claim: %w", err)
	}
	if ignitionSecret != nil {
		baseIgnitionSecret := ignitionSecret.DeepCopy()
		if err := ctrl.SetControllerReference(sanitizationClaim, ignitionSecret, r.Scheme); err != nil {
			return nil, fmt.Errorf("setting server ignition secret: %w", err)
		}
		if err := r.Patch(ctx, ignitionSecret, client.MergeFrom(baseIgnitionSecret)); err != nil {
			return nil, fmt.Errorf("setting ignition to be owned by claim: %w", err)
		}
	}
	return sanitizationClaim, nil
}

// isIgnitionTokenExpired fetches the ignition secret owned by the claim and
// checks whether the embedded JWT token is expired. Returns false (fail-open)
// if no secret is found or the token cannot be extracted.
func (r *ServerSanitizationReconciler) isIgnitionTokenExpired(ctx context.Context, claim *metalv1alpha1.ServerClaim) (bool, error) {
	secret := &corev1.Secret{}
	secretKey := client.ObjectKey{Namespace: claim.Namespace, Name: claim.Name}
	if err := r.Get(ctx, secretKey, secret); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	ignitionData, ok := secret.Data["ignition"]
	if !ok {
		return false, nil
	}
	// The sanitization ignition embeds the JWT as `"token": "<jwt>"` in the
	// /sanitizer/config JSON block. Extract it with a simple string search so
	// we avoid a full YAML+JSON parse of the ignition document.
	rawIgnition := string(ignitionData)
	const marker = `"token": "`
	idx := strings.Index(rawIgnition, marker)
	if idx < 0 {
		return false, nil
	}
	start := idx + len(marker)
	end := strings.IndexByte(rawIgnition[start:], '"')
	if end < 0 {
		return false, nil
	}
	tok := rawIgnition[start : start+end]
	if tok == "" {
		return false, nil
	}
	_, issuedAt, valid, err := token.VerifySignedDiscoveryToken(r.SigningKey, tok)
	if err != nil {
		return false, err
	}
	if !valid {
		// Token invalid (e.g. expired); treat as stale.
		return true, nil
	}
	// Proactively refresh when less than 10% of the token lifetime remains.
	if r.TokenExpiry > 0 {
		expiry := time.Unix(issuedAt, 0).Add(r.TokenExpiry)
		if time.Until(expiry) < r.TokenExpiry/10 {
			return true, nil
		}
	}
	return false, nil
}

func (r *ServerSanitizationReconciler) cleanupOutdatedSanitizationResources(
	ctx context.Context,
	server *metalv1alpha1.Server,
	sanitizationUID string,
) error {
	var (
		cleanupTypes = []client.Object{&metalv1alpha1.ServerClaim{}, &corev1.Secret{}}
		errs         []error
	)
	for _, cleanupType := range cleanupTypes {
		if err := r.DeleteAllOf(ctx, cleanupType,
			client.InNamespace(r.SanitizationNamespace),
			client.MatchingLabels{sanitizationForUIDLabel: string(server.UID)},
			client.MatchingFieldsSelector{
				Selector: fields.OneTermEqualSelector("metadata.name", sanitizationUID),
			},
		); err != nil {
			errs = append(errs, fmt.Errorf("cleaning up outdated sanitization resource type %T: %w",
				cleanupType, err))
		}
	}
	return errors.Join(errs...)
}

func (r *ServerSanitizationReconciler) serverPredicate() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		server := obj.(*metalv1alpha1.Server)
		if state := server.Status.State; state != metalv1alpha1.ServerStateAvailable &&
			state != metalv1alpha1.ServerStateReleased {
			return false
		}

		return getConditionStatus(server, conditionTypeSanitized) != metav1.ConditionTrue
	})
}

func (r *ServerSanitizationReconciler) serverClaimPredicate() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		serverClaim := obj.(*metalv1alpha1.ServerClaim)
		_, ok := serverClaim.GetLabels()[sanitizationForUIDLabel]
		return ok
	})
}

func (r *ServerSanitizationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("serversanitization").
		For(
			&metalv1alpha1.Server{},
			builder.WithPredicates(r.serverPredicate()),
		).
		Owns(
			&metalv1alpha1.ServerClaim{},
			builder.WithPredicates(r.serverClaimPredicate()),
		).
		Complete(r)
}

func getConditionStatus(server *metalv1alpha1.Server, conditionType string) metav1.ConditionStatus {
	for _, condition := range server.Status.Conditions {
		if condition.Type == conditionType {
			return condition.Status
		}
	}
	return metav1.ConditionUnknown
}

func addCondition(server *metalv1alpha1.Server, conditionsToAdd ...metav1.Condition) (modified bool) {
	for _, condToAdd := range conditionsToAdd {
		idx := slices.IndexFunc(server.Status.Conditions, func(cond metav1.Condition) bool {
			return cond.Type == condToAdd.Type
		})
		if idx < 0 {
			condToAdd.LastTransitionTime = metav1.Now()
			server.Status.Conditions = append(server.Status.Conditions, condToAdd)
			modified = true
			continue
		}

		actualCond := server.Status.Conditions[idx]
		if actualCond.Reason == condToAdd.Reason &&
			actualCond.Status == condToAdd.Status &&
			actualCond.Message == condToAdd.Message {
			continue
		}

		condToAdd.LastTransitionTime = metav1.Now()
		server.Status.Conditions[idx] = condToAdd
		modified = true
	}
	return modified
}
