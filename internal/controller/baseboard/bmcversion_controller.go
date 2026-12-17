// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ironcore-dev/controller-utils/clientutils"
	"github.com/ironcore-dev/controller-utils/conditionutils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	constants "github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	utils "github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	"github.com/ironcore-dev/metal-maintenance-operator/pkg/bmcutils"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"github.com/stmcginnis/gofish"
	"github.com/stmcginnis/gofish/schemas"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	bmcVersionFinalizer = "baseboard.metal.ironcore.dev/bmcversion"

	ReasonBMCVersionCompletionConditionApplied     = "BMCVersionUpgraded"
	ReasonBMCVersionCompletionConditionInitialized = "BMCVersionNotYetUpgraded"
	ReasonBMCVersionCompletionConditionInProgress  = "BMCVersionUpgradeInProgress"
)

// BMCVersionReconciler reconciles a BMCVersion object
type BMCVersionReconciler struct {
	client.Client
	ManagerNamespace   string
	DefaultProtocol    metalv1alpha1.ProtocolScheme
	SkipCertValidation bool
	Scheme             *runtime.Scheme
	BMCOptions         bmc.Options
	ResyncInterval     time.Duration
	// UpgradeTimeoutExpiry bounds how long an issued upgrade may take until it is verified.
	// A value <= 0 disables the timeout.
	UpgradeTimeoutExpiry        time.Duration
	Conditions                  *conditionutils.Accessor
	DefaultFailedAutoRetryCount int32
	// MinBMCResetInterval is the minimum time that must have passed since a BMC's last
	// completed reset.  Set to 0 to always reset.
	MinBMCResetInterval time.Duration
}

// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcversions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcversions/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcversions/finalizers,verbs=update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=bmcs,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="batch",resources=jobs,verbs=get;list;watch;create;update;patch;delete

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *BMCVersionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	bmcVersion := &baseboardv1alpha1.BMCVersion{}
	if err := r.Get(ctx, req.NamespacedName, bmcVersion); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Reconciling BMCVersion")

	return r.reconcileExists(ctx, bmcVersion)
}

func (r *BMCVersionReconciler) reconcileExists(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (ctrl.Result, error) {
	ok, err := r.shouldDelete(ctx, bmcVersion)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ok {
		return r.delete(ctx, bmcVersion)
	}
	return r.reconcile(ctx, bmcVersion)
}

func (r *BMCVersionReconciler) shouldDelete(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (bool, error) {
	isProgressing := func() (bool, error) {
		if bmcVersion.Status.State != baseboardv1alpha1.BMCVersionStateInProgress {
			return false, nil
		}
		if _, err := r.getBMCFromBMCVersion(ctx, bmcVersion); apierrors.IsNotFound(err) {
			return false, nil
		}
		return utils.IsAnyServerMaintenanceActive(ctx, r.Client, bmcVersion.Spec.ServerMaintenanceRefs)
	}
	return utils.ShouldProceedWithDeletion(ctx, bmcVersion, bmcVersionFinalizer, isProgressing)
}

func (r *BMCVersionReconciler) delete(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Deleting BMCVersion")
	if !controllerutil.ContainsFinalizer(bmcVersion, bmcVersionFinalizer) {
		return ctrl.Result{}, nil
	}

	if len(bmcVersion.Spec.ServerMaintenanceRefs) > 0 {
		active, err := utils.IsAnyServerMaintenanceActive(ctx, r.Client, bmcVersion.Spec.ServerMaintenanceRefs)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to check maintenance state: %w", err)
		}
		if active {
			log.V(1).Info("Skipping delete as BMCVersion is under active maintenance")
			return r.reconcile(ctx, bmcVersion)
		}
	}

	if err := r.cleanupCompletionCondition(ctx, bmcVersion); err != nil {
		return ctrl.Result{}, err
	}

	log.V(1).Info("Ensuring that the finalizer is removed")
	if modified, err := clientutils.PatchEnsureNoFinalizer(ctx, r.Client, bmcVersion, bmcVersionFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	log.V(1).Info("Deleted BMCVersion")
	return ctrl.Result{}, nil
}

// cleanupCompletionCondition removes Spec.CompletionConditionType, if set, from every Server
// related to this BMCVersion's BMC, so a future BMCVersion reusing the same condition type
// doesn't skip initialization because of a stale condition left behind by this deleted object.
func (r *BMCVersionReconciler) cleanupCompletionCondition(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) error {
	if bmcVersion.Spec.CompletionConditionType == "" || bmcVersion.Spec.BMCRef == nil {
		return nil
	}
	serverList := &metalv1alpha1.ServerList{}
	if err := r.List(ctx, serverList, client.MatchingFields{constants.BMCRefField: bmcVersion.Spec.BMCRef.Name}); err != nil {
		return fmt.Errorf("failed to list servers for completion condition cleanup: %w", err)
	}
	for i := range serverList.Items {
		if err := utils.RemoveServerCondition(ctx, r.Client, &serverList.Items[i], bmcVersion.Spec.CompletionConditionType); err != nil {
			return err
		}
	}
	return nil
}

func (r *BMCVersionReconciler) removeServerMaintenances(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) error {
	log := ctrl.LoggerFrom(ctx)

	log.V(1).Info("Removing orphan ServerMaintenances")

	// List all ServerMaintenance objects owned by this BMCVersion using owner references
	serverMaintenanceList := &maintenancev1alpha1.ServerMaintenanceList{}
	if err := clientutils.ListAndFilterControlledBy(ctx, r.Client, bmcVersion, serverMaintenanceList); err != nil {
		return fmt.Errorf("failed to list ServerMaintenance objects: %w", err)
	}

	var finalErr []error

	// Delete all ServerMaintenance objects owned by this BMCVersion
	for i := range serverMaintenanceList.Items {
		serverMaintenance := &serverMaintenanceList.Items[i]
		if serverMaintenance.DeletionTimestamp.IsZero() && metav1.IsControlledBy(serverMaintenance, bmcVersion) {
			log.V(1).Info("Deleting ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance))
			if err := r.Delete(ctx, serverMaintenance); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				log.V(1).Info("Failed to delete ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance))
				finalErr = append(finalErr, err)
			}
		} else {
			log.V(1).Info(
				"Skipping deletion of ServerMaintenance as it has a different owner",
				"ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance),
				"State", serverMaintenance.Status.State)
		}
	}

	if len(finalErr) == 0 {
		if err := r.patchMaintenanceRequestRefOnBMCVersion(ctx, bmcVersion, nil); err != nil {
			return fmt.Errorf("failed to clean up serverMaintenance ref in bmcVersion status: %w", err)
		}
		log.V(1).Info("ServerMaintenance ref all cleaned up")
	}
	return errors.Join(finalErr...)
}

func (r *BMCVersionReconciler) reconcile(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldIgnoreReconciliation(bmcVersion) {
		log.V(1).Info("Skipped BMCVersion reconciliation")
		return ctrl.Result{}, nil
	}

	if modified, err := clientutils.PatchEnsureFinalizer(ctx, r.Client, bmcVersion, bmcVersionFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	return r.ensureBMCVersionStateTransition(ctx, bmcVersion)
}

func (r *BMCVersionReconciler) ensureBMCVersionStateTransition(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	// Evaluated before the BMC is fetched, so an unreachable BMC cannot keep the upgrade InProgress forever.
	if timedOut, err := r.checkUpgradeTimeout(ctx, bmcVersion); timedOut || err != nil {
		return ctrl.Result{}, err
	}

	bmcObj, err := r.getBMCFromBMCVersion(ctx, bmcVersion)
	if err != nil {
		log.V(1).Info("Referred BMC object could not be fetched", "BMCVersion", bmcVersion.Name)
		return ctrl.Result{}, err
	}

	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions, nil)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC is not available, skipping", "BMC", bmcObj.Name, "error", err)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		log.Error(err, "Failed to create BMC client", "BMC", bmcObj.Name)
		return ctrl.Result{}, err
	}
	defer bmcClient.Logout()

	switch bmcVersion.Status.State {
	case "", baseboardv1alpha1.BMCVersionStatePending:
		// remove the retry annotation if it's present as we are retrying now
		if utils.ShouldRetryReconciliation(bmcVersion) {
			bmcVersionBase := bmcVersion.DeepCopy()
			annotations := bmcVersion.GetAnnotations()
			delete(annotations, constants.OperationAnnotation)
			bmcVersion.SetAnnotations(annotations)
			if err := r.Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion for retrying: %w", err)
			}
			return ctrl.Result{}, nil
		}
		if err := r.ensureCompletionConditionInitialized(ctx, bmcClient, bmcVersion); err != nil {
			return ctrl.Result{}, err
		}
		satisfied, reasons, err := r.checkBMCVersionReadinessGates(ctx, bmcClient, bmcVersion)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates not satisfied", "Reasons", reasons)
			// Never hold a ServerMaintenance while blocked on gates: the sibling this object
			// waits for may need exclusive access to the same Servers to settle (deadlock). A
			// retry (Failed -> Pending) carries the maintenance over, so release it here.
			// Owned ServerMaintenances are discovered via owner references,
			// so cleanup must also run when the refs were never persisted.
			if err := r.removeServerMaintenances(ctx, bmcVersion); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, r.patchBMCVersionReadinessGatesNotSatisfied(ctx, bmcVersion, baseboardv1alpha1.BMCVersionStatePending, reasons)
		}
		if err := r.markBMCVersionReadinessGatesSatisfied(ctx, bmcVersion, bmcVersion.Status.State); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.removeServerMaintenanceRefAndResetConditions(ctx, bmcVersion, bmcClient, bmcObj)
	case baseboardv1alpha1.BMCVersionStateInProgress:
		return r.handleBMCVersionInProgressState(ctx, bmcVersion, bmcClient, bmcObj)
	case baseboardv1alpha1.BMCVersionStateCompleted:
		return r.handleBMCVersionCompletedState(ctx, bmcVersion, bmcClient, bmcObj)
	case baseboardv1alpha1.BMCVersionStateFailed:
		return r.handleFailedState(ctx, bmcClient, bmcVersion, bmcObj)
	}

	log.V(1).Info("Unknown State found", "State", bmcVersion.Status.State)
	return ctrl.Result{}, nil
}

