// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package system

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	utils "github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	"github.com/ironcore-dev/metal-maintenance-operator/pkg/bmcutils"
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

	"github.com/ironcore-dev/controller-utils/clientutils"
	"github.com/ironcore-dev/controller-utils/conditionutils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	systemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/system/v1alpha1"
	constants "github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
)

const (
	biosSettingsFinalizer = "system.metal.ironcore.dev/biossettings"

	ConditionPendingSettingsCheck        = "PendingSettingsCheck"
	ConditionSettingsDuplicateKeys       = "SettingsDuplicateKeys"
	ConditionSettingsUpdateStartTime     = "SettingsUpdateStartTime"
	ConditionSettingsTimedOut            = "SettingsTimedOut"
	ConditionSettingsServerPowerOn       = "ServerPowerOn"
	ConditionSettingsServerPowerOnIssued = "ServerPowerOnIssued"
	ConditionSettingsUpdateIssued        = "SettingsUpdateIssued"
	ConditionSettingsUnknownPending      = "UnknownPendingSettingState"
	ConditionSettingsRebootPostUpdate    = "RebootPostUpdate"
	ConditionSettingsRebootIssued        = "RebootIssued"
	ConditionSettingsRebootObservedOff   = "RebootObservedOff"
	ConditionSettingsRebootTimedOut      = "RebootTimedOut"
	ConditionSettingsRebootPowerOn       = "RebootPowerOn"
	ConditionSettingsVerify              = "VerifySettingsPostUpdate"
	ConditionSettingsValidationFailed    = "SettingsValidationFailed"
	ConditionReadinessGatesSatisfied     = "ReadinessGatesSatisfied"

	ReasonPendingSettingsFound                       = "PendingSettingsFound"
	ReasonSettingsDuplicateKeysFound                 = "SettingsDuplicateKeysFound"
	ReasonSettingsUpdateStarted                      = "SettingsUpdateStarted"
	ReasonSettingsTimedOut                           = "SettingsTimedOutDuringUpdate"
	ReasonSettingsServerPoweredOn                    = "ServerPoweredOn"
	ReasonSettingsServerPowerOnIssued                = "ServerPowerOnIssued"
	ReasonSettingsUpdateIssued                       = "SettingsUpdateIssued"
	ReasonSettingsUnexpectedPending                  = "UnexpectedPendingSettings"
	ReasonSettingsSkipReboot                         = "SkipServerReboot"
	ReasonSettingsRebootNeeded                       = "RebootPostSettingUpdate"
	ReasonSettingsRebootIssued                       = "RebootRequestIssuedToBMC"
	ReasonSettingsRebootObservedOff                  = "RebootObservedServerLeftPowerOnState"
	ReasonSettingsRebootTimedOut                     = "RebootTimedOutWaitingForPowerState"
	ReasonSettingsRebootPowerOn                      = "PowerOnCompletedDuringReboot"
	ReasonSettingsVerificationCompleted              = "VerificationCompleted"
	ReasonSettingsVerificationNotDone                = "VerificationNotCompleted"
	ReasonSettingsValidationFailed                   = "SettingsValidationFailed"
	ReasonReadinessGatesNotSatisfied                 = "ReadinessGatesNotSatisfied"
	ReasonReadinessGatesSatisfied                    = "ReadinessGatesSatisfied"
	ReasonBIOSSettingsCompletionConditionApplied     = "BIOSSettingsApplied"
	ReasonBIOSSettingsCompletionConditionInitialized = "BIOSSettingsNotYetApplied"
	ReasonBIOSSettingsCompletionConditionInProgress  = "BIOSSettingsApplyInProgress"
)

// BIOSSettingsReconciler reconciles a BIOSSettings object
type BIOSSettingsReconciler struct {
	client.Client
	ManagerNamespace            string
	DefaultProtocol             metalv1alpha1.ProtocolScheme
	SkipCertValidation          bool
	Scheme                      *runtime.Scheme
	BMCOptions                  bmc.Options
	ResyncInterval              time.Duration
	TimeoutExpiry               time.Duration
	RebootTimeoutExpiry         time.Duration
	Conditions                  *conditionutils.Accessor
	DefaultFailedAutoRetryCount int32
	// MinBMCResetInterval is the minimum time that must have passed since a BMC's last
	// completed reset. Set to 0 to always reset.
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

// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biossettings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biossettings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=system.metal.ironcore.dev,resources=biossettings/finalizers,verbs=update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=servers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=bmcs,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=maintenance.metal.ironcore.dev,resources=servermaintenances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="batch",resources=jobs,verbs=get;list;watch;create;update;patch;delete

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *BIOSSettingsReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	biosSettings := &systemv1alpha1.BIOSSettings{}
	if err := r.Get(ctx, req.NamespacedName, biosSettings); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return r.reconcileExists(ctx, biosSettings)
}

func (r *BIOSSettingsReconciler) reconcileExists(ctx context.Context, settings *systemv1alpha1.BIOSSettings) (ctrl.Result, error) {
	ok, err := r.shouldDelete(ctx, settings)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ok {
		return r.delete(ctx, settings)
	}
	return r.reconcile(ctx, settings)
}

func (r *BIOSSettingsReconciler) shouldDelete(ctx context.Context, settings *systemv1alpha1.BIOSSettings) (bool, error) {
	isProgressing := func() (bool, error) {
		if settings.Status.State != systemv1alpha1.BIOSSettingsStateInProgress {
			return false, nil
		}
		if settings.Spec.ServerRef != nil {
			if _, err := utils.GetServerByName(ctx, r.Client, settings.Spec.ServerRef.Name); apierrors.IsNotFound(err) {
				return false, nil
			}
		}
		if settings.Spec.ServerMaintenanceRef == nil {
			return false, nil
		}
		return utils.IsAnyServerMaintenanceActive(ctx, r.Client, []metalv1alpha1.ObjectReference{*settings.Spec.ServerMaintenanceRef})
	}
	return utils.ShouldProceedWithDeletion(ctx, settings, biosSettingsFinalizer, isProgressing)
}

func (r *BIOSSettingsReconciler) delete(ctx context.Context, settings *systemv1alpha1.BIOSSettings) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	log.V(1).Info("Deleting BIOSSettings")
	if err := r.cleanupReferences(ctx, settings); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to cleanup references: %w", err)
	}
	log.V(1).Info("Ensured references were removed")

	log.V(1).Info("Ensuring that the finalizer is removed")
	if modified, err := clientutils.PatchEnsureNoFinalizer(ctx, r.Client, settings, biosSettingsFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}
	log.V(1).Info("Ensured that the finalizer is removed")

	log.V(1).Info("BIOSSettings is deleted")
	return ctrl.Result{}, nil
}

func (r *BIOSSettingsReconciler) removeServerMaintenance(ctx context.Context, settings *systemv1alpha1.BIOSSettings) error {
	log := ctrl.LoggerFrom(ctx)
	if settings.Spec.ServerMaintenanceRef == nil {
		return nil
	}
	maintenance, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, settings.Spec.ServerMaintenanceRef)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get ServerMaintenance for BIOSSettings: %w", err)
	}

	var condition *metav1.Condition
	if err == nil && maintenance.DeletionTimestamp.IsZero() {
		if metav1.IsControlledBy(maintenance, settings) {
			log.V(1).Info("Deleting ServerMaintenance", "ServerMaintenance", client.ObjectKeyFromObject(maintenance), "State", maintenance.Status.State)
			condition, err = utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionServerMaintenanceDeleted)
			if err != nil {
				return fmt.Errorf("failed to get the delete condition for ServerMaintenance: %w", err)
			}
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonMaintenanceDeleted),
				conditionutils.UpdateMessage(fmt.Sprintf("Deleting %s", maintenance.Name)),
			); err != nil {
				return fmt.Errorf("failed to update deleting ServerMaintenance condition: %w", err)
			}
			if err := r.Delete(ctx, maintenance); err != nil {
				return err
			}
		} else {
			log.V(1).Info("ServerMaintenance is owned by someone else", "ServerMaintenance", client.ObjectKeyFromObject(maintenance), "State", maintenance.Status.State)
		}
	}

	if apierrors.IsNotFound(err) || err == nil {
		log.V(1).Info("Cleaning up ServerMaintenance ref in BIOSSettings as the object is gone")
		if err := r.patchMaintenanceRef(ctx, settings, nil); err != nil {
			return fmt.Errorf("failed to remove the ServerMaintenance reference in BIOSSettings status: %w", err)
		}
		// Update condition to reflect deletion
		if err := r.updateStatus(ctx, settings, settings.Status.State, condition); err != nil {
			return fmt.Errorf("failed to patch BIOSSettings conditions: %w", err)
		}
	}
	return nil
}

func (r *BIOSSettingsReconciler) cleanupReferences(ctx context.Context, settings *systemv1alpha1.BIOSSettings) error {
	if settings.Spec.CompletionConditionType == "" || settings.Spec.ServerRef == nil {
		return nil
	}
	server, err := utils.GetServerByName(ctx, r.Client, settings.Spec.ServerRef.Name)
	if err != nil {
		return client.IgnoreNotFound(err)
	}
	return utils.RemoveServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType)
}

