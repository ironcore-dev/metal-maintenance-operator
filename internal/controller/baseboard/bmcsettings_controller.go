// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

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

	"github.com/ironcore-dev/controller-utils/clientutils"
	"github.com/ironcore-dev/controller-utils/conditionutils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/bmcmultistep"
	constants "github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	utils "github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	"github.com/ironcore-dev/metal-maintenance-operator/pkg/bmcutils"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"github.com/stmcginnis/gofish/schemas"
)

// BMCSettingsReconciler reconciles a BMCSettings object
type BMCSettingsReconciler struct {
	client.Client
	ManagerNamespace            string
	ResyncInterval              time.Duration
	DefaultProtocol             metalv1alpha1.ProtocolScheme
	SkipCertValidation          bool
	Scheme                      *runtime.Scheme
	BMCOptions                  bmc.Options
	Conditions                  *conditionutils.Accessor
	DefaultFailedAutoRetryCount int32
	HMACKey                     []byte
	// MinBMCResetInterval is the minimum time that must have passed since a BMC's last
	// completed reset. Set to 0 to always reset.
	MinBMCResetInterval time.Duration
}

const (
	BMCSettingFinalizer = "baseboard.metal.ironcore.dev/bmcsettings"

	ConditionBMCResetPostSettingApply    = "ResetPostSettingApply"
	ConditionBMCPoweredOff               = "PoweredOff"
	ConditionBMCSettingsChangesIssued    = "ChangesIssued"
	ConditionBMCSettingsChangesVerified  = "ChangesVerified"
	ConditionBMCSettingsValidationFailed = "SettingsValidationFailed"
	ConditionReadinessGatesSatisfied     = "ReadinessGatesSatisfied"

	ReasonBMCPoweredOff                             = "PoweredOff"
	ReasonBMCVersionMatching                        = "VersionMatching"
	ReasonBMCSettingsChangesIssued                  = "ChangesIssued"
	ReasonBMCSettingsChangesVerified                = "ChangesVerified"
	ReasonBMCSettingsVerificationPending            = "SettingsVerificationPending"
	ReasonBMCSettingsValidationFailed               = "SettingsValidationFailed"
	ReasonReadinessGatesNotSatisfied                = "ReadinessGatesNotSatisfied"
	ReasonReadinessGatesSatisfied                   = "ReadinessGatesSatisfied"
	ReasonBMCSettingsCompletionConditionApplied     = "BMCSettingsApplied"
	ReasonBMCSettingsCompletionConditionInitialized = "BMCSettingsNotYetApplied"
	ReasonBMCSettingsCompletionConditionInProgress  = "BMCSettingsApplyInProgress"
)

// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcsettings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcsettings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=baseboard.metal.ironcore.dev,resources=bmcsettings/finalizers,verbs=update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="batch",resources=jobs,verbs=get;list;watch;create;update;patch;delete

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *BMCSettingsReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	settings := &baseboardv1alpha1.BMCSettings{}
	if err := r.Get(ctx, req.NamespacedName, settings); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Reconciling BMCSettings")

	return r.reconcileExists(ctx, settings)
}

// Determine whether reconciliation is required. It's not required if:
// - object is being deleted
// - object does not contain reference to a BMC
// - the referred BMC references another BMCSettings object with a lower version
func (r *BMCSettingsReconciler) reconcileExists(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	ok, err := r.shouldDelete(ctx, settings)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ok {
		log.V(1).Info("Object is being deleted")
		return r.delete(ctx, settings)
	}

	return r.reconcile(ctx, settings)
}

func (r *BMCSettingsReconciler) shouldDelete(ctx context.Context, bmcSetting *baseboardv1alpha1.BMCSettings) (bool, error) {
	isProgressing := func() (bool, error) {
		if bmcSetting.Status.State != baseboardv1alpha1.BMCSettingsStateInProgress {
			return false, nil
		}
		if _, err := r.getBMC(ctx, bmcSetting); apierrors.IsNotFound(err) {
			return false, nil
		}
		refs := make([]metalv1alpha1.ObjectReference, 0, len(bmcSetting.Spec.ServerMaintenanceRefs))
		for _, item := range bmcSetting.Spec.ServerMaintenanceRefs {
			if item.ServerMaintenanceRef != nil {
				refs = append(refs, *item.ServerMaintenanceRef)
			}
		}
		return utils.IsAnyServerMaintenanceActive(ctx, r.Client, refs)
	}
	return utils.ShouldProceedWithDeletion(ctx, bmcSetting, BMCSettingFinalizer, isProgressing)
}

func (r *BMCSettingsReconciler) delete(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if err := r.cleanupReferences(ctx, settings); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to cleanup references: %w", err)
	}
	log.V(1).Info("Ensured references were cleaned up")

	if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to cleanup server maintenance references: %w", err)
	}
	log.V(1).Info("Ensured server maintenance references were cleaned up")

	log.V(1).Info("Ensuring that the finalizer is removed")
	if modified, err := clientutils.PatchEnsureNoFinalizer(ctx, r.Client, settings, BMCSettingFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	log.V(1).Info("Deleted BMCSettings")
	return ctrl.Result{}, nil
}

func (r *BMCSettingsReconciler) cleanupServerMaintenanceReferences(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) error {
	log := ctrl.LoggerFrom(ctx)
	if settings.Spec.ServerMaintenanceRefs == nil {
		return nil
	}
	serverMaintenances, errs := r.getReferredServerMaintenances(ctx, settings.Spec.ServerMaintenanceRefs)

	var finalErr []error
	var missingServerMaintenanceRef []error

	if len(errs) > 0 {
		for _, err := range errs {
			if apierrors.IsNotFound(err) {
				missingServerMaintenanceRef = append(missingServerMaintenanceRef, err)
			} else {
				finalErr = append(finalErr, err)
			}
		}
	}

	if len(missingServerMaintenanceRef) != len(settings.Spec.ServerMaintenanceRefs) {
		for _, serverMaintenance := range serverMaintenances {
			if serverMaintenance.DeletionTimestamp.IsZero() && metav1.IsControlledBy(serverMaintenance, settings) {
				log.V(1).Info("Deleting server maintenance", "ServerMaintenance Name", serverMaintenance.Name, "State", serverMaintenance.Status.State)
				if err := r.Delete(ctx, serverMaintenance); err != nil {
					log.V(1).Info("Failed to delete server maintenance", "ServerMaintenance Name", serverMaintenance.Name)
					finalErr = append(finalErr, err)
				}
			} else {
				log.V(1).Info(
					"Server maintenance not deleted",
					"ServerMaintenance Name", serverMaintenance.Name,
					"State", serverMaintenance.Status.State,
					"Owner", serverMaintenance.OwnerReferences,
				)
			}
		}
	}

	if len(finalErr) == 0 {
		if err := r.patchMaintenanceRequestRefOnBMCSettings(ctx, settings, nil); err != nil {
			return fmt.Errorf("failed to clean up serverMaintenance ref in settings status: %w", err)
		}
		log.V(1).Info("ServerMaintenance refs cleaned up")
	}
	return errors.Join(finalErr...)
}

func (r *BMCSettingsReconciler) cleanupReferences(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) error {
	if settings.Spec.CompletionConditionType == "" || settings.Spec.BMCRef == nil {
		return nil
	}
	serverList := &metalv1alpha1.ServerList{}
	if err := r.List(ctx, serverList, client.MatchingFields{constants.BMCRefField: settings.Spec.BMCRef.Name}); err != nil {
		return fmt.Errorf("failed to list servers for completion condition cleanup: %w", err)
	}
	for i := range serverList.Items {
		if err := utils.RemoveServerCondition(ctx, r.Client, &serverList.Items[i], settings.Spec.CompletionConditionType); err != nil {
			return err
		}
	}
	return nil
}

func (r *BMCSettingsReconciler) reconcile(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldIgnoreReconciliation(settings) {
		log.V(1).Info("Skipped BMCSettings reconciliation")
		return ctrl.Result{}, nil
	}

	if settings.Spec.BMCRef == nil {
		log.V(1).Info("Object does not refer to BMC object")
		return ctrl.Result{}, nil
	}

	bmcObj, err := r.getBMC(ctx, settings)
	if err != nil {
		log.V(1).Info("Failed to fetch referred BMC object")
		return ctrl.Result{}, err
	}

	if modified, err := clientutils.PatchEnsureFinalizer(ctx, r.Client, settings, BMCSettingFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	return r.ensureBMCSettingsMaintenanceStateTransition(ctx, settings, bmcObj)
}

func (r *BMCSettingsReconciler) ensureBMCSettingsMaintenanceStateTransition(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	bmcClient, err := bmcutils.GetBMCClientFromBMC(ctx, r.Client, bmcObj, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC is not available, skipping", "BMC", bmcObj.Name, "error", err)
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to create BMC client: %w", err)
	}
	defer bmcClient.Logout()
	bmcClient = bmcmultistep.Wrap(bmcClient)
	switch settings.Status.State {
	case "", baseboardv1alpha1.BMCSettingsStatePending:
		// remove the retry annotation if it's present as we are retrying now
		if utils.ShouldRetryReconciliation(settings) {
			settingsBase := settings.DeepCopy()
			annotations := settings.GetAnnotations()
			delete(annotations, constants.OperationAnnotation)
			settings.SetAnnotations(annotations)
			if err := r.Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings for removing retrying annotation: %w", err)
			}
			return ctrl.Result{}, nil
		}
		if err := r.ensureCompletionConditionInitialized(ctx, bmcObj, bmcClient, settings); err != nil {
			return ctrl.Result{}, err
		}
		var state = baseboardv1alpha1.BMCSettingsStateInProgress
		satisfied, reasons, err := r.checkBMCSettingsReadinessGates(ctx, bmcObj, bmcClient, settings)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates not satisfied", "Reasons", reasons)
			// Never hold a ServerMaintenance while blocked on gates: the sibling this object
			// waits for may need exclusive access to the same Servers to settle (deadlock). A
			// retry (Failed -> Pending) carries the maintenance over, so release it here.
			if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
				return ctrl.Result{}, err
			}
			condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionReadinessGatesSatisfied)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to get readiness gates condition: %w", err)
			}
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonReadinessGatesNotSatisfied),
				conditionutils.UpdateMessage(strings.Join(reasons, "; ")),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update readiness gates condition: %w", err)
			}
			return ctrl.Result{}, r.updateBMCSettingsStatus(ctx, settings, baseboardv1alpha1.BMCSettingsStatePending, condition)
		}

		// Gates are satisfied: ensure the condition reflects that (it may be stale False from a previous reconcile)
		if err := r.markBMCSettingsReadinessGatesSatisfied(ctx, settings, settings.Status.State); err != nil {
			return ctrl.Result{}, err
		}

		versionCheckCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionVersionUpdatePending)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get Condition for pending BMCVersion update state: %w", err)
		}
		if settings.Spec.Version != "" && bmcObj.Status.FirmwareVersion != settings.Spec.Version {
			log.V(1).Info("Pending BMC version upgrade", "currentVersion", bmcObj.Status.FirmwareVersion, "requiredVersion", settings.Spec.Version)
			if err := r.Conditions.Update(
				versionCheckCondition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonVersionUpgradePending),
				conditionutils.UpdateMessage(fmt.Sprintf("Waiting to update BMCVersion: %v, current BMCVersion: %v", settings.Spec.Version, bmcObj.Status.FirmwareVersion)),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update Pending BMCVersion update condition: %w", err)
			}
			state = baseboardv1alpha1.BMCSettingsStatePending
		} else if versionCheckCondition.Status == metav1.ConditionTrue {
			if err := r.Conditions.Update(
				versionCheckCondition,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonBMCVersionMatching),
				conditionutils.UpdateMessage(fmt.Sprintf("BMCVersion matches: %v", settings.Spec.Version)),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update Pending BMCVersion update condition: %w", err)
			}
		} else {
			versionCheckCondition = nil
		}
		return ctrl.Result{}, r.updateBMCSettingsStatus(ctx, settings, state, versionCheckCondition)
	case baseboardv1alpha1.BMCSettingsStateInProgress:
		return r.handleSettingInProgressState(ctx, settings, bmcObj, bmcClient)
	case baseboardv1alpha1.BMCSettingsStateApplied:
		if err := r.handleSettingAppliedState(ctx, settings, bmcObj, bmcClient); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	case baseboardv1alpha1.BMCSettingsStateFailed:
		return r.handleFailedState(ctx, bmcClient, settings, bmcObj)
	}
	log.V(1).Info("Unknown State found", "BMCSettings state", settings.Status.State)
	return ctrl.Result{}, nil
}

