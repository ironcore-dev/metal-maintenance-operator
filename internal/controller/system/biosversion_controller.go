// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package system

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ironcore-dev/controller-utils/clientutils"
	"github.com/ironcore-dev/controller-utils/conditionutils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	systemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/system/v1alpha1"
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
)

// BIOSVersionReconciler reconciles a BIOSVersion object
const (
	BIOSVersionFinalizer = "system.metal.ironcore.dev/biosversion"

	ConditionUpgradeRebootIssued        = "VersionUpgradeRebootIssued"
	ConditionUpgradeRebootObservedOff   = "VersionUpgradeRebootObservedOff"
	ConditionUpgradePowerOn             = "VersionUpgradePowerOn"
	ConditionUpgradeRebootTimedOut      = "VersionUpgradeRebootTimedOut"
	ConditionUpgradeServerPowerOnIssued = "VersionUpgradeServerPowerOnIssued"

	ReasonRebootIssued                              = "RebootRequestIssuedToBMC"
	ReasonRebootObservedOff                         = "RebootObservedServerLeftPowerOnState"
	ReasonRebootPowerOn                             = "RebootPowerOn"
	ReasonRebootTimedOut                            = "RebootTimedOutWaitingForPowerState"
	ReasonServerPowerOnIssued                       = "ServerPowerOnIssuedToBMC"
	ReasonBIOSVersionCompletionConditionApplied     = "BIOSVersionUpgraded"
	ReasonBIOSVersionCompletionConditionInitialized = "BIOSVersionNotYetUpgraded"
	ReasonBIOSVersionCompletionConditionInProgress  = "BIOSVersionUpgradeInProgress"
)

type BIOSVersionReconciler struct {
	client.Client
	ManagerNamespace    string
	DefaultProtocol     metalv1alpha1.ProtocolScheme
	SkipCertValidation  bool
	Scheme              *runtime.Scheme
	BMCOptions          bmc.Options
	ResyncInterval      time.Duration
	RebootTimeoutExpiry time.Duration
	// UpgradeTimeoutExpiry bounds how long an issued upgrade may take until it is verified.
	// A value <= 0 disables the timeout.
	UpgradeTimeoutExpiry        time.Duration
	Conditions                  *conditionutils.Accessor
	DefaultFailedAutoRetryCount int32
	// MinBMCResetInterval is the minimum time that must have passed since a BMC's last
	// completed reset.  Set to 0 to always reset.
	// Has no effect for servers using an inline Spec.BMC (no managed BMC object to check).
	MinBMCResetInterval time.Duration
	// ServerPowerOffTimeout bounds how long to wait for a graceful power-off to complete, before
	// retrying a Failed resource, before escalating to a forced power-off. A value <= 0 disables
	// escalation.
	ServerPowerOffTimeout time.Duration
	// ServerResetGiveUpTimeout bounds how long each stage (power-off, and separately power-on) of
	// the server power-cycle performed before retrying a Failed resource may individually take
	// before giving up on the retry. Giving up stops further automatic retries but does not
	// release maintenance. A value <= 0 disables the give-up check.
	ServerResetGiveUpTimeout time.Duration
}

// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biosversions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biosversions/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biosversions/finalizers,verbs=update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="batch",resources=jobs,verbs=get;list;watch;create;update;patch;delete

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *BIOSVersionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	biosVersion := &systemv1alpha1.BIOSVersion{}
	if err := r.Get(ctx, req.NamespacedName, biosVersion); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	log.V(1).Info("Reconciling BIOSVersion")

	return r.reconcileExists(ctx, biosVersion)
}

func (r *BIOSVersionReconciler) reconcileExists(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (ctrl.Result, error) {
	ok, err := r.shouldDelete(ctx, biosVersion)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ok {
		return r.delete(ctx, biosVersion)
	}
	return r.reconcile(ctx, biosVersion)
}

func (r *BIOSVersionReconciler) shouldDelete(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (bool, error) {
	isProgressing := func() (bool, error) {
		if biosVersion.Status.State != systemv1alpha1.BIOSVersionStateInProgress {
			return false, nil
		}
		if biosVersion.Spec.ServerRef != nil {
			if _, err := utils.GetServerByName(ctx, r.Client, biosVersion.Spec.ServerRef.Name); apierrors.IsNotFound(err) {
				return false, nil
			}
		}
		if biosVersion.Spec.ServerMaintenanceRef == nil {
			return false, nil
		}
		return utils.IsAnyServerMaintenanceActive(ctx, r.Client, []metalv1alpha1.ObjectReference{*biosVersion.Spec.ServerMaintenanceRef})
	}
	return utils.ShouldProceedWithDeletion(ctx, biosVersion, BIOSVersionFinalizer, isProgressing)
}

func (r *BIOSVersionReconciler) delete(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Deleting BIOSVersion")
	defer log.V(1).Info("Deleted BIOSVersion")

	if !controllerutil.ContainsFinalizer(biosVersion, BIOSVersionFinalizer) {
		return ctrl.Result{}, nil
	}

	if err := r.cleanupCompletionCondition(ctx, biosVersion); err != nil {
		return ctrl.Result{}, err
	}

	log.V(1).Info("Ensuring that the finalizer is removed")
	if modified, err := clientutils.PatchEnsureNoFinalizer(ctx, r.Client, biosVersion, BIOSVersionFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// cleanupCompletionCondition removes Spec.CompletionConditionType, if set, from the related
// Server so a future BIOSVersion reusing the same condition type doesn't skip initialization
// because of a stale condition left behind by this deleted object.
func (r *BIOSVersionReconciler) cleanupCompletionCondition(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) error {
	if biosVersion.Spec.CompletionConditionType == "" || biosVersion.Spec.ServerRef == nil {
		return nil
	}
	server, err := utils.GetServerByName(ctx, r.Client, biosVersion.Spec.ServerRef.Name)
	if err != nil {
		return client.IgnoreNotFound(err)
	}
	return utils.RemoveServerCondition(ctx, r.Client, server, biosVersion.Spec.CompletionConditionType)
}

func (r *BIOSVersionReconciler) cleanupServerMaintenanceReferences(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) error {
	log := ctrl.LoggerFrom(ctx)
	if biosVersion.Spec.ServerMaintenanceRef == nil {
		return nil
	}

	serverMaintenance, err := r.getServerMaintenanceForRef(ctx, biosVersion.Spec.ServerMaintenanceRef)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get referred ServerMaintenance: %w", err)
	}

	if serverMaintenance.DeletionTimestamp.IsZero() {
		if metav1.IsControlledBy(serverMaintenance, biosVersion) {
			log.V(1).Info("Deleting ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance))
			if err := r.Delete(ctx, serverMaintenance); err != nil {
				return err
			}
		} else {
			log.V(1).Info("ServerMaintenance is controlled by somebody else", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance))
		}
	}

	// Remove the reference if the object is gone.
	if apierrors.IsNotFound(err) || err == nil {
		log.V(1).Info("Cleaning up ServerMaintenance ref in BIOSVersion as the object is gone")
		if err := r.patchServerMaintenanceRef(ctx, biosVersion, nil); err != nil {
			return fmt.Errorf("failed to clean up serverMaintenance ref in BIOSVersionReconciler status: %w", err)
		}
	}
	return nil
}

func (r *BIOSVersionReconciler) reconcile(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldIgnoreReconciliation(biosVersion) {
		log.V(1).Info("Skipped BIOSVersion reconciliation")
		return ctrl.Result{}, nil
	}

	if modified, err := clientutils.PatchEnsureFinalizer(ctx, r.Client, biosVersion, BIOSVersionFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	requeue, err := r.transitionState(ctx, biosVersion)
	if err != nil {
		return ctrl.Result{}, err
	}
	if requeue {
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}

	log.V(1).Info("Reconciled BIOSVersion")
	return ctrl.Result{}, nil
}

func (r *BIOSVersionReconciler) transitionState(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if biosVersion.Spec.ServerRef == nil {
		return false, fmt.Errorf("BIOSVersion does not have a ServerRef")
	}

	// Evaluated before the server and its BMC are fetched, so an unreachable BMC cannot keep the upgrade InProgress forever.
	if timedOut, err := r.checkUpgradeTimeout(ctx, biosVersion); timedOut || err != nil {
		return false, err
	}

	server, err := utils.GetServerByName(ctx, r.Client, biosVersion.Spec.ServerRef.Name)
	if err != nil {
		return false, fmt.Errorf("failed to fetch server: %w", err)
	}

	bmcClient, err := bmcutils.GetBMCClientForServer(ctx, r.Client, server, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions, nil)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC is not available, skipping", "BMC", server.Spec.BMCRef.Name, "Server", server.Name, "error", err)
			return true, nil
		}
		return false, fmt.Errorf("failed to get BMC client for server %s: %w", server.Name, err)
	}
	defer bmcClient.Logout()

	switch biosVersion.Status.State {
	case "", systemv1alpha1.BIOSVersionStatePending:
		// remove the retry annotation if it's present as we are retrying now
		if utils.ShouldRetryReconciliation(biosVersion) {
			biosVersionBase := biosVersion.DeepCopy()
			annotations := biosVersion.GetAnnotations()
			delete(annotations, constants.OperationAnnotation)
			biosVersion.SetAnnotations(annotations)
			if err := r.Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
				return true, fmt.Errorf("failed to patch BIOSVersion for retrying: %w", err)
			}
			log.V(1).Info("Removed retry annotation from BIOSVersion for retrying", "BIOSVersion", biosVersion.Annotations)
			return false, nil
		}
		if err := r.ensureCompletionConditionInitialized(ctx, server, biosVersion); err != nil {
			return true, err
		}
		if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, biosVersion.Spec.ReadinessGates); !satisfied {
			log.V(1).Info("Readiness gates not satisfied", "Reasons", reasons)
			// Never hold a ServerMaintenance while blocked on gates: the sibling this object
			// waits for may need exclusive access to the same Server to settle (deadlock). A
			// retry (Failed -> Pending) carries the maintenance over, so release it here.
			if err := r.cleanupServerMaintenanceReferences(ctx, biosVersion); err != nil {
				return true, err
			}
			condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
			if err != nil {
				return true, fmt.Errorf("failed to get readiness gates condition: %w", err)
			}
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
				conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
			); err != nil {
				return true, fmt.Errorf("failed to update readiness gates condition: %w", err)
			}
			if err := r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStatePending, biosVersion.Status.UpgradeTask, condition); err != nil {
				return false, err
			}
			return false, nil
		}
		if err := r.markBIOSVersionReadinessGatesSatisfied(ctx, biosVersion, biosVersion.Status.State); err != nil {
			return true, err
		}
		return false, r.cleanup(ctx, bmcClient, biosVersion, server)
	case systemv1alpha1.BIOSVersionStateInProgress:
		if ok, err := r.handleServerMaintenance(ctx, bmcClient, biosVersion, server); err != nil || !ok {
			return false, err
		}

		return r.processInProgressState(ctx, bmcClient, biosVersion, server)
	case systemv1alpha1.BIOSVersionStateCompleted:
		return r.handleCompletedState(ctx, bmcClient, biosVersion, server)
	case systemv1alpha1.BIOSVersionStateFailed:
		return r.processFailedState(ctx, bmcClient, biosVersion, server)
	}

	log.V(1).Info("Unknown State found", "State", biosVersion.Status.State)
	return false, nil
}

