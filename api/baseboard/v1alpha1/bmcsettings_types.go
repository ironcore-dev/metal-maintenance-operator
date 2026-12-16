// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ironcore-dev/metal-maintenance-operator/api"
)

// WriteOnlyDriftPolicy controls how the operator responds when the ETag for a
// resource that contains a write-only key changes.
//
// Write-only fields (e.g. passwords) cannot be read back from the BMC, so the
// operator cannot determine whether their values have drifted. The policy lets
// the operator accept the risk of an undetected drift, or always re-apply when
// an external write is detected (ETag changed), at the cost of a maintenance
// cycle on the server.
//
// Note: In conservative mode an externally changed write-only value
// (e.g. a password changed directly on the BMC) will NOT be automatically
// corrected unless the desired value in the referenced Secret is also changed.
//
// +kubebuilder:validation:Enum=Conservative;Strict
type WriteOnlyDriftPolicy string

const (
	// WriteOnlyDriftPolicyConservative (default) — if the desired value
	// fingerprint has not changed since the last apply, do not re-apply the
	// write-only key even when the ETag has changed.
	WriteOnlyDriftPolicyConservative WriteOnlyDriftPolicy = "Conservative"
	// WriteOnlyDriftPolicyStrict — re-apply write-only keys whenever the ETag
	// changes (external write detected), regardless of the desired value
	// fingerprint. No-op when the ETag is unchanged.
	WriteOnlyDriftPolicyStrict WriteOnlyDriftPolicy = "Strict"
)

// BMCSettingsTemplate defines the template for BMC settings to be applied.
// +kubebuilder:validation:XValidation:rule="!has(self.variables) || self.variables.all(v, self.variables.filter(w, w.key == v.key).size() == 1)",message="variable keys must be unique"
type BMCSettingsTemplate struct {
	api.SettingsTemplate `json:",inline"`
	api.ReadinessGating  `json:",inline"`
}

// BMCSettingsSpec defines the desired state of BMCSettings.
type BMCSettingsSpec struct {
	BMCSettingsTemplate `json:",inline"`

	// ServerMaintenanceRefs are references to ServerMaintenance objects which are created by the controller for each
	// server that needs to be updated with the BMC settings.
	// +optional
	ServerMaintenanceRefs []api.ServerMaintenanceRefItem `json:"serverMaintenanceRefs,omitempty"`

	// BMCRef is a reference to a specific BMC to apply settings to.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="bmcRef is immutable"
	// +required
	BMCRef *corev1.LocalObjectReference `json:"bmcRef,omitempty"`

	// WriteOnlyDriftPolicy controls the operator's behaviour when the ETag for
	// a resource containing a write-only key changes.  Defaults to Conservative.
	// See WriteOnlyDriftPolicy for full semantics and limitations.
	// +optional
	// +kubebuilder:default=Conservative
	WriteOnlyDriftPolicy WriteOnlyDriftPolicy `json:"writeOnlyDriftPolicy,omitempty"`
}

// BMCSettingsFlowState describes the state of a single settings-flow priority step.
type BMCSettingsFlowState string

const (
	// BMCSettingsFlowStatePending specifies that the settings update for this priority is pending.
	BMCSettingsFlowStatePending BMCSettingsFlowState = "Pending"
	// BMCSettingsFlowStateInProgress specifies that the settings update for this priority is in progress.
	BMCSettingsFlowStateInProgress BMCSettingsFlowState = "InProgress"
	// BMCSettingsFlowStateApplied specifies that the settings for this priority have been applied.
	BMCSettingsFlowStateApplied BMCSettingsFlowState = "Applied"
	// BMCSettingsFlowStateFailed specifies that the settings update for this priority has failed.
	BMCSettingsFlowStateFailed BMCSettingsFlowState = "Failed"
)

// BMCSettingsFlowStatus describes the per-priority-step reconciliation state.
type BMCSettingsFlowStatus struct {
	// Priority identifies the settings priority from the spec.
	Priority int32 `json:"priority"`

	// Name identifies the flow step from the spec.
	// +optional
	Name string `json:"name,omitempty"`

	// State is the current reconciliation state of this flow step.
	// +optional
	State BMCSettingsFlowState `json:"flowState,omitempty"`

	// Conditions represents the latest observations of this flow step's progress.
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type" protobuf:"bytes,1,rep,name=conditions"`

	// LastAppliedTime is the timestamp when this flow step was last successfully applied.
	// +optional
	LastAppliedTime *metav1.Time `json:"lastAppliedTime,omitempty"`
}

