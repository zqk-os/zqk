# ADR: Uniform Structured YAML (`-f yaml`) CLI Output Parity

**Status:** Accepted  
**Date:** December 2026  
**Scope:** `cmd/zqk/*`, `pkg/cli`, `pkg/cliapp`, `cmd/zqk/testdata/help_golden`

---

## Context

Autonomous agents, CI pipelines, and human operators invoke `zqk` commands across dozens of subsystems (`gate`, `explain`, `inbox`, `healthchk`, `matrix`, `io`, `steer`, `eval`, `mutate`, `query`, `router`, `vector`, `system`, `prime`, `state`, `docman`, `mcp`, `pack`, `graph`, `ci`, `grep`). Historically, many commands supported `-f json` alongside human-readable table/text output, while omitting `-f yaml` (or accepting `-f yaml` without normalizing whitespace/casing).

For LLM agents operating under strict token budgets and human operators inspecting nested kernel structures in terminals, YAML provides ~25–35% lower token overhead than pretty-printed JSON while preserving full structural fidelity and clean piping into `yq`, `jq`, and Go `gopkg.in/yaml.v3` parsers.

---

## Decision

Every `zqk` command that exposes `-f` / `--format` structured output MUST support **both** `json` and `yaml` with identical payload schemas:

1. **Normalized Format Parsing:**
   - Parse `--format` via `strings.ToLower(strings.TrimSpace(format))`.
   - Accept `"json"` and `"yaml"` (and `"yml"` where already supported) consistently.
   - Where a legacy `--json` boolean flag exists (for example, `zqk system holon-status --json`), `--json` takes precedence over `-f yaml` for backward compatibility.
2. **Schema Parity:**
   - Marshal the exact same Go struct or payload map for both `-f json` (`json.MarshalIndent(payload, "", "  ")`) and `-f yaml` (`yaml.Marshal(payload)`).
   - Never emit prose banners, ANSI color escape codes, or progress spinners to `stdout` when `-f json` or `-f yaml` is active.
3. **Help Menu & Golden Parity Gate (`TestHelpMenuParity`):**
   - Any change to `--format` flag usage strings (for example, `table, json` → `table, json, yaml`) MUST update the corresponding golden file(s) under `cmd/zqk/testdata/help_golden/*.txt` in the same PR.
   - Verify locally before commit via:
     ```bash
     ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -v -run TestHelpMenuParity ./cmd/zqk
     ```
4. **Deterministic Unit & Race Verification:**
   - Every command gaining `-f yaml` parity MUST include a unit test asserting that `-f yaml` output unmarshals cleanly via `gopkg.in/yaml.v3` with expected top-level keys, passes under `go test -race`, and isolates `ZQK_PROJECT_ROOT` to `t.TempDir()`.

---

## Consequences

### Positive
- Uniform machine-readable UX across the entire `zqk` CLI surface (`-f json` and `-f yaml` work everywhere).
- Lower token consumption for AI agents inspecting structured CLI output.
- Zero schema drift between JSON and YAML outputs because both serialize the same typed Go structs.

### Trade-offs & Guardrails
- Updating flag descriptions requires keeping `cmd/zqk/testdata/help_golden/*.txt` synchronized; `TestHelpMenuParity` enforces this automatically in CI.
- Commands that write WAL or temporary state during tests must register `storage.RunProjectTestTeardown` in `t.Cleanup` so `t.TempDir()` removal never races background writers.

---

## Verification

- **Unit & Race Proof:** `go test -race -count=1 ./cmd/zqk/<subsystem>`
- **Help Golden Parity:** `ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -v -run TestHelpMenuParity ./cmd/zqk`
- **Live Binary Smoke Proof:** Rebuild `./bin/zqk`, recycle daemons (`./bin/zqk daemon recycle --timeout 30s`), and execute `./bin/zqk <subsystem> <subcommand> -f yaml`.
