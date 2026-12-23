// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/bmcmultistep"
	utils "github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	webhookutils "github.com/ironcore-dev/metal-maintenance-operator/internal/webhook"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
)

var bmcsettingslog = logf.Log.WithName("bmcsettings-resource")

// SetupBMCSettingsWebhookWithManager registers the webhook for BMCSettings in the manager.
func SetupBMCSettingsWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &baseboardv1alpha1.BMCSettings{}).
		WithValidator(&BMCSettingsValidator{Client: mgr.GetAPIReader()}).
		Complete()
}

// NOTE: The 'path' attribute must follow a specific pattern and should not be modified directly here.
// +kubebuilder:webhook:path=/validate-baseboard-metal-ironcore-dev-v1alpha1-bmcsettings,mutating=false,failurePolicy=fail,sideEffects=None,groups=baseboard.metal.ironcore.dev,resources=bmcsettings,verbs=create;update;delete,versions=v1alpha1,name=vbmcsettings-v1alpha1.kb.io,admissionReviewVersions=v1

// BMCSettingsValidator struct is responsible for validating the BMCSettings resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type BMCSettingsValidator struct {
	Client client.Reader
}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type BMCSettings.
func (v *BMCSettingsValidator) ValidateCreate(ctx context.Context, obj *baseboardv1alpha1.BMCSettings) (admission.Warnings, error) {
	bmcsettingslog.Info("Validation for BMCSettings upon creation", "name", obj.GetName())
	if err := validateResourceSettings(obj); err != nil {
		return nil, err
	}
	bmcSettingsList := &baseboardv1alpha1.BMCSettingsList{}
	if err := v.Client.List(ctx, bmcSettingsList); err != nil {
		return nil, fmt.Errorf("failed to list BMCSettings: %w", err)
	}
	return checkForDuplicateBMCSettingsRefToBMC(bmcSettingsList, obj)
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type BMCSettings.
func (v *BMCSettingsValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *baseboardv1alpha1.BMCSettings) (admission.Warnings, error) {
	bmcsettingslog.Info("Validation for BMCSettings upon update", "name", newObj.GetName())
	if err := validateResourceSettings(newObj); err != nil {
		return nil, err
	}

	if !webhookutils.ShouldAllowForceUpdateInProgress(newObj) && len(oldObj.Spec.ServerMaintenanceRefs) > 0 &&
		oldObj.Status.State == baseboardv1alpha1.BMCSettingsStateInProgress &&
		!webhookutils.IsSpecUnchanged(oldObj.Spec, newObj.Spec) {
		refs := make([]metalv1alpha1.ObjectReference, 0, len(oldObj.Spec.ServerMaintenanceRefs))
		for _, item := range oldObj.Spec.ServerMaintenanceRefs {
			if item.ServerMaintenanceRef != nil {
				refs = append(refs, *item.ServerMaintenanceRef)
			}
		}
		active, err := utils.IsAnyServerMaintenanceActive(ctx, v.Client, refs)
		if err != nil {
			return nil, fmt.Errorf("failed to check maintenance state: %w", err)
		}
		if active {
			msg := fmt.Errorf("BMCSettings %s is under active maintenance, unable to update", oldObj.Name)
			return nil, apierrors.NewInvalid(
				schema.GroupKind{Group: newObj.GroupVersionKind().Group, Kind: oldObj.Kind},
				newObj.GetName(), field.ErrorList{field.Forbidden(field.NewPath("spec"), msg.Error())})
		}
	}

	bmcSettingsList := &baseboardv1alpha1.BMCSettingsList{}
	if err := v.Client.List(ctx, bmcSettingsList); err != nil {
		return nil, fmt.Errorf("failed to list BMCSettings: %w", err)
	}
	return checkForDuplicateBMCSettingsRefToBMC(bmcSettingsList, newObj)
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type BMCSettings.
func (v *BMCSettingsValidator) ValidateDelete(ctx context.Context, obj *baseboardv1alpha1.BMCSettings) (admission.Warnings, error) {
	bmcsettingslog.Info("Validation for BMCSettings upon deletion", "name", obj.GetName())

	if !webhookutils.ShouldAllowForceDeleteInProgress(obj) && len(obj.Spec.ServerMaintenanceRefs) > 0 &&
		obj.Status.State == baseboardv1alpha1.BMCSettingsStateInProgress {
		refs := make([]metalv1alpha1.ObjectReference, 0, len(obj.Spec.ServerMaintenanceRefs))
		for _, item := range obj.Spec.ServerMaintenanceRefs {
			if item.ServerMaintenanceRef != nil {
				refs = append(refs, *item.ServerMaintenanceRef)
			}
		}
		active, err := utils.IsAnyServerMaintenanceActive(ctx, v.Client, refs)
		if err != nil {
			return nil, fmt.Errorf("failed to check maintenance state: %w", err)
		}
		if active {
			return nil, apierrors.NewBadRequest("BMCSettings is under active maintenance, unable to delete")
		}
	}
	return nil, nil
}

func validateResourceSettings(settings *baseboardv1alpha1.BMCSettings) error {
	for i, flow := range settings.Spec.SettingsFlow {
		for key, value := range flow.Settings {
			method, name, found := strings.Cut(key, " ")
			if !found || method != baseboardv1alpha1.ApplyMethodMultiStep {
				continue
			}
			// Definitions referencing variables are validated by the controller after resolution.
			if strings.Contains(key, "$(") || strings.Contains(value, "$(") {
				continue
			}
			if _, err := bmcmultistep.Parse(name, []byte(value)); err != nil {
				return invalidResourceSetting(settings, i, key, err.Error())
			}
		}
	}
	return nil
}

func invalidResourceSetting(settings *baseboardv1alpha1.BMCSettings, flowIndex int, key, message string) error {
	path := field.NewPath("spec").Child("settingsFlow").Index(flowIndex).Child("settings").Key(key)
	return apierrors.NewInvalid(
		schema.GroupKind{Group: baseboardv1alpha1.SchemeGroupVersion.Group, Kind: "BMCSettings"},
		settings.GetName(),
		field.ErrorList{field.Invalid(path, key, message)},
	)
}

func checkForDuplicateBMCSettingsRefToBMC(settingsList *baseboardv1alpha1.BMCSettingsList, settings *baseboardv1alpha1.BMCSettings) (admission.Warnings, error) {
	if settings.Spec.BMCRef == nil {
		return nil, nil
	}
	for _, bs := range settingsList.Items {
		if settings.Name == bs.Name {
			continue
		}
		if bs.Spec.BMCRef == nil {
			continue
		}
		if bs.Spec.BMCRef.Name != settings.Spec.BMCRef.Name {
			continue
		}
		if len(settings.Spec.ReadinessGates) == 0 && len(bs.Spec.ReadinessGates) == 0 {
			err := fmt.Errorf("BMC (%s) referred in %s is duplicate of BMC (%s) referred in %s without readinessGates",
				settings.Spec.BMCRef.Name, settings.Name, bs.Spec.BMCRef.Name, bs.Name)
			return nil, apierrors.NewInvalid(
				schema.GroupKind{Group: settings.GroupVersionKind().Group, Kind: settings.Kind},
				settings.GetName(), field.ErrorList{field.Duplicate(field.NewPath("spec").Child("bmcRef"), err)})
		}
	}
	return nil, nil
}