// handleBMCVersionInProgressState handles the BMCVersion reconciliation while in the
// InProgress state
func (r *BMCVersionReconciler) handleBMCVersionInProgressState(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, bmcClient bmc.BMC, bmcObj *metalv1alpha1.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	requeue, err := r.requestMaintenanceOnServers(ctx, bmcClient, bmcVersion)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to request maintenance on servers: %w", err)
	}
	if requeue {
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}
	condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionServerMaintenanceWaiting)
	if err != nil {
		return ctrl.Result{}, err
	}

	if ok := r.checkIfMaintenanceGranted(ctx, bmcClient, bmcVersion); !ok {
		satisfied, reasons, err := r.checkBMCVersionReadinessGates(ctx, bmcClient, bmcVersion)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates no longer satisfied while waiting for maintenance approval, reverting to Pending", "Reasons", reasons)
			if err := r.removeServerMaintenances(ctx, bmcVersion); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, r.patchBMCVersionReadinessGatesNotSatisfied(ctx, bmcVersion, baseboardv1alpha1.BMCVersionStatePending, reasons)
		}
		if condition.Status != metav1.ConditionTrue {
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonMaintenanceWaiting),
				conditionutils.UpdateMessage(fmt.Sprintf("Waiting for approval of %v", bmcVersion.Spec.ServerMaintenanceRefs)),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
			}
			if err := r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, bmcVersion.Status.State, bmcVersion.Status.UpgradeTask, condition); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion ServerMaintenance waiting conditions: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	// once in maintenance, clear the waiting condition if present
	if condition.Reason != constants.ReasonMaintenanceApproved {
		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonMaintenanceApproved),
			conditionutils.UpdateMessage("Servers are now in Maintenance mode"),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update ServerMaintenance condition: %w", err)
		}

		if err := r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, bmcVersion.Status.State, bmcVersion.Status.UpgradeTask, condition); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion ServerMaintenance waiting completed conditions: %w", err)
		}
		return ctrl.Result{}, nil
	}

	if err := r.ensureCompletionConditionInProgress(ctx, bmcClient, bmcVersion); err != nil {
		return ctrl.Result{}, err
	}

	if ok, err := r.resetBMC(ctx, bmcVersion, bmcObj, constants.ConditionResetIssued); !ok || err != nil {
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to reset bmc %s: %w", client.ObjectKeyFromObject(bmcObj), err)
		}
		return ctrl.Result{}, nil
	}

	return r.handleUpgradeInProgressState(ctx, bmcVersion, bmcClient, bmcObj)
}

// handleBMCVersionCompletedState re-checks readiness gates, actual state on every resync while Completed
func (r *BMCVersionReconciler) handleBMCVersionCompletedState(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, bmcClient bmc.BMC, bmcObj *metalv1alpha1.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	satisfied, reasons, err := r.checkBMCVersionReadinessGates(ctx, bmcClient, bmcVersion)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !satisfied {
		log.V(1).Info("Readiness gates no longer satisfied, staying Completed", "Reasons", reasons)
		// Clean up ServerMaintenance refs; the upgrade is already completed, so holding
		// maintenance serves no purpose regardless of downstream gate status.
		if err := r.removeServerMaintenances(ctx, bmcVersion); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.patchBMCVersionReadinessGatesNotSatisfied(ctx, bmcVersion, baseboardv1alpha1.BMCVersionStateCompleted, reasons)
	}
	if err := r.markBMCVersionReadinessGatesSatisfied(ctx, bmcVersion, baseboardv1alpha1.BMCVersionStateCompleted); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.removeServerMaintenanceRefAndResetConditions(ctx, bmcVersion, bmcClient, bmcObj); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// patchBMCVersionReadinessGatesNotSatisfied patches the ReadinessGatesSatisfied condition to
// False with the given reasons and persists the given state unchanged.
func (r *BMCVersionReconciler) patchBMCVersionReadinessGatesNotSatisfied(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, state baseboardv1alpha1.BMCVersionState, reasons []string) error {
	condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
	if err != nil {
		return fmt.Errorf("failed to get readiness gates condition: %w", err)
	}
	if err := r.Conditions.Update(
		condition,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
		conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
	); err != nil {
		return fmt.Errorf("failed to update readiness gates condition: %w", err)
	}
	return r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, state, bmcVersion.Status.UpgradeTask, condition)
}

// markBMCVersionReadinessGatesSatisfied patches ConditionReadinessGatesSatisfied to True if it
// isn't already, so a previously-recorded failure does not remain stale once gates pass. It is a
// no-op when no ReadinessGates are configured and no condition has been recorded yet, so ungated
// resources never gain this condition out of nowhere; but if one was already set (e.g. from a
// transient error on an otherwise-ungated resource), it gets cleared to True instead of staying
// stuck at False forever.
func (r *BMCVersionReconciler) markBMCVersionReadinessGatesSatisfied(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, state baseboardv1alpha1.BMCVersionState) error {
	hasExisting := apimeta.FindStatusCondition(bmcVersion.Status.Conditions, ConditionReadinessGatesSatisfied) != nil
	if len(bmcVersion.Spec.ReadinessGates) == 0 && !hasExisting {
		return nil
	}
	condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
	if err != nil {
		return fmt.Errorf("failed to get readiness gates condition: %w", err)
	}
	if condition.Status == metav1.ConditionTrue {
		return nil
	}
	if err := r.Conditions.Update(
		condition,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(ReasonReadinessGatesSatisfied),
		conditionutils.UpdateMessage("Readiness gates satisfied"),
	); err != nil {
		return fmt.Errorf("failed to update readiness gates condition: %w", err)
	}
	return r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, state, bmcVersion.Status.UpgradeTask, condition)
}

