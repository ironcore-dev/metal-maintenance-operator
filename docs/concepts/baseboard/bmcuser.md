# BMCUser

A `BMCUser` manages one user account on a referenced BMC, including its Redfish role and corresponding credential Secret. If `bmcSecretRef` is omitted, the operator generates a manufacturer-compatible password and records the effective Secret in status.

The cluster-scoped resource supports scheduled password rotation. Each rotation creates a `BMCUserRotation`; new credentials are verified with a live connection test before they are promoted. `rotationHistoryLimit` controls how many completed rotation records remain.

`type` distinguishes a regular `ServiceAccount` (the default) from an `OperatorAdmin` credential used by the operator itself. Operator admin accounts use dual-account rotation and update the referenced BMC's active credential only after verification. `deletionPolicy` determines whether deleting the Kubernetes object also deletes the hardware account. When the field is omitted, `OperatorAdmin` users retain the hardware account and `ServiceAccount` users delete it.

## Example manifest

```yaml
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCUser
metadata:
  name: redfish-exporter
spec:
  userName: redfish-exporter
  roleID: ReadOnly
  description: Read-only monitoring account
  type: ServiceAccount
  rotationPeriod: 720h0m0s
  rotationHistoryLimit: 10
  deletionPolicy: Delete
  bmcRef:
    name: bmc-sample
```