// handleCompletedState re-checks readiness gates, actual state on every resync while Completed
func (r *BIOSVersionReconciler) handleCompletedState(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, biosVersion.Spec.ReadinessGates); !satisfied {
		log.V(1).Info("Readiness gates no longer satisfied, staying Completed", "Reasons", reasons)
		condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
		if err != nil {
			return false, fmt.Errorf("failed to get readiness gates condition: %w", err)
		}
		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
			conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
		); err != nil {
			return false, fmt.Errorf("failed to update readiness gates condition: %w", err)
		}
		// Clean up ServerMaintenance refs; the upgrade is already completed, so holding
		// maintenance serves no purpose regardless of downstream gate status.
		if err := r.cleanupServerMaintenanceReferences(ctx, biosVersion); err != nil {
			return false, err
		}
		if err := r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateCompleted, biosVersion.Status.UpgradeTask, condition); err != nil {
			return false, err
		}
		return false, nil
	}
	if err := r.markBIOSVersionReadinessGatesSatisfied(ctx, biosVersion, systemv1alpha1.BIOSVersionStateCompleted); err != nil {
		return false, err
	}
	if err := r.cleanup(ctx, bmcClient, biosVersion, server); err != nil {
		return false, err
	}
	return false, nil
}

func (r *BIOSVersionReconciler) handleServerMaintenance(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if requeue, err := r.requestServerMaintenance(ctx, biosVersion, server); err != nil || requeue {
		return false, err
	}

	condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionServerMaintenanceWaiting)
	if err != nil {
		return false, err
	}

	// The ServerMaintenance controller is solely responsible for requesting and confirming
	// that the Server is actually Parked before moving to InMaintenance, and for keeping
	// both in sync afterwards, so we only need to trust its reported state here.
	maintenance, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, biosVersion.Spec.ServerMaintenanceRef)
	if err != nil {
		return false, fmt.Errorf("failed to get referenced ServerMaintenance: %w", err)
	}
	// A terminating ServerMaintenance may still report InMaintenance but is about to release the Server.
	if !maintenance.DeletionTimestamp.IsZero() || maintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance {
		log.V(1).Info("Server not yet in maintenance", "Server", server.Name, "ServerMaintenanceState", maintenance.Status.State, "Terminating", !maintenance.DeletionTimestamp.IsZero())
		if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, biosVersion.Spec.ReadinessGates); !satisfied {
			log.V(1).Info("Readiness gates no longer satisfied while waiting for maintenance approval, reverting to Pending", "Reasons", reasons)
			if err := r.cleanupServerMaintenanceReferences(ctx, biosVersion); err != nil {
				return false, err
			}
			gatesCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
			if err != nil {
				return false, fmt.Errorf("failed to get readiness gates condition: %w", err)
			}
			if err := r.Conditions.Update(
				gatesCondition,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
				conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
			); err != nil {
				return false, fmt.Errorf("failed to update readiness gates condition: %w", err)
			}
			return false, r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStatePending, biosVersion.Status.UpgradeTask, gatesCondition)
		}
		if condition.Status != metav1.ConditionTrue {
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonMaintenanceWaiting),
				conditionutils.UpdateMessage(fmt.Sprintf("Waiting for approval of %v", biosVersion.Spec.ServerMaintenanceRef.Name)),
			); err != nil {
				return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
			}
			if err := r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, condition); err != nil {
				return false, fmt.Errorf("failed to patch BIOSVersion ServerMaintenance waiting conditions: %w", err)
			}
		}
		return false, nil
	}

	if condition.Reason != constants.ReasonMaintenanceApproved {
		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonMaintenanceApproved),
			conditionutils.UpdateMessage("Server is now in Maintenance mode"),
		); err != nil {
			return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}
		if err := r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, condition); err != nil {
			return false, fmt.Errorf("failed to patch BIOSVersion ServerMaintenance waiting conditions: %w", err)
		}
		return false, nil
	}
	if err := r.ensureCompletionConditionInProgress(ctx, biosVersion, server); err != nil {
		return false, err
	}

	if ok, err := r.handleBMCReset(ctx, bmcClient, biosVersion, server, constants.ConditionResetIssued); !ok || err != nil {
		return false, err
	}
	return true, nil
}

