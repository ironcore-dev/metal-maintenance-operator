# BMCUserRotation

A `BMCUserRotation` represents one password-rotation event for a `BMCUser`. The user controller normally creates this cluster-scoped resource when a rotation period expires, rotation is explicitly requested, the observed `PasswordExpiration` is already in the past, or factory-account bootstrap requires it. For period-based rotation, the controller requeues for the remaining interval; it does not schedule a separate reconciliation specifically at `PasswordExpiration`.

The spec is immutable and identifies the target `BMCUser` plus the rotation strategy:

- `DualAccount` preserves access through the peer administrator account while rotating the selected account.
- `SingleAccount` rotates the account directly. The new Secret is promoted only after its credential passes a live connection test. If that test fails and is retried after the hardware password changed, `spec.bmcSecretRef` can continue pointing at the old Secret until promotion succeeds. Consumers reading it can therefore use an outdated credential even though the BMC already requires the new one.

Status records the trigger, phase, completion time, replacement Secret on success, connection-test retries, conditions, and diagnostic message. Completed objects are retained according to the owning `BMCUser`'s `rotationHistoryLimit`.

The manifest below illustrates the resource shape; rotations are normally created by the controller rather than applied directly.

## Example manifest

```yaml
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCUserRotation
metadata:
  name: redfish-exporter-rotation-1
spec:
  bmcUserRef:
    name: redfish-exporter
  type: SingleAccount
```