func (r *BIOSSettingsReconciler) reconcile(ctx context.Context, settings *systemv1alpha1.BIOSSettings) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldIgnoreReconciliation(settings) {
		log.V(1).Info("Skipping BIOSSettings reconciliation")
		return ctrl.Result{}, nil
	}

	if settings.Spec.ServerRef == nil {
		log.V(1).Info("BIOSSettings does not have a ServerRef")
		return ctrl.Result{}, nil
	}

	server, err := utils.GetServerByName(ctx, r.Client, settings.Spec.ServerRef.Name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			log.V(1).Info("Server not found", "ServerName", settings.Spec.ServerRef.Name)
			if err := r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStatePending, nil); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if modified, err := clientutils.PatchEnsureFinalizer(ctx, r.Client, settings, biosSettingsFinalizer); err != nil || modified {
		return ctrl.Result{}, err
	}

	bmcClient, err := bmcutils.GetBMCClientForServer(ctx, r.Client, server, r.DefaultProtocol, r.SkipCertValidation, r.BMCOptions)
	if err != nil {
		if errors.As(err, &bmcutils.BMCUnAvailableError{}) {
			log.V(1).Info("BMC is not available", "BMC", server.Spec.BMCRef.Name, "Server", server.Name, "Message", err.Error())
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get BMC client for server: %w", err)
	}
	defer bmcClient.Logout()

	return r.ensureBIOSSettingsStateTransition(ctx, bmcClient, settings, server)
}

func (r *BIOSSettingsReconciler) ensureBIOSSettingsStateTransition(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (ctrl.Result, error) {
	switch settings.Status.State {
	case "", systemv1alpha1.BIOSSettingsStatePending:
		return r.handleSettingPendingState(ctx, bmcClient, settings, server)
	case systemv1alpha1.BIOSSettingsStateInProgress:
		return r.handleSettingInProgressState(ctx, bmcClient, settings, server)
	case systemv1alpha1.BIOSSettingsStateApplied:
		return r.handleAppliedState(ctx, bmcClient, settings, server)
	case systemv1alpha1.BIOSSettingsStateFailed:
		return r.handleFailedState(ctx, bmcClient, settings, server)
	default:
		return ctrl.Result{}, fmt.Errorf("invalid BIOSSettings state: %s", settings.Status.State)
	}
}

// ensureCompletionConditionInitialized makes sure Spec.CompletionConditionType, if set, is
// present on server with an explicit status (False)
func (r *BIOSSettingsReconciler) ensureCompletionConditionInitialized(ctx context.Context, server *metalv1alpha1.Server, settings *systemv1alpha1.BIOSSettings) error {
	if settings.Spec.CompletionConditionType == "" {
		return nil
	}
	if apimeta.FindStatusCondition(server.Status.Conditions, settings.Spec.CompletionConditionType) != nil {
		return nil
	}
	return utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionFalse, ReasonBIOSSettingsCompletionConditionInitialized, fmt.Sprintf("BIOSSettings %s has not yet applied", settings.Name))
}

// ensureCompletionConditionInProgress patches Spec.CompletionConditionType, if set, to
// Status=Unknown with ReasonBIOSSettingsCompletionConditionInProgress, once maintenance has been
// granted and the real apply work is about to start. so any chained object gating on this condition
// (e.g. requiredStatus: False) sees its gate go unsatisfied now and freezes
// itself before a conflicting write can happen, instead of discovering the
// conflict later via a live hardware read.
func (r *BIOSSettingsReconciler) ensureCompletionConditionInProgress(ctx context.Context, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) error {
	if settings.Spec.CompletionConditionType == "" {
		return nil
	}
	existing := apimeta.FindStatusCondition(server.Status.Conditions, settings.Spec.CompletionConditionType)
	if existing != nil && existing.Reason == ReasonBIOSSettingsCompletionConditionInProgress {
		return nil
	}
	return utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionUnknown, ReasonBIOSSettingsCompletionConditionInProgress, fmt.Sprintf("BIOSSettings %s apply in progress", settings.Name))
}

// markBIOSSettingsReadinessGatesSatisfied patches ConditionReadinessGatesSatisfied to True if it
// isn't already, so a previously-recorded failure does not remain stale once gates pass. It is a
// no-op when no ReadinessGates are configured and no condition has been recorded yet, so ungated
// resources never gain this condition out of nowhere; but if one was already set (e.g. from a
// transient error on an otherwise-ungated resource), it gets cleared to True instead of staying
// stuck at False forever.
func (r *BIOSSettingsReconciler) markBIOSSettingsReadinessGatesSatisfied(ctx context.Context, settings *systemv1alpha1.BIOSSettings, state systemv1alpha1.BIOSSettingsState) error {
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
	return r.updateStatus(ctx, settings, state, condition)
}

// patchBIOSSettingsReadinessGatesNotSatisfied patches ConditionReadinessGatesSatisfied to False
// with the given reasons.
func (r *BIOSSettingsReconciler) patchBIOSSettingsReadinessGatesNotSatisfied(ctx context.Context, settings *systemv1alpha1.BIOSSettings, state systemv1alpha1.BIOSSettingsState, reasons []string) error {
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
	return r.updateStatus(ctx, settings, state, condition)
}

func findDuplicateSettingsFlowKeys(flow []api.SettingsFlowItem) (duplicateName, duplicateSettingsNames []string) {
	allNames := map[string]struct{}{}
	allSettingsNames := map[string]struct{}{}
	duplicateName = make([]string, 0, len(flow))
	for _, flowItem := range flow {
		if _, ok := allNames[flowItem.Name]; ok {
			duplicateName = append(duplicateName, flowItem.Name)
		}
		allNames[flowItem.Name] = struct{}{}
		for key := range flowItem.Settings {
			if _, ok := allSettingsNames[key]; ok {
				duplicateSettingsNames = append(duplicateSettingsNames, key)
			}
			allSettingsNames[key] = struct{}{}
		}
	}
	return duplicateName, duplicateSettingsNames
}

func (r *BIOSSettingsReconciler) markMaintenanceApproved(ctx context.Context, settings *systemv1alpha1.BIOSSettings, condition *metav1.Condition) error {
	if err := r.Conditions.Update(
		condition,
		conditionutils.UpdateStatus(corev1.ConditionFalse),
		conditionutils.UpdateReason(constants.ReasonMaintenanceApproved),
		conditionutils.UpdateMessage("Server is now in Maintenance mode"),
	); err != nil {
		return fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
	}
	if err := r.updateStatus(ctx, settings, settings.Status.State, condition); err != nil {
		return fmt.Errorf("failed to patch BIOSSettings ServerMaintenance waiting conditions: %w", err)
	}
	return nil
}

func (r *BIOSSettingsReconciler) handleSettingPendingState(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if err := r.ensureCompletionConditionInitialized(ctx, server, settings); err != nil {
		return ctrl.Result{}, err
	}
	if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, settings.Spec.ReadinessGates); !satisfied {
		log.V(1).Info("Readiness gates not satisfied", "Reasons", reasons)
		// Never hold a ServerMaintenance while blocked on gates: the sibling this object
		// waits for may need exclusive access to the same Server to settle (deadlock). A
		// retry (Failed -> Pending) carries the maintenance over, so release it here.
		if err := r.removeServerMaintenance(ctx, settings); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.patchBIOSSettingsReadinessGatesNotSatisfied(ctx, settings, systemv1alpha1.BIOSSettingsStatePending, reasons); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Gates are satisfied, update the conditions
	if err := r.markBIOSSettingsReadinessGatesSatisfied(ctx, settings, settings.Status.State); err != nil {
		return ctrl.Result{}, err
	}

	if len(settings.Spec.SettingsFlow) == 0 {
		log.V(1).Info("Skipping BIOSSettings because no settings flow found")
		return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateApplied, nil)
	}
	// remove the retry annotation if it's present as we are retrying now
	if utils.ShouldRetryReconciliation(settings) {
		settingsBase := settings.DeepCopy()
		annotations := settings.GetAnnotations()
		delete(annotations, constants.OperationAnnotation)
		settings.SetAnnotations(annotations)
		if err := r.Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings for removing retrying annotation: %w", err)
		}
		return ctrl.Result{}, nil
	}

	pendingSettings, err := r.getPendingBIOSSettings(ctx, bmcClient, server)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get pending BIOS settings: %w", err)
	}

	if len(pendingSettings) > 0 {
		log.V(1).Info("Pending BIOS setting tasks found", "TaskCount", len(pendingSettings))

		pendingSettingStateCheckCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionPendingSettingsCheck)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get Condition for pending BIOSSettings state: %w", err)
		}

		if err := r.Conditions.Update(
			pendingSettingStateCheckCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonPendingSettingsFound),
			conditionutils.UpdateMessage(fmt.Sprintf("Found pending BIOS settings (%d)", len(pendingSettings))),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update pending BIOSSettings update condition: %w", err)
		}

		return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, pendingSettingStateCheckCondition)
	}

	// Verify that no duplicate name and duplicate settings are found
	duplicateName, duplicateSettingsNames := findDuplicateSettingsFlowKeys(settings.Spec.SettingsFlow)

	if len(duplicateName) > 0 || len(duplicateSettingsNames) > 0 {
		log.V(1).Info("Found duplicate keys", "DuplicatesCount", len(duplicateName), "DuplicatesSettingsCound", len(duplicateSettingsNames))
		duplicateCheckCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionSettingsDuplicateKeys)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get Condition for duplicate-key BIOSSettings state: %w", err)
		}
		if err := r.Conditions.Update(
			duplicateCheckCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsDuplicateKeysFound),
			conditionutils.UpdateMessage(fmt.Sprintf("Found duplicate keys (%d) and settings (%d)", len(duplicateName), len(duplicateSettingsNames))),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update pending BIOSSettings update condition: %w", err)
		}
		return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, duplicateCheckCondition)
	}

	// Check if all settings have been applied
	biosVersion, settingsDiff, err := r.getBIOSVersionAndSettingsDiff(ctx, bmcClient, settings, server)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get BIOSSettings: %w", err)
	}
	// if setting is not different, complete the BIOS tasks, does not matter if the bios version do not match
	// if conditions are present, skip this shortcut to be able to capture all conditions states (ex: verifySetting, reboot etc)
	if len(settingsDiff) == 0 && len(settings.Status.Conditions) == 0 {
		// move status to completed
		verifySettingUpdate, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, ConditionSettingsVerify)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get Condition for verified BIOSSettings condition: %w", err)
		}
		// move  biosSettings state to completed
		if err := r.Conditions.Update(
			verifySettingUpdate,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsVerificationCompleted),
			conditionutils.UpdateMessage("Required BIOS settings has been verified on the server"),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update verify biossetting condition: %w", err)
		}
		return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateApplied, verifySettingUpdate)
	}

	var state = systemv1alpha1.BIOSSettingsStateInProgress
	var condition *metav1.Condition
	if settings.Spec.Version != "" && biosVersion != settings.Spec.Version {
		versionCheckCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionVersionUpdatePending)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get Condition for pending BIOSVersion update state: %w", err)
		}
		if versionCheckCondition.Status == metav1.ConditionTrue {
			log.V(1).Info("Pending BIOS version upgrade", "currentBiosVersion", biosVersion, "requiredVersion", settings.Spec.Version)
			return ctrl.Result{}, nil
		}
		if err := r.Conditions.Update(
			versionCheckCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonVersionUpgradePending),
			conditionutils.UpdateMessage(fmt.Sprintf("Waiting to update biosVersion: %s, current biosVersion: %s", settings.Spec.Version, biosVersion)),
		); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to update Pending BIOSVersion update condition: %w", err)
		}
		state = systemv1alpha1.BIOSSettingsStatePending
		condition = versionCheckCondition
	}
	return ctrl.Result{}, r.updateStatus(ctx, settings, state, condition)
}