func (r *BMCSettingsReconciler) checkBMCSettingsReadinessGates(ctx context.Context, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC, settings *baseboardv1alpha1.BMCSettings) (bool, []string, error) {
	if len(settings.Spec.ReadinessGates) == 0 {
		return true, nil, nil
	}
	servers, err := r.getServers(ctx, bmcObj, bmcClient)
	if err != nil {
		return false, nil, fmt.Errorf("failed to get servers for readiness gate check: %w", err)
	}
	satisfied, reasons := utils.GatesSatisfiedForServers(servers, settings.Spec.ReadinessGates)
	return satisfied, reasons, nil
}

// ensureCompletionConditionInitialized makes sure Spec.CompletionConditionType, if set, is
// present on every Server with an explicit status (False)
func (r *BMCSettingsReconciler) ensureCompletionConditionInitialized(ctx context.Context, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC, settings *baseboardv1alpha1.BMCSettings) error {
	if settings.Spec.CompletionConditionType == "" {
		return nil
	}
	servers, err := r.getServers(ctx, bmcObj, bmcClient)
	if err != nil {
		return fmt.Errorf("failed to get servers for completion condition initialization: %w", err)
	}
	for _, server := range servers {
		if apimeta.FindStatusCondition(server.Status.Conditions, settings.Spec.CompletionConditionType) != nil {
			continue
		}
		if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionFalse, ReasonBMCSettingsCompletionConditionInitialized, fmt.Sprintf("BMCSettings %s has not yet applied", settings.Name)); err != nil {
			return err
		}
	}
	return nil
}

// ensureCompletionConditionInProgress patches Spec.CompletionConditionType, if set, to
// Status=Unknown with ReasonBMCSettingsCompletionConditionInProgress on every Server, once
// maintenance has been granted and the real apply work is about to start. so any chained object gating on this condition
// (e.g. requiredStatus: False) sees its gate go unsatisfied now and freezes itself before a conflicting write can happen,
func (r *BMCSettingsReconciler) ensureCompletionConditionInProgress(ctx context.Context, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC, settings *baseboardv1alpha1.BMCSettings) error {
	if settings.Spec.CompletionConditionType == "" {
		return nil
	}
	servers, err := r.getServers(ctx, bmcObj, bmcClient)
	if err != nil {
		return fmt.Errorf("failed to get servers for completion condition in-progress patch: %w", err)
	}
	for _, server := range servers {
		existing := apimeta.FindStatusCondition(server.Status.Conditions, settings.Spec.CompletionConditionType)
		if existing != nil && existing.Reason == ReasonBMCSettingsCompletionConditionInProgress {
			continue
		}
		if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionUnknown, ReasonBMCSettingsCompletionConditionInProgress, fmt.Sprintf("BMCSettings %s apply in progress", settings.Name)); err != nil {
			return err
		}
	}
	return nil
}

// markBMCSettingsReadinessGatesSatisfied patches ConditionReadinessGatesSatisfied to True if it
// isn't already, so a previously-recorded failure does not remain stale once gates pass.
func (r *BMCSettingsReconciler) markBMCSettingsReadinessGatesSatisfied(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, state baseboardv1alpha1.BMCSettingsState) error {
	hasExisting := apimeta.FindStatusCondition(settings.Status.Conditions, ConditionReadinessGatesSatisfied) != nil
	if len(settings.Spec.ReadinessGates) == 0 && !hasExisting {
		return nil
	}
	condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionReadinessGatesSatisfied)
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
	return r.updateBMCSettingsStatus(ctx, settings, state, condition)
}

// patchBMCSettingsReadinessGatesNotSatisfied patches ConditionReadinessGatesSatisfied to False
// with the given reasons and moves the object to state.
func (r *BMCSettingsReconciler) patchBMCSettingsReadinessGatesNotSatisfied(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, state baseboardv1alpha1.BMCSettingsState, reasons []string) error {
	condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionReadinessGatesSatisfied)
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
	return r.updateBMCSettingsStatus(ctx, settings, state, condition)
}

func (r *BMCSettingsReconciler) handleSettingInProgressState(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	settingsDiff, effectiveSettings, err := r.getBMCSettingsDifference(ctx, settings, bmcObj, bmcClient, false)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get BMC settings: %w", err)
	}
	if len(settingsDiff) == 0 {
		if len(settings.Spec.SettingsFlow) == 0 {
			return ctrl.Result{}, r.updateBMCSettingsStatus(ctx, settings, baseboardv1alpha1.BMCSettingsStateApplied, nil)
		}
		flowComplete, err := r.checkSettingsFlowBeforeMaintenance(ctx, settings)
		if err != nil {
			return ctrl.Result{}, err
		}
		if flowComplete {
			return ctrl.Result{}, nil
		}
	}

	if req, err := r.requestMaintenanceOnServers(ctx, settings, bmcObj, bmcClient); err != nil || req {
		return ctrl.Result{}, err
	}

	condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionServerMaintenanceWaiting)
	if err != nil {
		return ctrl.Result{}, err
	}

	granted, err := r.checkIfMaintenanceGranted(ctx, settings, bmcObj, bmcClient)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to check if maintenance is granted: %w", err)
	}
	if !granted {
		log.V(1).Info("Waiting for maintenance to be granted before continuing with updating settings")
		satisfied, reasons, err := r.checkBMCSettingsReadinessGates(ctx, bmcObj, bmcClient, settings)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates no longer satisfied while waiting for maintenance approval, reverting to Pending", "Reasons", reasons)
			if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, r.patchBMCSettingsReadinessGatesNotSatisfied(ctx, settings, baseboardv1alpha1.BMCSettingsStatePending, reasons)
		}
		if condition.Status != metav1.ConditionTrue {
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonMaintenanceWaiting),
				conditionutils.UpdateMessage(fmt.Sprintf("Waiting for approval of %v", settings.Spec.ServerMaintenanceRefs)),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
			}
			if err := r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, condition); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings ServerMaintenance waiting conditions: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	// Once in maintenance, clear the waiting condition if present
	if condition.Reason != constants.ReasonMaintenanceApproved {
		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonMaintenanceApproved),
			conditionutils.UpdateMessage("Server is now in Maintenance mode"),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}
		if err := r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, condition); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings ServerMaintenance waiting conditions: %w", err)
		}
		return ctrl.Result{}, nil
	}

	// Now that maintenance is granted, publish an early "in progress" signal on the
	if err := r.ensureCompletionConditionInProgress(ctx, bmcObj, bmcClient, settings); err != nil {
		return ctrl.Result{}, err
	}

	// Reset the BMC to ensure it's in a stable state before proceeding
	if ok, err := r.handleBMCReset(ctx, settings, bmcObj, constants.ConditionResetIssued); !ok || err != nil {
		return ctrl.Result{}, err
	}
	return r.updateSettingsAndVerify(ctx, settings, bmcObj, settingsDiff, effectiveSettings, bmcClient)
}

// checkSettingsFlowBeforeMaintenance skips maintenance when the merged top-level diff is empty,
// meaning the BMC already matches every managed key. All unapplied flow groups are marked
// Applied without issuing any BMC queries, and status is patched if anything changed.
func (r *BMCSettingsReconciler) checkSettingsFlowBeforeMaintenance(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
) (bool, error) {
	if len(settings.Spec.SettingsFlow) == 0 {
		return false, nil
	}

	base := settings.DeepCopy()

	resolvedVars, err := utils.ResolveVariables(ctx, r.Client, settings, settings.Spec.Variables)
	if err != nil {
		return false, fmt.Errorf("failed to resolve settings flow variables: %w", err)
	}
	flow := utils.SortedSettingsFlowGroups(settings.Spec.SettingsFlow)
	stateChanged := false
	for i := range flow {
		flow[i].Settings, err = utils.ApplyVariables(flow[i].Settings, resolvedVars)
		if err != nil {
			return false, fmt.Errorf("failed to apply variables to settings flow group %q: %w", flow[i].Name, err)
		}
		if !r.isFlowGroupApplied(settings, flow[i]) {
			r.setFlowGroupState(settings, flow[i], baseboardv1alpha1.BMCSettingsFlowStateApplied)
			stateChanged = true
		}
	}
	settings.Status.State = baseboardv1alpha1.BMCSettingsStateApplied
	settings.Status.ObservedGeneration = settings.Generation
	if !stateChanged && base.Status.State == baseboardv1alpha1.BMCSettingsStateApplied {
		// Kubernetes already reflects Applied with all groups Applied — no patch needed.
		return true, nil
	}
	if err := r.Status().Patch(ctx, settings, client.MergeFrom(base)); err != nil {
		return false, fmt.Errorf("failed to persist settings flow pre-maintenance status: %w", err)
	}
	return true, nil
}

func (r *BMCSettingsReconciler) updateSettingsAndVerify(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, settingsDiff schemas.SettingsAttributes, effectiveSettings map[string]string, bmcClient bmc.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	// Phase 1: Issue settings to the BMC (gated by ConditionBMCSettingsChangesIssued)
	changesIssued, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCSettingsChangesIssued)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get condition for settings changes issued: %w", err)
	}

	if changesIssued.Reason != ReasonBMCSettingsChangesIssued || changesIssued.ObservedGeneration < settings.Generation {
		// Settings not yet issued, or spec changed since last apply — (re-)apply them now.
		// Snapshot before Phase 1 mutations so the status patch captures FlowState changes.
		phase1Base := settings.DeepCopy()
		r.clearFlowStateOnGenerationChange(settings, changesIssued)
		if ok, err := r.handleBMCPowerState(ctx, bmcObj, settings); err != nil || ok {
			return ctrl.Result{}, err
		}

		pendingAttr, err := bmcClient.GetBMCPendingAttributeValues(ctx, bmcObj.Spec.BMCUUID)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to check pending BMC settings: %w", err)
		}

		// Skip nil-valued pending attrs (e.g. Dell password fields permanently reported as null).
		effectivePending := schemas.SettingsAttributes{}
		for k, v := range pendingAttr {
			if v != nil {
				effectivePending[k] = v
			}
		}

		if len(effectivePending) == 0 {
			groupDiff, effectiveSettings, _, err := r.flowGroupDiff(ctx, settings, bmcObj, bmcClient, settingsDiff, effectiveSettings, false)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to calculate current settings flow group diff: %w", err)
			}

			resetBMCReq, err := bmcClient.CheckBMCAttributes(ctx, bmcObj.Spec.BMCUUID, groupDiff)
			if err != nil {
				// err must not be logged or persisted as is: an InvalidBMCSettingsError prints the
				// rejected value, which may have been read from a Secret through a variable.
				summary, invalid := utils.InvalidBMCSettingsSummary(err)
				if !invalid {
					log.Error(err, "could not validate settings and determine if reboot needed")
					return ctrl.Result{}, fmt.Errorf("failed to check BMC settings provided: %w", err)
				}
				validationErr := errors.New(summary)
				log.Error(validationErr, "could not validate settings and determine if reboot needed")
				inValidSettings, errCond := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCSettingsValidationFailed)
				if errCond != nil {
					return ctrl.Result{}, fmt.Errorf("failed to get Condition for invalid BMC settings %v", errors.Join(validationErr, errCond))
				}
				if errCond := r.Conditions.Update(
					inValidSettings,
					conditionutils.UpdateStatus(corev1.ConditionTrue),
					conditionutils.UpdateReason(ReasonBMCSettingsValidationFailed),
					conditionutils.UpdateMessage(fmt.Sprintf("Settings provided is invalid. error: %s", summary)),
				); errCond != nil {
					return ctrl.Result{}, fmt.Errorf("failed to update Invalid Settings condition: %w", errors.Join(validationErr, errCond))
				}
				err := r.updateBMCSettingsStatus(ctx, settings, baseboardv1alpha1.BMCSettingsStateFailed, inValidSettings)
				return ctrl.Result{}, err
			}

			applyResults, err := bmcClient.SetBMCAttributesImmediately(ctx, bmcObj.Spec.BMCUUID, groupDiff)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to set BMC settings: %w", err)
			}
			log.V(1).Info("BMC settings issued successfully", "SettingKeys", utils.SettingKeys(groupDiff))

			if err := r.Conditions.Update(
				changesIssued,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonBMCSettingsChangesIssued),
				conditionutils.UpdateMessage("BMC settings have been issued on the server's BMC"),
				conditionutils.UpdateObserved(settings),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update BMCSettings Applied condition: %w", err)
			}

			if err := r.persistApplyCycleConditions(ctx, settings, phase1Base, changesIssued, resetBMCReq, applyResults, effectiveSettings); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}

		log.V(1).Info("Pending BMC attributes exist, waiting for them to clear before applying settings")
		return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
	}

	// Phase 2: Handle BMC reset if required
	if ok, err := r.handleBMCReset(ctx, settings, bmcObj, ConditionBMCResetPostSettingApply); !ok || err != nil {
		return ctrl.Result{}, err
	}

	// Phase 3: Verify settings
	settingsDiff, effectiveSettings, err = r.getBMCSettingsDifference(ctx, settings, bmcObj, bmcClient, true)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get BMC settings: %w", err)
	}
	BMCSettingsVerifiedCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCSettingsChangesVerified)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get Condition for verification BMC settings changes: %w", err)
	}

	settingsDiff, flowStateChanged, err := r.updateFlowStateAfterVerification(ctx, settings, bmcObj, bmcClient, changesIssued, settingsDiff, effectiveSettings)
	if err != nil {
		return ctrl.Result{}, err
	}
	if flowStateChanged {
		return ctrl.Result{}, nil
	}

	if len(settingsDiff) == 0 {
		if err := r.Conditions.Update(
			BMCSettingsVerifiedCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonBMCSettingsChangesVerified),
			conditionutils.UpdateMessage("BMC settings changes have been verified on the server's BMC"),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update BMCSettings verified condition: %w", err)
		}
		return ctrl.Result{}, r.updateBMCSettingsStatus(ctx, settings, baseboardv1alpha1.BMCSettingsStateApplied, BMCSettingsVerifiedCondition)
	}

	if BMCSettingsVerifiedCondition.Status == metav1.ConditionFalse && BMCSettingsVerifiedCondition.Reason != ReasonBMCSettingsVerificationPending {
		if err := r.Conditions.Update(
			BMCSettingsVerifiedCondition,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(ReasonBMCSettingsVerificationPending),
			conditionutils.UpdateMessage("BMC Settings changes are not yet verified on the server's BMC"),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update BMCSettings verified condition: %w", err)
		}
		return ctrl.Result{}, r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, BMCSettingsVerifiedCondition)
	}

	return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
}