// ensureCompletionConditionInitialized makes sure Spec.CompletionConditionType, if set, is
// present on every Server with an explicit status (False)
func (r *BMCVersionReconciler) ensureCompletionConditionInitialized(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion) error {
	if bmcVersion.Spec.CompletionConditionType == "" {
		return nil
	}
	servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
	if err != nil {
		return fmt.Errorf("failed to get servers for completion condition initialization: %w", err)
	}
	for _, server := range servers {
		if apimeta.FindStatusCondition(server.Status.Conditions, bmcVersion.Spec.CompletionConditionType) != nil {
			continue
		}
		if err := utils.PatchServerCondition(ctx, r.Client, server, bmcVersion.Spec.CompletionConditionType, metav1.ConditionFalse, ReasonBMCVersionCompletionConditionInitialized, fmt.Sprintf("BMCVersion %s has not yet upgraded", bmcVersion.Name)); err != nil {
			return err
		}
	}
	return nil
}

// ensureCompletionConditionInProgress patches Spec.CompletionConditionType, if set, to
// Status=Unknown with ReasonBMCVersionCompletionConditionInProgress on every Server, once
// maintenance has been granted and the real upgrade work is about to start. It is a no-op if the
// condition is already recording this phase, so it isn't re-patched every reconcile.
func (r *BMCVersionReconciler) ensureCompletionConditionInProgress(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion) error {
	if bmcVersion.Spec.CompletionConditionType == "" {
		return nil
	}
	servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
	if err != nil {
		return fmt.Errorf("failed to get servers for completion condition in-progress patch: %w", err)
	}
	for _, server := range servers {
		existing := apimeta.FindStatusCondition(server.Status.Conditions, bmcVersion.Spec.CompletionConditionType)
		if existing != nil && existing.Reason == ReasonBMCVersionCompletionConditionInProgress {
			continue
		}
		if err := utils.PatchServerCondition(ctx, r.Client, server, bmcVersion.Spec.CompletionConditionType, metav1.ConditionUnknown, ReasonBMCVersionCompletionConditionInProgress, fmt.Sprintf("BMCVersion %s upgrade in progress", bmcVersion.Name)); err != nil {
			return err
		}
	}
	return nil
}

func (r *BMCVersionReconciler) checkBMCVersionReadinessGates(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion) (bool, []string, error) {
	if len(bmcVersion.Spec.ReadinessGates) == 0 {
		return true, nil, nil
	}
	servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
	if err != nil {
		return false, nil, fmt.Errorf("failed to get servers for readiness gate check: %w", err)
	}
	satisfied, reasons := utils.GatesSatisfiedForServers(servers, bmcVersion.Spec.ReadinessGates)
	return satisfied, reasons, nil
}

func (r *BMCVersionReconciler) handleUpgradeInProgressState(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	bmcClient bmc.BMC,
	BMC *metalv1alpha1.BMC,
) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	issuedCondition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionVersionUpgradeIssued)
	if err != nil {
		return ctrl.Result{}, err
	}

	if issuedCondition.Status != metav1.ConditionTrue {
		log.V(1).Info("Issuing upgrade of BMC version")
		switch BMC.Status.PowerState {
		case metalv1alpha1.OnPowerState:
			// proceed silently
		case metalv1alpha1.UnknownPowerState:
			log.V(1).Info("BMC PowerState unknown, continuing anyway", "BMC", BMC.Name, "PowerState", BMC.Status.PowerState)
		default:
			log.V(1).Info("BMC is not powered on, cannot proceed", "BMC", BMC.Name, "PowerState", BMC.Status.PowerState)
			return ctrl.Result{}, nil
		}
		// Check for pending component upgrade BEFORE issuing upgrade to avoid interrupting staged firmware
		hasPending, err := bmcClient.CheckBMCPendingComponentUpgrade(ctx, bmc.ComponentTypeBMC)
		if err != nil {
			if errors.Is(err, bmc.ErrNotSupported) {
				log.V(1).Info("Pending component upgrade check not supported by this vendor, proceeding with upgrade", "BMC", BMC.Name)
			} else {
				log.Error(err, "Failed to check pending component upgrade, requeueing", "BMC", BMC.Name)
				return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
			}
		} else if hasPending {
			log.V(1).Info("Pending component upgrade detected, deferring BMC upgrade to avoid interruption", "BMC", BMC.Name)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		return ctrl.Result{}, r.issueBMCUpgrade(ctx, bmcVersion, bmcClient, BMC, issuedCondition)
	}

	completedCondition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionVersionUpgradeCompleted)
	if err != nil {
		return ctrl.Result{}, err
	}

	if completedCondition.Status != metav1.ConditionTrue {
		log.V(1).Info("Check upgrade task of BMC")
		ctrlResult, err := r.checkBMCUpgradeStatus(ctx, bmcVersion, bmcClient, BMC, completedCondition)
		if fetchErr, ok := errors.AsType[*utils.BMCTaskFetchFailedError](err); ok {
			return r.handleUpgradeTaskFetchFailure(ctx, bmcVersion, bmcClient, BMC, completedCondition, fetchErr, ctrlResult)
		}
		if err == nil {
			r.recordUpgradeTaskNotFound(ctx, bmcVersion, false, constants.ReasonUpgradeTaskFound, "Upgrade task found on the BMC")
		}
		return ctrlResult, err
	}

	if ok, err := r.resetBMC(ctx, bmcVersion, BMC, constants.ConditionVersionUpgradeReboot); !ok || err != nil {
		return ctrl.Result{}, err
	}

	condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionVersionUpgradeVerification)
	if err != nil {
		return ctrl.Result{}, err
	}

	if condition.Status != metav1.ConditionTrue {
		log.V(1).Info("Verify BMC Version update")

		currentBMCVersion, err := r.getBMCVersionFromBMC(ctx, bmcClient, BMC)
		if err != nil {
			return ctrl.Result{}, err
		}
		if currentBMCVersion != bmcVersion.Spec.Version {
			// TODO: Add timeout
			log.V(1).Info("BMC version not updated", "current BMC Version", currentBMCVersion, "Required Version", bmcVersion.Spec.Version)
			if condition.Reason == "" {
				if err := r.Conditions.Update(
					condition,
					conditionutils.UpdateStatus(corev1.ConditionFalse),
					conditionutils.UpdateReason("VerifyBMCVersionUpdate"),
					conditionutils.UpdateMessage("waiting for BMC Version update"),
				); err != nil {
					log.Error(err, "Failed to update the conditions status, retrying")
					return ctrl.Result{}, err
				}
			}
			log.V(1).Info("Waiting for BMC version to reflect the new version")
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}

		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonVersionUpdateVerified),
			conditionutils.UpdateMessage("BMC Version updated"),
		); err != nil {
			log.Error(err, "Failed to update the conditions status, retrying")
			return ctrl.Result{}, err
		}
		log.V(1).Info("BMC Version updated", "Version", currentBMCVersion)
		return ctrl.Result{}, r.patchBMCVersionStatusAndCondition(
			ctx, bmcVersion, baseboardv1alpha1.BMCVersionStateCompleted, bmcVersion.Status.UpgradeTask, condition,
		)
	}

	log.V(1).Info("Unknown Conditions found", "Condition", condition.Type)
	return ctrl.Result{}, nil
}

// checkUpgradeTimeout fails the BMCVersion if the upgrade has not been verified within
// r.UpgradeTimeoutExpiry of being issued. This covers the upgrade task, the BMC reset and the
// version verification, including a task the BMC no longer returns.

func (r *BMCVersionReconciler) checkUpgradeTimeout(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (bool, error) {
	if bmcVersion.Status.State != baseboardv1alpha1.BMCVersionStateInProgress {
		return false, nil
	}
	issuedCondition := apimeta.FindStatusCondition(bmcVersion.Status.Conditions, constants.ConditionVersionUpgradeIssued)
	if !utils.UpgradeTimeoutExceeded(issuedCondition, r.UpgradeTimeoutExpiry, time.Now()) {
		return false, nil
	}
	startTime := issuedCondition.LastTransitionTime.Time
	ctrl.LoggerFrom(ctx).V(1).Info("Timeout while upgrading the BMC version")
	timedOut, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionVersionUpgradeTimedOut)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for timeout of BMC version upgrade: %w", err)
	}
	if err := r.Conditions.Update(
		timedOut,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonVersionUpgradeTimedOut),
		conditionutils.UpdateMessage(fmt.Sprintf("Timeout after: %v. upgradeIssuedAt: %v. timedOut on: %v", r.UpgradeTimeoutExpiry, startTime, time.Now().String())),
	); err != nil {
		return false, fmt.Errorf("failed to update upgrade timeout condition: %w", err)
	}
	return true, r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, baseboardv1alpha1.BMCVersionStateFailed, bmcVersion.Status.UpgradeTask, timedOut)
}

