# Install with Helm

## Prerequisites

- A Kubernetes cluster and `kubectl` configured with permission to install CRDs and cluster-wide RBAC.
- Metal-operator and its CRDs installed separately.
- Helm 3.
- Access to the manager and sanitizer images from the cluster.
- A DNS name, ingress controller, and trusted TLS setup if sanitization callbacks arrive through an ingress.

The chart installs MMO, not metal-operator. Cert-manager integration, admission webhooks, Prometheus ServiceMonitors, ingress, and network policies are disabled by default.

## Configure values

Start from `dist/chart/values.yaml` and create a local values file. Avoid local plaintext credential files in version control; use Kubernetes Secrets and the chart’s existing secret integration where appropriate.

A minimal remote-image installation typically overrides the manager repository, since the source chart’s local default is `controller`:

```yaml
manager:
  image:
    repository: ghcr.io/ironcore-dev/metal-maintenance-operator-controller-manager
    tag: main

sanitization:
  namespace: metal-maintenance-sanitization
  image: ghcr.io/ironcore-dev/sanitizer:<release-tag-or-digest>
  reportBaseURL: https://metal-maintenance-operator.example.com/sanitizations

ingress:
  enabled: true
  domain: metal-maintenance-operator.example.com
  port: 8082
  tls: true
```

Substitute real image tags/digests and your own DNS name. The chart creates the Service and Ingress, but your ingress controller, DNS record, and TLS certificate must be managed appropriately for that controller. The TLS secret name rendered by the chart is `tls-<chart-fullname>`.

The sanitizer refuses to send its bearer token over plain HTTP. The source chart’s default `sanitization.reportBaseURL` is an in-cluster HTTP example; replace it with a reachable HTTPS URL before relying on sanitization callbacks. Include `/sanitizations` in the base URL because the chart's ingress forwards paths unchanged and MMO appends the attempt UUID to that route.

## Install from a checkout

```sh
git clone https://github.com/ironcore-dev/metal-maintenance-operator.git
cd metal-maintenance-operator
helm upgrade --install metal-maintenance-operator ./dist/chart \
  --namespace metal-maintenance-operator-system \
  --create-namespace \
  -f /path/to/mmo-values.yaml
```

Using `upgrade --install` also works for later upgrades. CRDs are installed by default and retained on uninstall because `crd.enabled=true` and `crd.keep=true`.

The Makefile provides an equivalent convenience target:

```sh
make helm-deploy \
  IMG=ghcr.io/ironcore-dev/metal-maintenance-operator-controller-manager:main \
  HELM_EXTRA_ARGS='-f /path/to/mmo-values.yaml'
```

## Install from OCI

The release workflow publishes charts to GHCR. Select a published chart version and use the OCI reference rather than an HTTP chart repository:

```sh
helm upgrade --install metal-maintenance-operator \
  oci://ghcr.io/ironcore-dev/charts/metal-maintenance-operator \
  --version <chart-version> \
  --namespace metal-maintenance-operator-system \
  --create-namespace \
  -f /path/to/mmo-values.yaml
```

For private forks or registries, replace `ghcr.io/ironcore-dev` with the owner used by that fork’s publishing workflow.

### CRD upgrades between OCI package variants

The publisher creates two package variants for each release:

- `<chart-version>-crds` keeps CRDs in `templates/crd`. Helm installs them as ordinary release resources and upgrades them on later `helm upgrade` runs. Use this suffix consistently when you want Helm to manage both MMO and its CRDs.
- `<chart-version>` places CRDs in Helm's `crds/` directory. Helm installs that directory only once; it does not apply later CRD changes on upgrade. Use this package only if you manage CRD lifecycle separately.

For a fully Helm-managed lifecycle, use the same `<chart-version>-crds` package form for the initial installation and every upgrade. If you installed the regular package, either apply updated CRDs separately with `make install` or review and switch to the matching `-crds` package intentionally; do not assume a regular OCI upgrade updates CRDs.

## Verify and upgrade

Check release and rollout status:

```sh
helm status metal-maintenance-operator \
  --namespace metal-maintenance-operator-system
kubectl rollout status deployment/metal-maintenance-operator-controller-manager \
  -n metal-maintenance-operator-system
kubectl get pods -n metal-maintenance-operator-system
```

The Makefile equivalents are `make helm-status`, `make helm-history`, and `make helm-rollback`.

Apply changes with the same values file. This example uses the OCI chart and the `-crds` package variant so CRDs are upgraded as release resources and no local checkout is required:

```sh
helm upgrade metal-maintenance-operator \
  oci://ghcr.io/ironcore-dev/charts/metal-maintenance-operator \
  --version <chart-version>-crds \
  --namespace metal-maintenance-operator-system \
  -f /path/to/mmo-values.yaml
```

Review `manager.args` carefully when upgrading. Helm arrays replace rather than merge values, so a custom list must retain these required entries:

```yaml
manager:
  args:
    - --leader-elect
    - "--sanitization-namespace={{ .Values.sanitization.namespace }}"
    - "--sanitization-image={{ .Values.sanitization.image }}"
    - "--report-base-url={{ .Values.sanitization.reportBaseURL }}"
    # Add optional flags here.
```

## Uninstall

> When `sanitization.createNamespace=true` (the default), `helm uninstall` deletes the chart-owned sanitization namespace and everything remaining in it, including claims and Ignition Secrets.

Before uninstalling, inspect that namespace and ensure no required or active sanitization resources remain:

```sh
kubectl get serverclaims,secrets -n metal-maintenance-sanitization
```

Preserve or migrate anything you still need before continuing. Do not assume those resources remain available for separate cleanup after the release is removed.

Then uninstall:

```sh
helm uninstall metal-maintenance-operator \
  --namespace metal-maintenance-operator-system
```

The Make target is `make helm-uninstall`.

Uninstalling the release does not remove retained CRDs or their custom resources. Remove custom resources and operation history deliberately, and only remove CRDs after the controller is gone and no objects need to be retained.