// updateFlowStateAfterVerification advances FlowState after verifying the current group against the BMC.
func (r *BMCSettingsReconciler) updateFlowStateAfterVerification(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
	bmcObj *metalv1alpha1.BMC,
	bmcClient etagDriftClient,
	changesIssued *metav1.Condition,
	mergedDiff schemas.SettingsAttributes,
	mergedSettings map[string]string,
) (schemas.SettingsAttributes, bool, error) {
	flowStateBase := settings.DeepCopy()
	groupDiff, _, flowStateChanged, err := r.flowGroupDiff(ctx, settings, bmcObj, bmcClient, mergedDiff, mergedSettings, true)
	if err != nil {
		return nil, false, fmt.Errorf("failed to calculate current settings flow group diff: %w", err)
	}
	if !flowStateChanged {
		return groupDiff, false, nil
	}
	if err := r.Conditions.Update(
		changesIssued,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(ReasonBMCSettingsVerificationPending),
		conditionutils.UpdateMessage("Advancing settings flow priority group"),
	); err != nil {
		return nil, false, fmt.Errorf("failed to reset ChangesIssued for next flow group: %w", err)
	}
	if err := r.updateFlowStateAndCondition(ctx, settings, flowStateBase, changesIssued); err != nil {
		return nil, false, err
	}
	return groupDiff, true, nil
}

// flowGroupDiff computes the next unapplied group's diff using its resolved values.
// Once all groups are Applied, it uses the merged diff to detect drift.
func (r *BMCSettingsReconciler) flowGroupDiff(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
	bmcObj *metalv1alpha1.BMC,
	bmcClient etagDriftClient,
	mergedDiff schemas.SettingsAttributes,
	mergedSettings map[string]string,
	verifyOnly bool,
) (schemas.SettingsAttributes, map[string]string, bool, error) {
	if len(settings.Spec.SettingsFlow) == 0 {
		return mergedDiff, mergedSettings, false, nil
	}

	resolvedVars, err := utils.ResolveVariables(ctx, r.Client, settings, settings.Spec.Variables)
	if err != nil {
		return nil, nil, false, fmt.Errorf("failed to resolve settings flow variables: %w", err)
	}
	flow := utils.SortedSettingsFlowGroups(settings.Spec.SettingsFlow)
	for i := range flow {
		flow[i].Settings, err = utils.ApplyVariables(flow[i].Settings, resolvedVars)
		if err != nil {
			return nil, nil, false, fmt.Errorf("failed to apply variables to settings flow group %q: %w", flow[i].Name, err)
		}
	}

	stateChanged := false
	for _, item := range flow {
		if r.isFlowGroupApplied(settings, item) {
			continue
		}
		groupDiff, err := r.getBMCSettingsDifferenceForDesiredSettings(ctx, settings, bmcObj, bmcClient, item.Settings, verifyOnly)
		if err != nil {
			return nil, nil, stateChanged, err
		}
		if len(groupDiff) == 0 {
			r.setFlowGroupState(settings, item, baseboardv1alpha1.BMCSettingsFlowStateApplied)
			stateChanged = true
			continue
		}
		// groupDiff is non-empty: this group needs work.
		// Write Pending on first encounter so the entry is visible before the apply issues.
		// Upgrade to InProgress when we are about to issue (not verify-only).
		// Neither transition counts as forward progress (stateChanged) — only Applied does.
		if !r.hasFlowGroupEntry(settings, item) {
			r.setFlowGroupState(settings, item, baseboardv1alpha1.BMCSettingsFlowStatePending)
		}
		if !verifyOnly {
			r.setFlowGroupState(settings, item, baseboardv1alpha1.BMCSettingsFlowStateInProgress)
		}
		return groupDiff, item.Settings, stateChanged, nil
	}

	if len(mergedDiff) == 0 {
		return schemas.SettingsAttributes{}, mergedSettings, stateChanged, nil
	}

	// All groups were previously Applied but drift was detected on the merged state.
	// Apply the full merged diff in one cycle — ordering is not required because all
	// groups were already complete.
	//
	// Always signal stateChanged=true so the caller (updateFlowStateAfterVerification)
	// resets ChangesIssued and re-arms the apply cycle.
	//
	// In apply mode (not verifyOnly), also re-mark every group Applied so that on the
	// next reconcile the sequential forward pass skips them all and the merged-drift
	// check re-runs cleanly.  Resetting to nil would cause the first group's
	// subset-settings to appear as a new diff (because a later group's overriding
	// values are still on the BMC), stalling the controller.
	if !verifyOnly {
		for _, item := range flow {
			r.setFlowGroupState(settings, item, baseboardv1alpha1.BMCSettingsFlowStateApplied)
		}
	}
	return mergedDiff, mergedSettings, true, nil
}

// isFlowGroupApplied reports whether the given flow item is recorded as Applied in FlowState.
func (r *BMCSettingsReconciler) isFlowGroupApplied(settings *baseboardv1alpha1.BMCSettings, item api.SettingsFlowItem) bool {
	for _, fs := range settings.Status.FlowState {
		if fs.Name == item.Name && fs.Priority == item.Priority {
			return fs.State == baseboardv1alpha1.BMCSettingsFlowStateApplied
		}
	}
	return false
}

// allFlowGroupsApplied reports whether every item in spec.settingsFlow has a corresponding Applied entry in FlowState.
func (r *BMCSettingsReconciler) allFlowGroupsApplied(settings *baseboardv1alpha1.BMCSettings) bool {
	for _, item := range settings.Spec.SettingsFlow {
		if !r.isFlowGroupApplied(settings, item) {
			return false
		}
	}
	return true
}

// hasFlowGroupEntry reports whether the given flow item has any entry in FlowState.
func (r *BMCSettingsReconciler) hasFlowGroupEntry(settings *baseboardv1alpha1.BMCSettings, item api.SettingsFlowItem) bool {
	for _, fs := range settings.Status.FlowState {
		if fs.Name == item.Name && fs.Priority == item.Priority {
			return true
		}
	}
	return false
}

// setFlowGroupState upserts the FlowState entry for the given flow item.
func (r *BMCSettingsReconciler) setFlowGroupState(settings *baseboardv1alpha1.BMCSettings, item api.SettingsFlowItem, state baseboardv1alpha1.BMCSettingsFlowState) {
	for i, fs := range settings.Status.FlowState {
		if fs.Name == item.Name && fs.Priority == item.Priority {
			settings.Status.FlowState[i].State = state
			return
		}
	}
	settings.Status.FlowState = append(settings.Status.FlowState, baseboardv1alpha1.BMCSettingsFlowStatus{
		Priority: item.Priority,
		Name:     item.Name,
		State:    state,
	})
}

// clearFlowStateOnGenerationChange clears flow progress when either generation marker is stale.
func (r *BMCSettingsReconciler) clearFlowStateOnGenerationChange(settings *baseboardv1alpha1.BMCSettings, changesIssued *metav1.Condition) bool {
	changesIssuedStale := changesIssued.ObservedGeneration > 0 && changesIssued.ObservedGeneration < settings.Generation
	statusStale := settings.Status.ObservedGeneration > 0 && settings.Status.ObservedGeneration < settings.Generation
	legacyNoOpFlow := changesIssued.ObservedGeneration == 0 &&
		settings.Status.ObservedGeneration == 0 &&
		settings.Status.State == baseboardv1alpha1.BMCSettingsStateApplied &&
		len(settings.Spec.SettingsFlow) > 0 &&
		settings.Generation > 1
	if changesIssuedStale || statusStale || legacyNoOpFlow {
		settings.Status.FlowState = nil
		return true
	}
	return false
}

// updateFlowStateAndCondition patches FlowState and a single condition atomically.
// base must be a snapshot of settings taken before FlowState was mutated in-memory,
// so that MergeFrom produces a patch that includes the FlowState change.
func (r *BMCSettingsReconciler) updateFlowStateAndCondition(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, base *baseboardv1alpha1.BMCSettings, cond *metav1.Condition) error {
	patched := base.DeepCopy()
	patched.Status.FlowState = settings.Status.FlowState
	if err := r.Conditions.UpdateSlice(&patched.Status.Conditions, cond.Type,
		conditionutils.UpdateStatus(cond.Status),
		conditionutils.UpdateReason(cond.Reason),
		conditionutils.UpdateMessage(cond.Message),
	); err != nil {
		return fmt.Errorf("failed to update condition in flow-state patch: %w", err)
	}
	return r.Status().Patch(ctx, patched, client.MergeFrom(base))
}

// persistApplyCycleConditions atomically patches the BMC reset condition, stores
// per-key ETags from applyResults, and updates the POST key fingerprints for
// idempotency, using phase1Base as the patch baseline.
func (r *BMCSettingsReconciler) persistApplyCycleConditions(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, phase1Base *baseboardv1alpha1.BMCSettings, changesIssued *metav1.Condition, resetBMCReq bool, applyResults map[string]bmc.ApplyResult, effectiveSettings map[string]string) error {
	log := ctrl.LoggerFrom(ctx)

	resetCond, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCResetPostSettingApply)
	if err != nil {
		return fmt.Errorf("failed to get condition for reset of BMC: %w", err)
	}
	verifiedCond, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCSettingsChangesVerified)
	if err != nil {
		return fmt.Errorf("failed to get condition for settings changes verified: %w", err)
	}
	if err := r.Conditions.Update(
		verifiedCond,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(ReasonBMCSettingsVerificationPending),
		conditionutils.UpdateMessage("Verification pending for new apply cycle"),
	); err != nil {
		return fmt.Errorf("failed to reset settings changes verified condition: %w", err)
	}

	if resetBMCReq {
		if err := r.Conditions.Update(
			resetCond,
			conditionutils.UpdateStatus(corev1.ConditionFalse),
			conditionutils.UpdateReason(constants.ReasonResetRequired),
			conditionutils.UpdateMessage("BMC reset required after settings apply"),
		); err != nil {
			return fmt.Errorf("failed to update reset required condition: %w", err)
		}
	} else {
		if err := r.Conditions.Update(
			resetCond,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonNoResetRequired),
			conditionutils.UpdateMessage("No BMC reset required for this apply cycle"),
		); err != nil {
			return fmt.Errorf("failed to update reset not required condition: %w", err)
		}
	}

	// Persist conditions, FlowState, and AppliedETags atomically.
	// The pre-mutation base includes FlowState updates made during Phase 1.
	BMCSettingsBase := phase1Base
	if len(applyResults) > 0 {
		if settings.Status.AppliedETags == nil {
			settings.Status.AppliedETags = make(map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry, len(applyResults))
		}
		for key, applyRes := range applyResults {
			// Store value hash so future reconciles can detect desired-state changes.
			var vHash string
			if raw, ok := effectiveSettings[key]; ok {
				vHash = hmacValueHash(r.HMACKey, raw)
			}
			settings.Status.AppliedETags[key] = baseboardv1alpha1.BMCSettingsApplyResultEntry{
				URI:         applyRes.URI,
				ETag:        applyRes.ETag,
				ValueHash:   vHash,
				ApplyMethod: applyMethodFor(key, applyRes),
			}
		}
	}
	for _, cond := range []*metav1.Condition{changesIssued, verifiedCond, resetCond} {
		updateOpts := []conditionutils.UpdateOption{
			conditionutils.UpdateStatus(cond.Status),
			conditionutils.UpdateReason(cond.Reason),
			conditionutils.UpdateMessage(cond.Message),
		}
		if cond.ObservedGeneration > 0 {
			updateOpts = append(updateOpts, conditionutils.UpdateObservedGeneration(cond.ObservedGeneration))
		}
		if err := r.Conditions.UpdateSlice(
			&settings.Status.Conditions,
			cond.Type,
			updateOpts...,
		); err != nil {
			return fmt.Errorf("failed to update condition %s in slice: %w", cond.Type, err)
		}
	}
	if err := r.Status().Patch(ctx, settings, client.MergeFrom(BMCSettingsBase)); err != nil {
		return fmt.Errorf("failed to patch settings status: %w", err)
	}
	log.V(1).Info("Persisted apply-cycle conditions atomically")
	return nil
}

