// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// BMCCertificateState describes the lifecycle phase of a BMCCertificate.
type BMCCertificateState string

const (
	// BMCCertificateStatePending means the controller will check whether a certificate
	// needs to be issued or renewed.
	BMCCertificateStatePending BMCCertificateState = "Pending"

	// BMCCertificateStateCSRCreated means a Kubernetes CertificateSigningRequest has been
	// submitted and the controller is waiting for a signer to sign it.
	BMCCertificateStateCSRCreated BMCCertificateState = "CSRCreated"

	// BMCCertificateStateInstalling means a signed certificate has been retrieved and
	// the controller is installing it on the BMC.
	BMCCertificateStateInstalling BMCCertificateState = "Installing"

	// BMCCertificateStateResetting means the certificate has been installed and the
	// controller is waiting for the BMC manager reset to complete so the new cert takes effect.
	BMCCertificateStateResetting BMCCertificateState = "Resetting"

	// BMCCertificateStateIssued means the signed certificate has been successfully
	// installed on the BMC. The controller monitors expiry and renews when needed.
	BMCCertificateStateIssued BMCCertificateState = "Issued"

	// BMCCertificateStateFailed means the last operation failed. The controller will
	// retry on the next reconcile.
	BMCCertificateStateFailed BMCCertificateState = "Failed"
)

// CSRSubjectSpec holds the X.509 subject fields to include in the generated CSR.
type CSRSubjectSpec struct {
	// Organization is the O field (e.g. "Example Corp").
	// +optional
	Organization string `json:"organization,omitempty"`

	// OrganizationalUnit is the OU field.
	// +optional
	OrganizationalUnit string `json:"organizationalUnit,omitempty"`

	// Country is the two-letter ISO 3166-1 C field (e.g. "DE").
	// +optional
	Country string `json:"country,omitempty"`

	// State is the ST field (e.g. "Baden-Württemberg").
	// +optional
	State string `json:"state,omitempty"`

	// City is the L (locality) field (e.g. "Walldorf").
	// +optional
	City string `json:"city,omitempty"`
}

// BMCCertificateSpec defines the desired state of BMCCertificate.
type BMCCertificateSpec struct {
	// BMCRef is a reference to the BMC object whose TLS certificate should be managed.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="bmcRef is immutable"
	// +required
	BMCRef *corev1.LocalObjectReference `json:"bmcRef"`

	// CommonName is the CN to use in the CSR. Defaults to the BMC's hostname when unset.
	// +optional
	CommonName string `json:"commonName,omitempty"`

	// DNSNames is the list of DNS Subject Alternative Names to include in the CSR.
	// +optional
	DNSNames []string `json:"dnsNames,omitempty"`

	// IPAddresses is a list of IP address SANs to include in the CSR.
	// +optional
	IPAddresses []string `json:"ipAddresses,omitempty"`

	// SignerName is the signer to request when creating the CertificateSigningRequest.
	// Use a cert-manager signer such as "clusterissuers.cert-manager.io/my-issuer",
	// or the custom BMC signer "metal.ironcore.dev/bmc-https".
	// Do not use "kubernetes.io/kubelet-serving" — that signer only validates
	// kubelet serving certificates and will reject BMC CSRs.
	// +required
	SignerName string `json:"signerName"`

	// AutoApprove controls whether the operator auto-approves its own CSR.
	// When nil or unset, defaults to false (external approver required).
	// Set to true only in isolated, trusted environments.
	// +optional
	AutoApprove *bool `json:"autoApprove,omitempty"`

	// RenewalWindow is how far before expiry to begin renewal. Defaults to 30 days.
	// +kubebuilder:default="720h"
	// +optional
	RenewalWindow metav1.Duration `json:"renewalWindow,omitempty"`

	// CSRSubject holds optional X.509 subject fields for the CSR (O, OU, C, ST, L).
	// +optional
	CSRSubject *CSRSubjectSpec `json:"csrSubject,omitempty"`
}

// BMCCertificateStatus defines the observed state of BMCCertificate.
type BMCCertificateStatus struct {
	// State is the current lifecycle phase.
	// +kubebuilder:default=Pending
	State BMCCertificateState `json:"state,omitempty"`

	// CertificateSigningRequestName is the name of the Kubernetes CSR object created
	// during the most recent issuance attempt.
	// +optional
	CertificateSigningRequestName string `json:"certificateSigningRequestName,omitempty"`

	// PrivateKeySecretName is the name of the Secret (in the manager namespace) that holds
	// the PEM-encoded private key generated during CSR creation for vendors that generate the
	// key locally (e.g. Fujitsu iRMC). The secret is deleted once the certificate is installed.
	// +optional
	PrivateKeySecretName string `json:"privateKeySecretName,omitempty"`

	// CertificateExpiry is when the installed certificate expires.
	// +optional
	CertificateExpiry *metav1.Time `json:"certificateExpiry,omitempty"`

	// ObservedGeneration is the generation of the spec that was last successfully issued.
	// It is set when the resource enters Issued state and cleared on reissuance.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// FailedAt records when the resource last entered Failed state.
	// The controller uses this to enforce a minimum retry interval.
	// +optional
	FailedAt *metav1.Time `json:"failedAt,omitempty"`

	// Conditions holds the latest available observations.
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type" protobuf:"bytes,1,rep,name=conditions"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=bmccert
// +kubebuilder:printcolumn:name="BMCRef",type=string,JSONPath=`.spec.bmcRef.name`
// +kubebuilder:printcolumn:name="Signer",type=string,JSONPath=`.spec.signerName`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Expiry",type=date,JSONPath=`.status.certificateExpiry`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// BMCCertificate is the Schema for the bmccertificates API.
// Only BMCs whose vendor implements bmc.CertificateManager (currently Fujitsu iRMC)
// are supported; the controller moves to Failed for all other manufacturers.
//
// Key-generation note: Fujitsu iRMC does not support BMC-side RSA key generation
// via the standard Redfish CertificateService GenerateCSR action. The controller
// therefore generates the key pair locally and stores the private key temporarily in
// a Kubernetes Secret (see status.privateKeySecretName). The Secret is deleted once
// the certificate is successfully installed. This is an explicit exception to the
// usual expectation that private keys are generated and stored on the BMC hardware.
type BMCCertificate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BMCCertificateSpec   `json:"spec,omitempty"`
	Status BMCCertificateStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BMCCertificateList contains a list of BMCCertificate.
type BMCCertificateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BMCCertificate `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &BMCCertificate{}, &BMCCertificateList{})
		return nil
	})
}