func (r *BIOSVersionReconciler) processInProgressState(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	issuedCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionVersionUpgradeIssued)
	if err != nil {
		return false, err
	}

	if issuedCondition.Status != metav1.ConditionTrue {
		log.V(1).Info("Processing BIOS version upgrade")
		inPowerOnState, err := utils.IsServerInPowerState(ctx, bmcClient, server, metalv1alpha1.ServerOnPowerState)
		if err != nil {
			return false, fmt.Errorf("failed to check server power state: %w", err)
		}
		if !inPowerOnState {
			powerOnIssued, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradeServerPowerOnIssued)
			if err != nil {
				return false, fmt.Errorf("failed to get Condition for issued powerOn of server: %w", err)
			}
			if powerOnIssued.Status != metav1.ConditionTrue {
				if err := bmcClient.PowerOn(ctx, server.Spec.SystemURI); err != nil {
					return false, fmt.Errorf("failed to power on server: %w", err)
				}
				if err := r.Conditions.Update(
					powerOnIssued,
					conditionutils.UpdateStatus(corev1.ConditionTrue),
					conditionutils.UpdateReason(ReasonServerPowerOnIssued),
					conditionutils.UpdateMessage("Issued PowerOn request to the server via BMC"),
				); err != nil {
					return false, fmt.Errorf("failed to update issued power on condition: %w", err)
				}
				return false, r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, powerOnIssued)
			}
			// no watch event to notice the power-on completing in real BMC - poll periodically instead.
			log.V(1).Info("Server in powered off state, retrying", "Server", server.Name)
			return true, nil
		}
		// Check for pending component upgrade BEFORE issuing upgrade to avoid interrupting staged firmware
		hasPending, err := bmcClient.CheckBMCPendingComponentUpgrade(ctx, bmc.ComponentTypeBIOS)
		if err != nil {
			if errors.Is(err, bmc.ErrNotSupported) {
				log.V(1).Info("Pending component upgrade check not supported by this vendor, proceeding with upgrade", "Server", server.Name)
			} else {
				log.Error(err, "Failed to check pending component upgrade, requeueing", "Server", server.Name)
				return true, nil
			}
		} else if hasPending {
			log.Info("Pending component upgrade detected, deferring BIOS upgrade to avoid interruption", "Server", server.Name)
			return true, nil
		}
		return false, r.upgradeBIOSVersion(ctx, bmcClient, biosVersion, server, issuedCondition)
	}

	completedCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionVersionUpgradeCompleted)
	if err != nil {
		return false, err
	}

	if completedCondition.Status != metav1.ConditionTrue {
		log.V(1).Info("Check BIOS version upgrade task status")
		requeue, err := r.checkUpdateBiosUpgradeStatus(ctx, bmcClient, biosVersion, server, completedCondition)
		if fetchErr, ok := errors.AsType[*utils.BMCTaskFetchFailedError](err); ok {
			return r.handleUpgradeTaskFetchFailure(ctx, bmcClient, biosVersion, server, completedCondition, fetchErr, requeue)
		}
		if err == nil {
			r.recordUpgradeTaskNotFound(ctx, biosVersion, false, constants.ReasonUpgradeTaskFound, "Upgrade task found on the BMC")
		}
		return requeue, err
	}

	rebootPowerOnCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradePowerOn)
	if err != nil {
		return false, err
	}

	if rebootPowerOnCondition.Status != metav1.ConditionTrue {
		// we cannot rely on watch event to notice the reboot completing - poll periodically instead.
		return true, r.rebootServer(ctx, bmcClient, biosVersion, server)
	}

	condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionVersionUpgradeVerification)
	if err != nil {
		return false, err
	}

	if condition.Status != metav1.ConditionTrue {
		log.V(1).Info("Verifying BIOS version update")

		currentBiosVersion, err := r.getBIOSVersionFromBMC(ctx, bmcClient, server)
		if err != nil {
			return false, err
		}
		if currentBiosVersion != biosVersion.Spec.Version {
			// TODO: Add timeout
			log.V(1).Info("BIOS version not updated", "Version", currentBiosVersion, "DesiredVersion", biosVersion.Spec.Version)
			if condition.Reason == "" {
				if err := r.Conditions.Update(
					condition,
					conditionutils.UpdateStatus(corev1.ConditionFalse),
					conditionutils.UpdateReason(constants.ReasonVersionVerificationFailed),
					conditionutils.UpdateMessage("waiting for BIOS Version update"),
				); err != nil {
					return false, fmt.Errorf("failed to update the verification condition: %w", err)
				}
			}
			log.V(1).Info("Waiting for BIOS version to reflect the new version")
			return true, nil
		}

		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonVersionUpdateVerified),
			conditionutils.UpdateMessage("BIOS Version updated"),
		); err != nil {
			return false, fmt.Errorf("failed to update conditions: %w", err)
		}

		return false, r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateCompleted, biosVersion.Status.UpgradeTask, condition)
	}

	log.V(1).Info("Unknown Conditions found", "Condition", condition.Type)
	return false, nil
}

func (r *BIOSVersionReconciler) processFailedState(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldRetryReconciliation(biosVersion) {
		log.V(1).Info("Retrying BIOSVersion after failure", "FailedAttempts", biosVersion.Status.FailedAttempts)
		if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, biosVersion, server); err != nil || !ready {
			return true, err
		}
		biosVersionBase := biosVersion.DeepCopy()
		biosVersion.Status.FailedAttempts = 0
		biosVersion.Status.State = systemv1alpha1.BIOSVersionStatePending
		biosVersion.Status.UpgradeTask = nil
		biosVersion.Status.ObservedGeneration = biosVersion.Generation
		annotations := biosVersion.GetAnnotations()
		retryCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
		if err != nil {
			return true, fmt.Errorf("failed to get retry condition for BIOSVersion: %w", err)
		}
		// update only once
		if retryCondition.Status != metav1.ConditionTrue {
			err := r.Conditions.Update(retryCondition,
				conditionutils.UpdateStatus(metav1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonRetryOfFailedResourceIssued),
				conditionutils.UpdateMessage(annotations[constants.OperationAnnotation]),
			)
			if err != nil {
				return true, fmt.Errorf("failed to update retry condition for BIOSVersion: %w", err)
			}
		}
		biosVersion.Status.Conditions = []metav1.Condition{*retryCondition}
		if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
			return true, fmt.Errorf("failed to patch BIOSVersion status for retrying: %w", err)
		}
		return true, nil
	}
	var maxAttempts int32
	if biosVersion.Spec.RetryPolicy != nil && biosVersion.Spec.RetryPolicy.MaxAttempts != nil {
		// if RetryPolicy is given (even if MaxAttempts is 0), do not use the default value.
		maxAttempts = *biosVersion.Spec.RetryPolicy.MaxAttempts
	} else if r.DefaultFailedAutoRetryCount > 0 {
		// set the retry to this, if the optional RetryPolicy is not given and default retry count is set on the reconciler.
		maxAttempts = r.DefaultFailedAutoRetryCount
	}
	if maxAttempts > 0 {
		if biosVersion.Status.ObservedGeneration != biosVersion.Generation {
			// if the generation has changed, it means the spec has been updated after the failure, we can reset the retry count and retry.
			// Persist FailedAttempts and ObservedGeneration together, atomically, right away
			biosVersionBase := biosVersion.DeepCopy()
			biosVersion.Status.FailedAttempts = 0
			biosVersion.Status.ObservedGeneration = biosVersion.Generation
			if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
				return true, fmt.Errorf("failed to patch BIOSVersion status for retry count reset: %w", err)
			}
		}
		if biosVersion.Status.FailedAttempts < maxAttempts {
			log.V(1).Info("Retrying BIOSVersion automatically")
			if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, biosVersion, server); err != nil || !ready {
				return true, err
			}
			biosVersionBase := biosVersion.DeepCopy()
			biosVersion.Status.State = systemv1alpha1.BIOSVersionStatePending
			biosVersion.Status.UpgradeTask = nil
			biosVersion.Status.ObservedGeneration = biosVersion.Generation
			retryCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
			if err != nil {
				return true, fmt.Errorf("failed to get Retry condition for BIOSVersion: %w", err)
			}
			if retryCondition.Status == metav1.ConditionTrue {
				// keep the condition if it's already true,
				// otherwise SET resource will patch the retry annotation again.
				biosVersion.Status.Conditions = []metav1.Condition{*retryCondition}
			} else {
				biosVersion.Status.Conditions = nil
			}
			biosVersion.Status.FailedAttempts++
			if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
				return true, fmt.Errorf("failed to patch BIOSVersion status for auto-retrying: %w", err)
			}
			return true, nil
		}
	}

	// Keep status consistent when retries are disabled or exhausted.
	if biosVersion.Status.FailedAttempts != 0 &&
		(maxAttempts == 0 || biosVersion.Status.ObservedGeneration != biosVersion.Generation) {
		biosVersionBase := biosVersion.DeepCopy()
		biosVersion.Status.FailedAttempts = 0
		biosVersion.Status.ObservedGeneration = biosVersion.Generation
		if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
			return true, fmt.Errorf("failed to patch BIOSVersion status for disabled auto-retry: %w", err)
		}
	}
	log.V(1).Info("Failed to upgrade BIOSVersion", "BIOSVersion", biosVersion.Name, "Status", biosVersion.Status, "Server", server.Name)
	return false, nil
}