func (r *BMCSettingsReconciler) handleSettingAppliedState(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC) error {
	log := ctrl.LoggerFrom(ctx)

	// Re-check readiness gates, actual state on every resync while Applied:
	satisfied, reasons, err := r.checkBMCSettingsReadinessGates(ctx, bmcObj, bmcClient, settings)
	if err != nil {
		return err
	}
	if !satisfied {
		log.V(1).Info("Readiness gates no longer satisfied, staying Applied", "Reasons", reasons)
		condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionReadinessGatesSatisfied)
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
		// Clean up maintenance CRD and references; the settings are already applied, so
		// holding maintenance serves no purpose regardless of downstream gate status.
		if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
			return err
		}
		return r.updateBMCSettingsStatus(ctx, settings, baseboardv1alpha1.BMCSettingsStateApplied, condition)
	}
	if err := r.markBMCSettingsReadinessGatesSatisfied(ctx, settings, baseboardv1alpha1.BMCSettingsStateApplied); err != nil {
		return err
	}
	if len(settings.Spec.SettingsFlow) > 0 {
		changesIssued, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionBMCSettingsChangesIssued)
		if err != nil {
			return fmt.Errorf("failed to get condition for settings changes issued: %w", err)
		}
		base := settings.DeepCopy()
		if r.clearFlowStateOnGenerationChange(settings, changesIssued) {
			settings.Status.State = ""
			settings.Status.ObservedGeneration = settings.Generation
			// Remove only apply-cycle conditions that are stale for the new generation.
			// Persistent conditions (ReadinessGatesSatisfied, ServerMaintenance*, VersionUpdatePending)
			// reflect external state independent of spec content and must survive.
			for _, t := range []string{
				ConditionBMCSettingsChangesIssued,
				ConditionBMCSettingsChangesVerified,
				ConditionBMCResetPostSettingApply,
				ConditionBMCSettingsValidationFailed,
				constants.ConditionResetIssued,
				constants.ConditionRetryOfFailedResourceIssued,
			} {
				apimeta.RemoveStatusCondition(&settings.Status.Conditions, t)
			}
			if err := r.Status().Patch(ctx, settings, client.MergeFrom(base)); err != nil {
				return fmt.Errorf("failed to reset settings flow for new generation: %w", err)
			}
			return nil
		}
	}

	// Skip the merged-diff drift check when settingsFlow is partially applied.
	// The merged diff reflects the final desired state, which won't match the BMC
	// until all groups have been applied in order. Drift is re-evaluated once all
	// groups are Applied.
	if len(settings.Spec.SettingsFlow) > 0 && !r.allFlowGroupsApplied(settings) {
		return nil
	}

	settingsDiff, _, err := r.getBMCSettingsDifference(ctx, settings, bmcObj, bmcClient, true)
	if err != nil {
		return fmt.Errorf("failed to fetch and check BMCSettings: %w", err)
	}
	if len(settingsDiff) > 0 {
		log.V(1).Info("Settings drift detected, resetting state for re-apply")
		if settings.Spec.CompletionConditionType != "" {
			servers, err := r.getServers(ctx, bmcObj, bmcClient)
			if err != nil {
				return fmt.Errorf("failed to get servers for completion condition reset: %w", err)
			}
			for _, server := range servers {
				if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionFalse, utils.CompletionConditionReset, fmt.Sprintf("BMCSettings %s no longer applied, drift detected", settings.Name)); err != nil {
					return err
				}
			}
		}
		// Clean up maintenance CRD and references now that the drift reset is recorded.
		if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
			return err
		}
		return r.updateBMCSettingsStatus(ctx, settings, "", nil)
	}

	if settings.Spec.CompletionConditionType != "" {
		servers, err := r.getServers(ctx, bmcObj, bmcClient)
		if err != nil {
			return fmt.Errorf("failed to get servers for completion condition patch: %w", err)
		}
		for _, server := range servers {
			if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionTrue, ReasonBMCSettingsCompletionConditionApplied, fmt.Sprintf("BMCSettings %s applied", settings.Name)); err != nil {
				return err
			}
		}
	}

	// Clean up maintenance CRD and references
	if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
		return err
	}

	log.V(1).Info("Done with BMC setting update", "BMCSetting", settings.Name, "BMC", bmcObj.Name)
	return nil
}

func (r *BMCSettingsReconciler) handleBMCPowerState(
	ctx context.Context,
	BMC *metalv1alpha1.BMC,
	bmcSetting *baseboardv1alpha1.BMCSettings,
) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	switch BMC.Status.PowerState {
	case metalv1alpha1.OnPowerState:
		fallthrough
	case metalv1alpha1.UnknownPowerState:
		BMCPoweredOffCond, err := utils.GetCondition(r.Conditions, bmcSetting.Status.Conditions, ConditionBMCPoweredOff)
		if err != nil {
			return false, fmt.Errorf("failed to get Condition for powered off BMC state %v", err)
		}
		if BMCPoweredOffCond.Status == metav1.ConditionTrue {
			if err := r.Conditions.Update(
				BMCPoweredOffCond,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason("BMCPoweredBackOn"),
				conditionutils.UpdateMessage(fmt.Sprintf("BMC in Powered On, Power State: %v", BMC.Status.PowerState)),
			); err != nil {
				return false, fmt.Errorf("failed to update Pending BMCSetting update condition: %w", err)
			}
			err = r.updateBMCSettingsStatus(ctx, bmcSetting, bmcSetting.Status.State, BMCPoweredOffCond)
			return true, err
		}
	default:
		log.V(1).Info("BMC is not Powered On. Can not proceed", "PowerState", BMC.Status.PowerState)
		BMCPoweredOffCond, err := utils.GetCondition(r.Conditions, bmcSetting.Status.Conditions, ConditionBMCPoweredOff)
		if err != nil {
			return false, fmt.Errorf("failed to get Condition for powered off BMC state %v", err)
		}
		if err := r.Conditions.Update(
			BMCPoweredOffCond,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonBMCPoweredOff),
			conditionutils.UpdateMessage(fmt.Sprintf("BMC in not Powered On, Power State: %v", BMC.Status.PowerState)),
		); err != nil {
			return false, fmt.Errorf("failed to update Pending BMCSetting update condition: %w", err)
		}
		err = r.updateBMCSettingsStatus(ctx, bmcSetting, baseboardv1alpha1.BMCSettingsStateFailed, BMCPoweredOffCond)
		return true, err
	}
	return false, nil
}

func (r *BMCSettingsReconciler) handleBMCReset(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
	bmcObj *metalv1alpha1.BMC,
	conditionType string,
) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	resetBMC, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, conditionType)
	if err != nil {
		return false, fmt.Errorf("failed to get condition for reset of BMC of server %v", err)
	}

	// The post-apply reset phase can be skipped explicitly when no reset was needed.
	if conditionType == ConditionBMCResetPostSettingApply && resetBMC.Status == metav1.ConditionTrue && resetBMC.Reason == constants.ReasonNoResetRequired {
		return true, nil
	}

	log.V(1).Info("Handling BMC reset", "conditionType", conditionType)

	return utils.HandleBMCReset(ctx, r.Conditions, utils.BMCResetArgs{
		Condition: resetBMC,
		Reason:    constants.ReasonResetIssued,
		// The post-apply reset is required to make the just-applied settings take effect, and the
		// retry reset is required to recover from a failed state, so neither must be skipped due to
		// an earlier, unrelated reset falling within the cooldown.
		SkipRecentlyResetCheck: conditionType == ConditionBMCResetPostSettingApply || conditionType == constants.ConditionRetryResetIssued,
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
			return r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, resetBMC)
		},
	})
}

func (r *BMCSettingsReconciler) handleFailedState(ctx context.Context, bmcClient bmc.BMC, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldRetryReconciliation(settings) {
		log.V(1).Info("Retrying BMCSettings after failure")
		if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, settings, bmcObj); err != nil || !ready {
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
		}
		settingsBase := settings.DeepCopy()
		settings.Status.FailedAttempts = 0
		settings.Status.State = baseboardv1alpha1.BMCSettingsStatePending
		settings.Status.ObservedGeneration = settings.Generation
		annotations := settings.GetAnnotations()
		retryCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get retry condition for BMCSettings: %w", err)
		}
		if retryCondition.Status != metav1.ConditionTrue {
			err := r.Conditions.Update(retryCondition,
				conditionutils.UpdateStatus(metav1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonRetryOfFailedResourceIssued),
				conditionutils.UpdateMessage(annotations[constants.OperationAnnotation]),
			)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update retry condition for BMCSettings: %w", err)
			}
		}
		settings.Status.Conditions = []metav1.Condition{*retryCondition}
		settings.Status.FlowState = nil
		if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings status for retrying: %w", err)
		}
		return ctrl.Result{}, nil
	}
	var maxAttempts int32
	if settings.Spec.RetryPolicy != nil && settings.Spec.RetryPolicy.MaxAttempts != nil {
		// if RetryPolicy is given (even if MaxAttempts is 0), do not use the default value.
		maxAttempts = *settings.Spec.RetryPolicy.MaxAttempts
	} else if r.DefaultFailedAutoRetryCount > 0 {
		// set the retry to this, if the optional RetryPolicy is not given and default retry count is set on the reconciler.
		maxAttempts = r.DefaultFailedAutoRetryCount
	}
	if maxAttempts > 0 {
		if settings.Status.ObservedGeneration != settings.Generation {
			// if the generation has changed, it means the spec has been updated after the failure, we can reset the retry count and retry.
			// Persist FailedAttempts and ObservedGeneration together, atomically, right away
			settingsBase := settings.DeepCopy()
			settings.Status.FailedAttempts = 0
			settings.Status.ObservedGeneration = settings.Generation
			if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings status for retry count reset: %w", err)
			}
		}
		if settings.Status.FailedAttempts < maxAttempts {
			log.V(1).Info("Retrying BMCSettings automatically", "FailedAttempts", settings.Status.FailedAttempts)
			if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, settings, bmcObj); err != nil || !ready {
				return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
			}
			settingsBase := settings.DeepCopy()
			settings.Status.State = baseboardv1alpha1.BMCSettingsStatePending
			settings.Status.ObservedGeneration = settings.Generation
			retryCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to get Retry condition for BMCSettings: %w", err)
			}
			if retryCondition.Status == metav1.ConditionTrue {
				// keep the condition if it's already true,
				// otherwise SET resource will patch the retry annotation again.
				settings.Status.Conditions = []metav1.Condition{*retryCondition}
			} else {
				settings.Status.Conditions = nil
			}
			settings.Status.FlowState = nil
			settings.Status.FailedAttempts++
			if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings status for auto-retrying: %w", err)
			}
			return ctrl.Result{}, nil
		}
	}
	// Keep status consistent when retries are disabled or exhausted.
	if settings.Status.FailedAttempts != 0 &&
		(maxAttempts == 0 || settings.Status.ObservedGeneration != settings.Generation) {
		settingsBase := settings.DeepCopy()
		settings.Status.FailedAttempts = 0
		settings.Status.ObservedGeneration = settings.Generation
		if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BMCSettings status for disabled auto-retry: %w", err)
		}
	}
	// Mark any InProgress flow group as Failed so status reflects the terminal state.
	if len(settings.Spec.SettingsFlow) > 0 {
		for i, fs := range settings.Status.FlowState {
			if fs.State == baseboardv1alpha1.BMCSettingsFlowStateInProgress {
				settingsBase := settings.DeepCopy()
				settings.Status.FlowState[i].State = baseboardv1alpha1.BMCSettingsFlowStateFailed
				if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
					return ctrl.Result{}, fmt.Errorf("failed to mark flow group %q as failed: %w", fs.Name, err)
				}
				break
			}
		}
	}
	// todo: revisit this logic to either create maintenance if not present, put server in Error state on failed bmc settings maintenance
	log.V(1).Info("Failed to update BMC setting", "ctx", ctx, "bmcSetting", settings, "BMC", bmcObj)
	return ctrl.Result{}, nil
}

