# API Groups

The operator's resources are organized by the part of the bare-metal lifecycle they manage. All resources currently use the `v1alpha1` API version.

| API group | Purpose |
| --- | --- |
| [Baseboard](baseboard/) `baseboard.metal.ironcore.dev` | BMC settings, firmware, certificates, and credentials |
| [System](system/) `system.metal.ironcore.dev` | BIOS configuration and server firmware updates |
| [Maintenance](maintenance/) `maintenance.metal.ironcore.dev` | Exclusive maintenance windows for servers |
| [Discovery](discovery/) `discovery.metal.ironcore.dev` | Hardware inventory collected during discovery boot |
| [Readiness](readiness/) `readiness.metal.ironcore.dev` | Validation of discovered network wiring |
| [Vendor Console](vendorconsole/) `vendorconsole.metal.ironcore.dev` | Integration with vendor management consoles |

Each group overview links to every resource kind in that group. Resource pages describe the reconciliation behavior and end with an example manifest.

The [Readiness Gates](../concepts/readiness-gates.md) guide covers the separate cross-group mechanism for sequencing BMC and BIOS operations.

## API Reference

The generated [API Reference](../api-reference/api.md) provides field-level documentation for every resource type, including selected validation metadata and defaults. It does not render CEL expressions, such as immutability rules. Running `make docs` generates it from the Go API types with `crd-ref-docs`; do not edit the generated Markdown directly.
