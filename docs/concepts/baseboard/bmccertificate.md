# BMCCertificate

A `BMCCertificate` manages the TLS certificate for one referenced BMC. The controller creates a Kubernetes CertificateSigningRequest (CSR), retrieves the signed certificate, installs it on the BMC, and waits for any required manager reset. It tracks the installed certificate's expiry and starts renewal during the configured renewal window.

The resource is cluster-scoped. `signerName` is required and external approval is required by default. `CSRCreated` means the CSR is pending or has not been signed yet. Configure an external signer to handle the chosen name and approve the CSR; otherwise the resource remains in that state without a signed certificate. If an external approver denies the CSR or marks it failed, `status.state` becomes `Failed`. Enable `autoApprove` only in an isolated, trusted environment where the operator may approve its own CSR using the built-in `metal.ironcore.dev/bmc-https` signer name.

Certificate installation currently requires a BMC vendor that implements the operator's certificate-manager interface; the API identifies Fujitsu iRMC as the supported implementation. For an unsupported manufacturer, reconciliation returns an error and does not set `status.state` to `Failed`.

## Example manifest

```yaml
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCCertificate
metadata:
  name: bmccertificate-sample
spec:
  bmcRef:
    name: endpoint-sample
  commonName: bmc.example.com
  dnsNames:
    - bmc.example.com
  ipAddresses:
    - "10.0.0.1"
  signerName: clusterissuers.cert-manager.io/metal-bmc-issuer
  renewalWindow: 720h
  csrSubject:
    organization: Example Corp
    country: DE
    state: Baden-Württemberg
    city: Walldorf
```
