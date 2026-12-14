# Console

A `Console` connects selected metal-operator `Server` objects to a vendor management console. The namespaced resource defines the server selector, console endpoint, manufacturer, TLS behavior, and credential Secret reference.

Normal reconciliation compares selected servers with those already registered in the console and starts vendor-specific import operations for missing servers. It does not remove imported servers that stop matching the selector, so remove those manually from the console. Console deletion is not a reliable cleanup mechanism because the controller has no finalizer; remove all imported servers manually before deleting the `Console`, including servers that still match its selector, unless the controller gains a reliable cleanup mechanism. Asynchronous import jobs are tracked in `status.pendingOperations`, while managed, unmanaged, and selected server counts appear in the remaining status fields.

The Secret referenced by `bmcCredentialSecretRef` must be in the `Console` namespace and contain `username` and `password` keys for the vendor console connection. The controller can update its `token` key when the vendor client issues a token. Keep `insecureSkipTLSVerify` disabled unless the console certificate cannot be verified through normal trust configuration.

## Example manifest

```yaml
apiVersion: vendorconsole.metal.ironcore.dev/v1alpha1
kind: Console
metadata:
  name: console-sample
  namespace: metal-servers
spec:
  serverSelector:
    matchLabels:
      metal.ironcore.dev/Manufacturer: Dell
  manufacturer: Dell Inc.
  connection:
    url: https://openmanage.example.com
    insecureSkipTLSVerify: false
  bmcCredentialSecretRef:
    name: openmanage-credentials
```