func (r *BIOSSettingsReconciler) handleSettingInProgressState(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if req, err := r.requestMaintenanceForServer(ctx, settings, server); err != nil || req {
		return ctrl.Result{}, err
	}

	condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionServerMaintenanceWaiting)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ok := r.isServerInMaintenance(ctx, settings, server); !ok {
		log.V(1).Info("Server is not yet in Maintenance status, skipping")
		if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, settings.Spec.ReadinessGates); !satisfied {
			log.V(1).Info("Readiness gates no longer satisfied while waiting for maintenance approval, reverting to Pending", "Reasons", reasons)
			if err := r.removeServerMaintenance(ctx, settings); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, r.patchBIOSSettingsReadinessGatesNotSatisfied(ctx, settings, systemv1alpha1.BIOSSettingsStatePending, reasons)
		}
		if condition.Status != metav1.ConditionTrue {
			if err := r.Conditions.Update(
				condition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonMaintenanceWaiting),
				conditionutils.UpdateMessage(fmt.Sprintf("Waiting for approval of %v", settings.Spec.ServerMaintenanceRef.Name)),
			); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
			}
			if err := r.updateStatus(ctx, settings, settings.Status.State, condition); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings ServerMaintenance waiting conditions: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}
	// once in maintenance, clear the waiting condition if present
	if condition.Reason != constants.ReasonMaintenanceApproved {
		return ctrl.Result{}, r.markMaintenanceApproved(ctx, settings, condition)
	}
	if err := r.ensureCompletionConditionInProgress(ctx, settings, server); err != nil {
		return ctrl.Result{}, err
	}

	if ok, err := r.handleBMCReset(ctx, bmcClient, settings, server, constants.ConditionResetIssued); !ok || err != nil {
		return ctrl.Result{}, err
	}

	settingsFlow := append([]api.SettingsFlowItem{}, settings.Spec.SettingsFlow...)

	slices.SortFunc(settingsFlow, func(a, b api.SettingsFlowItem) int {
		return int(a.Priority) - int(b.Priority)
	})

	// loop through all the sequence in priority order and verify/Apply the settings
	for _, settingsFlowItem := range settingsFlow {
		// check each setting in the order of priority apply and verify it
		currentSettingsFlowStatus := r.getFlowItemFromSettingsStatus(settings, &settingsFlowItem)

		// if the setting state is not found, create it
		if currentSettingsFlowStatus == nil {
			currentSettingsFlowStatus = &systemv1alpha1.BIOSSettingsFlowStatus{
				Priority: settingsFlowItem.Priority,
				Name:     settingsFlowItem.Name,
			}
			return ctrl.Result{}, r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateInProgress, currentSettingsFlowStatus, nil)
		}

		// if the state is InProgress, go ahead and apply/Verify the settings
		if currentSettingsFlowStatus.State != systemv1alpha1.BIOSSettingsFlowStateInProgress {
			// else, check if the settings is still as expected, and proceed.
			settingsDiff, err := r.getSettingsDiff(ctx, bmcClient, settingsFlowItem.Settings, server)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed get current BIOS settings difference: %w", err)
			}
			if len(settingsDiff) > 0 {
				log.V(1).Info("Found BIOSSettings difference on Server", "Server", server.Name, "SettingsDifference", settingsDiff)
			}

			// Handle if no setting update is needed
			if len(settingsDiff) == 0 {
				// if the state reflects it move on
				if currentSettingsFlowStatus.State == systemv1alpha1.BIOSSettingsFlowStateApplied {
					continue
				}
				// mark completed, and move on
				verifySettingUpdate, err := utils.GetCondition(r.Conditions, currentSettingsFlowStatus.Conditions, ConditionSettingsVerify)
				if err != nil {
					return ctrl.Result{}, fmt.Errorf("failed to get Condition for verified BIOSSettings condition: %w", err)
				}
				// move  biosSettings state to completed
				if err := r.Conditions.Update(
					verifySettingUpdate,
					conditionutils.UpdateStatus(corev1.ConditionTrue),
					conditionutils.UpdateReason(ReasonSettingsVerificationCompleted),
					conditionutils.UpdateMessage("Required BIOS settings has been RE verified on the server. Hence, moving out of Pending state"),
				); err != nil {
					return ctrl.Result{}, fmt.Errorf("failed to update verified BIOSSettings condition: %w", err)
				}
				return ctrl.Result{}, r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateApplied, currentSettingsFlowStatus, verifySettingUpdate)
			}

			// If the BIOS settings are different and the status was previously applied,
			// make sure to reapply settings, reset any other InProgress state for higher Priority Settings.
			if currentSettingsFlowStatus.State == systemv1alpha1.BIOSSettingsFlowStateApplied {
				// update the state to reflect the current settings we are about to apply
				// may be added condition to indicate the reapply
				return ctrl.Result{}, r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateInProgress, currentSettingsFlowStatus, nil)
			}
		}

		if ok, err := r.applySettingUpdate(ctx, bmcClient, settings, &settingsFlowItem, currentSettingsFlowStatus, server); ok && err == nil {
			requeue, err := r.verifySettingsUpdateComplete(ctx, bmcClient, settings, &settingsFlowItem, currentSettingsFlowStatus, server)
			if requeue && err == nil {
				return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
			}

			return ctrl.Result{}, err
		} else if err == nil {
			// Still waiting on a live BMC condition (e.g. power-on or reboot confirmation).
			// Server.Status is frozen while parked, so we cannot rely on a Server watch
			// event to re-trigger reconciliation here - poll periodically instead.
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, nil
		} else {
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateApplied, nil)
}

func (r *BIOSSettingsReconciler) handleBMCReset(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server, conditionType string) (bool, error) {
	resetBMC, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, conditionType)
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
			return r.updateStatus(ctx, settings, settings.Status.State, resetBMC)
		},
	})
}