// ensureResetBeforeRetry makes sure all referenced servers' ServerMaintenance is active, then
// resets the BMC before a Failed BMCSettings is retried
func (r *BMCSettingsReconciler) ensureResetBeforeRetry(ctx context.Context, bmcClient bmc.BMC, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	maintenanceActive, err := r.checkIfMaintenanceGranted(ctx, settings, bmcObj, bmcClient)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("failed to check if maintenance is granted: %w", err)
		}
		// A referenced ServerMaintenance is gone (stale ref) - treat maintenance as not
		// active and fall through to the readiness-gate check and requestMaintenanceOnServers,
		// which detects the missing reference and clears/recreates it.
		maintenanceActive = false
	}
	if !maintenanceActive {
		// Only gate while maintenance hasn't been granted yet (i.e. before/while
		// requesting it). Once ServerMaintenance is active, this resource already
		// holds exclusive access to these Servers - continuing to gate here
		// could deadlock against that sibling (it waits for us to release
		// ServerMaintenance, we'd wait for its condition).
		satisfied, reasons, err := r.checkBMCSettingsReadinessGates(ctx, bmcObj, bmcClient, settings)
		if err != nil {
			return false, err
		}
		if !satisfied {
			log.V(1).Info("Readiness gates not satisfied, waiting before resetting for retry", "Reasons", reasons)
			// A queued (not yet active) request must not keep its place in line while blocked.
			if err := r.cleanupServerMaintenanceReferences(ctx, settings); err != nil {
				return false, err
			}
			condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionReadinessGatesSatisfied)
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
			return false, r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, condition)
		}
		if err := r.markBMCSettingsReadinessGatesSatisfied(ctx, settings, settings.Status.State); err != nil {
			return false, err
		}
	}
	if req, err := r.requestMaintenanceOnServers(ctx, settings, bmcObj, bmcClient); err != nil || req {
		return false, err
	}
	if !maintenanceActive {
		granted, err := r.checkIfMaintenanceGranted(ctx, settings, bmcObj, bmcClient)
		if err != nil {
			return false, fmt.Errorf("failed to check if maintenance is granted: %w", err)
		}
		if !granted {
			log.V(1).Info("Waiting for ServerMaintenance before resetting BMC for retry", "BMC", bmcObj.Name)
			return false, nil
		}
	}
	log.V(1).Info("Resetting BMC for retry")
	return r.handleBMCReset(ctx, settings, bmcObj, constants.ConditionRetryResetIssued)
}

// getBMCSettingsDifference computes the set of settings keys that need to be applied.
// Pass verifyOnly=true from Phase 3 so that when ETag data is unavailable the
// Strict policy is downgraded to Conservative, preventing write-only keys whose
// fingerprint is unchanged from re-appearing in the diff and blocking the Applied transition.
func (r *BMCSettingsReconciler) getBMCSettingsDifference(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC, verifyOnly bool) (diff schemas.SettingsAttributes, effectiveSettings map[string]string, err error) {
	resolvedVars, err := utils.ResolveVariables(ctx, r.Client, settings, settings.Spec.Variables)
	if err != nil {
		return diff, nil, fmt.Errorf("failed to resolve BMCSettings variables: %w", err)
	}
	effectiveSettingsMap, err := utils.ApplyVariables(utils.MergeSettingsFlow(settings.Spec.SettingsFlow), resolvedVars)
	if err != nil {
		return diff, nil, fmt.Errorf("failed to apply BMCSettings variables: %w", err)
	}
	if err := validateMultiStepSettings(effectiveSettingsMap); err != nil {
		return diff, nil, err
	}
	diff, err = r.getBMCSettingsDifferenceForDesiredSettings(ctx, settings, bmcObj, bmcClient, effectiveSettingsMap, verifyOnly)
	return diff, effectiveSettingsMap, err
}

// getBMCSettingsDifferenceForDesiredSettings computes the BMC diff for an explicit desired settings map.
func (r *BMCSettingsReconciler) getBMCSettingsDifferenceForDesiredSettings(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
	bmcObj *metalv1alpha1.BMC,
	bmcClient etagDriftClient,
	effectiveSettingsMap map[string]string,
	verifyOnly bool,
) (schemas.SettingsAttributes, error) {
	log := ctrl.LoggerFrom(ctx)
	var diff schemas.SettingsAttributes

	policy := settings.Spec.WriteOnlyDriftPolicy
	if policy == "" {
		policy = baseboardv1alpha1.WriteOnlyDriftPolicyConservative
	}

	// Attempt ETag-aware diff when stored ETags are present.
	if len(settings.Status.AppliedETags) > 0 {
		diff, currentETags, backfillHashes, err := r.etagAwareDiff(ctx, bmcClient, bmcObj.Spec.BMCUUID, effectiveSettingsMap, settings.Status.AppliedETags, policy, verifyOnly)
		if err != nil {
			return nil, err
		}
		r.persistETagRefreshes(ctx, settings, diff, currentETags, backfillHashes)
		log.V(1).Info("ETag-aware diff computed", "diffKeys", utils.SettingKeys(diff))
		return diff, nil
	}
	// Fallback: full value-map GET (no stored ETags yet).
	currentSettings, err := bmcClient.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
		UUID:       bmcObj.Spec.BMCUUID,
		Attributes: effectiveSettingsMap,
	})
	if err != nil {
		return diff, fmt.Errorf("failed to get BMC settings: %w", err)
	}

	log.V(1).Info("Current BMC settings fetched", "SettingKeys", utils.SettingKeys(currentSettings))

	var errs []error
	diff, errs = buildFallbackDiff(effectiveSettingsMap, currentSettings, settings.Status.AppliedETags, r.HMACKey, policy, verifyOnly)
	if len(errs) > 0 {
		return diff, fmt.Errorf("failed to find diff for some BMC settings: %v", errs)
	}

	return diff, nil
}

// buildFallbackDiff computes the settings diff from a full GET response when no stored ETags exist.
// Extracted from getBMCSettingsDifference so it can be unit-tested without a full bmc.BMC mock.
func buildFallbackDiff(
	desired map[string]string,
	current schemas.SettingsAttributes,
	storedETags map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry,
	hmacKey []byte,
	policy baseboardv1alpha1.WriteOnlyDriftPolicy,
	verifyOnly bool,
) (diff schemas.SettingsAttributes, errs []error) {
	diff = schemas.SettingsAttributes{}
	for key, value := range desired {
		res, ok := current[key]
		// Null value: write-only semantics — BMC never returns the current value.
		// Applied on first reconcile (no stored fingerprint); skipped when the stored
		// fingerprint matches the desired value; always applied under Strict.
		if ok && res == nil {
			stored, hasStored := storedETags[key]
			effPolicy := policy
			if verifyOnly {
				effPolicy = baseboardv1alpha1.WriteOnlyDriftPolicyConservative
			}
			if effPolicy == baseboardv1alpha1.WriteOnlyDriftPolicyStrict || !hasStored || hmacValueHash(hmacKey, value) != stored.ValueHash {
				diff[key] = value
			}
			continue
		}
		if ok {
			switch data := res.(type) {
			case int:
				intvalue, err := strconv.Atoi(value)
				if err != nil {
					errs = append(errs, fmt.Errorf("failed to check type for name %v; value %v; error: %w", key, value, err))
					continue
				}
				if data != intvalue {
					diff[key] = intvalue
				}
			case string:
				if data != value {
					diff[key] = value
				}
			case float64:
				floatvalue, err := strconv.ParseFloat(value, 64)
				if err != nil {
					errs = append(errs, fmt.Errorf("failed to check type for name %v; value %v; error: %w", key, value, err))
					continue
				}
				if data != floatvalue {
					diff[key] = floatvalue
				}
			case bool:
				boolvalue, err := strconv.ParseBool(value)
				if err != nil {
					errs = append(errs, fmt.Errorf("failed to check type for name %v; value %v; error: %w", key, value, err))
					continue
				}
				if data != boolvalue {
					diff[key] = boolvalue
				}
			}
		} else {
			stored, hasStored := storedETags[key]
			effPolicy := policy
			if verifyOnly {
				effPolicy = baseboardv1alpha1.WriteOnlyDriftPolicyConservative
			}
			if effPolicy == baseboardv1alpha1.WriteOnlyDriftPolicyStrict || !hasStored || hmacValueHash(hmacKey, value) != stored.ValueHash {
				diff[key] = value
			}
		}
	}
	return diff, errs
}

func (r *BMCSettingsReconciler) checkIfMaintenanceGranted(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC) (bool, error) {
	log := logf.FromContext(ctx)
	if settings.Spec.ServerMaintenanceRefs == nil {
		return false, nil
	}

	servers, err := r.getServers(ctx, bmcObj, bmcClient)
	if err != nil {
		return false, fmt.Errorf("failed to get referred servers to determine maintenance state: %w", err)
	}

	if len(settings.Spec.ServerMaintenanceRefs) != len(servers) {
		log.V(1).Info("Not all servers have Maintenance", "ServerMaintenanceRefs", settings.Spec.ServerMaintenanceRefs, "Servers", servers)
		return false, nil
	}

	serverNames := make(map[string]struct{}, len(servers))
	for _, s := range servers {
		serverNames[s.Name] = struct{}{}
	}

	// The ServerMaintenance controller is solely responsible for requesting and confirming
	// that each Server is actually Parked before moving to InMaintenance, and for keeping
	// both in sync afterwards, so we only need to trust its reported state here.
	notInMaintenanceState := make([]string, 0, len(settings.Spec.ServerMaintenanceRefs))
	for _, item := range settings.Spec.ServerMaintenanceRefs {
		if item.ServerMaintenanceRef == nil {
			log.V(1).Info("Nil ServerMaintenanceRef entry in ServerMaintenanceRefs")
			return false, nil
		}
		serverMaintenance, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, item.ServerMaintenanceRef)
		if err != nil {
			return false, fmt.Errorf("failed to get ServerMaintenance %s/%s: %w", item.ServerMaintenanceRef.Namespace, item.ServerMaintenanceRef.Name, err)
		}
		if serverMaintenance.Spec.ServerRef == nil || serverMaintenance.Spec.ServerRef.Name == "" {
			log.V(1).Info("ServerMaintenance has no ServerRef", "ServerMaintenance", serverMaintenance.Name)
			return false, nil
		}
		if _, ok := serverNames[serverMaintenance.Spec.ServerRef.Name]; !ok {
			log.V(1).Info("ServerMaintenance references a server not managed by this BMC", "ServerMaintenance", serverMaintenance.Name, "Server", serverMaintenance.Spec.ServerRef.Name)
			return false, nil
		}
		// A terminating ServerMaintenance may still report InMaintenance but is about to release the Server.
		if !serverMaintenance.DeletionTimestamp.IsZero() {
			log.V(1).Info("ServerMaintenance is being deleted", "ServerMaintenance", serverMaintenance.Name)
			return false, nil
		}
		if serverMaintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance {
			log.V(1).Info("ServerMaintenance did not reach InMaintenance state", "ServerMaintenance", serverMaintenance.Name, "State", serverMaintenance.Status.State)
			notInMaintenanceState = append(notInMaintenanceState, serverMaintenance.Name)
		}
	}

	if len(notInMaintenanceState) > 0 {
		log.V(1).Info("Some servers not yet in maintenance",
			"Required maintenances on servers", settings.Spec.ServerMaintenanceRefs,
			"Servers not in maintenance", notInMaintenanceState)
		return false, nil
	}

	return true, nil
}