// ensureResetBeforeRetry makes sure the server has an active ServerMaintenance, then resets the
// BMC and reboots (or powers on) the server before a Failed BIOSVersion is retried
func (r *BIOSVersionReconciler) ensureResetBeforeRetry(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	maintenanceActive := false
	if biosVersion.Spec.ServerMaintenanceRef != nil {
		active, err := utils.IsAnyServerMaintenanceActive(ctx, r.Client, []metalv1alpha1.ObjectReference{*biosVersion.Spec.ServerMaintenanceRef})
		if err != nil {
			return false, fmt.Errorf("failed to check maintenance state before retry: %w", err)
		}
		maintenanceActive = active
	}
	if !maintenanceActive {
		// Only gate while maintenance hasn't been granted yet (i.e. before/while
		// requesting it). Once ServerMaintenance is active, this resource already
		// holds exclusive access to the Server, so a sibling resource sharing it is
		// blocked behind that very ServerMaintenance - continuing to gate here could
		// deadlock against that sibling (it waits for us to release ServerMaintenance,
		// we'd wait for its condition). This mirrors handleServerMaintenance's
		// InProgress-state gate handling.
		if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, biosVersion.Spec.ReadinessGates); !satisfied {
			log.V(1).Info("Readiness gates not satisfied, waiting before resetting for retry", "Reasons", reasons)
			// A queued (not yet active) request must not keep its place in line while blocked.
			if err := r.cleanupServerMaintenanceReferences(ctx, biosVersion); err != nil {
				return false, err
			}
			condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
			if err != nil {
				return false, fmt.Errorf("failed to get readiness gates condition: %w", err)
			}
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
				conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
			); err != nil {
				return false, fmt.Errorf("failed to update readiness gates condition: %w", err)
			}
			return false, r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, condition)
		}
		if err := r.markBIOSVersionReadinessGatesSatisfied(ctx, biosVersion, biosVersion.Status.State); err != nil {
			return false, err
		}
	}
	if req, err := r.requestServerMaintenance(ctx, biosVersion, server); err != nil || req {
		return false, err
	}
	if !maintenanceActive {
		log.V(1).Info("Waiting for ServerMaintenance before resetting BMC/server for retry", "Server", server.Name)
		return false, nil
	}
	if ok, err := r.handleBMCReset(ctx, bmcClient, biosVersion, server, constants.ConditionRetryResetIssued); !ok || err != nil {
		return false, err
	}

	return utils.HandleServerPowerCycle(ctx, utils.ServerRetryResetArgs{
		Conditions:       r.Conditions,
		StatusConditions: biosVersion.Status.Conditions,
		BMCClient:        bmcClient,
		Server:           server,
		Persist: func(ctx context.Context, condition *metav1.Condition) error {
			return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, nil, condition)
		},
		PowerOffTimeout: r.ServerPowerOffTimeout,
		GiveUpTimeout:   r.ServerResetGiveUpTimeout,
		GiveUp: func(ctx context.Context) error {
			// clear any pending manual retry request, and mark automatic retries as exhausted so they don't
			// keep re-triggering give-up. An explicit manual retry (new annotation) or a spec change
			// can still trigger retrying.
			if utils.ShouldRetryReconciliation(biosVersion) {
				biosVersionBase := biosVersion.DeepCopy()
				annotations := biosVersion.GetAnnotations()
				delete(annotations, constants.OperationAnnotation)
				biosVersion.SetAnnotations(annotations)
				if err := r.Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
					return fmt.Errorf("failed to clear retry annotation after giving up retry: %w", err)
				}
			}
			if biosVersion.Status.FailedAttempts != math.MaxInt32 {
				biosVersionBase := biosVersion.DeepCopy()
				biosVersion.Status.FailedAttempts = math.MaxInt32
				if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
					return fmt.Errorf("failed to mark automatic retries exhausted after giving up: %w", err)
				}
			}
			return nil
		},
	})
}

func (r *BIOSVersionReconciler) handleBMCReset(
	ctx context.Context,
	bmcClient bmc.BMC,
	biosVersion *systemv1alpha1.BIOSVersion,
	server *metalv1alpha1.Server,
	conditionType string,
) (bool, error) {
	// reset BMC if not already done
	resetBMC, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, conditionType)
	if err != nil {
		return false, fmt.Errorf("failed to get condition for reset of BMC of server: %w", err)
	}

	return utils.HandleBMCReset(ctx, r.Conditions, utils.BMCResetArgs{
		Condition: resetBMC,
		Reason:    constants.ReasonResetIssued,
		// The retry reset is required to recover from a failed state, so it must never be skipped
		// due to an earlier, unrelated reset falling within the cooldown.
		SkipRecentlyResetCheck: conditionType == constants.ConditionRetryResetIssued,
		RecentlyReset: func(ctx context.Context) (bool, error) {
			return utils.BMCWasRecentlyReset(ctx, r.Client, server, r.MinBMCResetInterval)
		},
		IssueReset: func(ctx context.Context) error {
			return utils.ResetBMCOfServer(ctx, r.Client, server, bmcClient)
		},
		ResetPending: func(ctx context.Context) (bool, error) {
			return utils.IsBMCResetAnnotationPending(ctx, r.Client, server)
		},
		Persist: func(ctx context.Context) error {
			return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, nil, resetBMC)
		},
	})
}

func (r *BIOSVersionReconciler) getBIOSVersionFromBMC(ctx context.Context, bmcClient bmc.BMC, server *metalv1alpha1.Server) (string, error) {
	currentBiosVersion, err := bmcClient.GetBiosVersion(ctx, server.Spec.SystemURI)
	if err != nil {
		return "", fmt.Errorf("failed to get BIOS version: %w", err)
	}

	return currentBiosVersion, nil
}

