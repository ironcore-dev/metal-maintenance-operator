# Configuration

The manager is configured with command-line flags and controller-specific ConfigMaps. In Kustomize, change the manager container’s `args`; in Helm, set `manager.args`. All flags shown here are for MMO, not metal-operator.

The source chart defaults favor an insecure local-development deployment in some places. Production installations should use pinned images, HTTPS callbacks, appropriate Secret cache boundaries, and TLS configuration for metrics and webhooks.

## Required settings

| Setting | Default | Purpose |
| --- | --- | --- |
| `--sanitization-namespace` | none; required | Namespace for temporary sanitization claims and Ignition Secrets. Helm uses `sanitization.namespace`. |
| `--sanitization-image` | none; required | Sanitization boot image. Helm uses `sanitization.image` and pins a specific immutable image in `values.yaml`. |
| `--report-base-url` | none; required | Base callback URL including `/sanitizations`; the sanitizer posts to `<base-url>/<attempt-uuid>`. Helm uses `sanitization.reportBaseURL`. |
| `--manager-namespace` | `$POD_NAMESPACE`, otherwise required | Namespace used for manager-owned Secrets and boot configuration. |
| `--sanitized-server-address` | `:8082` | Sanitization callback listen address. |

Use an HTTPS `report-base-url` with a certificate the sanitization boot can verify. A token-bearing callback over plain HTTP is rejected by the sanitizer. Include `/sanitizations` in the base URL; MMO appends the attempt UUID, and the chart's ingress forwards paths unchanged without stripping a prefix. The report listener itself is a plain HTTP server, so terminate TLS at a trusted ingress or another protected reverse proxy and forward to port `8082`.

## Helm values

The complete source of truth is `dist/chart/values.yaml`. Frequently changed values:

| Value | Default | Description |
| --- | --- | --- |
| `manager.enabled` | `true` | Install the manager deployment. |
| `manager.replicas` | `1` | Number of manager pods. Keep this at one for discovery because its registry is process-local and is not shared. |
| `manager.image.repository` | `controller` | Manager image repository. Override for a published or private image. |
| `manager.image.tag` | chart `appVersion` | Manager tag. Published chart pipelines can inject an image-specific tag. |
| `manager.image.pullPolicy` | `IfNotPresent` | Image pull policy. |
| `manager.args` | leader election plus required sanitization flags | Manager flags, rendered with Helm `tpl`. Preserve required entries when replacing the array. |
| `manager.env` | `POD_NAMESPACE` field reference | Container environment variables. |
| `manager.envOverrides` | `{}` | Additional or overriding `NAME: value` environment entries. |
| `manager.imagePullSecrets` | not set | Pull Secret names for private registries. |
| `manager.resources` | `10m/64Mi` requests, `500m/128Mi` limits | CPU and memory requests and limits. |
| `manager.healthProbe.port` | `8081` | Liveness and readiness probe port. |
| `manager.affinity`, `nodeSelector`, `tolerations` | `{}`, `{}`, `[]` | Pod placement controls. |
| `manager.topologySpreadConstraints`, `strategy`, `priorityClassName` | not set | Additional rollout and placement controls. |
| `manager.pod.*`, `manager.labels`, `manager.annotations` | not set | Additional deployment or pod metadata. |
| `rbac.namespaced` | `false` | Use namespaced Role/RoleBinding instead of cluster-wide RBAC. |
| `rbac.helpers.enabled` | `false` | Install convenience admin/editor/viewer roles for CRDs. |
| `serviceAccount.enabled` | `true` | Create the manager ServiceAccount. Set `serviceAccount.name` when using an existing account instead. |
| `crd.enabled` | `true` | Install CRDs with the chart. |
| `crd.keep` | `true` | Preserve CRDs on uninstall. |
| `metrics.enabled` | `true` | Expose `/metrics`; chart binds it to `metrics.port`. |
| `metrics.port` | `8443` | Metrics listen port. |
| `metrics.secure` | `false` | Whether metrics use HTTPS with authentication and authorization. |
| `certManager.enabled` | `false` | Create cert-manager resources for supported certificates. |
| `webhook.enabled` | `false` | Enable admission webhook deployment. Requires appropriate TLS/certificate setup. |
| `webhook.port` | `9443` | Webhook server port. |
| `prometheus.enabled` | `false` | Install a Prometheus ServiceMonitor; requires prometheus-operator. |
| `networkPolicy.enabled` | `false` | Install controller ingress network policies. |
| `sanitization.createNamespace` | `true` | Create the sanitization namespace. Disable if managed elsewhere. |
| `sanitization.namespace` | `metal-maintenance-sanitization` | Temporary sanitization claim namespace. |
| `sanitization.image` | pinned GHCR sanitizer image | Boot image; replace with a tested release for controlled upgrades. |
| `sanitization.reportBaseURL` | in-cluster HTTP example | Callback base URL. Replace with reachable HTTPS for signed callbacks. |
| `ingress.enabled` | `false` | Create the sanitization Service and Ingress. |
| `ingress.domain` | empty | Ingress host and TLS host. Supports Helm templating. |
| `ingress.port` | `8082` | Service and backend callback port. |
| `ingress.tls` | `true` | Add the ingress TLS block; DNS and certificate lifecycle remain environment-specific. |
| `ingress.annotations` | `{}` | Controller-specific ingress annotations. |
| `serverReadinessNamespaces` | `[]` | Additional namespaces to create for readiness resources. |
| `additionalSecrets` | `[]` | Additional Secret definitions for deployment-specific credentials. |
| `extraObjects` | `[]` | Arbitrary additional Kubernetes manifests to install with the release. |