// handleUpgradeTaskFetchFailure handles the BMC not returning the upgrade task. A task the BMC
// cannot find is recorded in the UpgradeTaskNotFound condition. Some vendors delete the task once
// the upgrade is done, so the current version is checked and the workflow proceeds if it matches.
func (r *BMCVersionReconciler) handleUpgradeTaskFetchFailure(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	bmcClient bmc.BMC,
	BMC *metalv1alpha1.BMC,
	completedCondition *metav1.Condition,
	fetchErr *utils.BMCTaskFetchFailedError,
	ctrlResult ctrl.Result,
) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Failed to fetch BMC upgrade task status from BMC", "error", fetchErr)
	if fetchErr.NotFound() {
		r.recordUpgradeTaskNotFound(ctx, bmcVersion, true, constants.ReasonUpgradeTaskNotFound, fetchErr.NotFoundMessage())
	}

	currentBMCVersion, errVersionFetch := r.getBMCVersionFromBMC(ctx, bmcClient, BMC)
	if errVersionFetch != nil {
		// need to give time if BMC is not responding, hence requeue
		log.Error(errors.Join(fetchErr, errVersionFetch), "Failed to fetch current BMC version from BMC after upgrade task fetch failure")
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}
	if currentBMCVersion != bmcVersion.Spec.Version {
		log.V(1).Info("BMC version not updated yet, need to wait for task details", "Version", currentBMCVersion, "DesiredVersion", bmcVersion.Spec.Version)
		return ctrlResult, fetchErr
	}

	// mark as completed, and procced with the workflow as the task might have been deleted post successful upgrade
	log.V(1).Info("BMC version shows upgraded successfully even though task fetch failure", "Version", currentBMCVersion)
	r.recordUpgradeTaskNotFound(ctx, bmcVersion, false, constants.ReasonUpgradeTaskNotRequired, "BMC version already matches the requested version")
	if err := r.Conditions.Update(
		completedCondition,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonUpgradeTaskCompleted),
		conditionutils.UpdateMessage("Upgrade Task is missing. BMC version successfully upgraded to: "+bmcVersion.Spec.Version),
	); err != nil {
		return ctrlResult, fmt.Errorf("failed to update conditions: %w", err)
	}
	return ctrlResult, r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, bmcVersion.Status.State, utils.UpgradeTaskNotAvailable(bmcVersion.Status.UpgradeTask), completedCondition)
}

// recordUpgradeTaskNotFound sets or clears the UpgradeTaskNotFound condition and persists it only
// when it changed. It is informational only: a failure is logged and never alters the reconcile flow.
func (r *BMCVersionReconciler) recordUpgradeTaskNotFound(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, notFound bool, reason, message string) {
	base := bmcVersion.DeepCopy()
	changed, err := utils.SetUpgradeTaskNotFound(r.Conditions, &bmcVersion.Status.Conditions, notFound, reason, message)
	if err == nil && changed {
		err = r.Status().Patch(ctx, bmcVersion, client.MergeFrom(base))
	}
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "Failed to record the UpgradeTaskNotFound condition")
	}
}

func (r *BMCVersionReconciler) handleFailedState(
	ctx context.Context,
	bmcClient bmc.BMC,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	BMC *metalv1alpha1.BMC,
) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldRetryReconciliation(bmcVersion) {
		log.V(1).Info("Retrying BMCVersion as per annotation")
		if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, bmcVersion, BMC); err != nil || !ready {
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
		}
		bmcVersionBase := bmcVersion.DeepCopy()
		bmcVersion.Status.FailedAttempts = 0
		bmcVersion.Status.State = baseboardv1alpha1.BMCVersionStatePending
		bmcVersion.Status.UpgradeTask = nil
		bmcVersion.Status.ObservedGeneration = bmcVersion.Generation
		annotations := bmcVersion.GetAnnotations()

		retryCondition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get retry condition for BMCVersion: %w", err)
		}
		if retryCondition.Status != metav1.ConditionTrue {
			err := r.Conditions.Update(retryCondition,
				conditionutils.UpdateStatus(metav1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonRetryOfFailedResourceIssued),
				conditionutils.UpdateMessage(annotations[constants.OperationAnnotation]),
			)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update retry condition for BMCVersion: %w", err)
			}
		}
		bmcVersion.Status.Conditions = []metav1.Condition{*retryCondition}
		if err := r.Status().Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion status for retrying: %w", err)
		}
		return ctrl.Result{}, nil
	}
	var maxAttempts int32
	if bmcVersion.Spec.RetryPolicy != nil && bmcVersion.Spec.RetryPolicy.MaxAttempts != nil {
		// if RetryPolicy is given (even if MaxAttempts is 0), do not use the default value.
		maxAttempts = *bmcVersion.Spec.RetryPolicy.MaxAttempts
	} else if r.DefaultFailedAutoRetryCount > 0 {
		// set the retry to this, if the optional RetryPolicy is not given and default retry count is set on the reconciler.
		maxAttempts = r.DefaultFailedAutoRetryCount
	}
	if maxAttempts > 0 {
		if bmcVersion.Status.ObservedGeneration != bmcVersion.Generation {
			// if the generation has changed, it means the spec has been updated after the failure, we can reset the retry count and retry.
			// Persist FailedAttempts and ObservedGeneration together, atomically, right away
			bmcVersionBase := bmcVersion.DeepCopy()
			bmcVersion.Status.FailedAttempts = 0
			bmcVersion.Status.ObservedGeneration = bmcVersion.Generation
			if err := r.Status().Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion status for retry count reset: %w", err)
			}
		}
		if bmcVersion.Status.FailedAttempts < maxAttempts {
			log.V(1).Info("Retrying BMCVersion automatically", "FailedAttempts", bmcVersion.Status.FailedAttempts)
			if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, bmcVersion, BMC); err != nil || !ready {
				return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
			}
			bmcVersionBase := bmcVersion.DeepCopy()
			bmcVersion.Status.State = baseboardv1alpha1.BMCVersionStatePending
			bmcVersion.Status.UpgradeTask = nil
			bmcVersion.Status.ObservedGeneration = bmcVersion.Generation
			retryCondition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to get Retry condition for BMCVersion: %w", err)
			}
			if retryCondition.Status == metav1.ConditionTrue {
				// keep the condition if it's already true,
				// otherwise SET resource will patch the retry annotation again.
				bmcVersion.Status.Conditions = []metav1.Condition{*retryCondition}
			} else {
				bmcVersion.Status.Conditions = nil
			}
			bmcVersion.Status.FailedAttempts++
			if err := r.Status().Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion status for auto-retrying: %w", err)
			}
			return ctrl.Result{}, nil
		}
	}
	// Keep status consistent when retries are disabled or exhausted.
	if bmcVersion.Status.FailedAttempts != 0 &&
		(maxAttempts == 0 || bmcVersion.Status.ObservedGeneration != bmcVersion.Generation) {
		bmcVersionBase := bmcVersion.DeepCopy()
		bmcVersion.Status.FailedAttempts = 0
		bmcVersion.Status.ObservedGeneration = bmcVersion.Generation
		if err := r.Status().Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCVersion status for disabled auto-retry: %w", err)
		}
	}
	log.V(1).Info("Failed to upgrade BMC via BMCVersion", "BMCVersion", bmcVersion.Name, "BMC", BMC.Name)
	return ctrl.Result{}, nil
}