func (r *BIOSVersionReconciler) cleanup(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) error {
	log := ctrl.LoggerFrom(ctx)
	wasCompleted := biosVersion.Status.State == systemv1alpha1.BIOSVersionStateCompleted
	currentBiosVersion, err := r.getBIOSVersionFromBMC(ctx, bmcClient, server)
	if err != nil {
		return err
	}

	if currentBiosVersion == biosVersion.Spec.Version {
		if err := utils.PatchServerCondition(ctx, r.Client, server, biosVersion.Spec.CompletionConditionType, metav1.ConditionTrue, ReasonBIOSVersionCompletionConditionApplied, fmt.Sprintf("BIOSVersion %s upgraded to %s", biosVersion.Name, currentBiosVersion)); err != nil {
			return err
		}

		if err := r.cleanupServerMaintenanceReferences(ctx, biosVersion); err != nil {
			return err
		}

		log.V(1).Info("Upgraded BIOS version", "Version", currentBiosVersion, "Server", server.Name)
		return r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateCompleted, nil, nil)
	}
	state := systemv1alpha1.BIOSVersionStateInProgress
	if wasCompleted {
		log.V(1).Info("BIOS version drift detected after completion, resetting completion condition", "Server", server.Name)
		if err := utils.PatchServerCondition(ctx, r.Client, server, biosVersion.Spec.CompletionConditionType, metav1.ConditionFalse, utils.CompletionConditionReset, fmt.Sprintf("BIOSVersion %s no longer upgraded, drift detected", biosVersion.Name)); err != nil {
			return err
		}
		state = systemv1alpha1.BIOSVersionStatePending
	}
	retryFailedCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
	if err != nil {
		return fmt.Errorf("failed to get retry condition for BIOSVersion: %w", err)
	}
	if retryFailedCondition.Status == metav1.ConditionTrue {
		return r.updateStatus(ctx, biosVersion, state, nil, retryFailedCondition)
	}
	return r.updateStatus(ctx, biosVersion, state, nil, nil)
}

func (r *BIOSVersionReconciler) getServerMaintenanceForRef(ctx context.Context, serverMaintenanceRef *metalv1alpha1.ObjectReference) (*maintenancev1alpha1.ServerMaintenance, error) {
	if serverMaintenanceRef == nil {
		return nil, fmt.Errorf("server maintenance reference is nil")
	}

	serverMaintenance := &maintenancev1alpha1.ServerMaintenance{}
	if err := r.Get(ctx, client.ObjectKey{Name: serverMaintenanceRef.Name, Namespace: r.ManagerNamespace}, serverMaintenance); err != nil {
		return serverMaintenance, err
	}

	return serverMaintenance, nil
}

func (r *BIOSVersionReconciler) updateStatus(
	ctx context.Context,
	biosVersion *systemv1alpha1.BIOSVersion,
	state systemv1alpha1.BIOSVersionState,
	upgradeTask *api.Task,
	condition *metav1.Condition,
) error {
	if biosVersion.Status.State == state && condition == nil && upgradeTask == nil {
		return nil
	}

	biosVersionBase := biosVersion.DeepCopy()
	biosVersion.Status.State = state
	biosVersion.Status.ObservedGeneration = biosVersion.Generation

	if condition != nil {
		if err := r.Conditions.UpdateSlice(
			&biosVersion.Status.Conditions,
			condition.Type,
			conditionutils.UpdateStatus(condition.Status),
			conditionutils.UpdateReason(condition.Reason),
			conditionutils.UpdateMessage(condition.Message),
		); err != nil {
			return fmt.Errorf("failed to patch BIOSVersion condition: %w", err)
		}
	} else {
		biosVersion.Status.Conditions = []metav1.Condition{}
	}

	biosVersion.Status.UpgradeTask = upgradeTask

	if err := r.Status().Patch(ctx, biosVersion, client.MergeFrom(biosVersionBase)); err != nil {
		return fmt.Errorf("failed to patch BIOSVersion status: %w", err)
	}

	return nil
}

// ensureCompletionConditionInitialized makes sure Spec.CompletionConditionType, if set, is
// present on server with an explicit status (False)
func (r *BIOSVersionReconciler) ensureCompletionConditionInitialized(ctx context.Context, server *metalv1alpha1.Server, biosVersion *systemv1alpha1.BIOSVersion) error {
	if biosVersion.Spec.CompletionConditionType == "" {
		return nil
	}
	if apimeta.FindStatusCondition(server.Status.Conditions, biosVersion.Spec.CompletionConditionType) != nil {
		return nil
	}
	return utils.PatchServerCondition(ctx, r.Client, server, biosVersion.Spec.CompletionConditionType, metav1.ConditionFalse, ReasonBIOSVersionCompletionConditionInitialized, fmt.Sprintf("BIOSVersion %s has not yet upgraded", biosVersion.Name))
}

// ensureCompletionConditionInProgress patches Spec.CompletionConditionType, if set, to
// Status=Unknown with ReasonBIOSVersionCompletionConditionInProgress, once maintenance has been
// granted and the real upgrade work is about to start. It is a no-op if the condition is already
// recording this phase, so it isn't re-patched every reconcile.
func (r *BIOSVersionReconciler) ensureCompletionConditionInProgress(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) error {
	if biosVersion.Spec.CompletionConditionType == "" {
		return nil
	}
	existing := apimeta.FindStatusCondition(server.Status.Conditions, biosVersion.Spec.CompletionConditionType)
	if existing != nil && existing.Reason == ReasonBIOSVersionCompletionConditionInProgress {
		return nil
	}
	return utils.PatchServerCondition(ctx, r.Client, server, biosVersion.Spec.CompletionConditionType, metav1.ConditionUnknown, ReasonBIOSVersionCompletionConditionInProgress, fmt.Sprintf("BIOSVersion %s upgrade in progress", biosVersion.Name))
}

// markBIOSVersionReadinessGatesSatisfied patches ConditionReadinessGatesSatisfied to True if it
// isn't already, so a previously-recorded failure does not remain stale once gates pass. It is a
// no-op when no ReadinessGates are configured and no condition has been recorded yet, so ungated
// resources never gain this condition out of nowhere; but if one was already set (e.g. from a
// transient error on an otherwise-ungated resource), it gets cleared to True instead of staying
// stuck at False forever.
func (r *BIOSVersionReconciler) markBIOSVersionReadinessGatesSatisfied(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, state systemv1alpha1.BIOSVersionState) error {
	hasExisting := apimeta.FindStatusCondition(biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied) != nil
	if len(biosVersion.Spec.ReadinessGates) == 0 && !hasExisting {
		return nil
	}
	condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionReadinessGatesSatisfied)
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
	return r.updateStatus(ctx, biosVersion, state, biosVersion.Status.UpgradeTask, condition)
}

func (r *BIOSVersionReconciler) patchServerMaintenanceRef(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, serverMaintenance *maintenancev1alpha1.ServerMaintenance) error {
	biosVersionsBase := biosVersion.DeepCopy()

	if serverMaintenance == nil {
		biosVersion.Spec.ServerMaintenanceRef = nil
	} else {
		biosVersion.Spec.ServerMaintenanceRef = &metalv1alpha1.ObjectReference{
			Namespace: serverMaintenance.Namespace,
			Name:      serverMaintenance.Name,
		}
	}

	if err := r.Patch(ctx, biosVersion, client.MergeFrom(biosVersionsBase)); err != nil {
		return err
	}

	return nil
}