`manager.securityContext` and `manager.podSecurityContext` provide restrictive defaults, including a read-only root filesystem, no privilege escalation, dropped capabilities, non-root execution, and `RuntimeDefault` seccomp.

## General reconciliation

| Flag | Default | Description |
| --- | --- | --- |
| `--leader-elect` | `false` | Enable leader election. The Helm/Kustomize examples enable it. |
| `--leader-election-namespace` | pod namespace in-cluster | Namespace for leader-election records. |
| `--resync-interval` | `2m` | BMC/BIOS controller resync interval. Must be positive. |
| `--default-failed-auto-retry-count` | `3` | Automatic retries for failed operations. Valid range is 0 through 10. |
| `--default-protocol` | `http` | Default protocol scheme for BMC connections; use `https` in production. |
| `--skip-cert-validation` | `false` | Disable BMC TLS verification. Avoid outside controlled testing. |
| `--min-bmc-reset-interval` | `24h` | Minimum delay before another BMC reset may be issued. |
| `--reboot-timeout-expiry` | `10m` | Timeout waiting for a server reboot or power cycle. |
| `--bios-settings-timeout-expiry` | `30m` | Timeout for BIOS settings application. |
| `--bios-version-timeout-expiry` | `1h` | BIOS upgrade timeout; zero or negative disables it. |
| `--bmc-version-timeout-expiry` | `1h` | BMC upgrade timeout; zero or negative disables it. |
| `--bmcuser-bootstrap-retry-delay` | `30s` | Backoff before retrying an unproven BMCUser credential. |
| `--kubeconfig` | empty | Out-of-cluster kubeconfig path. Normally unnecessary for deployed pods. |

## Secret and ConfigMap access

| Flag | Default | Description |
| --- | --- | --- |
| `--secret-cache-namespaces` | unrestricted | Comma-separated allowlist for cached Secrets. Manager and sanitization namespaces are added automatically. |
| `--configmap-cache-namespaces` | unrestricted except as described below | Comma-separated allowlist for cached ConfigMaps. When a controller ConfigMap is named, an empty list restricts the cache to that named ConfigMap. List every namespace containing an opted-in variable source as well. |
| `--bmcuser-config-name` | empty | ConfigMap with BMC password-policy overrides. Empty disables overrides. |
| `--bmcuser-config-namespace` | `$POD_NAMESPACE` | BMCUser ConfigMap namespace when a name is configured. |
| `--firmwareupdate-config-name` | empty | ConfigMap with FirmwareUpdate controller overrides. Empty disables overrides. |
| `--firmwareupdate-config-namespace` | `$POD_NAMESPACE` | FirmwareUpdate ConfigMap namespace when a name is configured. |

