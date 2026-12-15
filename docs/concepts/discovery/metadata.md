# Metadata

A `Metadata` object stores the hardware inventory discovered for one metal-operator `Server`. By convention, its name exactly matches the server name and it is created in the configured discovery namespace.

This namespaced resource is a pure data object: inventory fields live directly on the object, with no `spec` or `status`. The discovery controller writes the collection timestamp and available DMI/SMBIOS, CPU, network-interface, LLDP, storage, memory, NIC, and PCI-device data after receiving a fresh report from the discovery probe.

The object remains available to consumers after the temporary discovery claim is removed. For example, `ServerWiring` uses its network and LLDP data to validate physical cabling. The example shows a deliberately small inventory; real discovery reports can contain all supported collections.

## Example manifest

```yaml
apiVersion: discovery.metal.ironcore.dev/v1alpha1
kind: Metadata
metadata:
  name: node-0
  namespace: metal-servers
timestamp: "2026-01-01T00:00:00Z"
systemInfo:
  systemInformation:
    manufacturer: ExampleCorp
    productName: EX-1000
    uuid: 550e8400-e29b-41d4-a716-446655440000
networkInterfaces:
  - name: eth0
    macAddress: 00:11:22:33:44:55
    ipAddresses:
      - 10.0.0.1
```
