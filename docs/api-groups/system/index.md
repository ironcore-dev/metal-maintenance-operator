# System API Group

The `system.metal.ironcore.dev/v1alpha1` group manages server-level BIOS configuration and firmware updates.

`BIOSSettings` and `BIOSVersion` target one server, while their `*Set` variants select servers and manage one child resource per selected server. Settings resources converge configuration values; version resources apply a specific firmware image. `FirmwareUpdate` and `FirmwareUpdateSet` provide repository-based Dell firmware updates.

BIOS settings/version resources are cluster-scoped. Firmware update resources are namespaced.

## Resource types

- [BIOSSettings](../../concepts/system/biossettings.md) applies desired BIOS settings to one server.
- [BIOSSettingsSet](../../concepts/system/biossettingsset.md) applies a BIOS settings template to selected servers.
- [BIOSVersion](../../concepts/system/biosversion.md) upgrades one server to a specified BIOS version.
- [BIOSVersionSet](../../concepts/system/biosversionset.md) rolls a BIOS version out to selected servers.
- [FirmwareUpdate](../../concepts/system/firmwareupdate.md) performs a repository-based firmware update on one server.
- [FirmwareUpdateSet](../../concepts/system/firmwareupdateset.md) manages firmware updates for selected servers.

For ordering these operations across resources, see [Readiness Gates](../../concepts/readiness-gates.md).
