# Maintenance API Group

The `maintenance.metal.ironcore.dev/v1alpha1` group coordinates exclusive maintenance access to physical servers.

Other controllers create `ServerMaintenance` resources before changing BIOS/BMC settings or firmware. The maintenance controller orders competing requests, applies the requested approval policy, and works with metal-operator to move the server into and out of maintenance. Deleting the resource completes that maintenance window and allows the next pending request to proceed.

## Resource types

- [ServerMaintenance](../../concepts/maintenance/servermaintenance.md) represents one namespaced maintenance window for a server, including its policy, priority, and optional locator LED. Approval is recorded through the approval label on the associated metal-operator `ServerClaim`, not through a field on `ServerMaintenance`.
