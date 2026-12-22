# ADR: Unified Vendor-Capability Registry (`F-ARCH-007`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/vendorregistry/`, `pkg/agentdelivery/host_model_adapter.go`, `pkg/agentprompt/host.go`, `pkg/swarm/usage_ingest.go`
- **CEF Finding:** `F-ARCH-007` (Introduce one vendor-capability registry)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-ARCH-007` identified duplicated vendor-specific normalization tables, host capability switches, model-tier alias tables, and workspace/environment detection markers spread across multiple packages:

- `pkg/agentdelivery/host_model_adapter.go` maintained its own `NormalizeHostVendor` switch and hardcoded static model-tier alias tables for `claude_code`, `antigravity`, and `generic`.
- `pkg/agentprompt/host.go` duplicated canonical host constants, alias normalization (`claude-code`, `claude`, `agent`), prompt-profile support checks, and environment/workspace markers (`CLAUDECODE`, `CLAUDE_CODE_ENTRYPOINT`, `.mcp.json`, `.agent`, `ANTIGRAVITY.md`, `.cursor`, `.cursorrules`, `.ide`, `.iderules`).
- `pkg/swarm/usage_ingest.go` duplicated vendor constants and a separate `NormalizeUsageVendor` switch for usage-transcript ingestion.

Because these tables evolved independently, adding a vendor alias, capability flag, or marker required synchronized edits across unrelated packages and risked silent drift between prompt profiling, model routing, and usage accounting.

## Decision

Introduce a stdlib-only leaf package, `pkg/vendorregistry`, as the single thread-safe source of truth for agent and host vendor identity, aliases, model-tier aliases, adapter vendor mappings, capability flags, and detection markers:

1. **Zero-Cycle Leaf Package (`pkg/vendorregistry`):**
   - Imports only the Go standard library (`errors`, `maps`, `slices`, `sort`, `strings`, `sync`), allowing any higher-level package (`pkg/agentdelivery`, `pkg/agentprompt`, `pkg/swarm`, etc.) to consume it without introducing import cycles.
   - Defines canonical vendor ID constants: `VendorClaudeCode` (`claude_code`), `VendorAntigravity` (`antigravity`), `VendorCursor` (`cursor`, display name `Cursor`, markers `.cursor`, `.cursorrules`, `.ide`, `.iderules`), `VendorGrokBuild` (`grok_build`, display name `Grok Build`, aliases `grok`, `grok-build`, marker `.grok`), `VendorCline` (`cline`), `VendorRooCode` (`roo_code`), `VendorZed` (`zed`), `VendorContinue` (`continue`), `VendorAider` (`aider`), `VendorWindsurf` (`windsurf`), and `VendorGeneric` (`generic`), alongside `DefaultModelAlias` (`inherit`).
2. **Immutable `CapabilityDescriptor` Snapshots & Concurrency-Safe `Registry`:**
   - `CapabilityDescriptor` declares `ID`, `DisplayName`, `Aliases`, `AdapterVendor`, `ModelAliases`, `DefaultModelAlias`, `SupportsPromptProfile`, `SupportsUsageIngest`, `EnvMarkers`, and `ProjectMarkers`.
   - `Registry` coordinates concurrent reads and registrations with `sync.RWMutex`. `NewRegistry()` pre-populates all 11 built-in canonical vendors (supporting both `Cursor` and `Grok Build` side-by-side) and aliases (`claude-code`, `claude`, `agent`, `grok-build`, `grok`, `roo`, `roo-code`, `codeium`).
   - `Lookup(raw)` and `List()` return defensive copies of all maps and slices (`maps.Clone` / `slices.Clone`), and `Register(desc)` copies and normalizes incoming descriptors so external mutations cannot corrupt registry state.
   - `List()` returns descriptors in deterministic ascending order by canonical `ID`.
   - `ResolveModelAlias(rawVendor, tier)` resolves tier strings (`fast`, `standard`, `heavy`, `local`, `inherit`) case-insensitively and defaults to `DefaultModelAlias` (`inherit`).
   - `AdapterVendors(rawVendor)` resolves composite `"ide"` to `["generic", "cursor"]` and single vendors to their configured `AdapterVendor`.
   - Package-level convenience entry points (`Default()`, `Normalize`, `Lookup`, `List`, `ResolveModelAlias`, `SupportsPromptProfile`, `SupportsUsageIngest`, `AdapterVendors`) delegate to the pre-populated default registry.
3. **Backward-Compatible Consumer Migrations:**
   - `pkg/agentdelivery/host_model_adapter.go`: `NormalizeHostVendor` delegates to `vendorregistry.Normalize` (mapping empty input to `generic`), and `NewHostModelAdapterRegistry` builds built-in adapters from `vendorregistry.Default().List()`.
   - `pkg/agentprompt/host.go`: `Host*` constants alias `vendorregistry.Vendor*`, `NormalizePromptHost` delegates to `vendorregistry.Normalize` (preserving `HostAuto` for empty input), `ValidatePromptHost` checks `vendorregistry.SupportsPromptProfile`, and `isClaudeCodeEnv` / `hasClaudeCodeProjectMarkerOnly` read `EnvMarkers` and `ProjectMarkers` from `vendorregistry.Lookup`.
   - `pkg/swarm/usage_ingest.go`: `UsageVendor*` constants alias `vendorregistry.Vendor*`, and `NormalizeUsageVendor` delegates to `vendorregistry.Normalize` plus `vendorregistry.SupportsUsageIngest`, preserving exact error contracts.

## Invariants & Fail-Closed Boundaries

1. **Stdlib-Only Leaf Boundary:** Production code in `pkg/vendorregistry` MUST NOT import any internal or third-party package outside the Go standard library.
2. **Fail-Closed Registration:** `(*Registry).Register` rejects a `nil` receiver (`ErrNilRegistry`) and empty/whitespace `ID` values (`ErrEmptyVendorID`). Re-registering an existing vendor cleans up stale aliases before binding the replacement set.
3. **Defensive Immutability:** Mutating slices or maps passed to `Register` or returned by `Lookup` / `List` MUST NOT affect stored registry state.
4. **Safe Unknown & Empty Fallbacks:** `Normalize` returns `""` for empty input and the lower-trimmed raw string for unregistered vendors; `Lookup` returns `ok=false`; `SupportsPromptProfile` and `SupportsUsageIngest` return `false`; `ResolveModelAlias` defaults to `"inherit"`.
5. **Race-Free Concurrency:** Concurrent `Register`, `Lookup`, `Normalize`, `List`, `ResolveModelAlias`, `AdapterVendors`, and capability checks are verified under `go test -race`.

## Consequences

- Eliminates duplicate vendor normalization switches, model-tier alias tables, and host detection marker lists across `pkg/agentdelivery`, `pkg/agentprompt`, and `pkg/swarm`.
- Adding a new vendor alias, model tier mapping, capability flag, or detection marker now happens in one audited leaf package.
- Preserves 100% backward compatibility for all exported constants, functions, and error strings in migrated consumer packages.

## Verification

- `go test -race ./pkg/vendorregistry/... ./pkg/agentdelivery/... ./pkg/agentprompt/... ./pkg/swarm/...` — verifies built-in catalog order, alias normalization, model-tier resolution, adapter vendor mapping, defensive immutability, fail-closed negative boundaries, concurrent `-race` safety, and backward-compatible consumer behavior.
- `golangci-lint run --config=.golangci.yml ./pkg/vendorregistry/... ./pkg/agentdelivery/... ./pkg/agentprompt/... ./pkg/swarm/...` — 0 lint issues.
- `zqk-vet --suite hygiene`, `zqk-vet --suite tree_police`, and `zqk-vet --suite docs` — 0 errors, 0 warnings.
- `scripts/open-core/check-public-release-payload.sh` — `RESULT=PASS`.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [`KERNEL_VENDOR_INSTRUCTION_PROJECTION.md`](./KERNEL_VENDOR_INSTRUCTION_PROJECTION.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