func (r *BIOSSettingsReconciler) applySettingUpdate(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, flowItem *api.SettingsFlowItem, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if modified, err := r.setTimeoutForAppliedSettings(ctx, settings, flowStatus); modified || err != nil {
		return false, err
	}
	turnOnServer, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsServerPowerOn)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for Initial powerOn of server: %w", err)
	}

	if turnOnServer.Status != metav1.ConditionTrue {
		inPowerOnState, err := utils.IsServerInPowerState(ctx, bmcClient, server, metalv1alpha1.ServerOnPowerState)
		if err != nil {
			return false, fmt.Errorf("failed to check server power state: %w", err)
		}
		if inPowerOnState {
			if err := r.Conditions.Update(
				turnOnServer,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonSettingsServerPoweredOn),
				conditionutils.UpdateMessage("Server is powered On to start the biosUpdate process"),
			); err != nil {
				return false, fmt.Errorf("failed to update power on server condition: %w", err)
			}
			return false, r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, turnOnServer)
		}
		// we need to request maintenance to get the server to power-On to apply the BIOS settings
		log.V(1).Info("Server powered off, request maintenance to turn the server On")
		if requeue, err := r.requestMaintenanceForServer(ctx, settings, server); err != nil || requeue {
			return false, err
		}

		return r.ensureServerPowerOnIssued(ctx, bmcClient, settings, flowStatus, server)
	}

	// check if we have already determined if we need reboot of not.
	// if the condition is present, we have checked the skip reboot condition.
	condFound, err := r.Conditions.FindSlice(flowStatus.Conditions, ConditionSettingsRebootPostUpdate, &metav1.Condition{})
	if err != nil {
		return false, fmt.Errorf("failed to find Condition %v. error: %w", ConditionSettingsRebootPostUpdate, err)
	}

	if !condFound {
		log.V(1).Info("Verify if the current Settings needs reboot of server")
		settingsDiff, err := r.getSettingsDiff(ctx, bmcClient, flowItem.Settings, server)
		if err != nil {
			return false, fmt.Errorf("failed to get BIOS settings difference: %w", err)
		}
		if len(settingsDiff) > 0 {
			log.V(1).Info("Found BIOSSettings difference on Server", "Server", server.Name, "SettingsDifference", settingsDiff)
		}

		resetReq, err := bmcClient.CheckBiosAttributes(settingsDiff)
		if err != nil {
			log.Error(err, "Could not validate settings and determine if reboot needed")
			if _, ok := errors.AsType[*bmc.InvalidBIOSSettingsError](err); ok {
				inValidSettings, errCond := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsValidationFailed)
				if errCond != nil {
					return false, errors.Join(fmt.Errorf("failed to get Condition for skip reboot post setting update: %w", errCond), err)
				}
				if errCond := r.Conditions.Update(
					inValidSettings,
					conditionutils.UpdateStatus(corev1.ConditionTrue),
					conditionutils.UpdateReason(ReasonSettingsValidationFailed),
					conditionutils.UpdateMessage(fmt.Sprintf("Settings provided is invalid. error: %v", err)),
				); errCond != nil {
					return false, fmt.Errorf("failed to update Invalid Settings condition: %w", errors.Join(err, errCond))
				}
				err = r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateFailed, flowStatus, inValidSettings)
				return false, errors.Join(err, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, nil))
			}
			return false, err
		}

		skipReboot, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootPostUpdate)
		if err != nil {
			return false, fmt.Errorf("failed to get Condition for skip reboot post setting update: %w", err)
		}

		// if we dont need reboot. skip reboot steps.
		if !resetReq {
			log.V(1).Info("BIOSSettings update does not need reboot")
			if err := r.Conditions.Update(
				skipReboot,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonSettingsSkipReboot),
				conditionutils.UpdateMessage("Settings provided does not need server reboot"),
			); err != nil {
				return false, fmt.Errorf("failed to update skip reboot condition: %w", err)
			}
		} else {
			if err := r.Conditions.Update(
				skipReboot,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonSettingsRebootNeeded),
				conditionutils.UpdateMessage("Settings provided needs server reboot"),
			); err != nil {
				return false, fmt.Errorf("failed to update skip reboot condition: %w", err)
			}
		}
		err = r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, skipReboot)
		log.V(1).Info("Reconciled biosSettings at check if reboot is needed")
		return false, err
	}

	issueBiosUpdate, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsUpdateIssued)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for issuing BIOSSetting update to server: %w", err)
	}

	if issueBiosUpdate.Status != metav1.ConditionTrue {
		return false, r.applyBIOSSettings(ctx, bmcClient, settings, flowItem, flowStatus, server, issueBiosUpdate)
	}

	skipReboot, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootPostUpdate)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for reboot needed condition: %w", err)
	}

	if skipReboot.Status != metav1.ConditionTrue {
		rebootPowerOnCondition, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootPowerOn)
		if err != nil {
			return false, fmt.Errorf("failed to get Condition for reboot PowerOn condition: %w", err)
		}
		// reboot is not yet completed
		if rebootPowerOnCondition.Status != metav1.ConditionTrue {
			return false, r.rebootServer(ctx, bmcClient, settings, flowStatus, server)
		}
	}
	return true, nil
}

// ensureServerPowerOnIssued issues a PowerOn request to the server via BMC if it has not
// already been issued, and updates the corresponding flow condition accordingly.
func (r *BIOSSettingsReconciler) ensureServerPowerOnIssued(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	powerOnIssued, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsServerPowerOnIssued)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for issued powerOn of server: %w", err)
	}
	if powerOnIssued.Status != metav1.ConditionTrue {
		if err := bmcClient.PowerOn(ctx, server.Spec.SystemURI); err != nil {
			return false, fmt.Errorf("failed to power on Server %w", err)
		}
		if err := r.Conditions.Update(
			powerOnIssued,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsServerPowerOnIssued),
			conditionutils.UpdateMessage("Issued PowerOn request to the server via BMC"),
		); err != nil {
			return false, fmt.Errorf("failed to update issued power on condition: %w", err)
		}
		return false, r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, powerOnIssued)
	}
	log.V(1).Info("Reconciled BIOSSettings at TurnOnServer Condition, waiting for server to power on")
	return false, nil
}

func (r *BIOSSettingsReconciler) setTimeoutForAppliedSettings(ctx context.Context, settings *systemv1alpha1.BIOSSettings, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	timeoutCheck, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsUpdateStartTime)
	if err != nil {
		return false, fmt.Errorf("failed to get condition for TimeOut during setting update: %w", err)
	}
	if timeoutCheck.Status != metav1.ConditionTrue {
		if err := r.Conditions.Update(
			timeoutCheck,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsUpdateStarted),
			conditionutils.UpdateMessage("Settings are being updated on Server. Timeout will occur beyond this point if settings are not applied"),
		); err != nil {
			return false, fmt.Errorf("failed to update starting setting update condition: %w", err)
		}
		return true, r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, timeoutCheck)
	} else {
		startTime := timeoutCheck.LastTransitionTime.Time
		if time.Now().After(startTime.Add(r.TimeoutExpiry)) {
			log.V(1).Info("Timeout while updating the biosSettings")
			timedOut, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsTimedOut)
			if err != nil {
				return false, fmt.Errorf("failed to get Condition for Timeout of BIOSSettings update: %w", err)
			}
			if err := r.Conditions.Update(
				timedOut,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonSettingsTimedOut),
				conditionutils.UpdateMessage(fmt.Sprintf("Timeout after: %v. startTime: %v. timedOut on: %v", r.TimeoutExpiry, startTime, time.Now().String())),
			); err != nil {
				return false, fmt.Errorf("failed to update timeout during settings update condition: %w", err)
			}
			err = r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateFailed, flowStatus, timedOut)
			return true, errors.Join(err, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, nil))
		}
	}
	return false, nil
}

func (r *BIOSSettingsReconciler) verifySettingsUpdateComplete(ctx context.Context, bmcClient bmc.BMC, biosSettings *systemv1alpha1.BIOSSettings, flowItem *api.SettingsFlowItem, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	verifySettingUpdate, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsVerify)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for Verification condition: %w", err)
	}

	if verifySettingUpdate.Status != metav1.ConditionTrue {
		// make sure the setting has actually applied.
		settingsDiff, err := r.getSettingsDiff(ctx, bmcClient, flowItem.Settings, server)
		if err != nil {
			return false, fmt.Errorf("failed to get BIOS settings diff: %w", err)
		}

		// if setting is not different, complete the BIOS tasks
		if len(settingsDiff) == 0 {
			if err := r.Conditions.Update(
				verifySettingUpdate,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonSettingsVerificationCompleted),
				conditionutils.UpdateMessage("Required BIOS settings has been applied and verified on the server"),
			); err != nil {
				return false, fmt.Errorf("failed to update verify BIOSSetting condition: %w", err)
			}
			log.V(1).Info("Verified BIOS setting sequence", "Name", flowStatus.Name)
			return false, r.updateFlowStatus(ctx, biosSettings, systemv1alpha1.BIOSSettingsFlowStateApplied, flowStatus, verifySettingUpdate)
		}

		log.V(1).Info("Waiting on the BIOS setting to take place")
		if verifySettingUpdate.Reason != ReasonSettingsVerificationNotDone {
			if err := r.Conditions.Update(
				verifySettingUpdate,
				conditionutils.UpdateStatus(corev1.ConditionFalse),
				conditionutils.UpdateReason(ReasonSettingsVerificationNotDone),
				conditionutils.UpdateMessage("Required BIOS settings has not yet verified on the server"),
			); err != nil {
				return false, fmt.Errorf("failed to update verify BIOSSetting condition: %w", err)
			}
			return false, r.updateFlowStatus(ctx, biosSettings, flowStatus.State, flowStatus, verifySettingUpdate)
		}
		return true, nil
	}

	log.V(1).Info("BIOS settings have been applied and verified on the server", "SettingsFlow", flowItem.Name)
	return false, nil
}

