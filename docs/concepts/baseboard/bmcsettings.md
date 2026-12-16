# BMCSettings

`BMCSettings` applies a desired set of BMC (baseboard management controller) manager settings to exactly one
`BMC` object. Because a single BMC can manage multiple `Server` objects, the controller requests
[`ServerMaintenance`](../maintenance/servermaintenance.md) for every server managed by the referenced BMC before making changes.

## Key Points

- `BMCSettings` is cluster-scoped and immutably bound to one BMC via `spec.bmcRef`.
- Settings are only applied once the BMC's current firmware version matches `spec.version`; otherwise the object
  waits in `Pending`.
- `spec.settingsFlow` holds the BMC settings to apply. Values may reference `spec.variables` using `$(VarName)` syntax,
  resolved against the `BMCSettings` object itself, the referenced `BMC`, `ConfigMap`s, or `Secret`s. A `ConfigMap` or
  `Secret` can only be read if it is opted in — see [Variable Sources](#variable-sources).
- `spec.serverMaintenancePolicy` controls how maintenance is requested for the affected servers:
  - **Enforced:** maintenance starts immediately, without owner approval.
  - **OwnerApproval:** requires the `metal.ironcore.dev/maintenance-approved: "true"` label on the servers'
    [`ServerClaim`](https://github.com/ironcore-dev/metal-operator/blob/main/docs/concepts/serverclaim.md).
- `spec.serverMaintenanceRefs[]` is populated and managed by the controller; it tracks one `ServerMaintenance` per
  server that needs to be in maintenance for the settings change to be applied safely.
- `status.state` reflects the overall lifecycle: `Pending`, `InProgress`, `Applied`, or `Failed`.
- `spec.retryPolicy.maxAttempts` bounds automatic retries after a transient failure; if unset, the
  operator-level default (`--default-failed-auto-retry-count`) is used.
- `spec.readinessGates`/`spec.completionConditionType` (optional) let this object participate in a manual
  cross-resource sequencing chain — see [Readiness Gates](../readiness-gates.md).
- `spec.settingsFlow` (optional) applies settings in discrete, ordered priority groups instead of as one flat map —
  see [Settings Flow](#settings-flow) below.

## Workflow

1. The controller resolves the referenced `BMC` and waits until its firmware version matches `spec.version`.
2. If `spec.readinessGates` is set, it waits until those conditions are satisfied on every `Server` managed by the
   BMC before proceeding (see [Readiness Gates](../readiness-gates.md)).
3. It fetches every `Server` managed by the BMC and requests `ServerMaintenance` for each one that is not already
   in maintenance, according to `spec.serverMaintenancePolicy`.
4. Once all required servers are in maintenance, the controller resolves `spec.variables` and diffs the desired
   settings against the BMC's current manager settings. Groups from `spec.settingsFlow` are applied one at a time
   in priority order (see [Settings Flow](#settings-flow)).
5. Any drifted settings are issued to the BMC. If the BMC requires a reset to apply them, the controller powers the
   BMC off/on as needed and waits for it to come back.
6. The controller verifies the settings converged and marks `status.state` as `Applied` (patching
   `spec.completionConditionType` `True` on every related `Server`, if set); on unrecoverable failure, `Failed`
   (subject to `spec.retryPolicy`).
7. On deletion, the controller cleans up the `ServerMaintenance` objects it created and removes its finalizer once
   no maintenance for this object is still in progress.

## Settings Example

```yaml
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCSettings
metadata:
  name: bmc-settings-sample
spec:
  bmcRef:
    name: endpoint-sample
  version: 1.45.455b66-rev4
  serverMaintenancePolicy: Enforced
  settingsFlow:
    - name: main
      priority: 1
      settings:
        bootMode: "UEFI"
        hyperThreading: "Enabled"
```

## Variable Sources

`spec.variables[].valueFrom.secretKeyRef` and `configMapKeyRef` name an object by namespace and name. `BMCSettings` is
cluster-scoped and the operator can read objects in any namespace its cache covers, so the reference alone does not
grant access. Two controls apply:

- **Label (always):** the controller reads a `Secret` or `ConfigMap` only if it carries the label
  `metal.ironcore.dev/bmcsettings-variable-source: "true"`. A missing object and an unlabelled one produce the same
  error, so that error cannot be used to tell them apart. A reference to a labelled object with a missing key returns
  a distinct "key not found" error, which reveals that the labelled object exists. Only label objects that are meant
  to be written to BMCs, and keep them in a namespace that holds nothing else.
- **Namespaces (opt-in):** `--secret-cache-namespaces` and `--configmap-cache-namespaces` limit the namespaces the
  operator's manager cache covers, so an object outside them cannot be read through the manager client.
  - Secrets: `--secret-cache-namespaces` also applies to every other Secret the operator reads (credential and image
    references, sanitization), so list every namespace those use. `--manager-namespace` and
    `--sanitization-namespace` are added automatically. If the flag is empty, the Secret cache is not restricted; a
    non-empty value must name at least one namespace.
  - ConfigMaps: only the namespaces in `--configmap-cache-namespaces` are readable, plus the telemetry ConfigMap
    (by name) when telemetry is enabled. The manager and sanitization namespaces are not added automatically, so list
    the namespace of every labelled ConfigMap you reference (for example `kube-system` below). If the flag is empty
    and telemetry is disabled, the ConfigMap cache is not restricted; if telemetry is enabled, only the telemetry
    ConfigMap is readable.

Resolved values are not stored in `status` (only a keyed hash of applied values is). When the BMC rejects a setting
during validation, the `SettingsValidationFailed` condition lists the setting name and the reason only, not the
rejected value.

**Example** — a syslog server read from an opted-in `ConfigMap`:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: bmc-settings-config
  namespace: kube-system
  labels:
    metal.ironcore.dev/bmcsettings-variable-source: "true"
data:
  syslogServer: remotesyslog.example.com
---
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCSettings
metadata:
  name: bmc-settings-syslog
spec:
  bmcRef:
    name: endpoint-sample
  version: 1.45.455b66-rev4
  serverMaintenancePolicy: Enforced
  variables:
    - key: SyslogServer
      valueFrom:
        configMapKeyRef:
          name: bmc-settings-config
          namespace: kube-system
          key: syslogServer
  settingsFlow:
    - name: main
      priority: 1
      settings:
        SysLog.1.Server1: "$(SyslogServer)"
```

**Upgrading:** add the label to every `Secret` and `ConfigMap` your `BMCSettings` and `BMCSettingsSet` variables
already reference *before* rolling out a version with this check. Without it, resolution fails with
`... not found or not labelled metal.ironcore.dev/bmcsettings-variable-source=true` and the affected `BMCSettings`
stop progressing.

## Settings Flow

`spec.settingsFlow` provides ordered, staged application of BMC settings. Each entry is a named priority group with
its own `settings` map; groups are applied in ascending `priority` order (lower number = applied first), one
maintenance cycle at a time.

**Why use multiple groups?**  Some BMC firmware requires certain settings (e.g. `SecureBootMode`) to be applied and
verified before dependent settings (e.g. `BootMode`) can take effect. Multiple `settingsFlow` entries let you encode
that sequencing explicitly. A single-entry `settingsFlow` applies all settings in one maintenance cycle.

**How it works:**

1. Before entering maintenance, the controller checks whether the BMC already matches the full merged settings of all
   groups. If it does, every unapplied group is marked `Applied` immediately — no maintenance is requested.
2. Otherwise, the controller finds the first group (in priority order) whose desired settings are not yet reflected on
   the BMC and requests maintenance to apply that group only.
3. After each maintenance cycle the group is marked `Applied` in `status.flowState`; the controller then moves on to
   the next pending group in the next reconcile.
4. Once every group is `Applied` and the BMC matches the fully merged settings, `status.state` becomes `Applied`.

**Key fields:**

| Field | Description |
|---|---|
| `spec.settingsFlow[].name` | Unique label for the group (used in `status.flowState`). |
| `spec.settingsFlow[].priority` | Ascending application order; lower numbers are applied first. |
| `spec.settingsFlow[].settings` | Flat map of BMC settings for this group. Supports `$(VarName)` variable interpolation. |
| `status.flowState[].state` | Per-group state: `Pending`, `InProgress`, `Applied`, or `Failed`. |

**Example — apply SecureBoot settings before boot-mode settings:**

```yaml
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCSettings
metadata:
  name: bmc-settings-staged
spec:
  bmcRef:
    name: endpoint-sample
  version: 1.45.455b66-rev4
  serverMaintenancePolicy: Enforced
  settingsFlow:
    - name: secure-boot
      priority: 1
      settings:
        SecureBootMode: "UserMode"
    - name: boot-config
      priority: 2
      settings:
        BootMode: "UEFI"
        HttpBootUri: "https://boot.example.com/ipxe.efi"
```

## Creating or updating a resource with MULTISTEP

On Redfish BMCs that support generic `POST <uri>` and `PATCH <uri>` settings (Lenovo, HPE, and Dell), a
`MULTISTEP <name>` setting manages a readable resource that must be created with POST when it is missing and updated
with PATCH when it differs (for example Lenovo XCC syslog recipients). The operator runs the workflow itself
(GET → POST or PATCH → GET) on top of these generic operations, so the BMC library needs no MULTISTEP support. `<name>` is
a unique label (letters, digits, `.`, `_`, `-`; at most 63 characters) that identifies the setting in `status`; it is
not a URL. The value is a JSON definition of the workflow, not a request body:

| Field | Description |
|---|---|
| `verify.method` | Must be `GET`. |
| `verify.uri` | Resource that is read, compared, and PATCHed. |
| `verify.expected` | Non-empty JSON object; the resource matches when it contains these fields and values. |
| `errorDetection` | Optional. Configures how the controller identifies a "not found" condition. When omitted, only HTTP 404 is treated as "not found". |
| `errorDetection.httpStatusCodes` | List of HTTP status codes (4xx/5xx) that indicate the resource does not exist. Default: `[404]`. |
| `errorDetection.bodyContains` | List of substrings; if the error message contains any of them (case-insensitive), the error is treated as "not found". |
| `steps[]` | Exactly two steps: `when: NotFound` with `method: POST`, and `when: Different` with `method: PATCH`. |
| `steps[].uri` | POST: collection URI that creates the resource. PATCH: must equal `verify.uri`. |
| `steps[].body` | Non-empty JSON object sent with the request. |

All URIs must be absolute paths on the BMC (no host, query, or fragment). Unknown fields are rejected.

```yaml
settingsFlow:
  - name: syslog-recipient
    priority: 1
    settings:
      "MULTISTEP syslog-recipient-1": |
        {
          "verify": {
            "method": "GET",
            "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1",
            "expected": {
              "RecipientSettings": {
                "Address": "syslog.example.com:514",
                "RecipientName": "managed-syslog",
                "Enabledstate": true,
                "AlertType": "Syslog"
              }
            }
          },
          "steps": [
            {
              "when": "NotFound",
              "method": "POST",
              "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/",
              "body": {
                "Id": "1",
                "RecipientSettings": {
                  "Address": "syslog.example.com:514",
                  "RecipientName": "managed-syslog",
                  "Enabledstate": true,
                  "AlertType": "Syslog"
                }
              }
            },
            {
              "when": "Different",
              "method": "PATCH",
              "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1",
              "body": {
                "RecipientSettings": {
                  "Address": "syslog.example.com:514",
                  "RecipientName": "managed-syslog",
                  "Enabledstate": true,
                  "AlertType": "Syslog"
                }
              }
            }
          ]
        }
```

The controller runs the workflow as follows:

- It GETs `verify.uri`. If the resource contains `verify.expected`, it does nothing.
- If GET returns an error matching `errorDetection` (HTTP 404 by default, or any configured status code or body pattern), it runs the `NotFound` step (POST).
- If the resource exists but differs, it runs the `Different` step (PATCH), with `If-Match` when an ETag is available.
- Authentication, connectivity, or other GET errors that do not match `errorDetection` fail the operation; they do not trigger creation.
- After writing, it GETs `verify.uri` again and requires `verify.expected` to match before reporting success.

POST and PATCH bodies are configured separately because create-only fields such as Lenovo's `Id` must not be sent in a
PATCH request. The operator does not infer which fields are writable or transform vendor payloads.

The definition can be kept in a labelled `ConfigMap` and referenced through a [variable](#variable-sources). Variables
are resolved as text before the definition is parsed, so the admission webhook skips validation of values containing
`$(...)`; the controller validates the resolved definition before contacting the BMC and fails reconciliation if it
is invalid.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: bmc-syslog-workflows
  namespace: kube-system
  labels:
    metal.ironcore.dev/bmcsettings-variable-source: "true"
data:
  syslogRecipient1: |
    {"verify": {...}, "steps": [...]}
---
apiVersion: baseboard.metal.ironcore.dev/v1alpha1
kind: BMCSettings
metadata:
  name: bmc-settings-syslog-recipient
spec:
  bmcRef:
    name: endpoint-sample
  version: 1.45.455b66-rev4
  serverMaintenancePolicy: Enforced
  variables:
    - key: SyslogRecipient1
      valueFrom:
        configMapKeyRef:
          name: bmc-syslog-workflows
          namespace: kube-system
          key: syslogRecipient1
  settingsFlow:
    - name: syslog-recipient
      priority: 1
      settings:
        "MULTISTEP syslog-recipient-1": "$(SyslogRecipient1)"
```

MULTISTEP never DELETEs a resource and never falls back from a failed PATCH to POST. A write only counts as successful
when the following GET shows that the resource matches `verify.expected`; otherwise it is reported as an error and
retried in the next reconciliation. The readable comparison and periodic drift checks apply to MULTISTEP. It requires
readable expected fields and a known `verify.uri` that remains valid after creation. Dynamically assigned resource
URIs, other step conditions or methods, and write-only values are not supported. A POST `Location` header does not
override `verify.uri`.

### Custom Error Detection

By default, only HTTP 404 triggers the `NotFound` step. Some BMC firmware returns different status codes or error
messages for missing resources. Use `errorDetection` to handle these cases:

```yaml
settingsFlow:
  - name: syslog-recipient
    priority: 1
    settings:
      "MULTISTEP syslog-recipient-1": |
        {
          "verify": {
            "method": "GET",
            "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1",
            "expected": {
              "RecipientSettings": { "Address": "syslog.example.com:514" }
            }
          },
          "errorDetection": {
            "httpStatusCodes": [404, 410],
            "bodyContains": ["ResourceNotFound", "does not exist"]
          },
          "steps": [
            {
              "when": "NotFound",
              "method": "POST",
              "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/",
              "body": { "Id": "1", "RecipientSettings": { "Address": "syslog.example.com:514" } }
            },
            {
              "when": "Different",
              "method": "PATCH",
              "uri": "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1",
              "body": { "RecipientSettings": { "Address": "syslog.example.com:514" } }
            }
          ]
        }
```

In this example:
- HTTP 404 (Not Found) or 410 (Gone) triggers the POST step.
- An error message containing "ResourceNotFound" or "does not exist" (case-insensitive) also triggers POST.
- Other errors (401, 500, timeouts) fail the operation without attempting creation.

When `errorDetection` is omitted, the controller uses the default behavior (HTTP 404 only), ensuring backward
compatibility with existing MULTISTEP definitions.
