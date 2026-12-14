# Architecture

## Purpose

The Metal Maintenance Operator (MMO) adds day-2 operations to bare-metal servers managed by [metal-operator](https://github.com/ironcore-dev/metal-operator). It covers work that happens after a server has been discovered and provisioned: BMC and BIOS configuration, firmware updates, BMC credentials and certificates, coordinated maintenance windows, wiring validation, vendor-console integration, and data sanitization when a server is released.

MMO also has an optional discovery flow for collecting hardware inventory. This supports the onboarding boundary before regular day-2 operations begin, using the same Kubernetes integration model.

MMO is one opinionated implementation of these operations. It is not part of metal-operator's core reconciliation loop and does not replace metal-operator. Other operators can implement different maintenance workflows against the same metal-operator APIs in the future.

## Relationship with metal-operator

The two operators communicate through Kubernetes resources rather than direct controller calls.

| metal-operator responsibility | MMO responsibility |
| --- | --- |
| Models `Server`, `BMC`, `Endpoint`, `ServerClaim`, and related provisioning APIs | Defines APIs for settings, versions, credentials, maintenance, discovery, and readiness, plus a sanitization boot workflow |
| Manages server claims, boot configuration, provisioning, and operational server state | Reconciles desired day-2 configuration against BMCs and physical servers |
| Coordinates server claims when maintenance is requested or approved | Creates `ServerMaintenance` requests before disruptive work |
| Publishes server state and conditions consumed by other controllers | Watches referenced objects and reports operation status and selected conditions back to servers |

MMO references metal-operator objects with fields such as `serverRef`, `bmcRef`, and label selectors. Clients of both operators interact with the same Kubernetes API server, and either controller can react to changes made by the other.

The integration points are public APIs and documented conventions. MMO's controllers and internal packages are not a second metal-operator API that other implementations must reuse.

## Typical maintenance flow

Most disruptive operations follow this sequence:

1. A user, another controller, or an MMO `*Set` resource creates an MMO operation such as `BMCVersion`, `BIOSVersion`, or `FirmwareUpdate`.
2. The MMO controller resolves the referenced metal-operator `Server` or `BMC`. It waits for prerequisites such as the expected firmware version, credential bootstrap, or configured readiness gates.
3. MMO creates a `ServerMaintenance` for the affected server. If several requests target the same server, MMO orders them by descending priority, then puts `Enforced` ahead of `OwnerApproval`, and finally uses creation time, with the older request first. If all three are equal, MMO orders requests by namespace first and request name second, both lexicographically.
4. Metal-operator handles the claim interaction and approval model. `OwnerApproval` waits for the server owner to approve maintenance; `Enforced` proceeds without that approval.
5. Once the server enters maintenance, MMO performs the vendor operation and tracks its result in the operation resource's status. It can also publish a configured completion condition on the `Server` for a later operation to consume.
6. After the work completes, MMO removes its maintenance request. Metal-operator returns the server to its previous operational state or admits the next maintenance request.

This separation keeps provisioning and claim ownership in metal-operator while MMO focuses on hardware-specific day-2 reconciliation.

## Sanitization integration

MMO also handles the destructive cleanup stage of the server lifecycle. When metal-operator releases a server, MMO marks sanitization as required and clears the old claim reference. Once the server becomes available, MMO creates a temporary metal-operator `ServerClaim` that boots its sanitization image.

The sanitizer erases eligible unmounted disks and reports the result through an authenticated callback. MMO then marks the server as sanitized and removes the temporary claim and Ignition Secret. Metal-operator remains responsible for claims, boot configuration, and lifecycle operations throughout.

See [Sanitization](sanitization.md) for the device-selection rules, erase methods, callback authentication, and required deployment settings. Sanitization uses this operational workflow and does not introduce a separate MMO API group.

## Discovery and readiness integration

For servers carrying metal-operator's `Undiscovered` taint, MMO's optional discovery controller creates a temporary claim that tolerates the taint and boots the discovery probe. The probe reports hardware inventory, which MMO stores in a namespaced `Metadata` object named after the server.

MMO then sets `Discovered=True` on the metal-operator `Server` and removes the temporary discovery resources. A metal-operator `ServerReadinessRule` can use that condition to remove the discovery taint and make the server claimable for regular workloads.

`ServerWiring` extends this model for physical network validation. It compares expected NIC and LLDP information with `Metadata`, records mismatches, and sets `NetworkReady` on the `Server`. Other onboarding logic can consume that condition without querying MMO's internal registry.

These examples show the intended extension pattern: MMO reads metal-operator resources, performs a focused operation, and publishes interoperable state through Kubernetes conditions.

### Readiness gates versus readiness rules

These are separate mechanisms owned by different operators:

- MMO's `readinessGates` and `completionConditionType` fields sequence MMO operations. They check conditions before starting an operation and can publish completion when it succeeds. They do not add or remove server taints.
- Metal-operator's cluster-scoped [`ServerReadinessRule`](https://github.com/ironcore-dev/metal-operator/blob/main/api/v1alpha1/serverreadinessrule_types.go) enforces claim gating. It selects servers, watches their conditions, and applies its configured taint until all required conditions have the required status. A `NoBind` taint prevents claims that do not tolerate it from binding to the server.

A rule's `enforcementMode` controls what happens after the conditions are met. `BootstrapOnly` completes the one-time gate, while `Continuous` keeps evaluating conditions and reapplies the taint if they become unsatisfied. The [IEP-0014 availability-gating proposal](https://github.com/ironcore-dev/enhancements/pull/17) describes that model in detail.

The two mechanisms can interoperate through conditions without sharing ownership. For example, an MMO operation can publish its `completionConditionType`, or `ServerWiring` can publish `NetworkReady`; a metal-operator `ServerReadinessRule` can then use one of those conditions to control claimability. MMO does not own `ServerReadinessRule` and its readiness-related API group does not redefine it.

## API group boundaries

MMO divides its own APIs by responsibility:

- [Baseboard](api-groups/baseboard/) configures BMCs and manages their firmware, certificates, and credentials.
- [System](api-groups/system/) manages BIOS configuration and server firmware updates.
- [Maintenance](api-groups/maintenance/) coordinates exclusive maintenance windows.
- [Discovery](api-groups/discovery/) stores collected hardware inventory.
- [Readiness](api-groups/readiness/) validates expected physical network wiring.
- [Vendor Console](api-groups/vendorconsole/) integrates server inventory with vendor management consoles.

[Sanitization](sanitization.md) runs outside these API groups because it uses metal-operator's server lifecycle and claims directly.

The [Readiness Gates](concepts/readiness-gates.md) mechanism links individual operations into an explicit sequence by reading and writing conditions on metal-operator `Server` objects. Resources without those fields reconcile independently.

## Extension model

MMO chooses specific policies for maintenance approval, credential rotation, readiness sequencing, and vendor operations. Those choices are not requirements for the broader metal-operator ecosystem.

A different implementation could reuse metal-operator's `Server`, `BMC`, claim, readiness, and maintenance integration points while choosing different workflows or hardware backends. New MMO API groups and controllers can also be added without moving those responsibilities into metal-operator. This keeps metal-operator focused on discovery and provisioning primitives while allowing multiple day-2 implementations to coexist.