func (r *BMCSettingsReconciler) requestMaintenanceOnServers(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC) (bool, error) {
	log := ctrl.LoggerFrom(ctx)

	servers, err := r.getServers(ctx, bmcObj, bmcClient)
	if err != nil {
		return false, fmt.Errorf("failed to get referred servers to request maintenance: %w", err)
	}

	// If ServerMaintenance refs are already given, no further action required
	if settings.Spec.ServerMaintenanceRefs != nil && len(settings.Spec.ServerMaintenanceRefs) == len(servers) {
		if _, errs := r.getReferredServerMaintenances(ctx, settings.Spec.ServerMaintenanceRefs); len(errs) > 0 {
			missingMaintenancesNames := map[string]struct{}{}
			for _, e := range errs {
				if apierrors.IsNotFound(e) {
					missingMaintenancesNames[e.(*utils.MultiErrorTracker).Identifier] = struct{}{}
				}
			}

			if len(missingMaintenancesNames) > 0 {
				ServerMaintenanceRefs := make([]api.ServerMaintenanceRefItem, 0, len(settings.Spec.ServerMaintenanceRefs))
				for _, maintenance := range settings.Spec.ServerMaintenanceRefs {
					if _, ok := missingMaintenancesNames[maintenance.ServerMaintenanceRef.Name]; ok {
						log.V(1).Info("Referenced ServerMaintenance is missing", "ServerMaintenance", maintenance.ServerMaintenanceRef.Name)
						continue
					}
					ServerMaintenanceRefs = append(
						ServerMaintenanceRefs,
						api.ServerMaintenanceRefItem{
							ServerMaintenanceRef: &metalv1alpha1.ObjectReference{
								Namespace: maintenance.ServerMaintenanceRef.Namespace,
								Name:      maintenance.ServerMaintenanceRef.Name,
							}})
				}

				if len(ServerMaintenanceRefs) == 0 {
					log.V(1).Info("Referenced ServerMaintenances no longer exists, clearing ref to allow re-creation")
					if err := r.patchMaintenanceRequestRefOnBMCSettings(ctx, settings, nil); err != nil {
						return false, fmt.Errorf("failed to clear stale ServerMaintenance ref: %w", err)
					}
					return true, nil // requeue to re-create
				} else {
					log.V(1).Info("Some referenced ServerMaintenances are still present", "Missing ServerMaintenances", missingMaintenancesNames)
					if err := r.patchMaintenanceRequestRefOnBMCSettings(ctx, settings, ServerMaintenanceRefs); err != nil {
						return false, fmt.Errorf("failed to clear stale ServerMaintenances ref: %w", err)
					}
					return true, nil // requeue to update with remaining refs
				}
			} else {
				return false, fmt.Errorf("failed to verify ServerMaintenance existence: %w", errors.Join(errs...))
			}
		}
		condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionServerMaintenanceCreated)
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
			conditionutils.UpdateMessage(fmt.Sprintf("Created/present %v at %v", settings.Spec.ServerMaintenanceRefs, time.Now())),
		); err != nil {
			return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}
		if err := r.updateBMCSettingsStatus(ctx, settings, settings.Status.State, condition); err != nil {
			return false, fmt.Errorf("failed to patch BMCSettings conditions: %w", err)
		}
		return true, nil
	}

	// Create ServerMaintenance objects for servers that don't have one yet
	serverWithMaintenances := make(map[string]*maintenancev1alpha1.ServerMaintenance, len(servers))
	if settings.Spec.ServerMaintenanceRefs != nil {
		serverMaintenances, err := r.getReferredServerMaintenances(ctx, settings.Spec.ServerMaintenanceRefs)
		if err != nil {
			return false, errors.Join(err...)
		}
		for _, serverMaintenance := range serverMaintenances {
			serverWithMaintenances[serverMaintenance.Spec.ServerRef.Name] = serverMaintenance
		}
	}

	// Also fetch references owned by this resource in case we reconcile before refs are patched
	serverMaintenancesList := &maintenancev1alpha1.ServerMaintenanceList{}
	if err := clientutils.ListAndFilterControlledBy(ctx, r.Client, settings, serverMaintenancesList); err != nil {
		return false, err
	}
	for _, serverMaintenance := range serverMaintenancesList.Items {
		serverWithMaintenances[serverMaintenance.Spec.ServerRef.Name] = &serverMaintenance
	}

	var errs []error
	ServerMaintenanceRefs := make([]api.ServerMaintenanceRefItem, 0, len(servers))
	for _, server := range servers {
		if maintenance, ok := serverWithMaintenances[server.Name]; ok {
			log.V(1).Info("ServerMaintenance already exists for server, skipping creating new one", "Server", server.Name, "ServerMaintenance", maintenance.Name)
			ServerMaintenanceRefs = append(
				ServerMaintenanceRefs,
				api.ServerMaintenanceRefItem{
					ServerMaintenanceRef: &metalv1alpha1.ObjectReference{
						Namespace: maintenance.Namespace,
						Name:      maintenance.Name,
					}})
			continue
		}
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: r.ManagerNamespace,
				// Deterministic name prevents duplicate creation on cache-stale re-reconciles.
				Name: utils.VersionSetChildName(settings.Name, server.Name),
			},
		}
		opResult, err := controllerutil.CreateOrPatch(ctx, r.Client, serverMaintenance, func() error {
			serverMaintenance.Spec.Policy = settings.Spec.ServerMaintenancePolicy
			serverMaintenance.Spec.ServerRef = &corev1.LocalObjectReference{Name: server.Name}
			if serverMaintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance && serverMaintenance.Status.State != "" {
				serverMaintenance.Status.State = ""
			}
			return controllerutil.SetControllerReference(settings, serverMaintenance, r.Client.Scheme())
		})
		if err != nil {
			log.Error(err, "Failed to create or patch ServerMaintenance", "Server", server.Name)
			errs = append(errs, err)
			continue
		}
		log.V(1).Info("Created serverMaintenance", "ServerMaintenance", serverMaintenance.Name, "ServerMaintenance label", serverMaintenance.Labels, "Operation", opResult)

		ServerMaintenanceRefs = append(
			ServerMaintenanceRefs,
			api.ServerMaintenanceRefItem{
				ServerMaintenanceRef: &metalv1alpha1.ObjectReference{
					Namespace: serverMaintenance.Namespace,
					Name:      serverMaintenance.Name,
				}})
	}

	if len(errs) > 0 {
		return false, errors.Join(errs...)
	}

	if err := r.patchMaintenanceRequestRefOnBMCSettings(ctx, settings, ServerMaintenanceRefs); err != nil {
		return false, fmt.Errorf("failed to patch serverMaintenance ref in settings status: %w", err)
	}

	log.V(1).Info("Patched serverMaintenanceMap on settings")

	return true, nil
}

func (r *BMCSettingsReconciler) getBMC(ctx context.Context, settings *baseboardv1alpha1.BMCSettings) (*metalv1alpha1.BMC, error) {
	if settings.Spec.BMCRef == nil {
		return nil, fmt.Errorf("bmc ref not provided")
	}

	key := client.ObjectKey{Name: settings.Spec.BMCRef.Name}
	bmcObj := &metalv1alpha1.BMC{}
	if err := r.Get(ctx, key, bmcObj); err != nil {
		return nil, err
	}

	return bmcObj, nil
}

func (r *BMCSettingsReconciler) getServers(ctx context.Context, bmcObj *metalv1alpha1.BMC, bmcClient bmc.BMC) ([]*metalv1alpha1.Server, error) {
	bmcServers, err := bmcClient.GetSystems(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get servers from BMC %s: %w", bmcObj.Name, err)
	}
	serversRefList := make([]*corev1.LocalObjectReference, len(bmcServers))
	for i := range bmcServers {
		serversRefList[i] = &corev1.LocalObjectReference{Name: bmcutils.GetServerNameFromBMCandIndex(i, bmcObj)}
	}
	servers, err := r.getReferredServers(ctx, serversRefList)
	if err != nil {
		return servers, fmt.Errorf("errors occurred during fetching servers from BMC: %w", err)
	}
	return servers, nil
}

func (r *BMCSettingsReconciler) getReferredServers(ctx context.Context, serverRefList []*corev1.LocalObjectReference) ([]*metalv1alpha1.Server, error) {
	log := ctrl.LoggerFrom(ctx)
	var errs []error
	servers := make([]*metalv1alpha1.Server, 0, len(serverRefList))
	for _, serverRef := range serverRefList {
		key := client.ObjectKey{Name: serverRef.Name}
		server := &metalv1alpha1.Server{}
		if err := r.Get(ctx, key, server); err != nil {
			log.Error(err, "Failed to get referred server", "reference", serverRef.Name)
			errs = append(errs, err)
			continue
		}
		servers = append(servers, server)
	}

	return servers, errors.Join(errs...)
}

func (r *BMCSettingsReconciler) getReferredServerMaintenances(ctx context.Context, ServerMaintenanceRefs []api.ServerMaintenanceRefItem) ([]*maintenancev1alpha1.ServerMaintenance, []error) {
	log := ctrl.LoggerFrom(ctx)
	serverMaintenances := make([]*maintenancev1alpha1.ServerMaintenance, 0, len(ServerMaintenanceRefs))
	var errs []error
	for _, serverMaintenanceRef := range ServerMaintenanceRefs {
		key := client.ObjectKey{Name: serverMaintenanceRef.ServerMaintenanceRef.Name, Namespace: r.ManagerNamespace}
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{}
		if err := r.Get(ctx, key, serverMaintenance); err != nil {
			log.Error(err, "Failed to get referred ServerMaintenance", "ServerMaintenance", serverMaintenanceRef.ServerMaintenanceRef.Name)
			errs = append(errs, &utils.MultiErrorTracker{
				Err:        err,
				Identifier: serverMaintenanceRef.ServerMaintenanceRef.Name,
			})
			continue
		}
		serverMaintenances = append(serverMaintenances, serverMaintenance)
	}

	if len(errs) > 0 {
		return serverMaintenances, errs
	}

	return serverMaintenances, nil
}

func (r *BMCSettingsReconciler) patchMaintenanceRequestRefOnBMCSettings(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, ServerMaintenanceRefs []api.ServerMaintenanceRefItem) error {
	settingsBase := settings.DeepCopy()

	settings.Spec.ServerMaintenanceRefs = ServerMaintenanceRefs

	if err := r.Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
		return fmt.Errorf("failed to patch BMCSettings maintenance ref: %w", err)
	}

	return nil
}

func (r *BMCSettingsReconciler) updateBMCSettingsStatus(ctx context.Context, settings *baseboardv1alpha1.BMCSettings, state baseboardv1alpha1.BMCSettingsState, condition *metav1.Condition) error {
	log := ctrl.LoggerFrom(ctx)

	if settings.Status.State == state && condition == nil {
		return nil
	}

	BMCSettingsBase := settings.DeepCopy()
	settings.Status.State = state

	if condition != nil {
		updateOpts := []conditionutils.UpdateOption{
			conditionutils.UpdateStatus(condition.Status),
			conditionutils.UpdateReason(condition.Reason),
			conditionutils.UpdateMessage(condition.Message),
		}
		if condition.ObservedGeneration > 0 {
			updateOpts = append(updateOpts, conditionutils.UpdateObservedGeneration(condition.ObservedGeneration))
		}
		if err := r.Conditions.UpdateSlice(
			&settings.Status.Conditions,
			condition.Type,
			updateOpts...,
		); err != nil {
			return fmt.Errorf("failed to patch BMCSettings condition: %w", err)
		}
	} else if state == "" {
		settings.Status.Conditions = []metav1.Condition{}
	}

	if err := r.Status().Patch(ctx, settings, client.MergeFrom(BMCSettingsBase)); err != nil {
		return fmt.Errorf("failed to patch settings status: %w", err)
	}

	log.V(1).Info("Updated settings state", "State", state)

	return nil
}

func (r *BMCSettingsReconciler) enqueueBMCSettingsByBMCRefs(ctx context.Context, obj client.Object) []ctrl.Request {

	log := ctrl.LoggerFrom(ctx)
	bmcObj := obj.(*metalv1alpha1.BMC)
	settingsList := &baseboardv1alpha1.BMCSettingsList{}
	if err := r.List(ctx, settingsList); err != nil {
		log.Error(err, "Failed to list BMCSettingsList")
		return nil
	}

	var requests []ctrl.Request
	for _, settings := range settingsList.Items {
		if settings.Spec.BMCRef != nil && settings.Spec.BMCRef.Name == bmcObj.Name {
			// Applied is excluded since there's nothing left to do.
			if settings.Status.State == baseboardv1alpha1.BMCSettingsStateApplied {
				continue
			}
			if settings.Status.State == baseboardv1alpha1.BMCSettingsStateFailed {
				retryReset, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryResetIssued)
				if err != nil {
					log.Error(err, "Failed to get retry reset BMC condition")
					continue
				}
				// enqueue only if a retry-before-retry BMC reset is pending for this BMC
				if retryReset.Status == metav1.ConditionTrue || retryReset.Reason != constants.ReasonResetIssued {
					continue
				}
			}
			requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: settings.Namespace, Name: settings.Name}})
		}
	}
	return requests
}

// enqueueBMCSettingsByServerRefs enqueues BMCSettings whose BMCRef matches the BMC of the
// changed Server, so that readiness-gate re-evaluation is triggered promptly when the Server's
// conditions change, instead of waiting for the next periodic resync.
func (r *BMCSettingsReconciler) enqueueBMCSettingsByServerRefs(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	server := obj.(*metalv1alpha1.Server)
	if server.Spec.BMCRef == nil {
		return nil
	}

	settingsList := &baseboardv1alpha1.BMCSettingsList{}
	if err := r.List(ctx, settingsList); err != nil {
		log.Error(err, "Failed to list BMCSettingsList")
		return nil
	}

	var requests []ctrl.Request
	for _, settings := range settingsList.Items {
		if settings.Spec.BMCRef != nil && settings.Spec.BMCRef.Name == server.Spec.BMCRef.Name {
			if settings.Status.State == baseboardv1alpha1.BMCSettingsStateFailed {
				continue
			}
			// Applied and Pending (or not-yet-started) objects only depend on Server conditions
			// through their ReadinessGates; without any gates configured
			if len(settings.Spec.ReadinessGates) == 0 &&
				(settings.Status.State == "" ||
					settings.Status.State == baseboardv1alpha1.BMCSettingsStatePending ||
					settings.Status.State == baseboardv1alpha1.BMCSettingsStateApplied) {
				continue
			}
			requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: settings.Namespace, Name: settings.Name}})
		}
	}
	return requests
}

