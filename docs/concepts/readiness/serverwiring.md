# ServerWiring

A `ServerWiring` declares the expected network wiring for one metal-operator `Server` and validates it against the server's discovery `Metadata`.

Each expected interface is identified by MAC address. Validation can optionally require a particular carrier state and one or more LLDP neighbors, each identified by switch system name and port ID. MAC matching is case-insensitive. Every declared neighbor must be present for the interface to pass.

The namespaced resource reports `ready` and detailed `mismatches` in status and writes a `NetworkReady` condition to the referenced `Server`. Missing discovery data, missing interfaces, unexpected carrier state, and missing neighbors all produce failures. An empty interface list requires no network checks and results in a ready condition. Deleting the `ServerWiring` removes its `NetworkReady` condition from the server.

## Example manifest

```yaml
apiVersion: readiness.metal.ironcore.dev/v1alpha1
kind: ServerWiring
metadata:
  name: serverwiring-sample
  namespace: metal-servers
spec:
  serverRef:
    name: server-sample
  network:
    interfaces:
      - macAddress: "aa:bb:cc:dd:ee:ff"
        carrierStatus: up
        neighbors:
          - systemName: spine-01
            portID: Ethernet1/1
```