// rebootServer issues a single BMC power-cycle reset request to reboot the server (rather than
// separate PowerOff/PowerOn commands) and tracks the transition through 3 conditions, since BMC
// power state changes are asynchronous and must not be re-issued on every reconcile:
//  1. ConditionUpgradeRebootIssued - the reset request has been issued to the BMC (issued once).
//  2. ConditionUpgradeRebootObservedOff - best-effort evidence the server left the powered-on
//     state after the request (the resync interval may be too coarse to always observe this).
//  3. ConditionUpgradePowerOn - the server has returned to the powered-on state, i.e. the reboot
//     is confirmed complete.
func (r *BIOSVersionReconciler) rebootServer(ctx context.Context, bmcClient bmc.BMC, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) error {
	log := ctrl.LoggerFrom(ctx)
	rebootIssuedCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradeRebootIssued)
	if err != nil {
		return fmt.Errorf("failed to get RebootIssued condition: %w", err)
	}

	if rebootIssuedCondition.Status != metav1.ConditionTrue {
		// only issue a reboot if the server is currently on - a server that is already off does
		// not need a power-cycle.
		currentPowerState, err := utils.GetServerPowerState(ctx, bmcClient, server)
		if err != nil {
			return fmt.Errorf("failed to check server power state: %w", err)
		}
		switch currentPowerState {
		case metalv1alpha1.ServerOnPowerState:
			if err := bmcClient.Reset(ctx, server.Spec.SystemURI, schemas.GracefulRestartResetType); err != nil {
				return fmt.Errorf("failed to issue server reboot: %w", err)
			}
		case metalv1alpha1.ServerOffPowerState:
			if err := bmcClient.PowerOn(ctx, server.Spec.SystemURI); err != nil {
				return fmt.Errorf("failed to power on server: %w", err)
			}
		default:
			return fmt.Errorf("server is in an unexpected power state: %s", currentPowerState)
		}
		if err := r.Conditions.Update(
			rebootIssuedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonRebootIssued),
			conditionutils.UpdateMessage("Issued a power-cycle reboot request to the server via BMC"),
		); err != nil {
			return fmt.Errorf("failed to update RebootIssued condition: %w", err)
		}
		log.V(1).Info("Reconciled BIOSVersion. Issued reboot request to Server", "Server", server.Name)
		return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, rebootIssuedCondition)
	}

	if timedOut, err := r.checkRebootTimeout(ctx, biosVersion, rebootIssuedCondition); timedOut || err != nil {
		return err
	}

	// Best-effort: opportunistically record if we happen to observe the server having left
	// the powered-on state. This is NOT a gate for progressing to the PowerOn check below -
	// the resync/watch interval may be too coarse to ever catch this transient window (e.g.
	// controller-runtime coalesces rapid Off->On transitions into a single reconcile), and
	// requiring it before checking PowerOn would deadlock the reboot flow in that case.
	inPowerOnState, err := utils.IsServerInPowerState(ctx, bmcClient, server, metalv1alpha1.ServerOnPowerState)
	if err != nil {
		return fmt.Errorf("failed to check server power state: %w", err)
	}

	rebootObservedOffCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradeRebootObservedOff)
	if err != nil {
		return fmt.Errorf("failed to get RebootObservedOff condition: %w", err)
	}
	if rebootObservedOffCondition.Status != metav1.ConditionTrue && !inPowerOnState {
		if err := r.Conditions.Update(
			rebootObservedOffCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonRebootObservedOff),
			conditionutils.UpdateMessage("Observed server left the powered-on state after reboot request"),
		); err != nil {
			return fmt.Errorf("failed to update RebootObservedOff condition: %w", err)
		}
		return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, rebootObservedOffCondition)
	}

	rebootPowerOnCondition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradePowerOn)
	if err != nil {
		return fmt.Errorf("failed to get PowerOn condition: %w", err)
	}

	if rebootPowerOnCondition.Status != metav1.ConditionTrue {
		if inPowerOnState {
			if err := r.Conditions.Update(
				rebootPowerOnCondition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonRebootPowerOn),
				conditionutils.UpdateMessage("Server has completed reboot and returned to power on state"),
			); err != nil {
				return fmt.Errorf("failed to update reboot server powerOn condition: %w", err)
			}
			return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, rebootPowerOnCondition)
		}
		log.V(1).Info("Reconciled BIOSVersion. Waiting for server to power back on after reboot", "Server", server.Name)
		return nil
	}

	return nil
}

// checkUpgradeTimeout fails the BIOSVersion if the upgrade has not been verified within
// r.UpgradeTimeoutExpiry of being issued. This covers the upgrade task, the reboot and the version
// verification, including a task the BMC no longer returns.
func (r *BIOSVersionReconciler) checkUpgradeTimeout(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion) (bool, error) {
	if biosVersion.Status.State != systemv1alpha1.BIOSVersionStateInProgress {
		return false, nil
	}
	issuedCondition := apimeta.FindStatusCondition(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeIssued)
	if !utils.UpgradeTimeoutExceeded(issuedCondition, r.UpgradeTimeoutExpiry, time.Now()) {
		return false, nil
	}
	startTime := issuedCondition.LastTransitionTime.Time
	ctrl.LoggerFrom(ctx).V(1).Info("Timeout while upgrading the BIOS version")
	timedOut, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionVersionUpgradeTimedOut)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for timeout of BIOS version upgrade: %w", err)
	}
	if err := r.Conditions.Update(
		timedOut,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonVersionUpgradeTimedOut),
		conditionutils.UpdateMessage(fmt.Sprintf("Timeout after: %v. upgradeIssuedAt: %v. timedOut on: %v", r.UpgradeTimeoutExpiry, startTime, time.Now().String())),
	); err != nil {
		return false, fmt.Errorf("failed to update upgrade timeout condition: %w", err)
	}
	return true, r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, biosVersion.Status.UpgradeTask, timedOut)
}

// checkRebootTimeout fails the BIOSVersion upgrade if the server has not completed its reboot
// within r.RebootTimeoutExpiry of the reboot request being issued.
func (r *BIOSVersionReconciler) checkRebootTimeout(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, rebootIssuedCondition *metav1.Condition) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	startTime := rebootIssuedCondition.LastTransitionTime.Time
	if !time.Now().After(startTime.Add(r.RebootTimeoutExpiry)) {
		return false, nil
	}
	log.V(1).Info("Timeout while waiting for server reboot to complete")
	rebootTimedOut, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, ConditionUpgradeRebootTimedOut)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for reboot timeout: %w", err)
	}
	if err := r.Conditions.Update(
		rebootTimedOut,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(ReasonRebootTimedOut),
		conditionutils.UpdateMessage(fmt.Sprintf("Timeout after: %v. rebootIssuedAt: %v. timedOut on: %v", r.RebootTimeoutExpiry, startTime, time.Now().String())),
	); err != nil {
		return false, fmt.Errorf("failed to update reboot timeout condition: %w", err)
	}
	return true, r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, biosVersion.Status.UpgradeTask, rebootTimedOut)
}

func (r *BIOSVersionReconciler) requestServerMaintenance(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if biosVersion.Spec.ServerMaintenanceRef != nil {
		if _, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, biosVersion.Spec.ServerMaintenanceRef); apierrors.IsNotFound(err) {
			log.V(1).Info("Referenced ServerMaintenance no longer exists, clearing ref to allow re-creation")
			if err = r.patchServerMaintenanceRef(ctx, biosVersion, nil); err != nil {
				return false, fmt.Errorf("failed to clear stale ServerMaintenance ref: %w", err)
			}
			return true, nil // requeue to re-create
		} else if err != nil {
			return false, fmt.Errorf("failed to verify ServerMaintenance existence: %w", err)
		}
		condition, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionServerMaintenanceCreated)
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
			conditionutils.UpdateMessage(fmt.Sprintf("Created/Present %v at %v", biosVersion.Spec.ServerMaintenanceRef.Name, time.Now())),
		); err != nil {
			return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}
		if err := r.updateStatus(ctx, biosVersion, biosVersion.Status.State, biosVersion.Status.UpgradeTask, condition); err != nil {
			return false, fmt.Errorf("failed to patch BIOSVersion conditions: %w", err)
		}
		return true, nil
	}

	serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: r.ManagerNamespace,
			Name:      biosVersion.Name,
		},
	}

	opResult, err := controllerutil.CreateOrPatch(ctx, r.Client, serverMaintenance, func() error {
		if biosVersion.Spec.ServerMaintenancePolicy != "" {
			serverMaintenance.Spec.Policy = biosVersion.Spec.ServerMaintenancePolicy
		}
		serverMaintenance.Spec.ServerRef = &corev1.LocalObjectReference{Name: server.Name}
		if serverMaintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance && serverMaintenance.Status.State != "" {
			serverMaintenance.Status.State = ""
		}
		return controllerutil.SetControllerReference(biosVersion, serverMaintenance, r.Client.Scheme())
	})
	if err != nil {
		return false, fmt.Errorf("failed to create or patch serverMaintenance: %w", err)
	}
	log.V(1).Info("Created ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(serverMaintenance), "Operation", opResult)

	if err = r.patchServerMaintenanceRef(ctx, biosVersion, serverMaintenance); err != nil {
		return false, fmt.Errorf("failed to patch ServerMaintenance ref in BIOSVersion status: %w", err)
	}

	log.V(1).Info("Patched ServerMaintenance on BIOSVersion")
	return true, nil
}