func (r *BMCSettingsReconciler) enqueueBMCSettingsByBMCVersion(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	BMCVersion := obj.(*baseboardv1alpha1.BMCVersion)
	if BMCVersion.Status.State != baseboardv1alpha1.BMCVersionStateCompleted {
		return nil
	}

	BMCSettingsList := &baseboardv1alpha1.BMCSettingsList{}
	if err := r.List(ctx, BMCSettingsList); err != nil {
		log.Error(err, "Failed to list BMCSettings")
		return nil
	}

	var requests []ctrl.Request
	for _, settings := range BMCSettingsList.Items {
		if settings.Spec.BMCRef != nil && settings.Spec.BMCRef.Name == BMCVersion.Spec.BMCRef.Name {
			if settings.Status.State == baseboardv1alpha1.BMCSettingsStateApplied || settings.Status.State == baseboardv1alpha1.BMCSettingsStateFailed {
				continue
			}
			requests = append(requests, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: settings.Namespace, Name: settings.Name}})
		}
	}
	return requests
}

// enqueueBMCSettingsBySecret enqueues every BMCSettings that references the changed
// Secret via spec.variables[*].valueFrom.secretKeyRef.
// Selector name fields containing $(VAR) placeholders are expanded using any
// preceding fieldRef variables (resolved inline, no API calls) so that chained
// references such as secretKeyRef.name: "$(BmcName)" are matched correctly.
func (r *BMCSettingsReconciler) enqueueBMCSettingsBySecret(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	secretName := obj.GetName()
	secretNamespace := obj.GetNamespace()

	list := &baseboardv1alpha1.BMCSettingsList{}
	if err := r.List(ctx, list); err != nil {
		log.Error(err, "Failed to list BMCSettings for Secret watch")
		return nil
	}

	var requests []ctrl.Request
	for _, settings := range list.Items {
		// Pre-resolve fieldRef variables in declaration order — these are
		// free (no network) and cover the common chaining pattern.
		partialResolved := make(map[string]string)
		for _, v := range settings.Spec.Variables {
			if v.ValueFrom == nil || v.ValueFrom.FieldRef == nil {
				continue
			}
			val, err := utils.ResolveFieldRef(&settings, utils.SubstituteVars(v.ValueFrom.FieldRef.FieldPath, partialResolved))
			if err != nil {
				continue
			}
			partialResolved[v.Key] = val
		}

		for _, v := range settings.Spec.Variables {
			if v.ValueFrom == nil || v.ValueFrom.SecretKeyRef == nil {
				continue
			}
			ref := v.ValueFrom.SecretKeyRef
			if utils.SubstituteVars(ref.Name, partialResolved) == secretName && utils.SubstituteVars(ref.Namespace, partialResolved) == secretNamespace {
				requests = append(requests, ctrl.Request{
					NamespacedName: types.NamespacedName{Namespace: settings.Namespace, Name: settings.Name},
				})
				break
			}
		}
	}
	return requests
}

// enqueueBMCSettingsByConfigMap enqueues every BMCSettings that references the changed
// ConfigMap via spec.variables[*].valueFrom.configMapKeyRef.
// Selector name fields containing $(VAR) placeholders are expanded using any
// preceding fieldRef variables (resolved inline, no API calls) so that chained
// references such as configMapKeyRef.name: "$(BmcName)" are matched correctly.
func (r *BMCSettingsReconciler) enqueueBMCSettingsByConfigMap(ctx context.Context, obj client.Object) []ctrl.Request {
	log := ctrl.LoggerFrom(ctx)
	cmName := obj.GetName()
	cmNamespace := obj.GetNamespace()

	list := &baseboardv1alpha1.BMCSettingsList{}
	if err := r.List(ctx, list); err != nil {
		log.Error(err, "Failed to list BMCSettings for ConfigMap watch")
		return nil
	}

	var requests []ctrl.Request
	for _, settings := range list.Items {
		// Pre-resolve fieldRef variables in declaration order — these are
		// free (no network) and cover the common chaining pattern.
		partialResolved := make(map[string]string)
		for _, v := range settings.Spec.Variables {
			if v.ValueFrom == nil || v.ValueFrom.FieldRef == nil {
				continue
			}
			val, err := utils.ResolveFieldRef(&settings, utils.SubstituteVars(v.ValueFrom.FieldRef.FieldPath, partialResolved))
			if err != nil {
				continue
			}
			partialResolved[v.Key] = val
		}

		for _, v := range settings.Spec.Variables {
			if v.ValueFrom == nil || v.ValueFrom.ConfigMapKeyRef == nil {
				continue
			}
			ref := v.ValueFrom.ConfigMapKeyRef
			if utils.SubstituteVars(ref.Name, partialResolved) == cmName && utils.SubstituteVars(ref.Namespace, partialResolved) == cmNamespace {
				requests = append(requests, ctrl.Request{
					NamespacedName: types.NamespacedName{Namespace: settings.Namespace, Name: settings.Name},
				})
				break
			}
		}
	}
	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *BMCSettingsReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&baseboardv1alpha1.BMCSettings{}).
		Owns(&maintenancev1alpha1.ServerMaintenance{}).
		Watches(&metalv1alpha1.BMC{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCSettingsByBMCRefs)).
		Watches(&metalv1alpha1.Server{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCSettingsByServerRefs)).
		Watches(&baseboardv1alpha1.BMCVersion{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCSettingsByBMCVersion)).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCSettingsBySecret)).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBMCSettingsByConfigMap)).
		Complete(r)
}