// rebootServer issues a single BMC power-cycle reset request to reboot the server (rather than
// separate PowerOff/PowerOn commands) and tracks the transition through 3 conditions, since BMC
// power state changes are asynchronous and must not be re-issued on every reconcile:
//  1. ConditionSettingsRebootIssued - the reset request has been issued to the BMC (issued once).
//  2. ConditionSettingsRebootObservedOff - best-effort evidence the server left the powered-on
//     state after the request (the resync interval may be too coarse to always observe this).
//  3. ConditionSettingsRebootPowerOn - the server has returned to the powered-on state, i.e. the
//     reboot is confirmed complete.
func (r *BIOSSettingsReconciler) rebootServer(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, server *metalv1alpha1.Server) error {
	log := ctrl.LoggerFrom(ctx)
	rebootIssuedCondition, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootIssued)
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
			conditionutils.UpdateReason(ReasonSettingsRebootIssued),
			conditionutils.UpdateMessage("Issued a power-cycle reboot request to the server via BMC"),
		); err != nil {
			return fmt.Errorf("failed to update RebootIssued condition: %w", err)
		}
		log.V(1).Info("Reconciled BIOSSettings. Issued reboot request to Server", "Server", server.Name)
		return r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, rebootIssuedCondition)
	}

	if timedOut, err := r.checkRebootTimeout(ctx, settings, flowStatus, rebootIssuedCondition); timedOut || err != nil {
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

	rebootObservedOffCondition, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootObservedOff)
	if err != nil {
		return fmt.Errorf("failed to get RebootObservedOff condition: %w", err)
	}
	if rebootObservedOffCondition.Status != metav1.ConditionTrue && !inPowerOnState {
		if err := r.Conditions.Update(
			rebootObservedOffCondition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsRebootObservedOff),
			conditionutils.UpdateMessage("Observed server left the powered-on state after reboot request"),
		); err != nil {
			return fmt.Errorf("failed to update RebootObservedOff condition: %w", err)
		}
		return r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, rebootObservedOffCondition)
	}

	rebootPowerOnCondition, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootPowerOn)
	if err != nil {
		return fmt.Errorf("failed to get PowerOn condition: %w", err)
	}

	if rebootPowerOnCondition.Status != metav1.ConditionTrue {
		if inPowerOnState {
			if err := r.Conditions.Update(
				rebootPowerOnCondition,
				conditionutils.UpdateStatus(corev1.ConditionTrue),
				conditionutils.UpdateReason(ReasonSettingsRebootPowerOn),
				conditionutils.UpdateMessage("Server has completed reboot and returned to power on state"),
			); err != nil {
				return fmt.Errorf("failed to update reboot server powerOn condition: %w", err)
			}
			return r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, rebootPowerOnCondition)
		}
		log.V(1).Info("Reconciled BIOSSettings. Waiting for server to power back on after reboot", "Server", server.Name)
		return nil
	}

	return nil
}

// checkRebootTimeout fails the BIOSSettings flow if the server has not completed its reboot
// within r.RebootTimeoutExpiry of the reboot request being issued.
func (r *BIOSSettingsReconciler) checkRebootTimeout(ctx context.Context, settings *systemv1alpha1.BIOSSettings, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, rebootIssuedCondition *metav1.Condition) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	startTime := rebootIssuedCondition.LastTransitionTime.Time
	if !time.Now().After(startTime.Add(r.RebootTimeoutExpiry)) {
		return false, nil
	}
	log.V(1).Info("Timeout while waiting for server reboot to complete")
	rebootTimedOut, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootTimedOut)
	if err != nil {
		return false, fmt.Errorf("failed to get Condition for reboot timeout: %w", err)
	}
	if err := r.Conditions.Update(
		rebootTimedOut,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(ReasonSettingsRebootTimedOut),
		conditionutils.UpdateMessage(fmt.Sprintf("Timeout after: %v. rebootIssuedAt: %v. timedOut on: %v", r.RebootTimeoutExpiry, startTime, time.Now().String())),
	); err != nil {
		return false, fmt.Errorf("failed to update reboot timeout condition: %w", err)
	}
	err = r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateFailed, flowStatus, rebootTimedOut)
	return true, errors.Join(err, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, nil))
}

func (r *BIOSSettingsReconciler) applyBIOSSettings(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, flowItem *api.SettingsFlowItem, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, server *metalv1alpha1.Server, issueBiosUpdate *metav1.Condition) error {
	log := ctrl.LoggerFrom(ctx)
	settingsDiff, err := r.getSettingsDiff(ctx, bmcClient, flowItem.Settings, server)
	if err != nil {
		return fmt.Errorf("failed to get BIOS settings difference: %w", err)
	}

	if len(settingsDiff) == 0 {
		log.V(1).Info("No BIOS settings difference found to apply on server", "currentSettings Name", flowItem.Name)
		if err := r.Conditions.Update(
			issueBiosUpdate,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsUpdateIssued),
			conditionutils.UpdateMessage("BIOS Settings issue has been Skipped on the server as no difference found"),
		); err != nil {
			return fmt.Errorf("failed to update issued settings update condition: %w", err)
		}
		err = r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, issueBiosUpdate)
		log.V(1).Info("Reconciled BIOSSettings at issue Settings to server state", "SettingsFlow", flowItem.Name)
		return err
	}
	// check if the pending tasks not present on the bios settings
	pendingSettings, err := r.getPendingBIOSSettings(ctx, bmcClient, server)
	if err != nil {
		return fmt.Errorf("failed to get pending BIOS settings: %w", err)
	}
	var pendingSettingsDiff schemas.SettingsAttributes
	if len(pendingSettings) == 0 {
		log.V(1).Info("Issuing settings Update on BMC", "settingsDiff", settingsDiff, "SettingsName", flowItem.Name)
		err = bmcClient.SetBiosAttributesOnReset(ctx, server.Spec.SystemURI, settingsDiff)
		if err != nil {
			return fmt.Errorf("failed to set BMC settings: %w", err)
		}
	} else {
		// this can only happen if we have issued the settings update
		// or unexpected pending settings found because of spec update during Inprogress of settings
		return fmt.Errorf("pending settings found on BIOS, cannot issue new settings update. pending settings: %v", pendingSettings)
	}

	// Get the latest pending settings and expect it to be zero different from the required settings.
	pendingSettings, err = r.getPendingBIOSSettings(ctx, bmcClient, server)
	if err != nil {
		return fmt.Errorf("failed to get pending BIOS settings: %w", err)
	}

	skipReboot, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsRebootPostUpdate)
	if err != nil {
		return fmt.Errorf("failed to get Condition for reboot needed condition: %w", err)
	}

	// At this point the BIOS setting update needs to be already issued.
	// if no reboot is required, most likely the settings is already applied,
	// hence no pending task will be present.
	if len(pendingSettings) == 0 && skipReboot.Status == metav1.ConditionFalse {
		// TODO: Fail after X amount of time
		log.V(1).Info("BIOSSettings update issued to BMC was not accepted, retrying")
		return errors.Join(err, fmt.Errorf("bios setting issued to bmc not accepted"))
	}

	pendingSettingsDiff = make(schemas.SettingsAttributes, len(settingsDiff))
	for name, value := range settingsDiff {
		if pendingValue, ok := pendingSettings[name]; ok && value != pendingValue {
			pendingSettingsDiff[name] = pendingValue
		}
	}

	// all required settings should in pending settings.
	if len(pendingSettingsDiff) > 0 {
		log.V(1).Info("Difference between the pending settings and that of required", "SettingsDiff", pendingSettingsDiff)
		unexpectedPendingSettings, err := utils.GetCondition(r.Conditions, flowStatus.Conditions, ConditionSettingsUnknownPending)
		if err != nil {
			return fmt.Errorf("failed to get Condition for unexpected pending BIOSSetting state: %w", err)
		}
		if err := r.Conditions.Update(
			unexpectedPendingSettings,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(ReasonSettingsUnexpectedPending),
			conditionutils.UpdateMessage(fmt.Sprintf("Found unexpected settings after issuing settings update for BIOS. unexpected settings %v", pendingSettingsDiff)),
		); err != nil {
			return fmt.Errorf("failed to update unexpected pending BIOSSettings found condition: %w", err)
		}
		err = r.updateFlowStatus(ctx, settings, systemv1alpha1.BIOSSettingsFlowStateFailed, flowStatus, unexpectedPendingSettings)
		return errors.Join(err, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStateFailed, nil))
	}

	if err := r.Conditions.Update(
		issueBiosUpdate,
		conditionutils.UpdateStatus(corev1.ConditionTrue),
		conditionutils.UpdateReason(ReasonSettingsUpdateIssued),
		conditionutils.UpdateMessage("BIOS settings update has been triggered on the server"),
	); err != nil {
		return fmt.Errorf("failed to update issued BIOSSettings update condition: %w", err)
	}

	return r.updateFlowStatus(ctx, settings, flowStatus.State, flowStatus, issueBiosUpdate)
}

