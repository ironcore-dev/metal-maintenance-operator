# Readiness API Group

The `readiness.metal.ironcore.dev/v1alpha1` group validates whether discovered server hardware matches the expected physical setup.

`ServerWiring` compares expected NIC MAC addresses, optional carrier state, and optional LLDP neighbors against discovery `Metadata`. It records any mismatches and publishes a `NetworkReady` condition on the referenced metal-operator `Server`, allowing onboarding or later workflows to react to wiring problems.

This group is distinct from the [Readiness Gates](../../concepts/readiness-gates.md) fields that MMO uses to sequence BMC and BIOS operations.

It also does not define metal-operator's `ServerReadinessRule`. That cluster-scoped type belongs to `metal.ironcore.dev/v1alpha1` and manages taints from server conditions. `ServerWiring` only validates the network and writes `NetworkReady`; a metal-operator readiness rule can consume that condition separately to enforce a `NoBind` taint on claims without a matching toleration.

## Resource types

- [ServerWiring](../../concepts/readiness/serverwiring.md) declares and validates the expected network wiring for one server.