// ensureResetBeforeRetry makes sure all referenced servers' ServerMaintenance is active, then
// resets the BMC before a Failed BMCVersion is retried
func (r *BMCVersionReconciler) ensureResetBeforeRetry(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion, bmcObj *metalv1alpha1.BMC) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	// checkIfMaintenanceGranted treats nil ServerMaintenanceRefs as trivially granted
	// (nothing to wait for), which is only correct once requestMaintenanceOnServers has
	// actually run; guard with the nil check so "not yet requested" isn't mistaken for
	// "already active" here.
	maintenanceActive := bmcVersion.Spec.ServerMaintenanceRefs != nil && r.checkIfMaintenanceGranted(ctx, bmcClient, bmcVersion)
	if !maintenanceActive {
		// Only gate while maintenance hasn't been granted yet (i.e. before/while
		// requesting it). Once ServerMaintenance is active, this resource already
		// holds exclusive access to these Servers, so a sibling resource sharing one
		// is blocked behind that very ServerMaintenance - continuing to gate here
		// could deadlock against that sibling (it waits for us to release
		// ServerMaintenance, we'd wait for its condition).
		satisfied, reasons, err := r.checkBMCVersionReadinessGates(ctx, bmcClient, bmcVersion)
		if err != nil {
			return false, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates not satisfied, waiting before resetting for retry", "Reasons", reasons)
			// A queued (not yet active) request must not keep its place in line while blocked.
			// cleanup is owner-based and must also run when they were never persisted.
			if err := r.removeServerMaintenances(ctx, bmcVersion); err != nil {
				return false, err
			}
			return false, r.patchBMCVersionReadinessGatesNotSatisfied(ctx, bmcVersion, bmcVersion.Status.State, reasons)
		}
		if err := r.markBMCVersionReadinessGatesSatisfied(ctx, bmcVersion, bmcVersion.Status.State); err != nil {
			return false, err
		}
	}
	if requeue, err := r.requestMaintenanceOnServers(ctx, bmcClient, bmcVersion); err != nil || requeue {
		return false, err
	}
	if !maintenanceActive && !r.checkIfMaintenanceGranted(ctx, bmcClient, bmcVersion) {
		log.V(1).Info("Waiting for ServerMaintenance before resetting BMC for retry", "BMC", bmcObj.Name)
		return false, nil
	}
	log.V(1).Info("Resetting BMC for retry")
	return r.resetBMC(ctx, bmcVersion, bmcObj, constants.ConditionRetryResetIssued)
}

func (r *BMCVersionReconciler) getBMCVersionFromBMC(ctx context.Context, bmcClient bmc.BMC, BMC *metalv1alpha1.BMC) (string, error) {
	currentBMCVersion, err := bmcClient.GetBMCVersion(ctx, BMC.Spec.BMCUUID)
	if err != nil {
		return currentBMCVersion, fmt.Errorf("failed to load BMC version: %w for BMC %v", err, BMC.Name)
	}

	return currentBMCVersion, nil
}

func (r *BMCVersionReconciler) checkIfMaintenanceGranted(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion) bool {
	log := logf.FromContext(ctx)
	// todo length
	if bmcVersion.Spec.ServerMaintenanceRefs == nil {
		return true
	}

	servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
	if err != nil {
		log.Error(err, "Failed to get referred servers to determine maintenance state")
		return false
	}

	if len(bmcVersion.Spec.ServerMaintenanceRefs) != len(servers) {
		log.V(1).Info("Not all servers have Maintenance", "ServerMaintenanceRefs", bmcVersion.Spec.ServerMaintenanceRefs, "Servers", servers)
		return false
	}

	serverNames := make(map[string]struct{}, len(servers))
	for _, s := range servers {
		serverNames[s.Name] = struct{}{}
	}

	// The ServerMaintenance controller is solely responsible for requesting and confirming
	// that the Server is actually Parked before moving to InMaintenance, and for keeping
	// both in sync afterwards, so we only need to trust its reported state here.
	for _, ref := range bmcVersion.Spec.ServerMaintenanceRefs {
		maintenance, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, &ref)
		if err != nil {
			log.Error(err, "Failed to get referenced ServerMaintenance", "ServerMaintenance", ref.Name)
			return false
		}
		if maintenance.Spec.ServerRef == nil || maintenance.Spec.ServerRef.Name == "" {
			log.V(1).Info("ServerMaintenance has no ServerRef", "ServerMaintenance", maintenance.Name)
			return false
		}
		if _, ok := serverNames[maintenance.Spec.ServerRef.Name]; !ok {
			log.V(1).Info("ServerMaintenance references a server not managed by this BMC", "ServerMaintenance", maintenance.Name, "Server", maintenance.Spec.ServerRef.Name)
			return false
		}
		// A terminating ServerMaintenance may still report InMaintenance but is about to release the Server.
		if !maintenance.DeletionTimestamp.IsZero() {
			log.V(1).Info("ServerMaintenance is being deleted", "ServerMaintenance", maintenance.Name)
			return false
		}
		if maintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance {
			log.V(1).Info("ServerMaintenance did not reach InMaintenance state", "ServerMaintenance", maintenance.Name, "State", maintenance.Status.State)
			return false
		}
	}

	return true
}

func (r *BMCVersionReconciler) removeServerMaintenanceRefAndResetConditions(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	bmcClient bmc.BMC,
	BMC *metalv1alpha1.BMC,
) error {
	log := ctrl.LoggerFrom(ctx)
	wasCompleted := bmcVersion.Status.State == baseboardv1alpha1.BMCVersionStateCompleted
	currentBMCVersion, err := r.getBMCVersionFromBMC(ctx, bmcClient, BMC)
	if err != nil {
		return err
	}
	state := baseboardv1alpha1.BMCVersionStateInProgress
	var upgradeTask *api.Task
	if currentBMCVersion == bmcVersion.Spec.Version {
		if bmcVersion.Spec.CompletionConditionType != "" {
			servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
			if err != nil {
				return fmt.Errorf("failed to get servers for completion condition patch: %w", err)
			}
			for _, server := range servers {
				if err := utils.PatchServerCondition(ctx, r.Client, server, bmcVersion.Spec.CompletionConditionType, metav1.ConditionTrue, ReasonBMCVersionCompletionConditionApplied, fmt.Sprintf("BMCVersion %s upgraded to %s", bmcVersion.Name, currentBMCVersion)); err != nil {
					return err
				}
			}
		}
		if err := r.removeServerMaintenances(ctx, bmcVersion); err != nil {
			return err
		}
		log.V(1).Info("Upgraded BMC version", "BMCVersion", currentBMCVersion, "BMC", BMC.Name)
		state = baseboardv1alpha1.BMCVersionStateCompleted
		upgradeTask = bmcVersion.Status.UpgradeTask
	} else if wasCompleted {
		log.V(1).Info("BMC version drift detected after completion, resetting to Pending for re-evaluation", "BMC", BMC.Name)
		if bmcVersion.Spec.CompletionConditionType != "" {
			servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
			if err != nil {
				return fmt.Errorf("failed to get servers for completion condition reset: %w", err)
			}
			for _, server := range servers {
				if err := utils.PatchServerCondition(ctx, r.Client, server, bmcVersion.Spec.CompletionConditionType, metav1.ConditionFalse, utils.CompletionConditionReset, fmt.Sprintf("BMCVersion %s no longer upgraded, drift detected", bmcVersion.Name)); err != nil {
					return err
				}
			}
		}
		state = baseboardv1alpha1.BMCVersionStatePending
	}
	retryFailedCondition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
	if err != nil {
		return fmt.Errorf("failed to get retry condition for BMCVersion: %w", err)
	}
	if retryFailedCondition.Status == metav1.ConditionTrue {
		return r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, state, upgradeTask, retryFailedCondition)
	}

	if wasCompleted && state == baseboardv1alpha1.BMCVersionStateCompleted {
		return nil
	}

	err = r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, state, upgradeTask, nil)
	return err
}

func (r *BMCVersionReconciler) getServerMaintenances(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) ([]*maintenancev1alpha1.ServerMaintenance, []error) {
	log := ctrl.LoggerFrom(ctx)
	refs := bmcVersion.Spec.ServerMaintenanceRefs
	maintenances := make([]*maintenancev1alpha1.ServerMaintenance, 0, len(refs))
	var errs []error
	for _, ref := range refs {
		key := client.ObjectKey{Name: ref.Name, Namespace: r.ManagerNamespace}
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{}
		if err := r.Get(ctx, key, serverMaintenance); err != nil {
			log.Error(err, "Failed to get referred ServerMaintenance object", "ServerMaintenance", ref.Name)
			errs = append(errs, &utils.MultiErrorTracker{
				Err:        err,
				Identifier: ref.Name,
			})
			continue
		}
		maintenances = append(maintenances, serverMaintenance)
	}

	if len(errs) > 0 {
		return maintenances, errs
	}

	return maintenances, nil
}