func (r *BIOSSettingsReconciler) ensureNoStrandedStatus(ctx context.Context, settings *systemv1alpha1.BIOSSettings) (bool, error) {
	// In case the settings Spec got changed during in progress and left behind Stale states clean it up.
	settingsNamePriorityMap := map[string]int32{}
	settingsBase := settings.DeepCopy()
	for _, flowItem := range settings.Spec.SettingsFlow {
		settingsNamePriorityMap[flowItem.Name] = flowItem.Priority
	}

	nextFlowStatuses := make([]systemv1alpha1.BIOSSettingsFlowStatus, 0)
	for _, flowStatus := range settings.Status.FlowState {
		if value, ok := settingsNamePriorityMap[flowStatus.Name]; ok && value == flowStatus.Priority {
			nextFlowStatuses = append(nextFlowStatuses, flowStatus)
		}
	}

	if len(nextFlowStatuses) != len(settings.Status.FlowState) {
		settings.Status.FlowState = nextFlowStatuses
		if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
			return false, fmt.Errorf("failed to patch BIOSSettings FlowState status: %w", err)
		}
		return true, nil
	}
	return false, nil
}

func (r *BIOSSettingsReconciler) handleAppliedState(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	// Re-check readiness gates
	if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, settings.Spec.ReadinessGates); !satisfied {
		log.V(1).Info("Readiness gates no longer satisfied, staying Applied", "Reasons", reasons)
		// Clean up ServerMaintenance; the settings are already applied, so holding
		// maintenance serves no purpose regardless of downstream gate status.
		if err := r.removeServerMaintenance(ctx, settings); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.patchBIOSSettingsReadinessGatesNotSatisfied(ctx, settings, systemv1alpha1.BIOSSettingsStateApplied, reasons)
	}
	if err := r.markBIOSSettingsReadinessGatesSatisfied(ctx, settings, systemv1alpha1.BIOSSettingsStateApplied); err != nil {
		return ctrl.Result{}, err
	}

	if requeue, err := r.ensureNoStrandedStatus(ctx, settings); requeue || err != nil {
		return ctrl.Result{}, err
	}

	_, settingsDiff, err := r.getBIOSVersionAndSettingsDiff(ctx, bmcClient, settings, server)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get BIOS version and settings diff: %w", err)
	}
	if len(settingsDiff) > 0 {
		log.V(1).Info("Found BIOS setting difference after applied state", "SettingsDiff", settingsDiff)
		if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionFalse, utils.CompletionConditionReset, fmt.Sprintf("BIOSSettings %s no longer applied, drift detected", settings.Name)); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.updateStatus(ctx, settings, systemv1alpha1.BIOSSettingsStatePending, nil)
	}

	if err := utils.PatchServerCondition(ctx, r.Client, server, settings.Spec.CompletionConditionType, metav1.ConditionTrue, ReasonBIOSSettingsCompletionConditionApplied, fmt.Sprintf("BIOSSettings %s applied", settings.Name)); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.removeServerMaintenance(ctx, settings); err != nil {
		return ctrl.Result{}, err
	}

	log.V(1).Info("Finished BIOSSettings update", "server", server)
	return ctrl.Result{}, nil
}

func (r *BIOSSettingsReconciler) handleFailedState(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	if utils.ShouldRetryReconciliation(settings) {
		log.V(1).Info("Retrying BIOSSettings after failure")
		if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, settings, server); err != nil || !ready {
			return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
		}
		biosSettingsBase := settings.DeepCopy()
		settings.Status.FailedAttempts = 0
		settings.Status.State = systemv1alpha1.BIOSSettingsStatePending
		settings.Status.FlowState = []systemv1alpha1.BIOSSettingsFlowStatus{}
		settings.Status.ObservedGeneration = settings.Generation
		annotations := settings.GetAnnotations()
		retryCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get retry condition for BIOSSettings: %w", err)
		}
		// update only once
		if retryCondition.Status != metav1.ConditionTrue {
			err := r.Conditions.Update(retryCondition,
				conditionutils.UpdateStatus(metav1.ConditionTrue),
				conditionutils.UpdateReason(constants.ReasonRetryOfFailedResourceIssued),
				conditionutils.UpdateMessage(annotations[constants.OperationAnnotation]),
			)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to update retry condition for BIOSSettings: %w", err)
			}
		}
		settings.Status.Conditions = []metav1.Condition{*retryCondition}

		if err := r.Status().Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings status for retrying: %w", err)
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
			// Persist FailedAttempts and ObservedGeneration together, atomically, right away.
			biosSettingsBase := settings.DeepCopy()
			settings.Status.FailedAttempts = 0
			settings.Status.ObservedGeneration = settings.Generation
			if err := r.Status().Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings status for retry count reset: %w", err)
			}
		}
		if settings.Status.FailedAttempts < maxAttempts {
			log.V(1).Info("Retrying BIOSSettings automatically", "FailedAttempts", settings.Status.FailedAttempts)
			if ready, err := r.ensureResetBeforeRetry(ctx, bmcClient, settings, server); err != nil || !ready {
				return ctrl.Result{RequeueAfter: r.ResyncInterval}, err
			}
			biosSettingsBase := settings.DeepCopy()
			settings.Status.State = systemv1alpha1.BIOSSettingsStatePending
			settings.Status.FlowState = []systemv1alpha1.BIOSSettingsFlowStatus{}
			settings.Status.ObservedGeneration = settings.Generation
			retryCondition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryOfFailedResourceIssued)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to get Retry condition for BIOSSettings: %w", err)
			}
			if retryCondition.Status == metav1.ConditionTrue {
				// keep the condition if it's already true,
				// otherwise SET resource will patch the retry annotation again.
				settings.Status.Conditions = []metav1.Condition{*retryCondition}
			} else {
				settings.Status.Conditions = nil
			}
			settings.Status.FailedAttempts++
			if err := r.Status().Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings status for auto-retrying: %w", err)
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
			return ctrl.Result{}, fmt.Errorf("failed to patch BIOSSettings status for disabled auto-retry: %w", err)
		}
	}

	log.V(1).Info("Failed to update BIOS settings", "Server", server.Name)

	// Create maintenance object only if failure is due to pending settings
	// (maintenance not already present, or a previously referenced ServerMaintenance was removed)
	for _, condition := range settings.Status.Conditions {
		if condition.Type == ConditionPendingSettingsCheck && condition.Status == metav1.ConditionTrue {
			if _, err := r.requestMaintenanceForServer(ctx, settings, server); err != nil {
				return ctrl.Result{}, err
			}
			break
		}
	}

	return ctrl.Result{}, nil
}

// ensureResetBeforeRetry makes sure the server has an active ServerMaintenance, then resets the
// BMC and reboots (or powers on) the server before a Failed BIOSSettings is retried
func (r *BIOSSettingsReconciler) ensureResetBeforeRetry(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	maintenanceActive := r.isServerInMaintenance(ctx, settings, server)
	if !maintenanceActive {
		// Only gate while maintenance hasn't been granted yet (i.e. before/while
		// requesting it). Once ServerMaintenance is active, this resource already
		// holds exclusive access to the Server, so a sibling resource sharing it is
		// blocked behind that very ServerMaintenance - continuing to gate here could
		// deadlock against that sibling (it waits for us to release ServerMaintenance,
		// we'd wait for its condition). This mirrors handleServerMaintenance's
		// InProgress-state gate handling.
		if satisfied, reasons := utils.GatesSatisfied(server.Status.Conditions, settings.Spec.ReadinessGates); !satisfied {
			log.V(1).Info("Readiness gates not satisfied, waiting before resetting for retry", "Reasons", reasons)
			// A queued (not yet active) request must not keep its place in line while blocked.
			if err := r.removeServerMaintenance(ctx, settings); err != nil {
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
			return false, r.updateStatus(ctx, settings, settings.Status.State, condition)
		}
		if err := r.markBIOSSettingsReadinessGatesSatisfied(ctx, settings, settings.Status.State); err != nil {
			return false, err
		}
	}
	if req, err := r.requestMaintenanceForServer(ctx, settings, server); err != nil || req {
		return false, err
	}
	if !maintenanceActive {
		log.V(1).Info("Waiting for ServerMaintenance before resetting BMC/server for retry", "Server", server.Name)
		return false, nil
	}
	log.V(1).Info("Resetting BMC for retry")
	if ok, err := r.handleBMCReset(ctx, bmcClient, settings, server, constants.ConditionRetryResetIssued); !ok || err != nil {
		return false, err
	}

	log.V(1).Info("Resetting server for retry", "Server", server.Name)
	return utils.HandleServerPowerCycle(ctx, utils.ServerRetryResetArgs{
		Conditions:       r.Conditions,
		StatusConditions: settings.Status.Conditions,
		BMCClient:        bmcClient,
		Server:           server,
		Persist: func(ctx context.Context, condition *metav1.Condition) error {
			return r.updateStatus(ctx, settings, settings.Status.State, condition)
		},
		PowerOffTimeout: r.ServerPowerOffTimeout,
		GiveUpTimeout:   r.ServerResetGiveUpTimeout,
		GiveUp: func(ctx context.Context) error {
			// clear any pending manual retry request, and mark automatic retries as exhausted so they don't
			// keep re-triggering server reset. An explicit manual retry (new annotation) or a spec change
			// can still trigger new retrying.
			if utils.ShouldRetryReconciliation(settings) {
				settingsBase := settings.DeepCopy()
				annotations := settings.GetAnnotations()
				delete(annotations, constants.OperationAnnotation)
				settings.SetAnnotations(annotations)
				if err := r.Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
					return fmt.Errorf("failed to clear retry annotation after giving up retry: %w", err)
				}
			}
			if settings.Status.FailedAttempts != math.MaxInt32 {
				settingsBase := settings.DeepCopy()
				settings.Status.FailedAttempts = math.MaxInt32
				if err := r.Status().Patch(ctx, settings, client.MergeFrom(settingsBase)); err != nil {
					return fmt.Errorf("failed to mark automatic retries exhausted after giving up: %w", err)
				}
			}
			return nil
		},
	})
}