// handleUpgradeTaskFetchFailure handles the BMC not returning the upgrade task. A task the BMC
// cannot find is recorded in the UpgradeTaskNotFound condition. Some vendors delete the task once
// the upgrade is done, so the current version is checked and the workflow proceeds if it matches.
func (r *BIOSVersionReconciler) handleUpgradeTaskFetchFailure(
	ctx context.Context,
	bmcClient bmc.BMC,
	biosVersion *systemv1alpha1.BIOSVersion,
	server *metalv1alpha1.Server,
	completedCondition *metav1.Condition,
	fetchErr *utils.BMCTaskFetchFailedError,
	requeue bool,
) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Failed to fetch BIOS upgrade task status from BMC", "error", fetchErr)
	if fetchErr.NotFound() {
		r.recordUpgradeTaskNotFound(ctx, biosVersion, true, constants.ReasonUpgradeTaskNotFound, fetchErr.NotFoundMessage())
	}

	currentBiosVersion, errVersionFetch := r.getBIOSVersionFromBMC(ctx, bmcClient, server)
	if errVersionFetch != nil {
		// need to give time if BMC is not responding, hence requeue
		log.Error(errors.Join(fetchErr, errVersionFetch), "Failed to fetch current BIOS version from BMC after upgrade task fetch failure")
		return true, nil
	}
	if currentBiosVersion != biosVersion.Spec.Version {
		log.V(1).Info("BIOS version not updated yet, need to wait for task details", "Version", currentBiosVersion, "DesiredVersion", biosVersion.Spec.Version)
		return requeue, fetchErr
	}

	// mark as completed, and procced with the workflow as the task might have been deleted post successful upgrade
	log.V(1).Info("BIOS version shows upgraded successfully even though task fetch failure", "Version", currentBiosVersion)
	r.recordUpgradeTaskNotFound(ctx, biosVersion, false, constants.ReasonUpgradeTaskNotRequired, "BIOS version already matches the requested version")
	if err := r.Conditions.Update(
		completedCondition,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonUpgradeTaskCompleted),
		conditionutils.UpdateMessage("Upgrade Task is missing. BIOS version successfully upgraded to: "+biosVersion.Spec.Version),
	); err != nil {
		return false, fmt.Errorf("failed to update upgrade complete conditions: %w", err)
	}
	return false, r.updateStatus(ctx, biosVersion, biosVersion.Status.State, utils.UpgradeTaskNotAvailable(biosVersion.Status.UpgradeTask), completedCondition)
}

// recordUpgradeTaskNotFound sets or clears the UpgradeTaskNotFound condition and persists it only
// when it changed. It is informational only: a failure is logged and never alters the reconcile flow.
func (r *BIOSVersionReconciler) recordUpgradeTaskNotFound(ctx context.Context, biosVersion *systemv1alpha1.BIOSVersion, notFound bool, reason, message string) {
	base := biosVersion.DeepCopy()
	changed, err := utils.SetUpgradeTaskNotFound(r.Conditions, &biosVersion.Status.Conditions, notFound, reason, message)
	if err == nil && changed {
		err = r.Status().Patch(ctx, biosVersion, client.MergeFrom(base))
	}
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "Failed to record the UpgradeTaskNotFound condition")
	}
}

func (r *BIOSVersionReconciler) checkUpdateBiosUpgradeStatus(
	ctx context.Context,
	bmcClient bmc.BMC,
	biosVersion *systemv1alpha1.BIOSVersion,
	server *metalv1alpha1.Server,
	completedCondition *metav1.Condition,
) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	var taskURI string
	if biosVersion.Status.UpgradeTask != nil {
		taskURI = biosVersion.Status.UpgradeTask.URI
	}
	taskCurrentStatus, err := func() (*schemas.Task, error) {
		if taskURI == "" {
			return nil, fmt.Errorf("invalid task URI. uri provided: '%v'", taskURI)
		}
		return bmcClient.GetBiosUpgradeTask(ctx, server.Status.Manufacturer, taskURI)
	}()
	if err != nil {
		return false, &utils.BMCTaskFetchFailedError{
			TaskURI:  taskURI,
			Resource: "BIOSUpgrade",
			Err:      err,
		}
	}
	log.V(1).Info("BIOS upgrade task current status", "TaskState", taskCurrentStatus.TaskState)

	upgradeCurrentTaskStatus := &api.Task{
		URI:             taskURI,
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
		return false, fmt.Errorf("failed to create checkpoint for Condition. %w", err)
	}

	if taskCurrentStatus.TaskState == schemas.KilledTaskState ||
		taskCurrentStatus.TaskState == schemas.ExceptionTaskState ||
		taskCurrentStatus.TaskState == schemas.CancelledTaskState ||
		(taskCurrentStatus.TaskStatus != schemas.OKHealth && taskCurrentStatus.TaskStatus != "") {
		message := fmt.Sprintf(
			"Upgrade Bios task has failed. with message %v check '%v' for details",
			taskCurrentStatus.Messages,
			taskURI,
		)
		if err := r.Conditions.Update(
			completedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeTaskFailed),
			conditionutils.UpdateMessage(message),
		); err != nil {
			return false, fmt.Errorf("failed to update conditions: %w", err)
		}

		return false, r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, upgradeCurrentTaskStatus, completedCondition)
	}

	if taskCurrentStatus.TaskState == schemas.CompletedTaskState {
		if err := r.Conditions.Update(
			completedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeTaskCompleted),
			conditionutils.UpdateMessage("BIOS version successfully upgraded to: "+biosVersion.Spec.Version),
		); err != nil {
			return false, fmt.Errorf("failed to update conditions: %w", err)
		}

		return false, r.updateStatus(ctx, biosVersion, biosVersion.Status.State, upgradeCurrentTaskStatus, completedCondition)
	}

	// in-progress task states
	if err := r.Conditions.Update(
		completedCondition,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(taskCurrentStatus.TaskState),
		conditionutils.UpdateMessage(
			fmt.Sprintf("BIOS upgrade in state: %v: PercentageCompleted %d",
				taskCurrentStatus.TaskState,
				upgradeCurrentTaskStatus.PercentComplete),
		),
	); err != nil {
		return false, fmt.Errorf("failed to update conditions: %w", err)
	}

	if ok, err := checkpoint.Transitioned(r.Conditions, *completedCondition); !ok && err == nil {
		log.V(1).Info("BIOS upgrade task has not progressed, retrying")
	}

	// TODO: Fail the state after certain timeout
	// Task is still in progress - keep requesting a requeue until it reaches a terminal
	// state.
	return true, r.updateStatus(ctx, biosVersion, biosVersion.Status.State, upgradeCurrentTaskStatus, completedCondition)
}