// hmacValueHash returns a keyed HMAC-SHA256 fingerprint of a resolved setting value.
// Using an HMAC prevents offline dictionary attacks against hashes stored in
// cluster-readable BMCSettings status by principals without access to the key Secret.
func hmacValueHash(key []byte, value string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

// etagDriftClient is the narrow slice of bmc.BMC that ETag-aware drift detection needs.
type etagDriftClient interface {
	FetchETags(ctx context.Context, uris []string) (map[string]string, error)
	GetBMCAttributeValues(ctx context.Context, req bmc.GetBMCAttributeValuesRequest) (schemas.SettingsAttributes, error)
}

// etagDriftResult holds the outcome of a single key's ETag-based drift check.
type etagDriftResult struct {
	// needsApply is true when the key must be included in the next apply.
	needsApply bool
	// needsValueGet is true when a value-map GET is required to resolve the drift.
	needsValueGet bool
}

// classifyKey decides what action to take for a single settings key without issuing any BMC requests.
func classifyKey(
	_ string,
	desiredValue string,
	stored baseboardv1alpha1.BMCSettingsApplyResultEntry,
	currentETag string,
	hasStoredEntry bool,
	isWriteOnly bool,
	policy baseboardv1alpha1.WriteOnlyDriftPolicy,
	hmacKey []byte,
) etagDriftResult {
	if !hasStoredEntry || stored.ETag == "" {
		return etagDriftResult{needsValueGet: true}
	}

	desiredHash := hmacValueHash(hmacKey, desiredValue)

	if currentETag == "" {
		return etagDriftResult{needsValueGet: true}
	}

	etagChanged := currentETag != stored.ETag

	if !etagChanged {
		if stored.ValueHash == "" {
			// No fingerprint stored (pre-HMAC upgrade path): verify via GET for readable
			// keys; for write-only keys the GET will be absent/null and the fingerprint
			// fallback in applyDiffForKey will apply once to record the hash.
			return etagDriftResult{needsValueGet: true}
		}
		if desiredHash != stored.ValueHash {
			return etagDriftResult{needsApply: true}
		}
		return etagDriftResult{}
	}

	// ETag changed — something touched this resource since our last apply.
	if isWriteOnly {
		// Conservative: skip re-apply if the desired value hasn't changed.
		// Strict: always re-apply when ETag changed (cannot verify current value).
		// When ValueHash is empty (pre-HMAC upgrade), desiredHash != "" so Conservative
		// also re-applies once, recording the fingerprint on the next persistApplyCycleConditions.
		if policy == baseboardv1alpha1.WriteOnlyDriftPolicyStrict || desiredHash != stored.ValueHash {
			return etagDriftResult{needsApply: true}
		}
		return etagDriftResult{}
	}

	return etagDriftResult{needsValueGet: true}
}

// etagAwareDiff computes the settings diff using ETag-based optimisations where possible.
// Falls back to GetBMCAttributeValues when ETags are unavailable or insufficient.
func (r *BMCSettingsReconciler) etagAwareDiff(
	ctx context.Context,
	bmcClient etagDriftClient,
	bmcUUID string,
	effectiveSettings map[string]string,
	storedETags map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry,
	policy baseboardv1alpha1.WriteOnlyDriftPolicy,
	verifyOnly bool,
) (diff schemas.SettingsAttributes, currentETags map[string]string, backfillHashes map[string]string, err error) {
	log := ctrl.LoggerFrom(ctx)

	if len(effectiveSettings) == 0 {
		return schemas.SettingsAttributes{}, nil, nil, nil
	}

	// Step 1: Collect URIs with stored ETags.
	uriSet := map[string]struct{}{}
	for key, entry := range storedETags {
		if _, wantedKey := effectiveSettings[key]; wantedKey && entry.URI != "" && entry.ETag != "" {
			uriSet[entry.URI] = struct{}{}
		}
	}

	// Step 2: Fetch current ETags.
	if len(uriSet) > 0 {
		uris := make([]string, 0, len(uriSet))
		for u := range uriSet {
			uris = append(uris, u)
		}
		currentETags, err = bmcClient.FetchETags(ctx, uris)
		if err != nil {
			log.V(1).Info("ETag fetch failed, falling back to full value-map GET", "error", err)
			currentETags = nil
		}
	}

	// Step 3: Classify each key.
	needsGetKeys, immediateApply, _ := r.classifySettingsKeys(ctx, r.HMACKey, effectiveSettings, storedETags, currentETags, policy)

	diff = schemas.SettingsAttributes{}

	// Step 4: Issue GET for keys that need it.
	if len(needsGetKeys) > 0 {
		var current schemas.SettingsAttributes
		current, err = bmcClient.GetBMCAttributeValues(ctx, bmc.GetBMCAttributeValuesRequest{
			UUID:       bmcUUID,
			Attributes: needsGetKeys,
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("failed to get BMC attribute values: %w", err)
		}

		// Step 5: Classify each key as write-only or readable and build diff.
		for key, desiredValue := range needsGetKeys {
			r.applyDiffForKey(ctx, r.HMACKey, key, desiredValue, current, storedETags, currentETags, policy, verifyOnly, diff)
		}
	}

	// Step 6: Add immediate-apply keys.
	for key, desiredValue := range immediateApply {
		diff[key] = desiredValue
	}

	// Step 7: Collect ValueHash backfills for readable keys that had no drift but
	// lacked a stored fingerprint, and refresh resource fingerprints after a GET
	// confirms that the desired body is already present.
	// Without this, every reconcile would issue a GET for these keys instead of
	// using the ETag fast-path.
	// Only backfill after ETag fetching succeeds; resource keys additionally require
	// the readable GET to confirm that their desired body is present.
	if currentETags != nil {
		for key, desiredValue := range needsGetKeys {
			if _, inDiff := diff[key]; inDiff {
				continue
			}
			stored, hasStored := storedETags[key]
			if hasStored && (isReadbackResourceKey(key, stored, hasStored) || stored.ETag != "" && stored.ValueHash == "") {
				// For MULTISTEP keys, verify that the stored URI matches the current definition's verify.uri.
				// If the URI changed, skip backfill so the key is re-applied against the new target.
				if bmcmultistep.IsKey(key) {
					currentURI := bmcmultistep.VerifyURI(desiredValue)
					if currentURI != "" && stored.URI != "" && currentURI != stored.URI {
						log.V(1).Info("MULTISTEP key URI changed, skipping backfill",
							"key", key, "storedURI", stored.URI, "currentURI", currentURI)
						continue
					}
				}
				if backfillHashes == nil {
					backfillHashes = make(map[string]string)
				}
				// Hash is over the desired string, which GET confirmed equals the current BMC
				// value (no drift). Write-only keys with ValueHash=="" always land in diff
				// (see applyDiffForKey fallback), so the inDiff guard above keeps them out.
				backfillHashes[key] = hmacValueHash(r.HMACKey, desiredValue)
			}
		}
	}

	return diff, currentETags, backfillHashes, nil
}

// persistETagRefreshes updates stored ETags for keys whose resource ETag changed but had no drift,
// and backfills ValueHash for readable keys that matched during GET but had no stored fingerprint.
func (r *BMCSettingsReconciler) persistETagRefreshes(
	ctx context.Context,
	settings *baseboardv1alpha1.BMCSettings,
	diff schemas.SettingsAttributes,
	currentETags map[string]string,
	backfillHashes map[string]string,
) {
	log := ctrl.LoggerFrom(ctx)
	diffKeySet := make(map[string]struct{}, len(diff))
	for k := range diff {
		diffKeySet[k] = struct{}{}
	}
	refreshed := refreshedETags(settings.Status.AppliedETags, currentETags, diffKeySet)
	if len(refreshed) == 0 && len(backfillHashes) == 0 {
		return
	}
	base := settings.DeepCopy()
	patched := base.DeepCopy()
	if patched.Status.AppliedETags == nil {
		patched.Status.AppliedETags = make(map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry)
	}
	maps.Copy(patched.Status.AppliedETags, refreshed)
	for key, hash := range backfillHashes {
		// Step 7 guarantees the key is in storedETags (stored.ETag != ""),
		// so it is always present in patched (DeepCopy of settings).
		entry := patched.Status.AppliedETags[key]
		entry.ValueHash = hash
		patched.Status.AppliedETags[key] = entry
	}
	if patchErr := r.Status().Patch(ctx, patched, client.MergeFrom(base)); patchErr != nil {
		log.V(1).Info("Failed to persist ETag refresh (non-fatal)", "error", patchErr)
		return
	}
	if settings.Status.AppliedETags == nil {
		settings.Status.AppliedETags = make(map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry)
	}
	maps.Copy(settings.Status.AppliedETags, refreshed)
	for key, hash := range backfillHashes {
		entry := settings.Status.AppliedETags[key]
		entry.ValueHash = hash
		settings.Status.AppliedETags[key] = entry
	}
}

// classifySettingsKeys partitions effectiveSettings keys into needsGet, immediateApply, and postSkip maps.
func (r *BMCSettingsReconciler) classifySettingsKeys(
	ctx context.Context,
	hmacKey []byte,
	effectiveSettings map[string]string,
	storedETags map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry,
	currentETags map[string]string,
	policy baseboardv1alpha1.WriteOnlyDriftPolicy,
) (needsGetKeys, immediateApply map[string]string, postIdempotentSkip map[string]struct{}) {
	log := ctrl.LoggerFrom(ctx)
	needsGetKeys = map[string]string{}
	immediateApply = map[string]string{}
	postIdempotentSkip = map[string]struct{}{}

	for key, desiredValue := range effectiveSettings {
		stored, hasStored := storedETags[key]
		var currentETag string
		if hasStored && stored.URI != "" && currentETags != nil {
			currentETag = currentETags[stored.URI]
		}

		if isReadbackResourceKey(key, stored, hasStored) {
			currentHash := hmacValueHash(hmacKey, desiredValue)
			// For MULTISTEP keys, check if the verify.uri changed - if so, skip the fast path.
			uriChanged := false
			if bmcmultistep.IsKey(key) && hasStored && stored.URI != "" {
				currentURI := bmcmultistep.VerifyURI(desiredValue)
				if currentURI != "" && currentURI != stored.URI {
					log.V(1).Info("MULTISTEP key URI changed, forcing re-verification",
						"key", key, "storedURI", stored.URI, "currentURI", currentURI)
					uriChanged = true
				}
			}
			if !uriChanged && hasStored && stored.ValueHash != "" && currentHash == stored.ValueHash &&
				stored.ETag != "" && currentETags != nil && currentETag == stored.ETag {
				log.V(1).Info("Resource key skipped: ETag and desired value are unchanged",
					"key", key, "uri", stored.URI)
				continue
			}
			needsGetKeys[key] = desiredValue
			continue
		}

		// POST keys: skip if value unchanged since last apply.
		keyIsPost := isPostKey(key, stored, hasStored)
		if keyIsPost && hasStored {
			currentHash := hmacValueHash(hmacKey, desiredValue)
			log.V(1).Info("POST key idempotency check",
				"key", key, "storedHash", stored.ValueHash, "currentHash", currentHash)
			if stored.ValueHash != "" && currentHash == stored.ValueHash {
				log.V(1).Info("POST key skipped: desired value unchanged since last apply",
					"key", key, "uri", stored.URI)
				postIdempotentSkip[key] = struct{}{}
				continue
			}
			log.V(1).Info("POST key queued for re-apply: desired value changed", "key", key)
			immediateApply[key] = desiredValue
			continue
		}

		// isWriteOnly=false: write-only status is unknown at this stage; it is
		// discovered in applyDiffForKey after the GET for keys that need it.
		result := classifyKey(key, desiredValue, stored, currentETag, hasStored, false, policy, hmacKey)

		switch {
		case result.needsValueGet:
			needsGetKeys[key] = desiredValue
		case result.needsApply:
			immediateApply[key] = desiredValue
		default:
			log.V(2).Info("ETag fast-path: key skipped (ETag and value fingerprint unchanged)",
				"key", key, "uri", stored.URI)
		}
	}

	// If no ETags available, all keys need GET (except already-handled POST keys).
	if currentETags == nil && len(storedETags) > 0 {
		for key, val := range effectiveSettings {
			if _, isPostSkip := postIdempotentSkip[key]; isPostSkip {
				continue
			}
			if _, alreadyGet := needsGetKeys[key]; !alreadyGet {
				if _, alreadyApply := immediateApply[key]; !alreadyApply {
					needsGetKeys[key] = val
				}
			}
		}
	}
	return needsGetKeys, immediateApply, postIdempotentSkip
}

// applyDiffForKey classifies a single GET-result key and adds it to diff if needed.
func (r *BMCSettingsReconciler) applyDiffForKey(
	ctx context.Context,
	hmacKey []byte,
	key, desiredValue string,
	current schemas.SettingsAttributes,
	storedETags map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry,
	currentETags map[string]string,
	policy baseboardv1alpha1.WriteOnlyDriftPolicy,
	verifyOnly bool,
	diff schemas.SettingsAttributes,
) {
	log := ctrl.LoggerFrom(ctx)
	res, readable := current[key]
	if !readable {
		// Absent key: BMC does not expose it (write-only).
		absStored, absHasStored := storedETags[key]
		var absETag string
		if absHasStored && absStored.URI != "" && currentETags != nil {
			absETag = currentETags[absStored.URI]
		}
		absPolicy := policy
		if verifyOnly {
			absPolicy = baseboardv1alpha1.WriteOnlyDriftPolicyConservative
		}
		absResult := classifyKey(key, desiredValue, absStored, absETag, absHasStored, true, absPolicy, hmacKey)
		if absResult.needsApply {
			diff[key] = desiredValue
		} else if absResult.needsValueGet {
			// No ETag signal available — apply only if desired value changed since last apply.
			if !absHasStored || hmacValueHash(hmacKey, desiredValue) != absStored.ValueHash {
				diff[key] = desiredValue
			}
		}
		return
	}
	if res == nil {
		// Null value: write-only PATCH-prefix key (e.g. Dell password fields reported as null).
		// Delegate to classifyKey with isWriteOnly=true so the Strict/Conservative policy is
		// honoured consistently with the absent-key branch above.
		nullStored, nullHasStored := storedETags[key]
		var nullETag string
		if nullHasStored && nullStored.URI != "" && currentETags != nil {
			nullETag = currentETags[nullStored.URI]
		}
		nullPolicy := policy
		if verifyOnly {
			nullPolicy = baseboardv1alpha1.WriteOnlyDriftPolicyConservative
		}
		nullResult := classifyKey(key, desiredValue, nullStored, nullETag, nullHasStored, true, nullPolicy, hmacKey)
		if nullResult.needsApply {
			log.V(1).Info("Write-only null key included in diff", "key", key)
			diff[key] = desiredValue
		} else if nullResult.needsValueGet {
			// No ETag signal — apply only if desired value changed since last apply.
			if !nullHasStored || hmacValueHash(hmacKey, desiredValue) != nullStored.ValueHash {
				log.V(1).Info("Write-only null key included in diff (no ETag, value changed)", "key", key)
				diff[key] = desiredValue
			} else {
				log.V(1).Info("Write-only null key skipped (no ETag signal, value fingerprint unchanged)", "key", key)
			}
		} else {
			log.V(1).Info("Write-only null key skipped", "key", key)
		}
		return
	}
	// Readable key.
	stored, hasStored := storedETags[key]
	driftVal, hasDrift := computeReadableDiff(key, desiredValue, res)
	if hasDrift {
		diff[key] = driftVal
	} else if hasStored && stored.ETag != "" && currentETags != nil {
		currentETag := currentETags[stored.URI]
		if currentETag != stored.ETag && currentETag != "" {
			log.V(1).Info("ETag changed but managed values unaffected; will update stored ETag",
				"key", key, "uri", stored.URI,
				"oldETag", stored.ETag, "newETag", currentETag)
		}
	}
}

// computeReadableDiff compares a desired string value against the current BMC value and returns
// the coerced desired value plus whether a diff exists.
func computeReadableDiff(_ string, desiredValue string, current any) (any, bool) {
	switch data := current.(type) {
	case int:
		intVal, err := strconv.Atoi(desiredValue)
		if err != nil {
			// Invalid desired value — surface it so CheckBMCAttributes can reject it.
			return desiredValue, true
		}
		if data != intVal {
			return intVal, true
		}
	case string:
		if data != desiredValue {
			return desiredValue, true
		}
	case float64:
		floatVal, err := strconv.ParseFloat(desiredValue, 64)
		if err != nil {
			// Invalid desired value — surface it so CheckBMCAttributes can reject it.
			return desiredValue, true
		}
		if data != floatVal {
			return floatVal, true
		}
	case bool:
		boolVal, err := strconv.ParseBool(desiredValue)
		if err != nil {
			// Invalid desired value — surface it so CheckBMCAttributes can reject it.
			return desiredValue, true
		}
		if data != boolVal {
			return boolVal, true
		}
	default:
		if fmt.Sprintf("%v", data) != desiredValue {
			return desiredValue, true
		}
	}
	return nil, false
}

// refreshedETags returns updated ETag entries for keys whose resource ETag changed but had no drift.
func refreshedETags(
	storedETags map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry,
	currentETags map[string]string,
	diffKeys map[string]struct{},
) map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry {
	if len(currentETags) == 0 {
		return nil
	}
	var updated map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry
	for key, entry := range storedETags {
		if _, hasDrift := diffKeys[key]; hasDrift {
			continue
		}
		newETag, ok := currentETags[entry.URI]
		if !ok || newETag == entry.ETag || newETag == "" {
			continue
		}
		if updated == nil {
			updated = make(map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry)
		}
		updated[key] = baseboardv1alpha1.BMCSettingsApplyResultEntry{
			URI:         entry.URI,
			ETag:        newETag,
			ValueHash:   entry.ValueHash,
			ApplyMethod: entry.ApplyMethod,
		}
	}
	return updated
}

// applyMethodFor maps a settings key and its apply result to the operator's ApplyMethod string.
func applyMethodFor(key string, result bmc.ApplyResult) string {
	if bmcmultistep.IsKey(key) {
		return baseboardv1alpha1.ApplyMethodMultiStep
	}
	if result.IsPost {
		return baseboardv1alpha1.ApplyMethodPost
	}
	return baseboardv1alpha1.ApplyMethodPatch
}

// isReadbackResourceKey reports whether a settings key manages a readable resource.
func isReadbackResourceKey(key string, stored baseboardv1alpha1.BMCSettingsApplyResultEntry, hasStored bool) bool {
	return (hasStored && stored.ApplyMethod == baseboardv1alpha1.ApplyMethodMultiStep) ||
		strings.HasPrefix(key, baseboardv1alpha1.ApplyMethodMultiStep+" ")
}

// validateMultiStepSettings validates MULTISTEP definitions after variable resolution,
// so definitions sourced from ConfigMaps or Secrets are checked before any BMC request.
func validateMultiStepSettings(settings map[string]string) error {
	var errs []error
	for key, value := range settings {
		method, name, found := strings.Cut(key, " ")
		if !found || method != baseboardv1alpha1.ApplyMethodMultiStep {
			continue
		}
		if _, err := bmcmultistep.Parse(name, []byte(value)); err != nil {
			errs = append(errs, fmt.Errorf("invalid %s setting %q: %w", baseboardv1alpha1.ApplyMethodMultiStep, key, err))
		}
	}
	return errors.Join(errs...)
}

// isPostKey reports whether a settings key is a POST-based (create) key.
// It is POST when the stored entry records ApplyMethod POST, or when the key
// name carries the "POST <uri>" prefix — the latter also covers entries written
// by older controller versions that predate ApplyMethod.
func isPostKey(key string, stored baseboardv1alpha1.BMCSettingsApplyResultEntry, hasStored bool) bool {
	return (hasStored && stored.ApplyMethod == baseboardv1alpha1.ApplyMethodPost) ||
		strings.HasPrefix(key, http.MethodPost+" ")
}
