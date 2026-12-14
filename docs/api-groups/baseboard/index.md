# Baseboard API Group

The `baseboard.metal.ironcore.dev/v1alpha1` group manages Baseboard Management Controllers (BMCs): their configuration, firmware, TLS certificates, and user credentials.

Single-resource kinds reconcile one referenced BMC. `*Set` kinds select multiple BMCs and create or manage the corresponding child resources. Credential resources coordinate Kubernetes `Secret` objects with accounts on the physical BMC and verify new credentials before promoting them for operator use.

All resources in this group are cluster-scoped.

## Resource types

- [BMCCertificate](../../concepts/baseboard/bmccertificate.md) issues, installs, and renews TLS certificates on a BMC.
- [BMCSettings](../../concepts/baseboard/bmcsettings.md) applies desired configuration to one BMC.
- [BMCSettingsSet](../../concepts/baseboard/bmcsettingsset.md) applies a settings template to selected BMCs.
- [BMCUser](../../concepts/baseboard/bmcuser.md) manages one BMC account, its credential Secret, and optional password rotation.
- [BMCUserRotation](../../concepts/baseboard/bmcuserrotation.md) records one immutable password-rotation event for a `BMCUser`.
- [BMCUserSet](../../concepts/baseboard/bmcuserset.md) onboards and rotates account sets across selected BMCs.
- [BMCVersion](../../concepts/baseboard/bmcversion.md) upgrades one BMC to a specified firmware version.
- [BMCVersionSet](../../concepts/baseboard/bmcversionset.md) rolls a firmware version out to selected BMCs.
