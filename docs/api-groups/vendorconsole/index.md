# Vendor Console API Group

The `vendorconsole.metal.ironcore.dev/v1alpha1` group integrates bare-metal inventory with vendor-specific management consoles.

A `Console` selects metal-operator `Server` objects and reconciles their registration with the configured console endpoint. The controller tracks asynchronous import operations, exposes managed and unmanaged server counts, and retains pending-operation details while vendor import jobs are running.

## Resource types

- [Console](../../concepts/vendorconsole/console.md) configures one namespaced connection to a vendor management console and selects the servers it manages.