func (r *BIOSSettingsReconciler) getPendingBIOSSettings(ctx context.Context, bmcClient bmc.BMC, server *metalv1alpha1.Server) (schemas.SettingsAttributes, error) {
	if server == nil {
		return schemas.SettingsAttributes{}, fmt.Errorf("server is nil")
	}
	return bmcClient.GetBiosPendingAttributeValues(ctx, server.Spec.SystemURI)
}

func (r *BIOSSettingsReconciler) getSettingsDiff(ctx context.Context, bmcClient bmc.BMC, settings map[string]string, server *metalv1alpha1.Server) (schemas.SettingsAttributes, error) {
	keys := slices.Collect(maps.Keys(settings))

	// get the accepted type/values from the server BIOS for given keys
	actualSettings, err := bmcClient.GetBiosAttributeValues(ctx, server.Spec.SystemURI, keys)
	if err != nil {
		return schemas.SettingsAttributes{}, fmt.Errorf("failed to get BIOSSettings: %w", err)
	}

	// check if the given settings match the accepted setting's type/values from server BIOS
	diff := schemas.SettingsAttributes{}
	var errs []error
	for key, value := range settings {
		res, ok := actualSettings[key]
		if ok {
			switch data := res.(type) {
			case int:
				intValue, err := strconv.Atoi(value)
				if err != nil {
					errs = append(errs, fmt.Errorf("failed to check type for name %s; value %s; error: %w", key, value, err))
					continue
				}
				if data != intValue {
					diff[key] = intValue
				}
			case string:
				if data != value {
					diff[key] = value
				}
			case float64:
				floatValue, err := strconv.ParseFloat(value, 64)
				if err != nil {
					errs = append(errs, fmt.Errorf("failed to check type for name %s; value %s; error: %w", key, value, err))
				}
				if data != floatValue {
					diff[key] = floatValue
				}
			case nil:
				// Attribute exists in the registry but has no current value (e.g. write-only).
				// Always include it in the diff using the same numeric coercion as the absent-key path.
				if intValue, err := strconv.Atoi(value); err == nil {
					diff[key] = intValue
				} else if floatValue, err := strconv.ParseFloat(value, 64); err == nil {
					diff[key] = floatValue
				} else {
					diff[key] = value
				}
			}
		} else {
			// Key not present in actualSettings (BMC didn't return it yet).
			// Attempt numeric coercion so CheckBiosAttributes' type assertion passes
			// when the registry marks the attribute as Integer or Real.
			if intValue, err := strconv.Atoi(value); err == nil {
				diff[key] = intValue
			} else if floatValue, err := strconv.ParseFloat(value, 64); err == nil {
				diff[key] = floatValue
			} else {
				diff[key] = value
			}
		}
	}

	return diff, errors.Join(errs...)
}

func (r *BIOSSettingsReconciler) getBIOSVersionAndSettingsDiff(ctx context.Context, bmcClient bmc.BMC, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (string, schemas.SettingsAttributes, error) {
	log := ctrl.LoggerFrom(ctx)
	completeSettings := make(map[string]string)
	for _, flowItem := range settings.Spec.SettingsFlow {
		maps.Copy(completeSettings, flowItem.Settings)
	}

	diff, err := r.getSettingsDiff(ctx, bmcClient, completeSettings, server)
	if err != nil {
		return "", diff, fmt.Errorf("failed to find BIOS settings difference: %w", err)
	}
	if len(diff) > 0 {
		log.V(1).Info("Found BIOSSettings difference on Server", "Server", server.Name, "SettingsDifference", diff)
	}

	version, err := bmcClient.GetBiosVersion(ctx, server.Spec.SystemURI)
	if err != nil {
		return "", diff, fmt.Errorf("failed get BIOS version: %w", err)
	}

	return version, diff, nil
}

func (r *BIOSSettingsReconciler) isServerInMaintenance(ctx context.Context, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) bool {
	log := ctrl.LoggerFrom(ctx)
	if settings.Spec.ServerMaintenanceRef == nil {
		return false
	}

	// The ServerMaintenance controller is solely responsible for requesting and confirming
	// that the Server is actually Parked before moving to InMaintenance, and for keeping
	// both in sync afterwards, so we only need to trust its reported state here.
	maintenance, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, settings.Spec.ServerMaintenanceRef)
	if err != nil {
		log.V(1).Info("Failed to get referenced ServerMaintenance", "ServerMaintenance", settings.Spec.ServerMaintenanceRef.Name, "error", err)
		return false
	}
	// A terminating ServerMaintenance may still report InMaintenance but is about to release the Server.
	if !maintenance.DeletionTimestamp.IsZero() {
		log.V(1).Info("ServerMaintenance is being deleted", "ServerMaintenance", maintenance.Name)
		return false
	}
	if maintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance {
		log.V(1).Info("Server not yet in maintenance", "Server", server.Name, "ServerMaintenanceState", maintenance.Status.State)
		return false
	}

	return true
}

func (r *BIOSSettingsReconciler) requestMaintenanceForServer(ctx context.Context, settings *systemv1alpha1.BIOSSettings, server *metalv1alpha1.Server) (bool, error) {
	log := ctrl.LoggerFrom(ctx)
	if settings.Spec.ServerMaintenanceRef != nil {
		// Verify the referenced ServerMaintenance still exists
		if _, err := utils.GetServerMaintenanceForObjectReference(ctx, r.Client, settings.Spec.ServerMaintenanceRef); apierrors.IsNotFound(err) {
			log.V(1).Info("Referenced ServerMaintenance no longer exists, clearing ref to allow re-creation")
			if err := r.patchMaintenanceRef(ctx, settings, nil); err != nil {
				return false, fmt.Errorf("failed to clear stale ServerMaintenance ref: %w", err)
			}
			return true, nil // requeue to re-create
		} else if err != nil {
			return false, fmt.Errorf("failed to verify ServerMaintenance existence: %w", err)
		}
		condition, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionServerMaintenanceCreated)
		if err != nil {
			return false, err
		}
		if condition.Status == metav1.ConditionTrue {
			log.V(1).Info("ServerMaintenance already present for BIOSSettings", "ServerMaintenance", settings.Spec.ServerMaintenanceRef.Name)
			return false, nil
		}
		log.V(1).Info("ServerMaintenance present for BIOSSettings create condition")
		if err := r.Conditions.Update(
			condition,
			conditionutils.UpdateStatus(corev1.ConditionTrue),
			conditionutils.UpdateReason(constants.ReasonMaintenanceCreated),
			conditionutils.UpdateMessage(fmt.Sprintf("Created/present %v at %v", settings.Spec.ServerMaintenanceRef.Name, time.Now())),
		); err != nil {
			return false, fmt.Errorf("failed to update creating ServerMaintenance condition: %w", err)
		}
		// Update condition to reflect creation
		if err := r.updateStatus(ctx, settings, settings.Status.State, condition); err != nil {
			return false, fmt.Errorf("failed to patch BIOSSettings conditions: %w", err)
		}
		return true, nil
	}

	serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: r.ManagerNamespace,
			Name:      settings.Name,
		}}

	opResult, err := controllerutil.CreateOrPatch(ctx, r.Client, serverMaintenance, func() error {
		if settings.Spec.ServerMaintenancePolicy != "" {
			serverMaintenance.Spec.Policy = settings.Spec.ServerMaintenancePolicy
		}
		serverMaintenance.Spec.ServerRef = &corev1.LocalObjectReference{Name: server.Name}
		if serverMaintenance.Status.State != maintenancev1alpha1.ServerMaintenanceStateInMaintenance && serverMaintenance.Status.State != "" {
			serverMaintenance.Status.State = ""
		}
		return controllerutil.SetControllerReference(settings, serverMaintenance, r.Client.Scheme())
	})
	if err != nil {
		return false, fmt.Errorf("failed to create or patch serverMaintenance: %w", err)
	}
	log.V(1).Info("Created/Patched ServerMaintenance", "ServerMaintenance", serverMaintenance.Name, "Operation", opResult)

	if err := r.patchMaintenanceRef(ctx, settings, serverMaintenance); err != nil {
		return false, fmt.Errorf("failed to patch serverMaintenance ref in biosSettings status: %w", err)
	}

	log.V(1).Info("Patched ServerMaintenance reference on BIOSSettings")
	return true, nil
}

func (r *BIOSSettingsReconciler) patchMaintenanceRef(ctx context.Context, settings *systemv1alpha1.BIOSSettings, maintenance *maintenancev1alpha1.ServerMaintenance) error {
	biosSettingsBase := settings.DeepCopy()

	if maintenance == nil {
		settings.Spec.ServerMaintenanceRef = nil
	} else {
		settings.Spec.ServerMaintenanceRef = &metalv1alpha1.ObjectReference{
			Namespace: maintenance.Namespace,
			Name:      maintenance.Name,
		}
	}
	if err := r.Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
		return fmt.Errorf("failed to patch ServerMaintenance ref in BIOSSettings: %w", err)
	}

	return nil
}

