# Install with Kustomize

## Prerequisites

- A Kubernetes cluster and `kubectl` configured with permission to install CRDs and cluster-wide RBAC.
- Metal-operator and its CRDs installed. MMO references metal-operator `Server`, `BMC`, and `ServerClaim` resources but does not install metal-operator for you.
- Go, including when installing a published image, because the Make targets download required tools. Docker or Podman is additionally required when building images locally. Helm is not required.
- A container registry accessible from the cluster.
- Network connectivity and HTTPS trust from the sanitization boot environment to the callback endpoint.

For an end-to-end test, use an isolated Kind or development cluster, not a production cluster. Review all settings before enabling discovery or sanitization.

## 1. Clone and configure

```sh
git clone https://github.com/ironcore-dev/metal-maintenance-operator.git
cd metal-maintenance-operator
```

Set the container image repository and tag you want to deploy. The published manager image is `ghcr.io/ironcore-dev/metal-maintenance-operator-controller-manager`; example commands below use the `main` tag.

```sh
export IMG=ghcr.io/ironcore-dev/metal-maintenance-operator-controller-manager:main
```

Before deploying, replace the sanitization placeholders in `config/manager/manager.yaml`. The manager refuses to start if any of these arguments are empty or remain unset:

```yaml
- --sanitization-namespace=metal-maintenance-sanitization
- --sanitization-image=ghcr.io/ironcore-dev/sanitizer:<release-tag-or-digest>
- --report-base-url=https://metal-maintenance-operator.example.com/sanitizations
```

Use a sanitization image and callback URL that exist in your environment. Include the `/sanitizations` callback route because ingress does not rewrite paths; MMO appends the attempt UUID after that route. The sanitizer must be able to resolve and reach the URL. It refuses to send its bearer token over plain HTTP, so configure a valid HTTPS endpoint and trusted certificate. See [Configuration](configuration.md#sanitization) and [Sanitization](../sanitization.md).

The default Kustomize configuration deploys into `metal-maintenance-operator-system`. Webhooks, cert-manager, Prometheus monitoring, and network policies are scaffolded but disabled unless explicitly enabled in `config/default/kustomization.yaml`.

## 2. Create the sanitization namespace

Create the namespace used by `--sanitization-namespace` before starting the controller. The base Kustomize manifests create the manager namespace but not this sanitization namespace or a callback Service:

```sh
kubectl create namespace metal-maintenance-sanitization \
  --dry-run=client -o yaml | kubectl apply -f -
```

If you choose a different namespace, create that namespace instead and use the same name consistently throughout your configuration.

## 3. Expose the sanitization callback

The default Kustomize manifests do not expose the manager’s sanitization callback on port `8082`. MMO starts that listener, but you must provide a Service and a trusted TLS proxy so the sanitizer can reach it over HTTPS.

For a minimal ClusterIP Service, you can start with the development Service:

```sh
kubectl apply -f config/dev/sanitized-server-service.yaml
```

This Service forwards plain HTTP to the manager on port `8082`. Configure your trusted ingress or TLS proxy to forward HTTPS traffic to it, preserving the `/sanitizations` path without rewriting. Set `--report-base-url` to the public HTTPS endpoint including that path, not to the ClusterIP Service itself.

## 4. Install metal-maintenance-operator

Install MMO's CRDs:

```sh
make install
```

Deploy the CRDs, RBAC, and controller deployment:

```sh
make deploy IMG="$IMG"
```

Check the rollout:

```sh
kubectl rollout status deployment/metal-maintenance-operator-controller-manager \
  -n metal-maintenance-operator-system
kubectl get pods -n metal-maintenance-operator-system
```

`make deploy` updates `config/manager/kustomization.yaml` with the selected image and applies `config/default`. It does not install or upgrade metal-operator.

## Alternative: one installer manifest

Generate a consolidated installer after configuring the sanitization arguments:

```sh
make build-installer IMG="$IMG"
```

This writes `dist/install.yaml`. Review it, especially the image, namespace, RBAC, and callback URL, then apply it:

```sh
kubectl apply -f dist/install.yaml
```

## Build images yourself

When changing the manager or using a private registry, build and push the image instead of relying on a published tag:

```sh
export IMG=<registry.example/my-org/metal-maintenance-operator:<tag>
make docker-build docker-push IMG="$IMG"
make deploy IMG="$IMG"
```

For optional hardware discovery, also build and publish metalprobe:

```sh
export METALPROBE_IMG=<registry.example/my-org/metalprobe:<tag>
make docker-build-metalprobe docker-push-metalprobe METALPROBE_IMG="$METALPROBE_IMG"
```

The sanitizer is a separate kernel/initramfs-based image built from `sanitizer/`; choose an existing release or follow the sanitizer build workflow before setting `--sanitization-image`.

## Upgrade

Change the image tag and run `make deploy IMG="$IMG"` again. Kustomize updates the controller deployment in place.

Run `make install` when CRD definitions changed. Review CRD changes before applying them to existing custom resources. Use the project’s normal code-generation workflow when building from a modified checkout so `config/crd/bases` and the generated deployment artifacts stay consistent.

## Uninstall

Stop creating new operations and let active operations finish where possible. Do not delete MMO custom resources or CRDs while the controller is still working through its finalizers.

Remove the controller deployment and RBAC while leaving CRDs intact:

```sh
make undeploy
```

After the controller has stopped and CRDs are no longer needed, remove the CRDs:

```sh
make uninstall
```

> Deleting CRDs also deletes their custom resources and operation history. Preserve the CRDs and resources until that final step. Uninstalling MMO does not uninstall metal-operator or undo hardware changes already performed.
