# Discovery API Group

The `discovery.metal.ironcore.dev/v1alpha1` group stores hardware inventory collected during an optional discovery boot.

For a server carrying metal-operator's `Undiscovered` taint, the discovery controller starts a probe through a temporary claim. The probe reports DMI/SMBIOS, CPU, network, LLDP, storage, memory, and PCI data. The controller persists that report as `Metadata`, marks the server `Discovered`, and removes the temporary discovery resources.

`Metadata` is a namespaced data object rather than a desired-state controller API. Other consumers, including `ServerWiring`, can use the recorded inventory without accessing the discovery registry.

## Resource types

- [Metadata](../../concepts/discovery/metadata.md) contains the hardware inventory collected for one server.