func (r *BIOSSettingsReconciler) updateFlowStatus(ctx context.Context, settings *systemv1alpha1.BIOSSettings, state systemv1alpha1.BIOSSettingsFlowState, flowStatus *systemv1alpha1.BIOSSettingsFlowStatus, condition *metav1.Condition) error {
	if flowStatus == nil || (flowStatus.State == state && condition == nil) {
		return nil
	}

	biosSettingsBase := settings.DeepCopy()

	currentIdx := -1
	for idx, status := range settings.Status.FlowState {
		if status.Priority == flowStatus.Priority && status.Name == flowStatus.Name {
			settings.Status.FlowState[idx].State = state
			if state == systemv1alpha1.BIOSSettingsFlowStateApplied {
				now := metav1.Now()
				settings.Status.FlowState[idx].LastAppliedTime = &now
			}
			if condition != nil {
				if err := r.Conditions.UpdateSlice(
					&settings.Status.FlowState[idx].Conditions,
					condition.Type,
					conditionutils.UpdateStatus(condition.Status),
					conditionutils.UpdateReason(condition.Reason),
					conditionutils.UpdateMessage(condition.Message),
				); err != nil {
					return fmt.Errorf("failed to patch BIOSettings condition: %w", err)
				}
			} else {
				settings.Status.FlowState[idx].Conditions = []metav1.Condition{}
			}
			currentIdx = idx
			continue
		} else if state == systemv1alpha1.BIOSSettingsFlowStateInProgress &&
			status.State == systemv1alpha1.BIOSSettingsFlowStateInProgress {
			// if current is InProgress, move all other settings state to Pending state.
			// This can happen when we suddenly detect settings change in actual BMC and have to start over the settings
			settings.Status.FlowState[idx].State = systemv1alpha1.BIOSSettingsFlowStatePending
		}
	}

	if currentIdx == -1 {
		// if the currentFlowStatus is missing, add it.
		flowStatus.State = state
		settings.Status.FlowState = append(settings.Status.FlowState, *flowStatus)
	}

	if err := r.Status().Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
		return fmt.Errorf("failed to patch BIOSSettings FlowState status: %w", err)
	}

	return nil
}

func (r *BIOSSettingsReconciler) updateStatus(ctx context.Context, settings *systemv1alpha1.BIOSSettings, state systemv1alpha1.BIOSSettingsState, condition *metav1.Condition) error {
	if settings.Status.State == state && condition == nil {
		return nil
	}

	biosSettingsBase := settings.DeepCopy()
	settings.Status.State = state

	if state == systemv1alpha1.BIOSSettingsStateApplied {
		now := metav1.Now()
		settings.Status.LastAppliedTime = &now
	} else if !settings.Status.LastAppliedTime.IsZero() {
		settings.Status.LastAppliedTime = &metav1.Time{}
	}

	if condition != nil {
		if err := r.Conditions.UpdateSlice(
			&settings.Status.Conditions,
			condition.Type,
			conditionutils.UpdateStatus(condition.Status),
			conditionutils.UpdateReason(condition.Reason),
			conditionutils.UpdateMessage(condition.Message),
		); err != nil {
			return fmt.Errorf("failed to patch BIOSettings condition: %w", err)
		}
	} else if state == systemv1alpha1.BIOSSettingsStatePending {
		// reset, when we restart the setting update
		settings.Status.Conditions = []metav1.Condition{}
		settings.Status.FlowState = []systemv1alpha1.BIOSSettingsFlowStatus{}
	}
	settings.Status.ObservedGeneration = settings.Generation
	if err := r.Status().Patch(ctx, settings, client.MergeFrom(biosSettingsBase)); err != nil {
		return fmt.Errorf("failed to patch BIOSSettings status: %w", err)
	}
	return nil
}

func (r *BIOSSettingsReconciler) getFlowItemFromSettingsStatus(settings *systemv1alpha1.BIOSSettings, flowItem *api.SettingsFlowItem) *systemv1alpha1.BIOSSettingsFlowStatus {
	if len(settings.Status.FlowState) == 0 {
		return nil
	}

	for _, flowState := range settings.Status.FlowState {
		if flowState.Priority == flowItem.Priority &&
			flowItem.Name == flowState.Name {
			return &flowState
		}
	}
	return nil
}

func (r *BIOSSettingsReconciler) enqueueBiosSettingsByServerRefs(ctx context.Context, obj client.Object) []ctrl.Request {
	server := obj.(*metalv1alpha1.Server)
	log := ctrl.LoggerFrom(ctx).WithValues("Server", server.Name)

	if server.Status.State == metalv1alpha1.ServerStateError {
		return nil
	}

	settingsList := &systemv1alpha1.BIOSSettingsList{}
	if err := r.List(ctx, settingsList, client.MatchingFields{constants.ServerRefField: server.Name}); err != nil {
		log.Error(err, "Failed to list BIOSSettings by server ref")
		return nil
	}

	reqs := make([]ctrl.Request, 0, len(settingsList.Items))
	for _, settings := range settingsList.Items {
		if settings.Status.State == systemv1alpha1.BIOSSettingsStateFailed {
			continue
		}
		switch settings.Status.State {
		case systemv1alpha1.BIOSSettingsStateApplied, "", systemv1alpha1.BIOSSettingsStatePending:
			// These states only depend on Server changes through ReadinessGates (before, or in
			// the absence of, a ServerMaintenanceRef) or via an active ServerMaintenanceRef.
			if len(settings.Spec.ReadinessGates) == 0 && settings.Spec.ServerMaintenanceRef == nil {
				continue
			}
		default:
			if settings.Spec.ServerMaintenanceRef == nil {
				continue
			}
		}
		reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Name: settings.Name}})
	}
	return reqs
}

func (r *BIOSSettingsReconciler) enqueueBiosSettingsByBMC(ctx context.Context, obj client.Object) []ctrl.Request {
	bmcObj := obj.(*metalv1alpha1.BMC)
	log := ctrl.LoggerFrom(ctx).WithValues("BMC", bmcObj.Name)

	serverList := &metalv1alpha1.ServerList{}
	if err := r.List(ctx, serverList, client.MatchingFields{constants.BMCRefField: bmcObj.Name}); err != nil {
		log.Error(err, "Failed to list Servers by BMC ref")
		return nil
	}

	var reqs []ctrl.Request
	for _, server := range serverList.Items {
		settingsList := &systemv1alpha1.BIOSSettingsList{}
		if err := r.List(ctx, settingsList, client.MatchingFields{constants.ServerRefField: server.Name}); err != nil {
			log.Error(err, "Failed to list BIOSSettings by serverRef, skipping", "server", server.Name)
			continue
		}
		for i := range settingsList.Items {
			settings := &settingsList.Items[i]
			switch settings.Status.State {
			case systemv1alpha1.BIOSSettingsStateInProgress:
				// Only enqueue if BMC reset was issued but not yet completed
				resetCond, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionResetIssued)
				if err == nil && resetCond.Status != metav1.ConditionTrue && resetCond.Reason == constants.ReasonResetIssued {
					reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Name: settings.Name}})
				}
			case systemv1alpha1.BIOSSettingsStateFailed:
				// Only enqueue if a retry-before-retry BMC reset is pending for this BMC.
				retryReset, err := utils.GetCondition(r.Conditions, settings.Status.Conditions, constants.ConditionRetryResetIssued)
				if err == nil && retryReset.Status != metav1.ConditionTrue && retryReset.Reason == constants.ReasonResetIssued {
					reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Name: settings.Name}})
				}
			}
		}
	}
	return reqs
}

func (r *BIOSSettingsReconciler) enqueueBiosSettingsByBiosVersionResource(ctx context.Context, obj client.Object) []ctrl.Request {
	version := obj.(*systemv1alpha1.BIOSVersion)
	log := ctrl.LoggerFrom(ctx).WithValues("BIOSVersion", version.Name)

	if version.Status.State != systemv1alpha1.BIOSVersionStateCompleted || version.Spec.ServerRef == nil {
		return nil
	}

	settingsList := &systemv1alpha1.BIOSSettingsList{}
	if err := r.List(ctx, settingsList, client.MatchingFields{constants.ServerRefField: version.Spec.ServerRef.Name}); err != nil {
		log.Error(err, "Failed to list BIOSSettings by server ref")
		return nil
	}

	reqs := make([]ctrl.Request, 0, 1)
	for _, settings := range settingsList.Items {
		if settings.Status.State == systemv1alpha1.BIOSSettingsStateApplied ||
			settings.Status.State == systemv1alpha1.BIOSSettingsStateFailed {
			continue
		}
		reqs = append(reqs, ctrl.Request{NamespacedName: types.NamespacedName{Name: settings.Name}})
	}
	return reqs
}

// SetupWithManager sets up the controller with the Manager.
func (r *BIOSSettingsReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&systemv1alpha1.BIOSSettings{}).
		Owns(&maintenancev1alpha1.ServerMaintenance{}).
		Watches(&metalv1alpha1.Server{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBiosSettingsByServerRefs)).
		Watches(&systemv1alpha1.BIOSVersion{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBiosSettingsByBiosVersionResource)).
		Watches(&metalv1alpha1.BMC{}, handler.EnqueueRequestsFromMapFunc(r.enqueueBiosSettingsByBMC)).
		Complete(r)
}