// BMCSettingsState specifies the current state of the server maintenance.
type BMCSettingsState string

const (
	// BMCSettingsStatePending specifies that the BMC settings update is waiting.
	BMCSettingsStatePending BMCSettingsState = "Pending"
	// BMCSettingsStateInProgress specifies that the BMC settings changes are in progress.
	BMCSettingsStateInProgress BMCSettingsState = "InProgress"
	// BMCSettingsStateApplied specifies that the BMC settings have been applied.
	BMCSettingsStateApplied BMCSettingsState = "Applied"
	// BMCSettingsStateFailed specifies that the BMC settings update has failed.
	BMCSettingsStateFailed BMCSettingsState = "Failed"
)

// ApplyMethod values for BMCSettingsApplyResultEntry.
const (
	// ApplyMethodPost is set when the value was applied via HTTP POST (creates a resource).
	ApplyMethodPost = "POST"
	// ApplyMethodPatch is set when the value was applied via HTTP PATCH (modifies an existing resource).
	ApplyMethodPatch = "PATCH"
	// ApplyMethodMultiStep is set when a resource is managed via a MULTISTEP definition
	// (GET, then conditional POST or PATCH, then verifying GET).
	ApplyMethodMultiStep = "MULTISTEP"
)

// BMCSettingsApplyResultEntry holds the URI, ETag, and value hash from the last
// successful apply of a single settings key. Used for ETag-based drift detection.
type BMCSettingsApplyResultEntry struct {
	// URI is the Redfish resource URI from the apply response.
	// for PATCH operations this is the request URI; for POST operations this is
	// the Location header value pointing to the created resource.
	// For MULTISTEP operations this is the verify URI.
	// +optional
	URI string `json:"uri,omitempty"`

	// ETag is the drift-detection token captured after the last successful apply.
	// Either a real ETag returned by the BMC (e.g. W/"20B77DA6") or a SHA-256
	// hash of the GET response body prefixed with "hash:sha256:" for BMCs that
	// do not return ETag headers.
	// +optional
	ETag string `json:"etag,omitempty"`

	// ValueHash is the keyed HMAC-SHA256 fingerprint of the effective (resolved) value
	// at apply time. Used to detect desired-state changes from ConfigMap/Secret rotation
	// independent of BMC-side drift.
	// +optional
	ValueHash string `json:"valueHash,omitempty"`

	// ApplyMethod is the method used to apply the value (e.g. "POST", "PATCH", or "MULTISTEP").
	// POST keys are re-applied only when their desired value fingerprint changes. MULTISTEP
	// keys are read back from the BMC and reconciled against their target resource.
	// +optional
	ApplyMethod string `json:"applyMethod,omitempty"`
}

// BMCSettingsStatus defines the observed state of BMCSettings.
type BMCSettingsStatus struct {
	// State represents the current state of the BMC configuration task.
	// +optional
	State BMCSettingsState `json:"state,omitempty"`

	// FailedAttempts is the number of automatic retry attempts made after failure.
	// +optional
	FailedAttempts int32 `json:"failedAttempts,omitempty"`

	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// AppliedETags stores the URI, ETag, and value hash from the last successful
	// apply for each settings key. Used for ETag-based drift detection during
	// verification to avoid unnecessary re-applies and to reliably detect
	// write-only field drift (e.g. passwords) and MULTISTEP-managed resource drift.
	// +optional
	AppliedETags map[string]BMCSettingsApplyResultEntry `json:"appliedETags,omitempty"`

	// FlowState tracks the per-priority-step reconciliation state for settingsFlow items.
	// Each entry corresponds to one priority level in spec.settingsFlow.
	// +optional
	FlowState []BMCSettingsFlowStatus `json:"flowState,omitempty"`

	// Conditions represents the latest available observations of the BMC Settings Resource state.
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type" protobuf:"bytes,1,rep,name=conditions"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="BMCVersion",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="BMCRef",type=string,JSONPath=`.spec.bmcRef.name`

// BMCSettings is the Schema for the BMCSettings API.
type BMCSettings struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BMCSettingsSpec   `json:"spec,omitempty"`
	Status BMCSettingsStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BMCSettingsList contains a list of BMCSettings.
type BMCSettingsList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BMCSettings `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &BMCSettings{}, &BMCSettingsList{})
		return nil
	})
}