func (r *BIOSVersionReconciler) upgradeBIOSVersion(
	ctx context.Context,
	bmcClient bmc.BMC,
	biosVersion *systemv1alpha1.BIOSVersion,
	server *metalv1alpha1.Server,
	issuedCondition *metav1.Condition,
) error {
	log := ctrl.LoggerFrom(ctx)
	var username, password string
	if biosVersion.Spec.Image.SecretRef != nil {
		var err error
		username, password, err = utils.GetImageCredentialsForSecretRef(ctx, r.Client, biosVersion.Spec.Image.SecretRef)
		if err != nil {
			return fmt.Errorf("failed to get image credentials ref for: %w", err)
		}
	}

	var forceUpdate bool
	if biosVersion.Spec.UpdatePolicy != nil && *biosVersion.Spec.UpdatePolicy == api.UpdatePolicyForce {
		forceUpdate = true
	}

	parameters := &schemas.UpdateServiceSimpleUpdateParameters{
		ForceUpdate:      forceUpdate,
		ImageURI:         biosVersion.Spec.Image.URI,
		Password:         password,
		Username:         username,
		TransferProtocol: schemas.TransferProtocolType(biosVersion.Spec.Image.TransferProtocol),
	}

	taskMonitor, isFatal, err := func() (string, bool, error) {
		return bmcClient.UpgradeBiosVersion(ctx, server.Status.Manufacturer, parameters)
	}()

	upgradeCurrentTaskStatus := &api.Task{URI: taskMonitor}

	if isFatal {
		log.Error(err, "Failed to issue BIOS upgrade", "Version", biosVersion.Spec.Version, "Server", server.Name)
		if errCond := r.Conditions.Update(
			issuedCondition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonUpgradeIssueFailed),
			conditionutils.UpdateMessage("Fatal error occurred. Upgrade might still go through on server."),
		); errCond != nil {
			log.Error(errCond, "Failed to update conditions")
			err := r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, upgradeCurrentTaskStatus, issuedCondition)
			return errors.Join(errCond, err)
		}

		return r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, upgradeCurrentTaskStatus, issuedCondition)
	}
	if err != nil {
		log.Error(err, "Failed to issue BIOS upgrade", "Version", biosVersion.Spec.Version, "Server", server.Name)
		return err
	}
	if errCond := r.Conditions.Update(
		issuedCondition,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(constants.ReasonUpgradeIssued),
		conditionutils.UpdateMessage(fmt.Sprintf("Task to upgrade has been created %v", taskMonitor)),
	); errCond != nil {
		log.Error(errCond, "Failed to update conditions")
		if errCond := r.Conditions.Update(
			issuedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonUpgradeIssued),
			conditionutils.UpdateMessage(fmt.Sprintf("Task to upgrade has been created %v", taskMonitor)),
		); errCond != nil {
			log.Error(errCond, "Failed to update conditions")
			err := r.updateStatus(ctx, biosVersion, systemv1alpha1.BIOSVersionStateFailed, upgradeCurrentTaskStatus, issuedCondition)
			return errors.Join(errCond, err)
		}
	}

	return r.updateStatus(ctx, biosVersion, biosVersion.Status.State, upgradeCurrentTaskStatus, issuedCondition)
}

func (r *BIOSVersionReconciler) enqueueBiosVersionByServerRefs(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	host := obj.(*metalv1alpha1.Server)

	// don't requeue if host in wrong state
	if host.Status.State == metalv1alpha1.ServerStateError {
		return nil
	}

	biosVersionList := &systemv1alpha1.BIOSVersionList{}
	if err := r.List(ctx, biosVersionList); err != nil {
		log.Error(err, "Failed to list BIOSVersionList")
		return nil
	}

	var requests []ctrl.Request
	for _, biosVersion := range biosVersionList.Items {
		if biosVersion.Spec.ServerRef == nil || biosVersion.Spec.ServerRef.Name != host.Name {
			continue
		}
		// states where we do not need to requeue for host changes
		if biosVersion.Status.State == systemv1alpha1.BIOSVersionStateFailed {
			continue
		}
		switch biosVersion.Status.State {
		case systemv1alpha1.BIOSVersionStateCompleted, "", systemv1alpha1.BIOSVersionStatePending:
			// These states only depend on Server changes through ReadinessGates (before, or
			// in the absence of, a ServerMaintenanceRef) or via an active ServerMaintenanceRef.
			if len(biosVersion.Spec.ReadinessGates) == 0 && biosVersion.Spec.ServerMaintenanceRef == nil {
				continue
			}
		default:
			if biosVersion.Spec.ServerMaintenanceRef == nil {
				continue
			}
		}
		requests = append(requests, ctrl.Request{
			NamespacedName: types.NamespacedName{Namespace: biosVersion.Namespace, Name: biosVersion.Name},
		})
	}
	return requests
}

func (r *BIOSVersionReconciler) enqueueBiosSettingsByBMC(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	bmcObj := obj.(*metalv1alpha1.BMC)

	serverList := &metalv1alpha1.ServerList{}
	if err := clientutils.ListAndFilter(ctx, r.Client, serverList, func(object client.Object) (bool, error) {
		server := object.(*metalv1alpha1.Server)
		return server.Spec.BMCRef != nil && server.Spec.BMCRef.Name == bmcObj.Name, nil
	}); err != nil {
		log.Error(err, "Failed to list Servers created by this BMC resource", "BMC", bmcObj.Name)
		return nil
	}

	serverMap := make(map[string]struct{})
	for _, server := range serverList.Items {
		serverMap[server.Name] = struct{}{}
	}

	biosVersionList := &systemv1alpha1.BIOSVersionList{}
	if err := clientutils.ListAndFilter(ctx, r.Client, biosVersionList, func(object client.Object) (bool, error) {
		biosVersion := object.(*systemv1alpha1.BIOSVersion)
		if biosVersion.Spec.ServerRef == nil {
			return false, nil
		}
		if _, exists := serverMap[biosVersion.Spec.ServerRef.Name]; !exists {
			return false, nil
		}
		return true, nil
	}); err != nil {
		log.Error(err, "Failed to list BIOSVersion objects created by this BMC resource", "BMC", bmcObj.Name)
		return nil
	}

	reqs := make([]ctrl.Request, 0)
	for _, biosVersion := range biosVersionList.Items {
		switch biosVersion.Status.State {
		case systemv1alpha1.BIOSVersionStateInProgress:
			resetBMC, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionResetIssued)
			if err != nil {
				log.Error(err, "Failed to get reset BMC condition")
				continue
			}
			if resetBMC.Status == metav1.ConditionTrue {
				continue
			}
			// enqueue only if the BMC reset is requested for this BMC
			if resetBMC.Reason == constants.ReasonResetIssued {
				reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: biosVersion.Namespace, Name: biosVersion.Name}})
			}
		case systemv1alpha1.BIOSVersionStateFailed:
			retryReset, err := utils.GetCondition(r.Conditions, biosVersion.Status.Conditions, constants.ConditionRetryResetIssued)
			if err != nil {
				log.Error(err, "Failed to get retry reset BMC condition")
				continue
			}
			// enqueue only if a retry-before-retry BMC reset is pending for this BMC
			if retryReset.Status != metav1.ConditionTrue && retryReset.Reason == constants.ReasonResetIssued {
				reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: biosVersion.Namespace, Name: biosVersion.Name}})
			}
		}
	}
	return reqs
}

// SetupWithManager sets up the controller with the Manager.
func (r *BIOSVersionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&systemv1alpha1.BIOSVersion{}).
		Owns(&maintenancev1alpha1.ServerMaintenance{}).
		Watches(&metalv1alpha1.Server{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBiosVersionByServerRefs)).
		Watches(&metalv1alpha1.BMC{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBiosSettingsByBMC)).
		Complete(r)
}