When `--bmcuser-config-name` or `--firmwareupdate-config-name` is set and the cache allowlist is empty, MMO caches only the named controller ConfigMap. If a different ConfigMap is used as a BMCSettings variable source, add its namespace to `--configmap-cache-namespaces` even if no other cache restrictions are configured. Two named controller ConfigMaps with different names in the same namespace make that namespace unrestricted instead of silently dropping one ConfigMap.

A `BMCSettings` Secret or ConfigMap variable source must also carry `metal.ironcore.dev/bmcsettings-variable-source: "true"`; namespace access alone does not grant permission to read it. See [BMCSettings variable sources](../concepts/baseboard/bmcsettings.md#variable-sources).

## Sanitization

In addition to the required flags above:

| Flag | Default | Description |
| --- | --- | --- |
| `--sanitization-token-expiry` | `24h` | Signed callback-token lifetime; set longer than the slowest wipe. |

The Helm values do not expose every flag individually. Append additional flags to `manager.args` while preserving leader election and three required sanitization arguments. Read [Sanitization](../sanitization.md) before enabling the workflow.

## Discovery

Discovery is disabled by default. Enabling it makes MMO claim servers with the `Undiscovered` taint, boot metalprobe, persist `Metadata`, and publish `Discovered`.

| Flag | Default | Description |
| --- | --- | --- |
| `--enable-discovery` | `false` | Enable discovery claims, registry, and Metadata persistence. |
| `--discovery-namespace` | manager namespace | Namespace for discovery claims, Secrets, and Metadata. |
| `--probe-image` | empty | Metalprobe agent image; required when discovery is enabled. |
| `--probe-os-image` | empty | Discovery OS/boot image; required when discovery is enabled. |
| `--registry-url` | derived from environment | Externally reachable registry URL used by metalprobe. |
| `--registry-bind-address` | `:10000` | In-process HTTP registry listen address. |
| `--registry-data-max-age` | `2m` | Latest acceptable age for a probe report. |
| `--registry-resync-interval` | `10s` | Discovery registry resync interval. |
| `--discovery-token-expiry` | `10m` | Discovery token lifetime; allow enough time for the boot and report. |
| `--probe-enable-ssh` | `false` | Generate per-server temporary SSH credentials. |
| `--probe-enable-passwd` | `false` | Generate a per-server temporary login password. |
| `--probe-user` | `metal` | Optional discovery login user. |
| `--probe-ntp-servers` | empty | Space-separated NTP hostnames for the discovery environment. |

`REGISTRY_ADDRESS` can supply the advertised host when `--registry-url` is unset. Keep the discovery registry restricted to the intended provisioning network and align discovery/metalprobe images when changing their APIs.

## Metrics, webhooks, and logging

| Flag | Default | Description |
| --- | --- | --- |
| `--metrics-bind-address` | `0` | Metrics bind address. CLI default disables metrics; Helm sets `:8443` when enabled. |
| `--metrics-secure` | `true` | Serve metrics securely; source Helm values set this to `false` explicitly. |
| `--metrics-cert-path`, `--metrics-cert-name`, `--metrics-cert-key` | empty, `tls.crt`, `tls.key` | Metrics certificate directory and filenames. |
| `--health-probe-bind-address` | `:8081` | Health and readiness listener. |
| `--webhook-port` | `9443` | Webhook port; `-1` disables the webhook server. |
| `--webhook-cert-path`, `--webhook-cert-name`, `--webhook-cert-key` | empty, `tls.crt`, `tls.key` | Webhook certificate directory and filenames. |
| `--enable-http2` | `false` | Enable HTTP/2 for metrics and webhook servers. |

The chart injects `--metrics-bind-address`, `--health-probe-bind-address`, and `manager.args` independently. The authoritative full list, including `--zap-*` logging flags, is available from `manager --help`.