func (r *BMCVersionReconciler) resetBMC(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion, bmcObj *metalv1alpha1.BMC, conditionType string) (bool, error) {
	// reset BMC if not already done
	condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, conditionType)
	if err != nil {
		return false, fmt.Errorf("failed to get condition for reset of BMC of server: %w", err)
	}

	return utils.HandleBMCReset(ctx, r.Conditions, utils.BMCResetArgs{
		Condition: condition,
		Reason:    constants.ReasonResetIssued,
		// The post-upgrade reboot is required to make the just-upgraded firmware take effect, and the
		// retry reset is required to recover from a failed state, so neither must be skipped due to
		// an earlier, unrelated reset falling within the cooldown.
		SkipRecentlyResetCheck: conditionType == constants.ConditionVersionUpgradeReboot || conditionType == constants.ConditionRetryResetIssued,
		RecentlyReset: func(ctx context.Context) (bool, error) {
			return utils.IsBMCRecentlyReset(bmcObj, r.MinBMCResetInterval), nil
		},
		IssueReset: func(ctx context.Context) error {
			return utils.IssueBMCReset(ctx, r.Client, bmcObj)
		},
		ResetPending: func(ctx context.Context) (bool, error) {
			return utils.BMCHasPendingReset(bmcObj), nil
		},
		Persist: func(ctx context.Context) error {
			return r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, bmcVersion.Status.State, bmcVersion.Status.UpgradeTask, condition)
		},
	})
}

func (r *BMCVersionReconciler) getServersForBMCVersion(
	ctx context.Context,
	bmcClient bmc.BMC,
	bmcVersion *baseboardv1alpha1.BMCVersion,
) ([]*metalv1alpha1.Server, error) {
	log := ctrl.LoggerFrom(ctx)
	if bmcVersion.Spec.BMCRef == nil {
		return nil, fmt.Errorf("BMC reference not found")
	}
	bmcObj, err := r.getBMCFromBMCVersion(ctx, bmcVersion)
	if err != nil {
		log.Error(err, "Failed to get referred BMC")
		return nil, err
	}
	bmcServers, err := bmcClient.GetSystems(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get servers from BMC %s: %w", bmcObj.Name, err)
	}
	serversRefList := make([]*corev1.LocalObjectReference, len(bmcServers))
	for i := range bmcServers {
		serversRefList[i] = &corev1.LocalObjectReference{Name: bmcutils.GetServerNameFromBMCandIndex(i, bmcObj)}
	}
	servers, err := r.getServersForRefs(ctx, serversRefList)
	if err != nil {
		return servers, fmt.Errorf("errors occurred during fetching servers from BMC: %w", err)
	}
	return servers, nil
}

func (r *BMCVersionReconciler) getServersForRefs(ctx context.Context, serverRefList []*corev1.LocalObjectReference) ([]*metalv1alpha1.Server, error) {
	log := ctrl.LoggerFrom(ctx)
	var errs []error
	servers := make([]*metalv1alpha1.Server, len(serverRefList))
	for idx, serverRef := range serverRefList {
		key := client.ObjectKey{Name: serverRef.Name}
		server := &metalv1alpha1.Server{}
		if err := r.Get(ctx, key, server); err != nil {
			log.Error(err, "Failed to get referred server", "reference", serverRef.Name)
			errs = append(errs, err)
			continue
		}
		servers[idx] = server
	}
	return servers, errors.Join(errs...)
}

func (r *BMCVersionReconciler) getBMCFromBMCVersion(ctx context.Context, bmcVersion *baseboardv1alpha1.BMCVersion) (*metalv1alpha1.BMC, error) {
	if bmcVersion.Spec.BMCRef == nil {
		return nil, fmt.Errorf("no BMC reference found for BMC version %s", bmcVersion.Name)
	}

	bmcObj := &metalv1alpha1.BMC{}
	if err := r.Get(ctx, client.ObjectKey{Name: bmcVersion.Spec.BMCRef.Name}, bmcObj); err != nil {
		return bmcObj, err
	}

	return bmcObj, nil
}

func (r *BMCVersionReconciler) patchBMCVersionStatusAndCondition(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	state baseboardv1alpha1.BMCVersionState,
	upgradeTask *api.Task,
	condition *metav1.Condition,
) error {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Patching BMCVersion status")
	if bmcVersion.Status.State == state && condition == nil && upgradeTask == nil {
		return nil
	}

	bmcVersionBase := bmcVersion.DeepCopy()
	bmcVersion.Status.State = state

	if condition != nil {
		if err := r.Conditions.UpdateSlice(
			&bmcVersion.Status.Conditions,
			condition.Type,
			conditionutils.UpdateStatus(condition.Status),
			conditionutils.UpdateReason(condition.Reason),
			conditionutils.UpdateMessage(condition.Message),
		); err != nil {
			return fmt.Errorf("failed to patch BMCVersion condition: %w", err)
		}
	} else {
		bmcVersion.Status.Conditions = []metav1.Condition{}
	}

	bmcVersion.Status.UpgradeTask = upgradeTask
	bmcVersion.Status.ObservedGeneration = bmcVersion.Generation

	if err := r.Status().Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionBase)); err != nil {
		return fmt.Errorf("failed to patch BMCVersion status: %w", err)
	}

	log.V(1).Info("Patched BMCVersion status", "State", state)
	return nil
}

func (r *BMCVersionReconciler) patchMaintenanceRequestRefOnBMCVersion(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	serverMaintenanceRefs []metalv1alpha1.ObjectReference,
) error {
	bmcVersionsBase := bmcVersion.DeepCopy()

	if serverMaintenanceRefs == nil {
		bmcVersion.Spec.ServerMaintenanceRefs = nil
	} else {
		bmcVersion.Spec.ServerMaintenanceRefs = serverMaintenanceRefs
	}

	if err := r.Patch(ctx, bmcVersion, client.MergeFrom(bmcVersionsBase)); err != nil {
		return err
	}

	return nil
}

