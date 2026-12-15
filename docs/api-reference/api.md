# API Reference

## Packages
- [baseboard.metal.ironcore.dev/v1alpha1](#baseboardmetalironcoredevv1alpha1)
- [discovery.metal.ironcore.dev/v1alpha1](#discoverymetalironcoredevv1alpha1)
- [maintenance.metal.ironcore.dev/v1alpha1](#maintenancemetalironcoredevv1alpha1)
- [readiness.metal.ironcore.dev/v1alpha1](#readinessmetalironcoredevv1alpha1)
- [system.metal.ironcore.dev/v1alpha1](#systemmetalironcoredevv1alpha1)
- [vendorconsole.metal.ironcore.dev/v1alpha1](#vendorconsolemetalironcoredevv1alpha1)


## baseboard.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the baseboard v1alpha1 API group.

### Resource Types
- [BMCCertificate](#bmccertificate)
- [BMCSettings](#bmcsettings)
- [BMCSettingsSet](#bmcsettingsset)
- [BMCUser](#bmcuser)
- [BMCUserRotation](#bmcuserrotation)
- [BMCUserSet](#bmcuserset)
- [BMCVersion](#bmcversion)
- [BMCVersionSet](#bmcversionset)



#### BMCCertificate



BMCCertificate is the Schema for the bmccertificates API.
Only BMCs whose vendor implements bmc.CertificateManager (currently Fujitsu iRMC)
are supported; the controller moves to Failed for all other manufacturers.

Key-generation note: Fujitsu iRMC does not support BMC-side RSA key generation
via the standard Redfish CertificateService GenerateCSR action. The controller
therefore generates the key pair locally and stores the private key temporarily in
a Kubernetes Secret (see status.privateKeySecretName). The Secret is deleted once
the certificate is successfully installed. This is an explicit exception to the
usual expectation that private keys are generated and stored on the BMC hardware.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCCertificate` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCCertificateSpec](#bmccertificatespec)_ |  |  |  |
| `status` _[BMCCertificateStatus](#bmccertificatestatus)_ |  |  |  |


#### BMCCertificateSpec



BMCCertificateSpec defines the desired state of BMCCertificate.



_Appears in:_
- [BMCCertificate](#bmccertificate)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bmcRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCRef is a reference to the BMC object whose TLS certificate should be managed. |  | Required: \{\} <br /> |
| `commonName` _string_ | CommonName is the CN to use in the CSR. Defaults to the BMC's hostname when unset. |  | Optional: \{\} <br /> |
| `dnsNames` _string array_ | DNSNames is the list of DNS Subject Alternative Names to include in the CSR. |  | Optional: \{\} <br /> |
| `ipAddresses` _string array_ | IPAddresses is a list of IP address SANs to include in the CSR. |  | Optional: \{\} <br /> |
| `signerName` _string_ | SignerName is the signer to request when creating the CertificateSigningRequest.<br />Use a cert-manager signer such as "clusterissuers.cert-manager.io/my-issuer",<br />or the custom BMC signer "metal.ironcore.dev/bmc-https".<br />Do not use "kubernetes.io/kubelet-serving" — that signer only validates<br />kubelet serving certificates and will reject BMC CSRs. |  | Required: \{\} <br /> |
| `autoApprove` _boolean_ | AutoApprove controls whether the operator auto-approves its own CSR.<br />When nil or unset, defaults to false (external approver required).<br />Set to true only in isolated, trusted environments. |  | Optional: \{\} <br /> |
| `renewalWindow` _[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#duration-v1-meta)_ | RenewalWindow is how far before expiry to begin renewal. Defaults to 30 days. | 720h | Optional: \{\} <br /> |
| `csrSubject` _[CSRSubjectSpec](#csrsubjectspec)_ | CSRSubject holds optional X.509 subject fields for the CSR (O, OU, C, ST, L). |  | Optional: \{\} <br /> |


#### BMCCertificateState

_Underlying type:_ _string_

BMCCertificateState describes the lifecycle phase of a BMCCertificate.



_Appears in:_
- [BMCCertificateStatus](#bmccertificatestatus)

| Field | Description |
| --- | --- |
| `Pending` | BMCCertificateStatePending means the controller will check whether a certificate<br />needs to be issued or renewed.<br /> |
| `CSRCreated` | BMCCertificateStateCSRCreated means a Kubernetes CertificateSigningRequest has been<br />submitted and the controller is waiting for a signer to sign it.<br /> |
| `Installing` | BMCCertificateStateInstalling means a signed certificate has been retrieved and<br />the controller is installing it on the BMC.<br /> |
| `Resetting` | BMCCertificateStateResetting means the certificate has been installed and the<br />controller is waiting for the BMC manager reset to complete so the new cert takes effect.<br /> |
| `Issued` | BMCCertificateStateIssued means the signed certificate has been successfully<br />installed on the BMC. The controller monitors expiry and renews when needed.<br /> |
| `Failed` | BMCCertificateStateFailed means the last operation failed. The controller will<br />retry on the next reconcile.<br /> |


#### BMCCertificateStatus



BMCCertificateStatus defines the observed state of BMCCertificate.



_Appears in:_
- [BMCCertificate](#bmccertificate)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[BMCCertificateState](#bmccertificatestate)_ | State is the current lifecycle phase. | Pending |  |
| `certificateSigningRequestName` _string_ | CertificateSigningRequestName is the name of the Kubernetes CSR object created<br />during the most recent issuance attempt. |  | Optional: \{\} <br /> |
| `privateKeySecretName` _string_ | PrivateKeySecretName is the name of the Secret (in the manager namespace) that holds<br />the PEM-encoded private key generated during CSR creation for vendors that generate the<br />key locally (e.g. Fujitsu iRMC). The secret is deleted once the certificate is installed. |  | Optional: \{\} <br /> |
| `certificateExpiry` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | CertificateExpiry is when the installed certificate expires. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the generation of the spec that was last successfully issued.<br />It is set when the resource enters Issued state and cleared on reissuance. |  | Optional: \{\} <br /> |
| `failedAt` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | FailedAt records when the resource last entered Failed state.<br />The controller uses this to enforce a minimum retry interval. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions holds the latest available observations. |  | Optional: \{\} <br /> |


#### BMCSettings



BMCSettings is the Schema for the BMCSettings API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCSettings` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCSettingsSpec](#bmcsettingsspec)_ |  |  |  |
| `status` _[BMCSettingsStatus](#bmcsettingsstatus)_ |  |  |  |


#### BMCSettingsApplyResultEntry



BMCSettingsApplyResultEntry holds the URI, ETag, and value hash from the last
successful apply of a single settings key. Used for ETag-based drift detection.



_Appears in:_
- [BMCSettingsStatus](#bmcsettingsstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `uri` _string_ | URI is the Redfish resource URI from the apply response.<br />For PATCH operations this is the request URI; for POST operations this is<br />the Location header value pointing to the created resource. |  | Optional: \{\} <br /> |
| `etag` _string_ | ETag is the drift-detection token captured after the last successful apply.<br />Either a real ETag returned by the BMC (e.g. W/"20B77DA6") or a SHA-256<br />hash of the GET response body prefixed with "hash:sha256:" for BMCs that<br />do not return ETag headers. |  | Optional: \{\} <br /> |
| `valueHash` _string_ | ValueHash is the keyed HMAC-SHA256 fingerprint of the effective (resolved) value<br />at apply time. Used to detect desired-state changes from ConfigMap/Secret rotation<br />independent of BMC-side drift. |  | Optional: \{\} <br /> |
| `applyMethod` _string_ | ApplyMethod is the HTTP method used to apply the value (e.g. "POST" or "PATCH").<br />Values applied via POST create a (possibly ephemeral) resource whose URI cannot be<br />used for ETag-based drift detection. These keys are not read back from the BMC;<br />they are re-applied only when the desired value fingerprint (ValueHash) changes. |  | Optional: \{\} <br /> |


#### BMCSettingsFlowState

_Underlying type:_ _string_

BMCSettingsFlowState describes the state of a single settings-flow priority step.



_Appears in:_
- [BMCSettingsFlowStatus](#bmcsettingsflowstatus)

| Field | Description |
| --- | --- |
| `Pending` | BMCSettingsFlowStatePending specifies that the settings update for this priority is pending.<br /> |
| `InProgress` | BMCSettingsFlowStateInProgress specifies that the settings update for this priority is in progress.<br /> |
| `Applied` | BMCSettingsFlowStateApplied specifies that the settings for this priority have been applied.<br /> |
| `Failed` | BMCSettingsFlowStateFailed specifies that the settings update for this priority has failed.<br /> |


#### BMCSettingsFlowStatus



BMCSettingsFlowStatus describes the per-priority-step reconciliation state.



_Appears in:_
- [BMCSettingsStatus](#bmcsettingsstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `priority` _integer_ | Priority identifies the settings priority from the spec. |  |  |
| `name` _string_ | Name identifies the flow step from the spec. |  | Optional: \{\} <br /> |
| `flowState` _[BMCSettingsFlowState](#bmcsettingsflowstate)_ | State is the current reconciliation state of this flow step. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest observations of this flow step's progress. |  | Optional: \{\} <br /> |
| `lastAppliedTime` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastAppliedTime is the timestamp when this flow step was last successfully applied. |  | Optional: \{\} <br /> |


#### BMCSettingsSet



BMCSettingsSet is the Schema for the bmcsettingssets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCSettingsSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCSettingsSetSpec](#bmcsettingssetspec)_ |  |  |  |
| `status` _[BMCSettingsSetStatus](#bmcsettingssetstatus)_ |  |  |  |


#### BMCSettingsSetSpec



BMCSettingsSetSpec defines the desired state of BMCSettingsSet.



_Appears in:_
- [BMCSettingsSet](#bmcsettingsset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bmcSettingsTemplate` _[BMCSettingsTemplate](#bmcsettingstemplate)_ | BMCSettingsTemplate defines the template for the BMCSettings resource to be applied to the BMCs. |  | Required: \{\} <br /> |
| `bmcSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | BMCSelector specifies a label selector to identify the BMCs to be selected. |  | Required: \{\} <br /> |


#### BMCSettingsSetStatus



BMCSettingsSetStatus defines the observed state of BMCSettingsSet.



_Appears in:_
- [BMCSettingsSet](#bmcsettingsset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `fullyLabeledBMCs` _integer_ | FullyLabeledBMCs is the number of BMCs in the set. |  |  |
| `availableBMCSettings` _integer_ | AvailableBMCSettings is the number of BMCSettings currently created by the set. |  |  |
| `pendingBMCSettings` _integer_ | PendingBMCSettings is the total number of pending BMCSettings in the set. |  |  |
| `inProgressBMCSettings` _integer_ | InProgressBMCSettings is the total number of BMCSettings in the set that are currently in progress. |  |  |
| `completedBMCSettings` _integer_ | CompletedBMCSettings is the total number of completed BMCSettings in the set. |  |  |
| `failedBMCSettings` _integer_ | FailedBMCSettings is the total number of failed BMCSettings in the set. |  |  |


#### BMCSettingsSpec



BMCSettingsSpec defines the desired state of BMCSettings.



_Appears in:_
- [BMCSettings](#bmcsettings)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) these settings apply to. |  | Optional: \{\} <br /> |
| `settingsFlow` _[SettingsFlowItem](#settingsflowitem) array_ | SettingsFlow contains the settings sequence to apply in the given order. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `variables` _[Variable](#variable) array_ | Variables is a list of variables that can be used in the settings for templating. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `serverMaintenanceRefs` _ServerMaintenanceRefItem array_ | ServerMaintenanceRefs are references to ServerMaintenance objects which are created by the controller for each<br />server that needs to be updated with the BMC settings. |  | Optional: \{\} <br /> |
| `bmcRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCRef is a reference to a specific BMC to apply settings to. |  | Required: \{\} <br /> |
| `writeOnlyDriftPolicy` _[WriteOnlyDriftPolicy](#writeonlydriftpolicy)_ | WriteOnlyDriftPolicy controls the operator's behaviour when the ETag for<br />a resource containing a write-only key changes.  Defaults to Conservative.<br />See WriteOnlyDriftPolicy for full semantics and limitations. | Conservative | Enum: [Conservative Strict] <br />Optional: \{\} <br /> |


#### BMCSettingsState

_Underlying type:_ _string_

BMCSettingsState specifies the current state of the server maintenance.



_Appears in:_
- [BMCSettingsStatus](#bmcsettingsstatus)

| Field | Description |
| --- | --- |
| `Pending` | BMCSettingsStatePending specifies that the BMC settings update is waiting.<br /> |
| `InProgress` | BMCSettingsStateInProgress specifies that the BMC settings changes are in progress.<br /> |
| `Applied` | BMCSettingsStateApplied specifies that the BMC settings have been applied.<br /> |
| `Failed` | BMCSettingsStateFailed specifies that the BMC settings update has failed.<br /> |


#### BMCSettingsStatus



BMCSettingsStatus defines the observed state of BMCSettings.



_Appears in:_
- [BMCSettings](#bmcsettings)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[BMCSettingsState](#bmcsettingsstate)_ | State represents the current state of the BMC configuration task. |  | Optional: \{\} <br /> |
| `failedAttempts` _integer_ | FailedAttempts is the number of automatic retry attempts made after failure. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  | Optional: \{\} <br /> |
| `appliedETags` _object (keys:string, values:[BMCSettingsApplyResultEntry](#bmcsettingsapplyresultentry))_ | AppliedETags stores the URI, ETag, and value hash from the last successful<br />apply for each settings key. Used for ETag-based drift detection during<br />verification to avoid unnecessary re-applies and to reliably detect<br />write-only field drift (e.g. passwords) and POST-created resource drift<br />(e.g. certificates). |  | Optional: \{\} <br /> |
| `flowState` _[BMCSettingsFlowStatus](#bmcsettingsflowstatus) array_ | FlowState tracks the per-priority-step reconciliation state for settingsFlow items.<br />Each entry corresponds to one priority level in spec.settingsFlow. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the BMC Settings Resource state. |  | Optional: \{\} <br /> |


#### BMCSettingsTemplate



BMCSettingsTemplate defines the template for BMC settings to be applied.



_Appears in:_
- [BMCSettingsSetSpec](#bmcsettingssetspec)
- [BMCSettingsSpec](#bmcsettingsspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) these settings apply to. |  | Optional: \{\} <br /> |
| `settingsFlow` _[SettingsFlowItem](#settingsflowitem) array_ | SettingsFlow contains the settings sequence to apply in the given order. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `variables` _[Variable](#variable) array_ | Variables is a list of variables that can be used in the settings for templating. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |


#### BMCUser



BMCUser is the Schema for the bmcusers API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCUser` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCUserSpec](#bmcuserspec)_ |  |  |  |
| `status` _[BMCUserStatus](#bmcuserstatus)_ |  |  |  |


#### BMCUserRotation



BMCUserRotation is the Schema for the bmcuserrotations API.
Each object represents one rotation event for a BMCUser. Spec is immutable after creation.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCUserRotation` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCUserRotationSpec](#bmcuserrotationspec)_ |  |  |  |
| `status` _[BMCUserRotationStatus](#bmcuserrotationstatus)_ |  |  |  |


#### BMCUserRotationPhase

_Underlying type:_ _string_

BMCUserRotationPhase describes the current phase of a BMCUserRotation.

_Validation:_
- Enum: [Pending InProgress Succeeded Failed]

_Appears in:_
- [BMCUserRotationStatus](#bmcuserrotationstatus)

| Field | Description |
| --- | --- |
| `Pending` |  |
| `InProgress` |  |
| `Succeeded` |  |
| `Failed` |  |


#### BMCUserRotationSpec



BMCUserRotationSpec defines the desired state of BMCUserRotation.
Spec is immutable after creation.



_Appears in:_
- [BMCUserRotation](#bmcuserrotation)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bmcUserRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCUserRef references the BMCUser this rotation was triggered for. |  | Required: \{\} <br /> |
| `type` _[RotationStrategy](#rotationstrategy)_ | Type is the rotation strategy used for this rotation event. |  | Enum: [DualAccount SingleAccount] <br />Required: \{\} <br /> |


#### BMCUserRotationStatus



BMCUserRotationStatus defines the observed state of BMCUserRotation.



_Appears in:_
- [BMCUserRotation](#bmcuserrotation)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `phase` _[BMCUserRotationPhase](#bmcuserrotationphase)_ | Phase is the current lifecycle phase of this rotation. | Pending | Enum: [Pending InProgress Succeeded Failed] <br /> |
| `triggeredAt` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | TriggeredAt is the timestamp when the rotation was initiated. Recorded by the<br />controller when it creates the rotation. |  | Optional: \{\} <br /> |
| `triggerReason` _[BMCUserRotationTrigger](#bmcuserrotationtrigger)_ | TriggerReason describes what caused this rotation. |  | Enum: [RotationPeriod Annotation PasswordExpiry FactoryBootstrap] <br />Optional: \{\} <br /> |
| `completedAt` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | CompletedAt is the timestamp when the rotation finished (succeeded or failed). |  | Optional: \{\} <br /> |
| `newSecretRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | NewSecretRef references the BMCSecret created by this rotation.<br />Set on success. |  | Optional: \{\} <br /> |
| `message` _string_ | Message provides a human-readable description of the current state,<br />especially useful when Phase is Failed. |  | Optional: \{\} <br /> |
| `connectionTestRetries` _integer_ | ConnectionTestRetries counts how many times the post-password-change<br />connection test has been retried. When this exceeds the configured<br />MaxConnectionTestRetries the rotation is moved to Failed. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions reflects the progress of this rotation. |  |  |


#### BMCUserRotationTrigger

_Underlying type:_ _string_

BMCUserRotationTrigger describes what caused a rotation to be initiated.



_Appears in:_
- [BMCUserRotationStatus](#bmcuserrotationstatus)

| Field | Description |
| --- | --- |
| `RotationPeriod` |  |
| `Annotation` |  |
| `PasswordExpiry` |  |
| `FactoryBootstrap` |  |


#### BMCUserSet



BMCUserSet is the Schema for the bmcusersets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCUserSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCUserSetSpec](#bmcusersetspec)_ |  |  |  |
| `status` _[BMCUserSetStatus](#bmcusersetstatus)_ |  |  |  |


#### BMCUserSetSpec



BMCUserSetSpec defines the desired state of BMCUserSet.



_Appears in:_
- [BMCUserSet](#bmcuserset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bmcSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | BMCSelector selects which BMC objects this set manages. |  | Required: \{\} <br /> |
| `setupCredentialRef` _[SecretReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#secretreference-v1-core)_ | SetupCredentialRef references a corev1.Secret (keys: username, password) in the<br />operator namespace used for first contact with a new BMC before operator accounts exist.<br />This credential is used only during the bootstrap phase; once operator accounts<br />are proven it is never used again for that BMC.<br />When omitted, the controller falls back to the BMCSecret recorded in<br />BMCUser.Status.BootstrapSecretRef (the factory credential in BMC.Spec.BMCSecretRef<br />at the time the BMCUser was first created). |  | Optional: \{\} <br /> |
| `rotationStrategy` _[RotationStrategy](#rotationstrategy)_ | RotationStrategy determines how many BMCUser objects are created per BMC.<br />DualAccount (default) creates two users per BMC; SingleAccount creates one. | DualAccount | Enum: [DualAccount SingleAccount] <br />Optional: \{\} <br /> |
| `template` _[BMCUserTemplate](#bmcusertemplate)_ | Template defines the common fields for BMCUser objects created by this set. |  | Required: \{\} <br /> |
| `factoryAccount` _[FactoryAccount](#factoryaccount)_ | FactoryAccount configures how the factory/default BMC account is handled once<br />both operator admin accounts are proven. When omitted, the factory account is<br />left untouched. |  | Optional: \{\} <br /> |


#### BMCUserSetStatus



BMCUserSetStatus defines the observed state of BMCUserSet.



_Appears in:_
- [BMCUserSet](#bmcuserset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `totalBMCs` _integer_ | TotalBMCs is the number of BMCs matched by the selector. |  |  |
| `bootstrappedBMCs` _integer_ | BootstrappedBMCs is the number of BMCs where all operator accounts are proven<br />and the factory account has been handled. |  |  |
| `pendingBMCs` _integer_ | PendingBMCs is the number of BMCs still in the bootstrap phase. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions reflects the aggregate state of the BMCUserSet. |  |  |


#### BMCUserSpec



BMCUserSpec defines the desired state of BMCUser.



_Appears in:_
- [BMCUser](#bmcuser)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `userName` _string_ | UserName is the username of the BMC user. |  |  |
| `roleID` _string_ | RoleID is the ID of the role to assign to the user. |  |  |
| `description` _string_ | Description is a description for the BMC user. |  |  |
| `rotationPeriod` _[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#duration-v1-meta)_ | RotationPeriod defines how often the password should be rotated.<br />If not set, the password will not be rotated. |  |  |
| `bmcSecretRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCSecretRef references the BMCSecret containing the credentials for this user.<br />If not set, the operator will generate a secure password based on BMC manufacturer requirements. |  |  |
| `bmcRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCRef references the BMC this user should be created on. |  |  |
| `type` _[BMCUserType](#bmcusertype)_ | Type identifies the role of this BMCUser within the operator.<br />OperatorAdmin users propagate their verified credential to BMC.Spec.BMCSecretRef<br />and use dual-account rotation. Defaults to ServiceAccount. | ServiceAccount | Enum: [OperatorAdmin ServiceAccount] <br />Optional: \{\} <br /> |
| `rotationHistoryLimit` _integer_ | RotationHistoryLimit is the maximum number of completed (Succeeded or Failed)<br />BMCUserRotation objects to retain. Older objects beyond this limit are pruned.<br />Defaults to 10. | 10 | Minimum: 1 <br />Optional: \{\} <br /> |
| `deletionPolicy` _string_ | DeletionPolicy controls whether the BMC account is deleted when this BMCUser is removed.<br />Retain preserves the account on the BMC hardware; Delete removes it.<br />When empty, OperatorAdmin users default to Retain and ServiceAccount users to Delete. |  | Enum: [Retain Delete] <br />Optional: \{\} <br /> |


#### BMCUserStatus



BMCUserStatus defines the observed state of BMCUser.



_Appears in:_
- [BMCUser](#bmcuser)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `effectiveBMCSecretRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | EffectiveBMCSecretRef references the BMCSecret currently used for this user.<br />This may differ from Spec.BMCSecretRef if the operator generated a password. |  |  |
| `bootstrapSecretRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BootstrapSecretRef records the BMCSecret that was used for first contact with this BMC.<br />Written once by the BMCUserSet controller before the user is first reconciled, so the<br />peer (-b) can still bootstrap using the original factory credential even after -a has<br />promoted a new credential into BMC.Spec.BMCSecretRef.<br />Never changed after being set. |  | Optional: \{\} <br /> |
| `lastRotation` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastRotation is the timestamp of the last password rotation. |  |  |
| `passwordExpiration` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | PasswordExpiration is the timestamp when the password will expire. |  |  |
| `id` _string_ | ID is the identifier of the user in the BMC system. |  |  |
| `accountEnabled` _boolean_ | AccountEnabled reflects whether the BMC account is enabled on the hardware.<br />Nil means the state has not been observed yet. |  | Optional: \{\} <br /> |
| `accountLocked` _boolean_ | AccountLocked reflects whether the BMC has locked the account (e.g. after<br />repeated authentication failures). |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions reflects the current state of the BMCUser. |  |  |
| `factoryAccountHandled` _boolean_ | FactoryAccountHandled records whether the factory account on this user's BMC has been<br />successfully handled (e.g. rotated) after bootstrap. Set by the BMCUserSet controller<br />once the FactoryBootstrap rotation succeeds. |  | Optional: \{\} <br /> |


#### BMCUserTemplate



BMCUserTemplate defines the fields templated onto each BMCUser created by a BMCUserSet.



_Appears in:_
- [BMCUserSetSpec](#bmcusersetspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `userName` _string_ | UserName is the base username for the BMC account.<br />For DualAccount strategy, -a and -b suffixes are appended per instance. |  | Required: \{\} <br /> |
| `roleID` _string_ | RoleID is the Redfish role to assign (e.g. "Administrator", "ReadOnly"). |  | Required: \{\} <br /> |
| `rotationPeriod` _[Duration](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#duration-v1-meta)_ | RotationPeriod defines how often the password should be rotated. |  | Optional: \{\} <br /> |
| `credentialSecretNameTemplate` _string_ | CredentialSecretNameTemplate is a Go template for the stable corev1.Secret<br />name written for each BMC after the first successful credential promotion.<br />Available variable: .BMCName. Example rendered value: "bmc-operator-cred-endpoint-1".<br />If empty, no stable Secret is written. |  | Optional: \{\} <br /> |
| `credentialSecretNamespace` _string_ | CredentialSecretNamespace is the namespace in which stable credential Secrets<br />are created. Defaults to the operator namespace if empty. |  | Optional: \{\} <br /> |
| `rotationHistoryLimit` _integer_ | RotationHistoryLimit is the maximum number of completed (Succeeded or Failed)<br />BMCUserRotation objects to retain per BMCUser. Older objects are pruned once<br />the limit is exceeded. Defaults to 10. | 10 | Minimum: 1 <br />Optional: \{\} <br /> |
| `deletionPolicy` _string_ | DeletionPolicy controls whether the BMC account is deleted when the BMCUser is removed.<br />Retain (default for OperatorAdmin) preserves the account on the BMC hardware; Delete<br />removes it. Omitting this field uses Retain for OperatorAdmin users and Delete for<br />ServiceAccount users. |  | Enum: [Retain Delete] <br />Optional: \{\} <br /> |


#### BMCUserType

_Underlying type:_ _string_

BMCUserType identifies the role of a BMCUser within the operator.

_Validation:_
- Enum: [OperatorAdmin ServiceAccount]

_Appears in:_
- [BMCUserSpec](#bmcuserspec)

| Field | Description |
| --- | --- |
| `OperatorAdmin` | BMCUserTypeOperatorAdmin marks this BMCUser as the operator's own admin<br />credential for its referenced BMC. After a successful credential rotation<br />and live-auth verification, the controller updates BMC.Spec.BMCSecretRef<br />so all operator controllers pick up the new credential.<br /> |
| `ServiceAccount` | BMCUserTypeServiceAccount is the default type for a non-elevated BMCUser.<br /> |


#### BMCVersion



BMCVersion is the Schema for the bmcversions API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCVersion` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCVersionSpec](#bmcversionspec)_ |  |  |  |
| `status` _[BMCVersionStatus](#bmcversionstatus)_ |  |  |  |


#### BMCVersionSet



BMCVersionSet is the Schema for the bmcversionsets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `baseboard.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BMCVersionSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BMCVersionSetSpec](#bmcversionsetspec)_ |  |  |  |
| `status` _[BMCVersionSetStatus](#bmcversionsetstatus)_ |  |  |  |


#### BMCVersionSetSpec



BMCVersionSetSpec defines the desired state of BMCVersionSet.



_Appears in:_
- [BMCVersionSet](#bmcversionset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `bmcSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | BMCSelector specifies a label selector to identify the BMCs to be selected. |  | Required: \{\} <br /> |
| `bmcVersionTemplate` _[BMCVersionTemplate](#bmcversiontemplate)_ | BMCVersionTemplate defines the template for the BMCVersion resource to be applied to the BMCs. |  | Required: \{\} <br /> |


#### BMCVersionSetStatus



BMCVersionSetStatus defines the observed state of BMCVersionSet.



_Appears in:_
- [BMCVersionSet](#bmcversionset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `fullyLabeledBMCs` _integer_ | FullyLabeledBMCs is the number of BMCs in the set. |  |  |
| `availableBMCVersion` _integer_ | AvailableBMCVersion is the number of BMCVersion resources currently created by the set. |  |  |
| `pendingBMCVersion` _integer_ | PendingBMCVersion is the total number of pending BMCVersion resources in the set. |  |  |
| `inProgressBMCVersion` _integer_ | InProgressBMCVersion is the total number of BMCVersion resources in the set that are currently in progress. |  |  |
| `completedBMCVersion` _integer_ | CompletedBMCVersion is the total number of completed BMCVersion resources in the set. |  |  |
| `failedBMCVersion` _integer_ | FailedBMCVersion is the total number of failed BMCVersion resources in the set. |  |  |


#### BMCVersionSpec



BMCVersionSpec defines the desired state of BMCVersion.



_Appears in:_
- [BMCVersion](#bmcversion)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) to upgrade to. |  | Optional: \{\} <br /> |
| `updatePolicy` _[UpdatePolicy](#updatepolicy)_ | UpdatePolicy indicates whether the server's upgrade service should bypass vendor update policies. |  | Optional: \{\} <br /> |
| `image` _[ImageSpec](#imagespec)_ | Image specifies the image to use to upgrade to the given version. |  | Required: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `serverMaintenanceRefs` _ObjectReference array_ | ServerMaintenanceRefs are references to ServerMaintenance objects that the controller has requested for the related servers. |  | Optional: \{\} <br /> |
| `bmcRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCRef is a reference to a specific BMC to apply BMC upgrade on. |  | Required: \{\} <br /> |


#### BMCVersionState

_Underlying type:_ _string_

BMCVersionState describes the current state of a BMCVersion.



_Appears in:_
- [BMCVersionStatus](#bmcversionstatus)

| Field | Description |
| --- | --- |
| `Pending` | BMCVersionStatePending specifies that the BMC upgrade is waiting.<br /> |
| `InProgress` | BMCVersionStateInProgress specifies that upgrading BMC is in progress.<br /> |
| `Completed` | BMCVersionStateCompleted specifies that the BMC upgrade maintenance has been completed.<br /> |
| `Failed` | BMCVersionStateFailed specifies that the BMC upgrade maintenance has failed.<br /> |


#### BMCVersionStatus



BMCVersionStatus defines the observed state of BMCVersion.



_Appears in:_
- [BMCVersion](#bmcversion)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[BMCVersionState](#bmcversionstate)_ | State represents the current state of the BMC configuration task. |  |  |
| `upgradeTask` _[Task](#task)_ | UpgradeTask contains the state of the upgrade task created by the BMC. |  |  |
| `failedAttempts` _integer_ | FailedAttempts is the number of automatic retry attempts made after failure. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the BMC version upgrade state. |  | Optional: \{\} <br /> |


#### BMCVersionTemplate



BMCVersionTemplate defines the desired BMC firmware version and upgrade parameters.



_Appears in:_
- [BMCVersionSetSpec](#bmcversionsetspec)
- [BMCVersionSpec](#bmcversionspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) to upgrade to. |  | Optional: \{\} <br /> |
| `updatePolicy` _[UpdatePolicy](#updatepolicy)_ | UpdatePolicy indicates whether the server's upgrade service should bypass vendor update policies. |  | Optional: \{\} <br /> |
| `image` _[ImageSpec](#imagespec)_ | Image specifies the image to use to upgrade to the given version. |  | Required: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |


#### CSRSubjectSpec



CSRSubjectSpec holds the X.509 subject fields to include in the generated CSR.



_Appears in:_
- [BMCCertificateSpec](#bmccertificatespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `organization` _string_ | Organization is the O field (e.g. "Example Corp"). |  | Optional: \{\} <br /> |
| `organizationalUnit` _string_ | OrganizationalUnit is the OU field. |  | Optional: \{\} <br /> |
| `country` _string_ | Country is the two-letter ISO 3166-1 C field (e.g. "DE"). |  | Optional: \{\} <br /> |
| `state` _string_ | State is the ST field (e.g. "Baden-Württemberg"). |  | Optional: \{\} <br /> |
| `city` _string_ | City is the L (locality) field (e.g. "Walldorf"). |  | Optional: \{\} <br /> |


#### FactoryAccount



FactoryAccount configures how the factory/default BMC account is handled once both
operator admin accounts (DualAccount) are proven and BMC.Spec.BMCSecretRef points at
an operator-owned credential.



_Appears in:_
- [BMCUserSetSpec](#bmcusersetspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `action` _[FactoryAccountAction](#factoryaccountaction)_ | Action specifies what to do with the factory account once both operator accounts are proven.<br />Rotate changes the password (risky if interrupted; opt-in only). Disable sets Enabled=false on<br />the BMC and, when RetainCredential is true (the default), stores a new random password in a<br />break-glass BMCSecret before disabling (idempotent, reversible, recommended for production).<br />None leaves the account untouched.<br />Defaults to Disable. | Disable | Enum: [Rotate Disable None] <br />Optional: \{\} <br /> |
| `userNames` _string array_ | UserNames is an explicit list of factory account usernames to act on.<br />When empty, the username is read from the BMCSecret referenced by<br />BMCUser.Status.BootstrapSecretRef (the credential the BMC shipped with). |  | Optional: \{\} <br /> |
| `retainCredential` _boolean_ | RetainCredential keeps the rotated password as an immutable BMCSecret<br />labelled baseboard.metal.ironcore.dev/credential-role=break-glass.<br />The secret is owned by the active OperatorAdmin BMCUser.<br />Defaults to true. | true | Optional: \{\} <br /> |
| `ignoreVendors` _string array_ | IgnoreVendors lists manufacturers (case-insensitive, matched against<br />BMC.Status.Manufacturer) for which factory account handling is skipped. |  | Optional: \{\} <br /> |


#### FactoryAccountAction

_Underlying type:_ _string_

FactoryAccountAction specifies what to do with the factory/default BMC account after bootstrap.

_Validation:_
- Enum: [Rotate Disable None]

_Appears in:_
- [FactoryAccount](#factoryaccount)

| Field | Description |
| --- | --- |
| `Rotate` | FactoryAccountActionRotate changes the factory account's password to a new random one.<br />The original password is retained as a break-glass BMCSecret when RetainCredential is true.<br />Use with caution: if the rotation is interrupted, the factory account may be left in an<br />inconsistent state. Prefer Disable for production environments.<br /> |
| `Disable` | FactoryAccountActionDisable disables the factory account on the BMC via Redfish<br />(sets Enabled=false). The account remains on the BMC but cannot be used to log in.<br />When RetainCredential is true (the default), a new random password is generated and<br />stored in a break-glass BMCSecret before the account is disabled, so the credential<br />is available for emergency re-enable. This is the safest option: it is idempotent,<br />reversible, and does not permanently remove the account.<br /> |
| `None` | FactoryAccountActionNone leaves the factory account completely untouched.<br />Use when the factory account is managed externally or should not be modified.<br /> |


#### RotationStrategy

_Underlying type:_ _string_

RotationStrategy determines how many BMCUser objects are created per BMC
and how rotation is executed.

_Validation:_
- Enum: [DualAccount SingleAccount]

_Appears in:_
- [BMCUserRotationSpec](#bmcuserrotationspec)
- [BMCUserSetSpec](#bmcusersetspec)

| Field | Description |
| --- | --- |
| `DualAccount` | RotationStrategyDualAccount creates two BMCUser objects per BMC.<br />The account being rotated is never the one currently in use,<br />eliminating any lockout window. Required for operator admin accounts.<br /> |
| `SingleAccount` | RotationStrategySingleAccount creates one BMCUser per BMC.<br />A narrow failure window exists between hardware password change and<br />Secret update. Acceptable for non-critical read-only accounts.<br /> |


#### WriteOnlyDriftPolicy

_Underlying type:_ _string_

WriteOnlyDriftPolicy controls how the operator responds when the ETag for a
resource that contains a write-only key changes.

Write-only fields (e.g. passwords) cannot be read back from the BMC, so the
operator cannot determine whether their values have drifted. The policy lets
the operator accept the risk of an undetected drift, or always re-apply when
an external write is detected (ETag changed), at the cost of a maintenance
cycle on the server.

Note: In conservative mode an externally changed write-only value
(e.g. a password changed directly on the BMC) will NOT be automatically
corrected unless the desired value in the referenced Secret is also changed.

_Validation:_
- Enum: [Conservative Strict]

_Appears in:_
- [BMCSettingsSpec](#bmcsettingsspec)

| Field | Description |
| --- | --- |
| `Conservative` | WriteOnlyDriftPolicyConservative (default) — if the desired value<br />fingerprint has not changed since the last apply, do not re-apply the<br />write-only key even when the ETag has changed.<br /> |
| `Strict` | WriteOnlyDriftPolicyStrict — re-apply write-only keys whenever the ETag<br />changes (external write detected), regardless of the desired value<br />fingerprint. No-op when the ETag is unchanged.<br /> |



## discovery.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the discovery.metal.ironcore.dev v1alpha1 API group.

### Resource Types
- [Metadata](#metadata)



#### BIOSInformation



BIOSInformation holds DMI BIOS information.



_Appears in:_
- [DMI](#dmi)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `vendor` _string_ |  |  | Optional: \{\} <br /> |
| `version` _string_ |  |  | Optional: \{\} <br /> |
| `date` _string_ |  |  | Optional: \{\} <br /> |


#### BlockDevice



BlockDevice describes a discovered block device.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `path` _string_ |  |  | Optional: \{\} <br /> |
| `name` _string_ |  |  | Optional: \{\} <br /> |
| `rotational` _boolean_ |  |  | Optional: \{\} <br /> |
| `removable` _boolean_ |  |  | Optional: \{\} <br /> |
| `readOnly` _boolean_ |  |  | Optional: \{\} <br /> |
| `vendor` _string_ |  |  | Optional: \{\} <br /> |
| `model` _string_ |  |  | Optional: \{\} <br /> |
| `serial` _string_ |  |  | Optional: \{\} <br /> |
| `wwid` _string_ |  |  | Optional: \{\} <br /> |
| `physicalBlockSize` _integer_ |  |  | Optional: \{\} <br /> |
| `logicalBlockSize` _integer_ |  |  | Optional: \{\} <br /> |
| `hWSectorSize` _integer_ |  |  | Optional: \{\} <br /> |
| `sizeBytes` _integer_ |  |  | Optional: \{\} <br /> |
| `numaNodeID` _integer_ |  |  | Optional: \{\} <br /> |


#### BoardInformation



BoardInformation holds DMI baseboard information.



_Appears in:_
- [DMI](#dmi)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `manufacturer` _string_ |  |  | Optional: \{\} <br /> |
| `product` _string_ |  |  | Optional: \{\} <br /> |
| `version` _string_ |  |  | Optional: \{\} <br /> |
| `serialNumber` _string_ |  |  | Optional: \{\} <br /> |
| `assetTag` _string_ |  |  | Optional: \{\} <br /> |


#### CPUInfo



CPUInfo holds information about a single CPU.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `id` _integer_ |  |  | Optional: \{\} <br /> |
| `totalCores` _integer_ |  |  | Optional: \{\} <br /> |
| `totalHardwareThreads` _integer_ |  |  | Optional: \{\} <br /> |
| `vendor` _string_ |  |  | Optional: \{\} <br /> |
| `model` _string_ |  |  | Optional: \{\} <br /> |
| `capabilities` _string array_ |  |  | Optional: \{\} <br /> |


#### DMI



DMI holds DMI/SMBIOS information of a system.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `biosInformation` _[BIOSInformation](#biosinformation)_ |  |  | Optional: \{\} <br /> |
| `systemInformation` _[SystemInformation](#systeminformation)_ |  |  | Optional: \{\} <br /> |
| `boardInformation` _[BoardInformation](#boardinformation)_ |  |  | Optional: \{\} <br /> |


#### LLDPInterface



LLDPInterface holds LLDP information of a single interface.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ |  |  | Optional: \{\} <br /> |
| `neighbors` _[LLDPNeighbor](#lldpneighbor) array_ |  |  | Optional: \{\} <br /> |


#### LLDPNeighbor



LLDPNeighbor describes a single LLDP neighbor.



_Appears in:_
- [LLDPInterface](#lldpinterface)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `chassisId` _string_ |  |  | Optional: \{\} <br /> |
| `portId` _string_ |  |  | Optional: \{\} <br /> |
| `portDescription` _string_ |  |  | Optional: \{\} <br /> |
| `systemName` _string_ |  |  | Optional: \{\} <br /> |
| `systemDescription` _string_ |  |  | Optional: \{\} <br /> |
| `mgmtIp` _string_ |  |  | Optional: \{\} <br /> |
| `capabilities` _string array_ |  |  | Optional: \{\} <br /> |
| `vlanId` _string_ |  |  | Optional: \{\} <br /> |


#### MemoryDevice



MemoryDevice describes a discovered memory device.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `size` _integer_ | SizeBytes is the memory device size in bytes. |  | Optional: \{\} <br /> |
| `deviceSet` _string_ |  |  | Optional: \{\} <br /> |
| `deviceLocator` _string_ |  |  | Optional: \{\} <br /> |
| `bankLocator` _string_ |  |  | Optional: \{\} <br /> |
| `memoryType` _string_ |  |  | Optional: \{\} <br /> |
| `speed` _string_ |  |  | Optional: \{\} <br /> |
| `vendor` _string_ |  |  | Optional: \{\} <br /> |
| `serialNumber` _string_ |  |  | Optional: \{\} <br /> |
| `assetTag` _string_ |  |  | Optional: \{\} <br /> |
| `partNumber` _string_ |  |  | Optional: \{\} <br /> |
| `configuredMemorySpeed` _string_ |  |  | Optional: \{\} <br /> |
| `minimumVoltage` _string_ |  |  | Optional: \{\} <br /> |
| `maximumVoltage` _string_ |  |  | Optional: \{\} <br /> |
| `configuredVoltage` _string_ |  |  | Optional: \{\} <br /> |


#### Metadata



Metadata is a pure data object holding the hardware inventory discovered
during the discovery boot of a Server. By convention a Metadata object is
named exactly like the Server it describes.
The payload fields mirror what the metalprobe agent posts to the registry.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `discovery.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `Metadata` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `timestamp` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | Timestamp is when the discovery data has been collected. |  | Optional: \{\} <br /> |
| `systemInfo` _[DMI](#dmi)_ | SystemInfo holds DMI/SMBIOS information about the system. |  | Optional: \{\} <br /> |
| `cpu` _[CPUInfo](#cpuinfo) array_ | CPU holds the discovered CPU information. |  | Optional: \{\} <br /> |
| `networkInterfaces` _[NetworkInterface](#networkinterface) array_ | NetworkInterfaces holds the discovered network interfaces. |  | Optional: \{\} <br /> |
| `lldp` _[LLDPInterface](#lldpinterface) array_ | LLDP holds the discovered LLDP interface information. |  | Optional: \{\} <br /> |
| `storage` _[BlockDevice](#blockdevice) array_ | Storage holds the discovered block devices. |  | Optional: \{\} <br /> |
| `memory` _[MemoryDevice](#memorydevice) array_ | Memory holds the discovered memory devices. |  | Optional: \{\} <br /> |
| `nics` _[NIC](#nic) array_ | NICs holds the discovered NIC details. |  | Optional: \{\} <br /> |
| `pciDevices` _[PCIDevice](#pcidevice) array_ | PCIDevices holds the discovered PCI devices. |  | Optional: \{\} <br /> |


#### NIC



NIC describes a discovered network interface card.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ |  |  | Optional: \{\} <br /> |
| `mac` _string_ |  |  | Optional: \{\} <br /> |
| `pciAddress` _string_ |  |  | Optional: \{\} <br /> |
| `speed` _string_ |  |  | Optional: \{\} <br /> |
| `linkModes` _string array_ |  |  | Optional: \{\} <br /> |
| `supportedPorts` _string array_ |  |  | Optional: \{\} <br /> |
| `firmwareVersion` _string_ |  |  | Optional: \{\} <br /> |


#### NetworkInterface



NetworkInterface describes a discovered network interface.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name is the name of the network interface. |  | Required: \{\} <br /> |
| `ipAddresses` _string array_ | IPAddresses is the list of IP addresses assigned to the interface. |  | Optional: \{\} <br /> |
| `macAddress` _string_ | MACAddress is the MAC address of the network interface. |  | Required: \{\} <br /> |
| `carrierStatus` _string_ | CarrierStatus is the operational carrier status of the interface. |  | Optional: \{\} <br /> |


#### PCIDevice



PCIDevice describes a discovered PCI device.



_Appears in:_
- [Metadata](#metadata)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `address` _string_ |  |  | Optional: \{\} <br /> |
| `vendor` _string_ |  |  | Optional: \{\} <br /> |
| `vendorID` _string_ |  |  | Optional: \{\} <br /> |
| `product` _string_ |  |  | Optional: \{\} <br /> |
| `productID` _string_ |  |  | Optional: \{\} <br /> |
| `numaNodeID` _integer_ |  |  | Optional: \{\} <br /> |


#### SystemInformation



SystemInformation holds DMI system information.



_Appears in:_
- [DMI](#dmi)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `manufacturer` _string_ |  |  | Optional: \{\} <br /> |
| `productName` _string_ |  |  | Optional: \{\} <br /> |
| `version` _string_ |  |  | Optional: \{\} <br /> |
| `serialNumber` _string_ |  |  | Optional: \{\} <br /> |
| `uuid` _string_ |  |  | Optional: \{\} <br /> |
| `skuNumber` _string_ |  |  | Optional: \{\} <br /> |
| `family` _string_ |  |  | Optional: \{\} <br /> |



## maintenance.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the maintenance v1alpha1 API group.

### Resource Types
- [ServerMaintenance](#servermaintenance)



#### ServerMaintenance



ServerMaintenance is the Schema for the ServerMaintenance API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `maintenance.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `ServerMaintenance` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[ServerMaintenanceSpec](#servermaintenancespec)_ |  |  |  |
| `status` _[ServerMaintenanceStatus](#servermaintenancestatus)_ |  |  |  |


#### ServerMaintenancePolicy

_Underlying type:_ _string_

ServerMaintenancePolicy specifies the maintenance policy to be enforced on the server.



_Appears in:_
- [BIOSSettingsSpec](#biossettingsspec)
- [BIOSSettingsTemplate](#biossettingstemplate)
- [BIOSVersionSpec](#biosversionspec)
- [BIOSVersionTemplate](#biosversiontemplate)
- [BMCSettingsSpec](#bmcsettingsspec)
- [BMCSettingsTemplate](#bmcsettingstemplate)
- [BMCVersionSpec](#bmcversionspec)
- [BMCVersionTemplate](#bmcversiontemplate)
- [FirmwareUpdateSpec](#firmwareupdatespec)
- [FirmwareUpdateTemplate](#firmwareupdatetemplate)
- [ServerMaintenanceSpec](#servermaintenancespec)
- [SettingsTemplate](#settingstemplate)
- [VersionTemplate](#versiontemplate)

| Field | Description |
| --- | --- |
| `OwnerApproval` | ServerMaintenancePolicyOwnerApproval specifies that the maintenance policy requires owner approval.<br /> |
| `Enforced` | ServerMaintenancePolicyEnforced specifies that the maintenance policy is enforced.<br /> |


#### ServerMaintenanceSpec



ServerMaintenanceSpec defines the desired state of a ServerMaintenance.



_Appears in:_
- [ServerMaintenance](#servermaintenance)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `policy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | Policy specifies the maintenance policy to be enforced on the server. |  | Enum: [OwnerApproval Enforced] <br />Required: \{\} <br /> |
| `serverRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | ServerRef is a reference to the server that is to be maintained. |  | Required: \{\} <br /> |
| `locatorLED` _[IndicatorLED](https://github.com/ironcore-dev/metal-operator/blob/main/docs/api-reference/api.md#indicatorled)_ | LocatorLED specifies the desired state of the server's locator LED during maintenance.<br />When maintenance ends, the locator LED is turned off. |  | Optional: \{\} <br /> |
| `priority` _integer_ | Priority determines ordering when multiple ServerMaintenance resources target the same server.<br />Higher values are processed first. If priorities are equal, older resources are processed first.<br />If omitted, priority is treated as 0. | 0 | Optional: \{\} <br /> |


#### ServerMaintenanceState

_Underlying type:_ _string_

ServerMaintenanceState specifies the current state of the server maintenance.



_Appears in:_
- [ServerMaintenanceStatus](#servermaintenancestatus)

| Field | Description |
| --- | --- |
| `Pending` | ServerMaintenanceStatePending specifies that the server maintenance is pending.<br /> |
| `InMaintenance` | ServerMaintenanceStateInMaintenance specifies that the server is in maintenance.<br /> |
| `Failed` | ServerMaintenanceStateFailed specifies that the server maintenance has failed.<br /> |


#### ServerMaintenanceStatus



ServerMaintenanceStatus defines the observed state of a ServerMaintenance.



_Appears in:_
- [ServerMaintenance](#servermaintenance)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[ServerMaintenanceState](#servermaintenancestate)_ | State specifies the current state of the server maintenance. |  |  |



## readiness.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the readiness v1alpha1 API group.

### Resource Types
- [ServerWiring](#serverwiring)



#### ExpectedInterface



ExpectedInterface defines the expected state of a server network interface.



_Appears in:_
- [ExpectedNetworkSpec](#expectednetworkspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `macAddress` _string_ | MACAddress is the MAC address of the interface and acts as the primary key. |  | Required: \{\} <br /> |
| `carrierStatus` _string_ | CarrierStatus is the expected operational carrier status (e.g. "up").<br />If omitted, carrier status is not checked. |  | Optional: \{\} <br /> |
| `neighbors` _[ExpectedNeighbor](#expectedneighbor) array_ | Neighbors lists the LLDP neighbors that must all be present on this interface.<br />If omitted or empty, neighbor presence is not checked. |  | Optional: \{\} <br /> |


#### ExpectedNeighbor



ExpectedNeighbor defines an expected LLDP neighbor on a network interface.



_Appears in:_
- [ExpectedInterface](#expectedinterface)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `systemName` _string_ | SystemName is the LLDP system name of the expected neighbor (e.g. switch hostname). |  | Required: \{\} <br /> |
| `portID` _string_ | PortID is the LLDP port identifier of the expected neighbor. |  | Required: \{\} <br /> |


#### ExpectedNetworkSpec



ExpectedNetworkSpec defines the expected network wiring for a server.



_Appears in:_
- [ServerWiringSpec](#serverwiringspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `interfaces` _[ExpectedInterface](#expectedinterface) array_ | Interfaces is the list of expected network interfaces, keyed by MAC address. |  | Optional: \{\} <br /> |


#### InterfaceMismatch



InterfaceMismatch describes a single wiring validation failure on a network interface.



_Appears in:_
- [ServerWiringStatus](#serverwiringstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `macAddress` _string_ | MACAddress is the MAC address of the interface that failed validation. |  |  |
| `reason` _string_ | Reason is a machine-readable token identifying the failure type. |  | Optional: \{\} <br /> |
| `message` _string_ | Message describes the mismatch. |  |  |


#### ServerWiring



ServerWiring is the Schema for the serverwirings API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `readiness.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `ServerWiring` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[ServerWiringSpec](#serverwiringspec)_ |  |  |  |
| `status` _[ServerWiringStatus](#serverwiringstatus)_ |  |  |  |


#### ServerWiringSpec



ServerWiringSpec defines the desired state of ServerWiring.



_Appears in:_
- [ServerWiring](#serverwiring)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serverRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | ServerRef references the cluster-scoped Server to validate. |  | Required: \{\} <br /> |
| `network` _[ExpectedNetworkSpec](#expectednetworkspec)_ | Network defines the expected network wiring for the server. |  | Optional: \{\} <br /> |


#### ServerWiringStatus



ServerWiringStatus defines the observed state of ServerWiring.



_Appears in:_
- [ServerWiring](#serverwiring)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `ready` _boolean_ | Ready is true when all expected interfaces and neighbors were found. | false |  |
| `mismatches` _[InterfaceMismatch](#interfacemismatch) array_ | Mismatches lists validation failures for the server. |  | Optional: \{\} <br /> |



## system.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the system v1alpha1 API group.

### Resource Types
- [BIOSSettings](#biossettings)
- [BIOSSettingsSet](#biossettingsset)
- [BIOSVersion](#biosversion)
- [BIOSVersionSet](#biosversionset)
- [FirmwareUpdate](#firmwareupdate)
- [FirmwareUpdateSet](#firmwareupdateset)



#### BIOSSettings



BIOSSettings is the Schema for the biossettings API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BIOSSettings` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BIOSSettingsSpec](#biossettingsspec)_ |  |  |  |
| `status` _[BIOSSettingsStatus](#biossettingsstatus)_ |  |  |  |


#### BIOSSettingsFlowState

_Underlying type:_ _string_

BIOSSettingsFlowState describes the state of a single settings-flow priority step.



_Appears in:_
- [BIOSSettingsFlowStatus](#biossettingsflowstatus)

| Field | Description |
| --- | --- |
| `Pending` | BIOSSettingsFlowStatePending specifies that the BIOS settings update for the current priority is pending.<br /> |
| `InProgress` | BIOSSettingsFlowStateInProgress specifies that the BIOS settings update for the current priority is in progress.<br /> |
| `Applied` | BIOSSettingsFlowStateApplied specifies that the BIOS settings for the current priority have been applied.<br /> |
| `Failed` | BIOSSettingsFlowStateFailed specifies that the BIOS settings update has failed.<br /> |


#### BIOSSettingsFlowStatus



BIOSSettingsFlowStatus describes the per-priority-step reconciliation state.



_Appears in:_
- [BIOSSettingsStatus](#biossettingsstatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `flowState` _[BIOSSettingsFlowState](#biossettingsflowstate)_ | State represents the current state of the BIOS settings update for the current priority. |  | Optional: \{\} <br /> |
| `name` _string_ | Name identifies the current priority settings from the spec. |  | Optional: \{\} <br /> |
| `priority` _integer_ | Priority identifies the settings priority from the spec. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the BIOSSettings's current Flowstate. |  | Optional: \{\} <br /> |
| `lastAppliedTime` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastAppliedTime represents the timestamp when the last setting was successfully applied. |  | Optional: \{\} <br /> |


#### BIOSSettingsSet



BIOSSettingsSet is the Schema for the biossettingssets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BIOSSettingsSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BIOSSettingsSetSpec](#biossettingssetspec)_ |  |  |  |
| `status` _[BIOSSettingsSetStatus](#biossettingssetstatus)_ |  |  |  |


#### BIOSSettingsSetSpec



BIOSSettingsSetSpec defines the desired state of BIOSSettingsSet.



_Appears in:_
- [BIOSSettingsSet](#biossettingsset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `biosSettingsTemplate` _[BIOSSettingsTemplate](#biossettingstemplate)_ | BIOSSettingsTemplate defines the template for the BIOSSettings resource to be applied to the servers. |  | Required: \{\} <br /> |
| `serverSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | ServerSelector specifies a label selector to identify the servers that are to be selected. |  | Required: \{\} <br /> |


#### BIOSSettingsSetStatus



BIOSSettingsSetStatus defines the observed state of BIOSSettingsSet.



_Appears in:_
- [BIOSSettingsSet](#biossettingsset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `fullyLabeledServers` _integer_ | FullyLabeledServers is the number of servers in the set. |  |  |
| `availableBIOSSettings` _integer_ | AvailableBIOSSettings is the number of BIOSSettings currently created by the set. |  |  |
| `pendingBIOSSettings` _integer_ | PendingBIOSSettings is the total number of pending BIOSSettings in the set. |  |  |
| `inProgressBIOSSettings` _integer_ | InProgressBIOSSettings is the total number of BIOSSettings in the set that are currently in progress. |  |  |
| `completedBIOSSettings` _integer_ | CompletedBIOSSettings is the total number of completed BIOSSettings in the set. |  |  |
| `failedBIOSSettings` _integer_ | FailedBIOSSettings is the total number of failed BIOSSettings in the set. |  |  |


#### BIOSSettingsSpec



BIOSSettingsSpec defines the desired state of BIOSSettings.



_Appears in:_
- [BIOSSettings](#biossettings)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) these settings apply to. |  | Optional: \{\} <br /> |
| `settingsFlow` _[SettingsFlowItem](#settingsflowitem) array_ | SettingsFlow contains the settings sequence to apply in the given order. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `variables` _[Variable](#variable) array_ | Variables is a list of variables that can be used in the settings for templating. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `serverMaintenanceRef` _[ObjectReference](#objectreference)_ | ServerMaintenanceRef is a reference to a ServerMaintenance object that BIOSSettings has requested for the referred server. |  | Optional: \{\} <br /> |
| `serverRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | ServerRef is a reference to a specific server to apply the BIOS settings on. |  | Required: \{\} <br /> |


#### BIOSSettingsState

_Underlying type:_ _string_

BIOSSettingsState specifies the current state of the BIOS Settings update.



_Appears in:_
- [BIOSSettingsStatus](#biossettingsstatus)

| Field | Description |
| --- | --- |
| `Pending` | BIOSSettingsStatePending specifies that the BIOS settings update is waiting.<br /> |
| `InProgress` | BIOSSettingsStateInProgress specifies that the BIOS settings update is in progress.<br /> |
| `Applied` | BIOSSettingsStateApplied specifies that the BIOS settings have been applied.<br /> |
| `Failed` | BIOSSettingsStateFailed specifies that the BIOS settings update has failed.<br /> |


#### BIOSSettingsStatus



BIOSSettingsStatus defines the observed state of BIOSSettings.



_Appears in:_
- [BIOSSettings](#biossettings)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[BIOSSettingsState](#biossettingsstate)_ | State represents the current state of the BIOS settings update. |  | Optional: \{\} <br /> |
| `flowState` _[BIOSSettingsFlowStatus](#biossettingsflowstatus) array_ | FlowState is a list of individual BIOSSettings operation flows. |  |  |
| `lastAppliedTime` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastAppliedTime represents the timestamp when the last setting was successfully applied. |  | Optional: \{\} <br /> |
| `failedAttempts` _integer_ | FailedAttempts is the number of automatic retry attempts made after failure. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the BIOSSettings's current state. |  | Optional: \{\} <br /> |


#### BIOSSettingsTemplate



BIOSSettingsTemplate defines the template for BIOS settings to be applied.



_Appears in:_
- [BIOSSettingsSetSpec](#biossettingssetspec)
- [BIOSSettingsSpec](#biossettingsspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) these settings apply to. |  | Optional: \{\} <br /> |
| `settingsFlow` _[SettingsFlowItem](#settingsflowitem) array_ | SettingsFlow contains the settings sequence to apply in the given order. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `variables` _[Variable](#variable) array_ | Variables is a list of variables that can be used in the settings for templating. |  | MaxItems: 64 <br />Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |


#### BIOSVersion



BIOSVersion is the Schema for the biosversions API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BIOSVersion` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BIOSVersionSpec](#biosversionspec)_ |  |  |  |
| `status` _[BIOSVersionStatus](#biosversionstatus)_ |  |  |  |


#### BIOSVersionSet



BIOSVersionSet is the Schema for the biosversionsets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `BIOSVersionSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[BIOSVersionSetSpec](#biosversionsetspec)_ |  |  |  |
| `status` _[BIOSVersionSetStatus](#biosversionsetstatus)_ |  |  |  |


#### BIOSVersionSetSpec



BIOSVersionSetSpec defines the desired state of BIOSVersionSet.



_Appears in:_
- [BIOSVersionSet](#biosversionset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serverSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | ServerSelector specifies a label selector to identify the servers that are to be selected. |  | Required: \{\} <br /> |
| `biosVersionTemplate` _[BIOSVersionTemplate](#biosversiontemplate)_ | BIOSVersionTemplate defines the template for the BIOSVersion resource to be applied to the servers. |  | Required: \{\} <br /> |


#### BIOSVersionSetStatus



BIOSVersionSetStatus defines the observed state of BIOSVersionSet.



_Appears in:_
- [BIOSVersionSet](#biosversionset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `fullyLabeledServers` _integer_ | FullyLabeledServers is the number of servers in the set. |  |  |
| `availableBIOSVersion` _integer_ | AvailableBIOSVersion is the number of BIOSVersion created by the set. |  |  |
| `pendingBIOSVersion` _integer_ | PendingBIOSVersion is the total number of pending BIOSVersion in the set. |  |  |
| `inProgressBIOSVersion` _integer_ | InProgressBIOSVersion is the total number of BIOSVersion resources in the set that are currently in progress. |  |  |
| `completedBIOSVersion` _integer_ | CompletedBIOSVersion is the total number of completed BIOSVersion in the set. |  |  |
| `failedBIOSVersion` _integer_ | FailedBIOSVersion is the total number of failed BIOSVersion in the set. |  |  |


#### BIOSVersionSpec



BIOSVersionSpec defines the desired state of BIOSVersion.



_Appears in:_
- [BIOSVersion](#biosversion)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) to upgrade to. |  | Optional: \{\} <br /> |
| `updatePolicy` _[UpdatePolicy](#updatepolicy)_ | UpdatePolicy indicates whether the server's upgrade service should bypass vendor update policies. |  | Optional: \{\} <br /> |
| `image` _[ImageSpec](#imagespec)_ | Image specifies the image to use to upgrade to the given version. |  | Required: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `serverMaintenanceRef` _[ObjectReference](#objectreference)_ | ServerMaintenanceRef is a reference to a ServerMaintenance object that the controller has requested for the referred server. |  | Optional: \{\} <br /> |
| `serverRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | ServerRef is a reference to a specific server to apply the BIOS upgrade on. |  | Required: \{\} <br /> |


#### BIOSVersionState

_Underlying type:_ _string_

BIOSVersionState describes the current state of a BIOSVersion.



_Appears in:_
- [BIOSVersionStatus](#biosversionstatus)

| Field | Description |
| --- | --- |
| `Pending` | BIOSVersionStatePending specifies that the BIOS upgrade is waiting.<br /> |
| `InProgress` | BIOSVersionStateInProgress specifies that upgrading BIOS is in progress.<br /> |
| `Completed` | BIOSVersionStateCompleted specifies that the BIOS upgrade has been completed.<br /> |
| `Failed` | BIOSVersionStateFailed specifies that the BIOS upgrade has failed.<br /> |


#### BIOSVersionStatus



BIOSVersionStatus defines the observed state of BIOSVersion.



_Appears in:_
- [BIOSVersion](#biosversion)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[BIOSVersionState](#biosversionstate)_ | State represents the current state of the BIOS upgrade task. |  | Optional: \{\} <br /> |
| `upgradeTask` _[Task](#task)_ | UpgradeTask contains the state of the Upgrade Task created by the BMC. |  | Optional: \{\} <br /> |
| `failedAttempts` _integer_ | FailedAttempts is the number of automatic retry attempts made after failure. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the BIOS version upgrade state. |  | Optional: \{\} <br /> |


#### BIOSVersionTemplate



BIOSVersionTemplate defines the desired BIOS firmware version and upgrade parameters.



_Appears in:_
- [BIOSVersionSetSpec](#biosversionsetspec)
- [BIOSVersionSpec](#biosversionspec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `version` _string_ | Version specifies the software version (e.g. BIOS, BMC) to upgrade to. |  | Optional: \{\} <br /> |
| `updatePolicy` _[UpdatePolicy](#updatepolicy)_ | UpdatePolicy indicates whether the server's upgrade service should bypass vendor update policies. |  | Optional: \{\} <br /> |
| `image` _[ImageSpec](#imagespec)_ | Image specifies the image to use to upgrade to the given version. |  | Required: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be applied on the server. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |


#### ComponentJobsSummary



ComponentJobsSummary tallies the current pass's per-component jobs (ComponentJobs) by
completion state, computed by the controller purely for observability (e.g. printcolumns);
controller logic drives off ComponentJobs directly rather than this summary.



_Appears in:_
- [DellFirmwareUpdateStatus](#dellfirmwareupdatestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `total` _integer_ | Total is the number of component jobs discovered so far in the current pass. |  | Optional: \{\} <br /> |
| `completed` _integer_ | Completed is the number of component jobs that finished successfully. |  | Optional: \{\} <br /> |
| `inProgress` _integer_ | InProgress is the number of component jobs that have not yet reached a terminal state. |  | Optional: \{\} <br /> |
| `failed` _integer_ | Failed is the number of component jobs that finished in a failed state. |  | Optional: \{\} <br /> |


#### DellCertificateVerificationPolicy

_Underlying type:_ _string_

DellCertificateVerificationPolicy controls whether iDRAC verifies the TLS certificate
presented by the repository share (HTTPS/CIFS) before connecting, or ignores certificate
warnings (e.g. self-signed/untrusted certificates). If unset, certificates are verified.



_Appears in:_
- [DellFirmwareRepository](#dellfirmwarerepository)

| Field | Description |
| --- | --- |
| `Verify` | DellCertificateVerificationPolicyVerify requires the share's TLS certificate to be valid<br />and trusted. This is the default behavior when the field is unset.<br /> |
| `Ignore` | DellCertificateVerificationPolicyIgnore instructs iDRAC to ignore certificate warnings<br />(e.g. self-signed or untrusted certificates) when connecting to the share.<br /> |


#### DellFirmwareRepository



DellFirmwareRepository describes the network share hosting Dell's update repository/catalog,
as consumed by DellSoftwareInstallationService.InstallFromRepository.



_Appears in:_
- [FirmwareUpdateSpec](#firmwareupdatespec)
- [FirmwareUpdateTemplate](#firmwareupdatetemplate)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `shareType` _[DellShareType](#dellsharetype)_ | ShareType is the type of network share hosting the repository. |  | Enum: [NFS CIFS HTTP HTTPS] <br />Required: \{\} <br /> |
| `address` _string_ | Address is the share's hostname or IP address (e.g. downloads.dell.com). |  | Optional: \{\} <br /> |
| `shareName` _string_ | ShareName is the network share name. Not required for HTTP/HTTPS catalogs. |  | Optional: \{\} <br /> |
| `catalogFile` _string_ | CatalogFile is the catalog file name within the share. Defaults to "Catalog.xml". |  | Optional: \{\} <br /> |
| `credentialsRef` _[SecretReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#secretreference-v1-core)_ | CredentialsRef references the credentials used to authenticate against the share, if required.<br />Must not be set when ShareType is HTTP. |  | Optional: \{\} <br /> |
| `rebootNeeded` _boolean_ | RebootNeeded, if true, allows the BMC to reboot the server to apply updates. |  | Optional: \{\} <br /> |
| `applyVersionPolicy` _[DellVersionApplyPolicy](#dellversionapplypolicy)_ | ApplyVersionPolicy controls whether packages already at the same version and/or older<br />than the currently installed version are applied. If unset, only genuine upgrades are applied. |  | Enum: [AllowSameVersion AllowDowngradeVersion AllowSameAndDowngradeVersion] <br />Optional: \{\} <br /> |
| `certificateVerification` _[DellCertificateVerificationPolicy](#dellcertificateverificationpolicy)_ | CertificateVerification controls whether iDRAC verifies the TLS certificate presented by<br />the repository share, or ignores certificate warnings (e.g. self-signed/untrusted<br />certificates). If unset, certificates are verified. |  | Enum: [Verify Ignore] <br />Optional: \{\} <br /> |


#### DellFirmwareUpdateStatus



DellFirmwareUpdateStatus contains status fields specific to Dell's repository-based firmware
update mechanism (DellSoftwareInstallationService.InstallFromRepository). Keeping these fields
vendor-namespaced (rather than flat on FirmwareUpdateStatus) mirrors DellFirmwareRepository in
the spec and leaves room for sibling vendor-specific status structs (e.g. for Fujitsu/Lenovo
image-based updates) to be added to FirmwareUpdateStatus without colliding field names.



_Appears in:_
- [FirmwareUpdateStatus](#firmwareupdatestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `checkJob` _[RepositoryJob](#repositoryjob)_ | CheckJob contains the state of the dry-run catalog-check job. |  | Optional: \{\} <br /> |
| `updateJob` _[RepositoryJob](#repositoryjob)_ | UpdateJob contains the state of the main apply job. |  | Optional: \{\} <br /> |
| `componentJobs` _[RepositoryJob](#repositoryjob) array_ | ComponentJobs contains the state of the per-component jobs spawned by the current pass's apply job. |  | Optional: \{\} <br /> |
| `componentJobsSummary` _[ComponentJobsSummary](#componentjobssummary)_ | ComponentJobsSummary tallies ComponentJobs by completion state. |  | Optional: \{\} <br /> |
| `baselineJobIDs` _string array_ | BaselineJobIDs contains the iDRAC job IDs present just before issuing the apply call for the<br />current pass, used to diff and discover newly spawned component jobs. A non-nil (possibly<br />empty) slice indicates the baseline has been captured for the current pass. |  | Optional: \{\} <br /> |


#### DellShareType

_Underlying type:_ _string_

DellShareType is the type of network share hosting the Dell update repository/catalog.



_Appears in:_
- [DellFirmwareRepository](#dellfirmwarerepository)

| Field | Description |
| --- | --- |
| `NFS` |  |
| `CIFS` |  |
| `HTTP` |  |
| `HTTPS` |  |


#### DellVersionApplyPolicy

_Underlying type:_ _string_

DellVersionApplyPolicy controls whether Dell's InstallFromRepository job applies packages
that are already at the same version and/or older than the currently installed version.
If unset, only genuine upgrades (newer than the installed version) are applied.



_Appears in:_
- [DellFirmwareRepository](#dellfirmwarerepository)

| Field | Description |
| --- | --- |
| `AllowSameVersion` | DellVersionApplyPolicyAllowSameVersion re-applies packages already at the same version.<br /> |
| `AllowDowngradeVersion` | DellVersionApplyPolicyAllowDowngradeVersion allows applying packages older than the currently installed version.<br /> |
| `AllowSameAndDowngradeVersion` | DellVersionApplyPolicyAllowSameAndDowngradeVersion allows both re-applying same-version packages and downgrades.<br /> |


#### FirmwareUpdate



FirmwareUpdate is the Schema for the firmwareupdates API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `FirmwareUpdate` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[FirmwareUpdateSpec](#firmwareupdatespec)_ |  |  |  |
| `status` _[FirmwareUpdateStatus](#firmwareupdatestatus)_ |  |  |  |


#### FirmwareUpdateSet



FirmwareUpdateSet is the Schema for the firmwareupdatesets API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `system.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `FirmwareUpdateSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[FirmwareUpdateSetSpec](#firmwareupdatesetspec)_ |  |  |  |
| `status` _[FirmwareUpdateSetStatus](#firmwareupdatesetstatus)_ |  |  |  |


#### FirmwareUpdateSetSpec



FirmwareUpdateSetSpec defines the desired state of FirmwareUpdateSet.



_Appears in:_
- [FirmwareUpdateSet](#firmwareupdateset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serverSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | ServerSelector specifies a label selector to identify the servers that are to be selected. |  | Required: \{\} <br /> |
| `firmwareUpdateTemplate` _[FirmwareUpdateTemplate](#firmwareupdatetemplate)_ | FirmwareUpdateTemplate defines the template for the FirmwareUpdate resource to be applied to the servers.<br />Its ttlSecondsAfterFinished field, if set, causes this FirmwareUpdateSet to be deleted that<br />many seconds after all of its owned FirmwareUpdates have reached the Completed state (it is<br />not propagated to the owned FirmwareUpdates themselves). See FirmwareUpdateTemplate for details. |  | Required: \{\} <br /> |


#### FirmwareUpdateSetStatus



FirmwareUpdateSetStatus defines the observed state of FirmwareUpdateSet.



_Appears in:_
- [FirmwareUpdateSet](#firmwareupdateset)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `fullyLabeledServers` _integer_ | FullyLabeledServers is the number of servers in the set. |  |  |
| `availableFirmwareUpdate` _integer_ | AvailableFirmwareUpdate is the number of FirmwareUpdate resources currently created by the set. |  |  |
| `pendingFirmwareUpdate` _integer_ | PendingFirmwareUpdate is the total number of pending FirmwareUpdate resources in the set. |  |  |
| `inProgressFirmwareUpdate` _integer_ | InProgressFirmwareUpdate is the total number of FirmwareUpdate resources in the set that are currently in progress. |  |  |
| `completedFirmwareUpdate` _integer_ | CompletedFirmwareUpdate is the total number of completed FirmwareUpdate resources in the set. |  |  |
| `failedFirmwareUpdate` _integer_ | FailedFirmwareUpdate is the total number of failed FirmwareUpdate resources in the set. |  |  |


#### FirmwareUpdateSpec



FirmwareUpdateSpec defines the desired state of FirmwareUpdate.



_Appears in:_
- [FirmwareUpdate](#firmwareupdate)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `dellRepository` _[DellFirmwareRepository](#dellfirmwarerepository)_ | DellRepository describes the network share hosting the Dell update repository/catalog. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be enforced on the server. |  | Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `progressDeadlineSeconds` _integer_ | ProgressDeadlineSeconds is the maximum time in seconds to wait without observable forward<br />progress before the update is marked Failed. Defaults to 3600 (1 hour). | 3600 | Optional: \{\} <br /> |
| `ttlSecondsAfterFinished` _integer_ | TTLSecondsAfterFinished, if set, causes the FirmwareUpdate to be deleted that many seconds<br />after it reaches Completed state. Failed objects are retained for operator inspection.<br />When set via a FirmwareUpdateSet's firmwareUpdateTemplate, this value is not propagated to<br />the owned FirmwareUpdate children themselves (they are never auto-deleted individually);<br />instead the FirmwareUpdateSet reads it directly from its own template to delete itself once<br />all of its owned FirmwareUpdates have reached Completed. |  | Optional: \{\} <br /> |
| `serverRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | ServerRef is a reference to a specific server to apply the firmware update on. |  | Required: \{\} <br /> |


#### FirmwareUpdateState

_Underlying type:_ _string_

FirmwareUpdateState describes the current state of a FirmwareUpdate.



_Appears in:_
- [FirmwareUpdateStatus](#firmwareupdatestatus)

| Field | Description |
| --- | --- |
| `Pending` | FirmwareUpdateStatePending specifies that the firmware update is waiting.<br /> |
| `InProgress` | FirmwareUpdateStateInProgress specifies that the firmware update is in progress.<br /> |
| `Completed` | FirmwareUpdateStateCompleted specifies that the firmware update has been completed.<br /> |
| `Failed` | FirmwareUpdateStateFailed specifies that the firmware update has failed.<br /> |


#### FirmwareUpdateStatus



FirmwareUpdateStatus defines the observed state of FirmwareUpdate.



_Appears in:_
- [FirmwareUpdate](#firmwareupdate)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `state` _[FirmwareUpdateState](#firmwareupdatestate)_ | State represents the current state of the firmware update. |  | Optional: \{\} <br /> |
| `serverMaintenanceRef` _[ObjectReference](#objectreference)_ | ServerMaintenanceRef is a reference to the ServerMaintenance object the controller created for this update. |  | Optional: \{\} <br /> |
| `dellStatus` _[DellFirmwareUpdateStatus](#dellfirmwareupdatestatus)_ | DellStatus contains status fields specific to Dell's repository-based firmware update<br />mechanism. Populated only when Spec.DellRepository is set. |  | Optional: \{\} <br /> |
| `lastProgressTime` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastProgressTime records the last time the controller observed forward progress.<br />Used together with ProgressDeadlineSeconds to detect stalled updates. |  | Optional: \{\} <br /> |
| `passCount` _integer_ | PassCount is the number of check->apply->track->recheck passes completed so far. |  | Optional: \{\} <br /> |
| `failedAttempts` _integer_ | FailedAttempts is the number of automatic retry attempts made after failure. |  | Optional: \{\} <br /> |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  | Optional: \{\} <br /> |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#condition-v1-meta) array_ | Conditions represents the latest available observations of the firmware update state. |  | Optional: \{\} <br /> |


#### FirmwareUpdateTemplate



FirmwareUpdateTemplate defines the desired firmware update parameters.



_Appears in:_
- [FirmwareUpdateSetSpec](#firmwareupdatesetspec)
- [FirmwareUpdateSpec](#firmwareupdatespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `dellRepository` _[DellFirmwareRepository](#dellfirmwarerepository)_ | DellRepository describes the network share hosting the Dell update repository/catalog. |  | Optional: \{\} <br /> |
| `serverMaintenancePolicy` _[ServerMaintenancePolicy](#servermaintenancepolicy)_ | ServerMaintenancePolicy is a maintenance policy to be enforced on the server. |  | Optional: \{\} <br /> |
| `retryPolicy` _[RetryPolicy](#retrypolicy)_ | RetryPolicy defines the retry behavior for automatic retries on transient failures. |  | Optional: \{\} <br /> |
| `readinessGates` _ConditionRequirement array_ | ReadinessGates is a list of Server conditions that must be satisfied before the<br />controller starts applying this resource. Semantics mirror Kubernetes<br />Pod.Spec.ReadinessGates: every listed condition type must be present on the related<br />Server(s) with the required status. |  | Optional: \{\} <br /> |
| `completionConditionType` _string_ | CompletionConditionType, if set, is the condition Type patched (status True) onto the<br />related Server(s) once this resource reaches its terminal success state. Downstream<br />resources can reference this Type in their own ReadinessGates to build a manual<br />sequence across resources.<br />Immutable once set: it can be patched from empty to a value, but not changed or cleared<br />afterwards. |  | MaxLength: 316 <br />Pattern: `^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$` <br />Optional: \{\} <br /> |
| `progressDeadlineSeconds` _integer_ | ProgressDeadlineSeconds is the maximum time in seconds to wait without observable forward<br />progress before the update is marked Failed. Defaults to 3600 (1 hour). | 3600 | Optional: \{\} <br /> |
| `ttlSecondsAfterFinished` _integer_ | TTLSecondsAfterFinished, if set, causes the FirmwareUpdate to be deleted that many seconds<br />after it reaches Completed state. Failed objects are retained for operator inspection.<br />When set via a FirmwareUpdateSet's firmwareUpdateTemplate, this value is not propagated to<br />the owned FirmwareUpdate children themselves (they are never auto-deleted individually);<br />instead the FirmwareUpdateSet reads it directly from its own template to delete itself once<br />all of its owned FirmwareUpdates have reached Completed. |  | Optional: \{\} <br /> |


#### RepositoryJob



RepositoryJob represents a Dell iDRAC job resource tracking a repository-based firmware
operation. State is intentionally a plain string mirroring bmc.DellJob.



_Appears in:_
- [DellFirmwareUpdateStatus](#dellfirmwareupdatestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `jobID` _string_ |  |  | Optional: \{\} <br /> |
| `name` _string_ |  |  | Optional: \{\} <br /> |
| `jobType` _string_ |  |  | Optional: \{\} <br /> |
| `state` _string_ |  |  | Optional: \{\} <br /> |
| `message` _string_ |  |  | Optional: \{\} <br /> |
| `percentComplete` _integer_ |  |  | Optional: \{\} <br /> |



## vendorconsole.metal.ironcore.dev/v1alpha1

Package v1alpha1 contains API Schema definitions for the vendorconsole v1alpha1 API group.

### Resource Types
- [Console](#console)



#### Console



Console is the Schema for the consoles API.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `vendorconsole.metal.ironcore.dev/v1alpha1` | | |
| `kind` _string_ | `Console` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[ConsoleSpec](#consolespec)_ |  |  |  |
| `status` _[ConsoleStatus](#consolestatus)_ |  |  |  |


#### ConsoleConnection



ConsoleConnection describes how to reach the server management console.



_Appears in:_
- [ConsoleSpec](#consolespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `url` _string_ | URL is the URL of the server management console. |  | Required: \{\} <br /> |
| `insecureSkipTLSVerify` _boolean_ | InsecureSkipTLSVerify disables TLS certificate verification when<br />communicating with the management console. This should only be used for<br />consoles that present self-signed or otherwise untrusted certificates. | false | Optional: \{\} <br /> |


#### ConsoleSpec



ConsoleSpec defines the desired state of Console.



_Appears in:_
- [Console](#console)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serverSelector` _[LabelSelector](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#labelselector-v1-meta)_ | ServerSelector specifies a label selector to identify the servers that are to be selected. |  | Required: \{\} <br /> |
| `connection` _[ConsoleConnection](#consoleconnection)_ | Connection contains the console endpoint and transport-security settings. |  | Required: \{\} <br /> |
| `manufacturer` _[Manufacturer](#manufacturer)_ | Manufacturer is the manufacturer of the server management console (e.g., "Dell", "HPE", "Lenovo"). |  |  |
| `bmcCredentialSecretRef` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#localobjectreference-v1-core)_ | BMCCredentialSecretRef references the secret containing BMC credentials. |  |  |


#### ConsoleStatus



ConsoleStatus defines the observed state of Console.



_Appears in:_
- [Console](#console)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `managedServers` _integer_ | ManagedServers number of managed servers. |  |  |
| `unmanagedServers` _integer_ | UnmanagedServers number of unmanaged servers. |  |  |
| `totalServers` _integer_ | TotalServers total number of servers. |  |  |
| `pendingOperations` _[PendingOperation](#pendingoperation) array_ | PendingOperations tracks in-flight vendor operations. |  |  |


#### JobStatus

_Underlying type:_ _string_

JobStatus defines the status of a vendor operation.



_Appears in:_
- [PendingOperation](#pendingoperation)

| Field | Description |
| --- | --- |
| `Pending` | JobStatusPending indicates the operation has been queued but not started.<br /> |
| `Running` | JobStatusRunning indicates the operation is in progress.<br /> |
| `Completed` | JobStatusCompleted indicates the operation completed successfully.<br /> |
| `Failed` | JobStatusFailed indicates the operation failed.<br /> |
| `TimedOut` | JobStatusTimedOut indicates the operation exceeded the timeout period.<br /> |


#### OperationType

_Underlying type:_ _string_

OperationType defines the type of vendor operation.



_Appears in:_
- [PendingOperation](#pendingoperation)

| Field | Description |
| --- | --- |
| `Import` | OperationTypeImport represents importing a server into the console.<br /> |
| `Remove` | OperationTypeRemove represents removing a server from the console.<br /> |


#### PendingOperation



PendingOperation tracks an in-flight vendor operation.



_Appears in:_
- [ConsoleStatus](#consolestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `serverName` _string_ | ServerName is the name of the Server resource. |  |  |
| `hostname` _string_ | Hostname is the DNS name used for the server in the vendor console. |  |  |
| `ip` _string_ | IP is the BMC IP address of the server. |  |  |
| `operationType` _[OperationType](#operationtype)_ | OperationType is the type of operation (Import or Remove). |  |  |
| `jobId` _string_ | JobID is the vendor-specific job identifier for tracking. |  |  |
| `status` _[JobStatus](#jobstatus)_ | Status is the current status of the operation. |  |  |
| `startTime` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | StartTime is when the operation was initiated. |  |  |
| `lastChecked` _[Time](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#time-v1-meta)_ | LastChecked is when the job status was last polled. |  |  |
| `retryCount` _integer_ | RetryCount tracks how many times the operation has been retried. |  |  |
| `message` _string_ | Message provides human-readable status information. |  |  |


