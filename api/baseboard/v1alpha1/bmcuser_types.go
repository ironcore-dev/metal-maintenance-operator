// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// BMCUserType identifies the role of a BMCUser within the operator.
// +kubebuilder:validation:Enum=OperatorAdmin;ServiceAccount
type BMCUserType string

const (
	// BMCUserTypeOperatorAdmin marks this BMCUser as the operator's own admin
	// credential for its referenced BMC. After a successful credential rotation
	// and live-auth verification, the controller updates BMC.Spec.BMCSecretRef
	// so all operator controllers pick up the new credential.
	BMCUserTypeOperatorAdmin BMCUserType = "OperatorAdmin"

	// BMCUserTypeServiceAccount is the default type for a non-elevated BMCUser.
	BMCUserTypeServiceAccount BMCUserType = "ServiceAccount"
)

// BMCUserSpec defines the desired state of BMCUser.
type BMCUserSpec struct {
	// UserName is the username of the BMC user.
	UserName string `json:"userName"`

	// RoleID is the ID of the role to assign to the user.
	RoleID string `json:"roleID"`

	// Description is a description for the BMC user.
	Description string `json:"description,omitempty"`

	// RotationPeriod defines how often the password should be rotated.
	// If not set, the password will not be rotated.
	RotationPeriod *metav1.Duration `json:"rotationPeriod,omitempty"`

	// BMCSecretRef references the BMCSecret containing the credentials for this user.
	// If not set, the operator will generate a secure password based on BMC manufacturer requirements.
	BMCSecretRef *v1.LocalObjectReference `json:"bmcSecretRef,omitempty"`

	// BMCRef references the BMC this user should be created on.
	BMCRef *v1.LocalObjectReference `json:"bmcRef,omitempty"`

	// Type identifies the role of this BMCUser within the operator.
	// OperatorAdmin users propagate their verified credential to BMC.Spec.BMCSecretRef
	// and use dual-account rotation. Defaults to ServiceAccount.
	// +kubebuilder:default=ServiceAccount
	// +optional
	Type BMCUserType `json:"type,omitempty"`

	// RotationHistoryLimit is the maximum number of completed (Succeeded or Failed)
	// BMCUserRotation objects to retain. Older objects beyond this limit are pruned.
	// Defaults to 10.
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +optional
	RotationHistoryLimit *int32 `json:"rotationHistoryLimit,omitempty"`

	// DeletionPolicy controls whether the BMC account is deleted when this BMCUser is removed.
	// Retain preserves the account on the BMC hardware; Delete removes it.
	// When empty, OperatorAdmin users default to Retain and ServiceAccount users to Delete.
	// +kubebuilder:validation:Enum=Retain;Delete
	// +optional
	DeletionPolicy string `json:"deletionPolicy,omitempty"`
}

// BMCUserStatus defines the observed state of BMCUser.
type BMCUserStatus struct {
	// EffectiveBMCSecretRef references the BMCSecret currently used for this user.
	// This may differ from Spec.BMCSecretRef if the operator generated a password.
	EffectiveBMCSecretRef *v1.LocalObjectReference `json:"effectiveBMCSecretRef,omitempty"`

	// BootstrapSecretRef records the BMCSecret that was used for first contact with this BMC.
	// Written once by the BMCUserSet controller before the user is first reconciled, so the
	// peer (-b) can still bootstrap using the original factory credential even after -a has
	// promoted a new credential into BMC.Spec.BMCSecretRef.
	// Never changed after being set.
	// +optional
	BootstrapSecretRef *v1.LocalObjectReference `json:"bootstrapSecretRef,omitempty"`

	// LastRotation is the timestamp of the last password rotation.
	LastRotation *metav1.Time `json:"lastRotation,omitempty"`

	// PasswordExpiration is the timestamp when the password will expire.
	PasswordExpiration *metav1.Time `json:"passwordExpiration,omitempty"`

	// ID is the identifier of the user in the BMC system.
	ID string `json:"id,omitempty"`

	// AccountEnabled reflects whether the BMC account is enabled on the hardware.
	// Nil means the state has not been observed yet.
	// +optional
	AccountEnabled *bool `json:"accountEnabled,omitempty"`

	// AccountLocked reflects whether the BMC has locked the account (e.g. after
	// repeated authentication failures).
	// +optional
	AccountLocked bool `json:"accountLocked,omitempty"`

	// Conditions reflects the current state of the BMCUser.
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// FactoryAccountHandled records whether the factory account on this user's BMC has been
	// successfully handled (e.g. rotated) after bootstrap. Set by the BMCUserSet controller
	// once the FactoryBootstrap rotation succeeds.
	// +optional
	FactoryAccountHandled bool `json:"factoryAccountHandled,omitempty"`

	// OriginalFactorySecretRef references the break-glass BMCSecret containing the original
	// factory credential captured before FactoryBootstrap rotation began. Written once by the
	// BMCUserSet controller before the rotation object is created, so the original credential
	// is always recoverable even if the rotation fails. Protected from pruning.
	// Cleared when the rotation succeeds and RetainCredential=false.
	// +optional
	OriginalFactorySecretRef *v1.LocalObjectReference `json:"originalFactorySecretRef,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=bmcu
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=='Ready')].status`
// +kubebuilder:printcolumn:name="ID",type=string,JSONPath=`.status.id`
// +kubebuilder:printcolumn:name="UserName",type=string,JSONPath=`.spec.userName`
// +kubebuilder:printcolumn:name="RoleID",type=string,JSONPath=`.spec.roleID`
// +kubebuilder:printcolumn:name="LastRotation",type=date,JSONPath=`.status.lastRotation`
// +kubebuilder:printcolumn:name="PasswordExpiration",type=date,JSONPath=`.status.passwordExpiration`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// BMCUser is the Schema for the bmcusers API.
type BMCUser struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BMCUserSpec   `json:"spec,omitempty"`
	Status BMCUserStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BMCUserList contains a list of BMCUser.
type BMCUserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BMCUser `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &BMCUser{}, &BMCUserList{})
		return nil
	})
}
