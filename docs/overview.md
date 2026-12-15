# Documentation

The Metal Maintenance Operator (MMO) extends metal-operator with opinionated day-2 workflows for bare-metal servers: configuration, firmware, credentials, maintenance, discovery, sanitization, and vendor-console integration. It uses metal-operator's public APIs and conditions rather than replacing its discovery and provisioning responsibilities.

## Start here

1. Read the [Architecture overview](architecture.md) to understand what MMO is for, how the operators cooperate, and why other day-2 implementations can use the same integration points.
2. Browse the [API groups](api-groups/) for the resources behind those workflows, with explanations and example manifests for every kind.

## Installation

- [Kustomize](installation/kustomize.md) installs MMO with the repository's Make targets or a consolidated manifest.
- [Helm](installation/helm.md) installs from the source chart or the published OCI chart.
- [Configuration](installation/configuration.md) documents required settings, chart values, manager flags, discovery, and sanitization.

## API Reference

The generated [API Reference](api-reference/api.md) documents every API group, resource kind, field, and selected validation metadata and defaults. CEL expressions, such as immutability rules, are not rendered in the Markdown reference.