func (r *BMCVersionReconciler) requestMaintenanceOnServers(ctx context.Context, bmcClient bmc.BMC, bmcVersion *baseboardv1alpha1.BMCVersion) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	servers, err := r.getServersForBMCVersion(ctx, bmcClient, bmcVersion)
	if err != nil {
		log.Error(err, "Failed to get referred servers to request maintenance on servers")
		return false, err
	}

	// If ServerMaintenance ref is already set, ignoring.
	if bmcVersion.Spec.ServerMaintenanceRefs != nil && len(bmcVersion.Spec.ServerMaintenanceRefs) == len(servers) {
		if _, errs := r.getServerMaintenances(ctx, bmcVersion); len(errs) > 0 {
			missingMaintenancesNames := map[string]struct{}{}
			for _, e := range errs {
				if apierrors.IsNotFound(e) {
					missingMaintenancesNames[e.(*utils.MultiErrorTracker).Identifier] = struct{}{}
				}
			}

			if len(missingMaintenancesNames) > 0 {
				ServerMaintenanceRefs := make([]metalv1alpha1.ObjectReference, 0, len(bmcVersion.Spec.ServerMaintenanceRefs))
				for _, maintenance := range bmcVersion.Spec.ServerMaintenanceRefs {
					if _, ok := missingMaintenancesNames[maintenance.Name]; ok {
						log.V(1).Info("Referenced ServerMaintenance is missing", "ServerMaintenance", maintenance.Name)
						continue
					}
					ServerMaintenanceRefs = append(
						ServerMaintenanceRefs,
						metalv1alpha1.ObjectReference{
							Namespace: maintenance.Namespace,
							Name:      maintenance.Name,
						})
				}

				if len(ServerMaintenanceRefs) == 0 {
					log.V(1).Info("Referenced ServerMaintenances no longer exist, clearing ref to allow re-creation")
					if err := r.patchMaintenanceRequestRefOnBMCVersion(ctx, bmcVersion, nil); err != nil {
						return false, fmt.Errorf("failed to clear stale ServerMaintenance ref: %w", err)
					}
					return true, nil // requeue to re-create
				} else {
					log.V(1).Info("Some referenced ServerMaintenances are still present", "Missing ServerMaintenances", missingMaintenancesNames)
					if err := r.patchMaintenanceRequestRefOnBMCVersion(ctx, bmcVersion, ServerMaintenanceRefs); err != nil {
						return false, fmt.Errorf("failed to clear stale ServerMaintenance ref: %w", err)
					}
					return true, nil // requeue to update with remaining refs
				}
			} else {
				return false, fmt.Errorf("failed to verify ServerMaintenance existence: %w", errors.Join(errs...))
			}
		}
		condition, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionServerMaintenanceCreated)
		if err != nil {
			return false, err
		}

		if condition.Status == metav1.ConditionTrue {
			return false, nil
		}

		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonMaintenanceCreated),
			conditionutils.UpdateMessage(fmt.Sprintf("Created/present %v at %v", bmcVersion.Spec.ServerMaintenanceRefs, time.Now())),
		); err != nil {
			return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}

		if err := r.patchBMCVersionStatusAndCondition(ctx, bmcVersion, bmcVersion.Status.State, bmcVersion.Status.UpgradeTask, condition); err != nil {
			return false, fmt.Errorf("failed to patch BMCVersion conditions: %w", err)
		}
		return false, nil
	}

	// Ensure all affected Servers have a ServerMaintenance requested.
	serverWithMaintenances := make(map[string]*maintenancev1alpha1.ServerMaintenance, len(servers))
	if bmcVersion.Spec.ServerMaintenanceRefs != nil {
		// We fetch all the references already in the Spec (self created/provided by user)
		serverMaintenances, err := r.getServerMaintenances(ctx, bmcVersion)
		if err != nil {
			return false, errors.Join(err...)
		}
		for _, serverMaintenance := range serverMaintenances {
			serverWithMaintenances[serverMaintenance.Spec.ServerRef.Name] = serverMaintenance
		}
	}

	// We also fetch all the references owned by this Resource.
	// This is needed in case we are reconciling before we have patched the references.
	// Possible when we reconcile after CreateOrPatch and before the ref has been written.
	serverMaintenancesList := &maintenancev1alpha1.ServerMaintenanceList{}
	if err := clientutils.ListAndFilterControlledBy(ctx, r.Client, bmcVersion, serverMaintenancesList); err != nil {
		return false, err
	}
	for _, serverMaintenance := range serverMaintenancesList.Items {
		serverWithMaintenances[serverMaintenance.Spec.ServerRef.Name] = &serverMaintenance
	}

	var errs []error
	serverMaintenanceRefs := make([]metalv1alpha1.ObjectReference, 0, len(servers))
	for _, server := range servers {
		if maintenance, ok := serverWithMaintenances[server.Name]; ok {
			serverMaintenanceRefs = append(
				serverMaintenanceRefs,
				metalv1alpha1.ObjectReference{
					Namespace: maintenance.Namespace,
					Name:      maintenance.Name,
				})
			continue
		}
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: r.ManagerNamespace,
				// Deterministic name prevents duplicate creation on cache-stale re-reconciles.
				Name: utils.VersionSetChildName(bmcVersion.Name, server.Name),
			},
		}

		opResult, err := controllerutil.CreateOrPatch(ctx, r.Client, serverMaintenance, func() error {
			serverMaintenance.Spec.Policy = bmcVersion.Spec.ServerMaintenancePolicy
			serverMaintenance.Spec.ServerRef = &corev1.LocalObjectReference{Name: server.Name}
			if serverMaintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance && serverMaintenance.Status.State != "" {
				serverMaintenance.Status.State = ""
			}
			return controllerutil.SetControllerReference(bmcVersion, serverMaintenance, r.Client.Scheme())
		})
		if err != nil {
			log.Error(err, "Failed to create or patch ServerMaintenance for Server", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance), "Server", server.Name)
			errs = append(errs, err)
			continue
		}
		log.V(1).Info("Created ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance), "Operation", opResult)

		serverMaintenanceRefs = append(
			serverMaintenanceRefs,
			metalv1alpha1.ObjectReference{
				Namespace: serverMaintenance.Namespace,
				Name:      serverMaintenance.Name,
			})
	}

	if len(errs) > 0 {
		return false, errors.Join(errs...)
	}

	if err := r.patchMaintenanceRequestRefOnBMCVersion(ctx, bmcVersion, serverMaintenanceRefs); err != nil {
		return false, fmt.Errorf("failed to patch serverMaintenance ref in BMCVersion status: %w", err)
	}

	log.V(1).Info("Patched ServerMaintenanceMap on BMCVersion")

	return true, nil
}

func (r *BMCVersionReconciler) checkBMCUpgradeStatus(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	bmcClient bmc.BMC,
	bmcObj *metalv1alpha1.BMC,
	completedCondition *metav1.Condition,
) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	var bmcUpgradeTaskUri string
	if bmcVersion.Status.UpgradeTask != nil {
		bmcUpgradeTaskUri = bmcVersion.Status.UpgradeTask.URI
	}
	taskCurrentStatus, err := func() (*schemas.Task, error) {
		if bmcUpgradeTaskUri == "" {
			return nil, fmt.Errorf("invalid task URI. uri provided: '%v'", bmcUpgradeTaskUri)
		}
		return bmcClient.GetBMCUpgradeTask(ctx, bmcObj.Status.Manufacturer, bmcUpgradeTaskUri)
	}()
	if err != nil {
		log.Error(err, "Failed to get the task details of BMC upgrade task", "TaskURI", bmcUpgradeTaskUri)
		return ctrl.Result{}, &utils.BMCTaskFetchFailedError{
			TaskURI:  bmcUpgradeTaskUri,
			Resource: "BMCUpgrade",
			Err:      err,
		}
	}
	log.V(1).Info("BMC upgrade task current status", "TaskStatus", taskCurrentStatus)

	upgradeCurrentTaskStatus := &api.Task{
		URI:             bmcUpgradeTaskUri,
		State:           api.TaskState(taskCurrentStatus.TaskState),
		Status:          api.Health(taskCurrentStatus.TaskStatus),
		PercentComplete: int32(gofish.Deref(taskCurrentStatus.PercentComplete)),
	}

	// use checkpoint in case the job has stalled and we need to requeue
	transition := &conditionutils.FieldsTransition{
		IncludeStatus:  true,
		IncludeReason:  true,
		IncludeMessage: true,
	}
	checkpoint, err := transition.Checkpoint(r.Conditions, *completedCondition)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create checkpoint for Condition: %w", err)
	}

	if taskCurrentStatus.TaskState == schemas.KilledTaskState ||
		taskCurrentStatus.TaskState == schemas.ExceptionTaskState ||
		taskCurrentStatus.TaskState == schemas.CancelledTaskState ||
		(taskCurrentStatus.TaskStatus != schemas.OKHealth && taskCurrentStatus.TaskStatus != "") {
		message := fmt.Sprintf(
			"Upgrade BMC task has failed. with message %v check '%v' for details",
			taskCurrentStatus.Messages,
			bmcUpgradeTaskUri,
		)
		if err := r.Conditions.Update(
			completedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeTaskFailed),
			conditionutils.UpdateMessage(message),
		); err != nil {
			log.Error(err, "Failed to update the conditions status, reconciling again")
			return ctrl.Result{}, err
		}
		err = r.patchBMCVersionStatusAndCondition(
			ctx,
			bmcVersion,
			baseboardv1alpha1.BMCVersionStateFailed,
			upgradeCurrentTaskStatus,
			completedCondition,
		)
		return ctrl.Result{}, err
	}

	if taskCurrentStatus.TaskState == schemas.CompletedTaskState {
		if err := r.Conditions.Update(
			completedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeTaskCompleted),
			conditionutils.UpdateMessage("BMC successfully upgraded to: "+bmcVersion.Spec.Version),
		); err != nil {
			log.Error(err, "Failed to update the conditions status, reconciling again")
			return ctrl.Result{}, err
		}
		err = r.patchBMCVersionStatusAndCondition(
			ctx,
			bmcVersion,
			bmcVersion.Status.State,
			upgradeCurrentTaskStatus,
			completedCondition,
		)
		return ctrl.Result{}, err
	}

	// in progress task states
	if err := r.Conditions.Update(
		completedCondition,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(taskCurrentStatus.TaskState),
		conditionutils.UpdateMessage(
			fmt.Sprintf("BMC upgrade in state: %v: PercentageCompleted %d",
				taskCurrentStatus.TaskState,
				upgradeCurrentTaskStatus.PercentComplete),
		),
	); err != nil {
		log.Error(err, "Failed to update the conditions status, retrying")
		return ctrl.Result{}, err
	}
	ok, err := checkpoint.Transitioned(r.Conditions, *completedCondition)
	if !ok && err == nil {
		log.V(1).Info("BMC upgrade task has not progressed, retrying")
		// the job has stalled or slow, we need to requeue
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}
	// TODO: Fail the state after certain timeout
	err = r.patchBMCVersionStatusAndCondition(
		ctx,
		bmcVersion,
		bmcVersion.Status.State,
		upgradeCurrentTaskStatus,
		completedCondition,
	)
	return ctrl.Result{}, err
}

