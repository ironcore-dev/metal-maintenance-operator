# Sanitization

> **Destructive operation:** Sanitization erases data from eligible physical disks. Test the boot image, device selection, and callback path in an isolated environment before using it on servers containing data you need.

MMO sanitizes a server when it leaves its previous claim through metal-operator's `Released` state. The process boots a dedicated sanitization image and removes the server's data disks before the server returns to normal lifecycle handling. It does not run on every newly `Available` server: a server with no pending sanitization condition is skipped.

Sanitization is an operational workflow, not a separate MMO API group. It uses metal-operator `Server` and `ServerClaim` objects, an MMO-created Ignition Secret, and conditions on the `Server`.

## Lifecycle

1. When metal-operator reports a server as `Released`, MMO sets the server condition `maintenance.metal.ironcore.dev/sanitized=False` with reason `SanitizationRequired` and clears `spec.serverClaimRef`.
2. Once the server reaches `Available` with that pending condition, MMO creates a sanitization `ServerClaim` in the configured sanitization namespace. The claim references the server, powers it on, uses the configured sanitization image and tolerations, and points to an Ignition Secret created for this attempt.
3. Metal-operator claims and boots the server into the sanitization image using that Ignition configuration. The claim and Secret have a unique attempt name and labels tying them to the server UID.
4. The sanitizer reads its callback URL and bearer token from the Ignition-provided configuration, erases eligible disks, and posts the result to MMO's sanitization callback endpoint as JSON with `status: Success` or `status: Failure`.
5. The callback handler authenticates the request, checks that the token belongs to the server referenced by the claim, and adds the `maintenance.metal.ironcore.dev/sanitized=true` label to the claim.
6. MMO watches that claim, updates the server condition to `maintenance.metal.ironcore.dev/sanitized=True` with reason `Sanitized`, and deletes the temporary claim and Secret. Metal-operator can then tear down the sanitization boot and resume normal server lifecycle handling.

> **The sanitized condition is not proof of a successful wipe.** The callback handler ignores the JSON report body, so an authenticated `Failure` report also labels the claim sanitized and causes the controller to set the condition to `True`. Inspect sanitizer output and operational reports independently before reusing hardware.

The sanitizer process remains parked as PID 1 after reporting so it does not trigger a kernel panic. Metal-operator controls the subsequent reboot or teardown through the claim lifecycle.

Servers that reach `Available` without passing through the `Released` sanitization path are not sanitized automatically.

## Disk selection

The sanitizer enumerates local block devices and selects devices that meet all of these conditions:

- Nonzero size.
- A whole disk rather than a partition.
- Not mounted.
- NVMe, SATA, virtio, or MMC naming. Devices with unknown transport naming are skipped.

This selection is intentionally narrow. Verify that it includes every disk your hardware policy requires and excludes disks that must be preserved. In particular, a mount check only observes the sanitizer boot environment; it is not a way to protect disks that held a workload's mounted filesystem before the sanitization boot.

## Erase methods and reporting

The sanitizer tries hardware-assisted discard first, preferring secure discard when supported and falling back to normal discard. If the zero-length discard probe reports discard as unavailable, it selects a full random-data overwrite generated with an AES-CTR stream seeded from `crypto/rand`, followed by a device sync. If the probe succeeds but an actual discard operation is unsupported, the selected discard wiper returns an error and does not retry that disk with overwrite. Selected disks are processed concurrently, with a per-disk deadline based on the chosen method and device size.

Configure `report-base-url` with the `/sanitizations` route, for example `https://metal-maintenance-operator.example.com/sanitizations`. MMO appends `/<sanitizationUID>`, producing `POST /sanitizations/{sanitizationUID}` on the manager. The chart's ingress forwards paths unchanged and does not strip a prefix, so omitting `/sanitizations` from the base URL routes the callback incorrectly. The signed, time-limited token is bound to the server's system UUID, and the callback handler checks that binding before labeling the claim.

When a bearer token is configured, the sanitizer refuses to send it over plain HTTP. Configure an HTTPS `report-base-url` with a certificate the sanitization boot can verify. `--sanitized-server-address` controls the manager's callback listen address and defaults to `:8082`.

`--sanitization-token-expiry` defaults to 24 hours and must exceed the longest expected wipe. MMO replaces claims with expired or nearly expired callback tokens with a fresh claim and Ignition Secret instead of reusing a stale attempt.

## Deployment settings

The manager requires these sanitization settings at startup:

- `--sanitization-namespace`: namespace for temporary sanitization claims and Ignition Secrets.
- `--sanitization-image`: boot image containing the sanitizer environment.
- `--report-base-url`: externally reachable HTTPS base URL for the callback.

Optional settings include `--sanitization-tolerations`, `--sanitized-server-address`, and `--sanitization-token-expiry`. The secret cache automatically includes the configured sanitization namespace when namespace restrictions are enabled.

## Relationship with metal-operator

Metal-operator continues to own servers, claims, boot configuration, and power/lifecycle operations. MMO uses those primitives to schedule a special-purpose boot and publish sanitization state through the server condition.

A different sanitization implementation can follow the same pattern without implementing the other MMO day-2 APIs. The integration contract is the metal-operator server lifecycle and claims, not MMO's sanitizer internals.

Validate both the selected erase methods and your operational reporting against your data-destruction policy before relying on the sanitized condition for compliance or reuse decisions.