func (r *BMCVersionReconciler) issueBMCUpgrade(
	ctx context.Context,
	bmcVersion *baseboardv1alpha1.BMCVersion,
	bmcClient bmc.BMC,
	bmcObj *metalv1alpha1.BMC,
	issuedCondition *metav1.Condition,
) error {
	log := ctrl.LoggerFrom(ctx)
	var username, password string
	if bmcVersion.Spec.Image.SecretRef != nil {
		var err error
		username, password, err = utils.GetImageCredentialsForSecretRef(ctx, r.Client, bmcVersion.Spec.Image.SecretRef)
		if err != nil {
			return err
		}
	}

	var forceUpdate bool
	if bmcVersion.Spec.UpdatePolicy != nil && *bmcVersion.Spec.UpdatePolicy == api.UpdatePolicyForce {
		forceUpdate = true
	}

	parameters := &schemas.UpdateServiceSimpleUpdateParameters{
		ForceUpdate:      forceUpdate,
		ImageURI:         bmcVersion.Spec.Image.URI,
		Password:         password,
		Username:         username,
		TransferProtocol: schemas.TransferProtocolType(bmcVersion.Spec.Image.TransferProtocol),
	}

	taskMonitor, isFatal, err := func() (string, bool, error) {
		return bmcClient.UpgradeBMCVersion(ctx, bmcObj.Status.Manufacturer, parameters)
	}()

	upgradeCurrentTaskStatus := &api.Task{URI: taskMonitor}

	if isFatal {
		log.Error(err, "Failed to issue BMC upgrade", "requested bmc version", bmcVersion.Spec.Version, "BMC", bmcObj.Name)
		var errCond error
		if errCond = r.Conditions.Update(
			issuedCondition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonUpgradeIssueFailed),
			conditionutils.UpdateMessage("Fatal error occurred. Upgrade might still go through on server."),
		); errCond != nil {
			log.Error(errCond, "Failed to update the conditions status")
		}
		err := r.patchBMCVersionStatusAndCondition(
			ctx,
			bmcVersion,
			baseboardv1alpha1.BMCVersionStateFailed,
			upgradeCurrentTaskStatus,
			issuedCondition,
		)
		return errors.Join(errCond, err)
	}
	if err != nil {
		log.Error(err, "Failed to issue BMC upgrade", "bmc version", bmcVersion.Spec.Version, "BMC", bmcObj.Name)
		return err
	}
	var errCond error
	state := bmcVersion.Status.State
	if errCond = r.Conditions.Update(
		issuedCondition,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonUpgradeIssued),
		conditionutils.UpdateMessage(fmt.Sprintf("Task to upgrade has been created %v", taskMonitor)),
	); errCond != nil {
		log.Error(errCond, "Failed to update the conditions status, retrying")
		if errCond = r.Conditions.Update(
			issuedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeIssued),
			conditionutils.UpdateMessage(fmt.Sprintf("Task to upgrade has been created %v", taskMonitor)),
		); errCond != nil {
			state = baseboardv1alpha1.BMCVersionStateFailed
			log.Error(errCond, "Failed to update the conditions status, failing the upgrade process, BMC might still be updated to new version")
		}
	}
	err = r.patchBMCVersionStatusAndCondition(
		ctx,
		bmcVersion,
		state,
		upgradeCurrentTaskStatus,
		issuedCondition,
	)
	return errors.Join(errCond, err)
}

func (r *BMCVersionReconciler) enqueueBMCVersionByBMCRefs(ctx context.Context, obj client.Object) []ctrl.Request {

	log := ctrl.LoggerFrom(ctx)
	bmcObj := obj.(*metalv1alpha1.BMC)
	bmcVersionList := &baseboardv1alpha1.BMCVersionList{}
	if err := r.List(ctx, bmcVersionList); err != nil {
		log.Error(err, "Failed to list BMCVersionList")
		return nil
	}

	var requests []ctrl.Request
	for _, bmcVersion := range bmcVersionList.Items {
		if bmcVersion.Status.State == baseboardv1alpha1.BMCVersionStateFailed {
			retryReset, err := utils.GetCondition(r.Conditions, bmcVersion.Status.Conditions, constants.ConditionRetryResetIssued)
			if err != nil {
				log.Error(err, "Failed to get retry reset BMC condition")
				continue
			}
			// enqueue only if a retry-before-retry BMC reset is pending for this BMC
			if retryReset.Status == metav1.ConditionTrue || retryReset.Reason != constants.ReasonResetIssued {
				continue
			}
		}
		// A Completed object only needs to be re-evaluated if it has ReadinessGates
		// that could later become unsatisfied again; otherwise there is nothing to recheck.
		if bmcVersion.Status.State == baseboardv1alpha1.BMCVersionStateCompleted && len(bmcVersion.Spec.ReadinessGates) == 0 {
			continue
		}
		if bmcVersion.Spec.BMCRef != nil {
			if bmcVersion.Spec.BMCRef.Name == bmcObj.Name {
				requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: bmcVersion.Namespace, Name: bmcVersion.Name}})
			}
			continue
		}
		if referredBMC, err := r.getBMCFromBMCVersion(ctx, &bmcVersion); err == nil && referredBMC != nil && referredBMC.Name == bmcObj.Name {
			requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: bmcVersion.Namespace, Name: bmcVersion.Name}})
		}
	}
	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *BMCVersionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&baseboardv1alpha1.BMCVersion{}).
		Owns(&maintenancev1alpha1.ServerMaintenance{}).
		Watches(&metalv1alpha1.BMC{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCVersionByBMCRefs)).
		Watches(&metalv1alpha1.Server{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCVersionByServerRefs)).
		Complete(r)
}

// enqueueBMCVersionByServerRefs enqueues BMCVersions whose BMCRef matches the BMC of the
// changed Server.
func (r *BMCVersionReconciler) enqueueBMCVersionByServerRefs(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	server := obj.(*metalv1alpha1.Server)
	if server.Spec.BMCRef == nil {
		return nil
	}

	bmcVersionList := &baseboardv1alpha1.BMCVersionList{}
	if err := r.List(ctx, bmcVersionList); err != nil {
		log.Error(err, "Failed to list BMCVersionList")
		return nil
	}

	var requests []ctrl.Request
	for _, bmcVersion := range bmcVersionList.Items {
		if bmcVersion.Spec.BMCRef != nil && bmcVersion.Spec.BMCRef.Name == server.Spec.BMCRef.Name {
			if bmcVersion.Status.State == baseboardv1alpha1.BMCVersionStateFailed {
				continue
			}
			// A Completed object only needs to be re-evaluated if it has ReadinessGates
			// that could later become unsatisfied again; otherwise there is nothing to recheck.
			if bmcVersion.Status.State == baseboardv1alpha1.BMCVersionStateCompleted && len(bmcVersion.Spec.ReadinessGates) == 0 {
				continue
			}
			requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: bmcVersion.Namespace, Name: bmcVersion.Name}})
		}
	}
	return requests
}
