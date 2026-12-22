# ADR: Curated Top-Level CLI Help Surface & Progressive Discovery

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `cmd/zqk/app` (`help_surface.go`, `help_surface_test.go`, `root.go`, `root_commands.go`)
- **CEF Finding:** `F-UX-007` (Reduce top-level command and onboarding entrypoint sprawl)

---

## Context

Prior to this change, running `zqk --help` rendered the entire registered top-level command tree at once: 80 non-hidden domain commands across four public groups (plus `help`, and up to 82 domain commands when admin/test groups are present). For first-time developers and AI agent operators, printing over 80 top-level commands on Day-0 obscured the core onboarding entrypoints (`init`, `onboard`, `quickstart`, `prime`) and everyday workflow verbs (`do`, `go`, `object`, `new`, `plan`, `workflow`, `system`, `test`, `grep`, `query`, `mutate`, `explain`).

CEF finding `F-UX-007` flagged this top-level sprawl while requiring that any curation preserve strict backward compatibility:

1. Every registered top-level command MUST remain directly executable (`zqk <cmd> ...`) and inspectable (`zqk <cmd> --help`, `zqk help <cmd>`).
2. Shell completion (`zqk completion bash|zsh|fish`) and command-spec parity (`TestCommandSpecParity`) MUST remain unaffected.
3. Operators and power users MUST retain deterministic single-command access to the complete command tree (`zqk help --all` and `zqk --help --all`).
4. All four public command groups (`Getting Started:`, `Everyday Commands:`, `Integrations & Automation:`, `Advanced Knowledge Kernel:`) MUST remain non-empty in default help output.

---

## Decision

Introduce a curated top-level root help renderer and custom `help` subcommand in `cmd/zqk/app/help_surface.go`, wired into `ensureCommandsRegisteredLocked()` in `cmd/zqk/app/root.go`.

### 1. Progressive Disclosure Flow

```mermaid
flowchart TD
    A["CLI Help Request"] --> B{"Target Command?"}
    B -->|"Subcommand (zqk cmd --help / zqk help cmd)"| C["Default Cobra Help (Unmodified Full Subcommand Output)"]
    B -->|"Root Command"| D{"--all Flag Set?"}
    D -->|"No (zqk --help / zqk help)"| E["Curated Root Help (<= 25 Visible Commands + Footer Hint)"]
    D -->|"Yes (zqk help --all / zqk --help --all)"| F["Complete Registered Command Tree (All Non-Hidden Commands)"]
```

### 2. Non-Destructive Curation Mechanics

- **No Command Removal or Hiding:** All top-level commands remain registered and non-hidden on `rootCmd`, preserving `rootCmd.Find`, direct invocation, shell completion, `TestHelpExamplesAndCommandTreeParity`, and `TestCommandSpecParity`.
- **Root-Scoped Help & Usage Handlers:** `configureCuratedHelpSurface` installs root-scoped `HelpFunc` and `UsageFunc` wrappers that delegate immediately to Cobra's default handlers whenever `cmd != root`.
- **Stateless `--all` Flag Reset:** Both `rootCmd` (local `--all` flag, non-persistent to prevent subcommand flag collisions) and the custom `help` subcommand (`--all`) reset the flag state after rendering so repeated in-process executions never leak `--all=true`.
- **Everyday Placement of `new`:** `cmd/zqk/app/root_commands.go` places the `new` draft-minting shortcut in the `everyday` group so onboarding and daily CRUD verbs stay co-located.
- **Progressive-Disclosure Footer:** Curated default output closes with:
  `Showing 24 curated commands (of 80 total). Run "zqk help --all" to display all commands, or "zqk [command] --help" for details.`

### 3. Before / After Surface Reduction

| Surface Metric | Before | After (Default `zqk --help`) | Full Tree (`zqk help --all`) |
| :--- | ---: | ---: | ---: |
| Standard `zqk` grouped top-level commands | 80 | 24 | 80 |
| Standard `zqk` total rows (including `help`) | 81 | 25 | 81 |
| Test / admin binary grouped commands | 82 | 24 | 82 |
| Public command groups populated | 4 / 4 | 4 / 4 | 4 / 4 |
| Default visible ceiling (`<= 25`) | Exceeded (+56) | **Compliant (24 / 25)** | Complete tree |

### 4. Curated Default Command Allowlist (24 Commands)

| Command Group | Count | Curated Commands |
| :--- | ---: | :--- |
| **Getting Started** (`getting_started`) | 4 | `init`, `onboard`, `prime`, `quickstart` |
| **Everyday Commands** (`everyday`) | 12 | `do`, `explain`, `go`, `grep`, `mutate`, `new`, `object`, `plan`, `query`, `system`, `test`, `workflow` |
| **Integrations & Automation** (`integrations`) | 4 | `daemon`, `feed`, `mcp`, `scheduler` |
| **Advanced Knowledge Kernel** (`advanced`) | 4 | `agent`, `docman`, `graph`, `spec` |
| **Additional Commands** | 1 | `help` |

---

## Fail-Closed Verification (Three-Fold Proof)

Enforced in `cmd/zqk/app/help_surface_test.go` via `validateCuratedHelpSurface` and `parseRenderedHelpCommandNames`:

1. **Static Floor (`TestHelpSurface_StaticFloor`):** Asserts default `zqk --help` renders `<= 25` visible commands, populates all four public group sections, prints the `help --all` progressive-disclosure hint, and confirms `zqk help --all` exposes every registered non-hidden command with zero omissions.
2. **Operational Proof (`TestHelpSurface_OperationalProof`):** Executes `zqk --help`, `zqk help`, `zqk help --all`, `zqk --help --all`, and both `zqk <cmd> --help` and `zqk help <cmd>` on curated (`init`, `onboard`, `object`, `docman`) and non-curated (`convergence`, `vector`, `router`, `keystore`, `eval`) commands under `-race`, verifying zero flag-state leakage and zero regressions.
3. **Negative Adversarial Boundaries (`TestHelpSurface_NegativeBoundaries`):** Proves fail-closed rejection when the curated allowlist exceeds 25 visible commands, references an unknown/hidden command, leaves any public group empty, or omits any registered non-hidden command from `help --all`.

---

## Consequences & Trade-Offs

### Positive

- Cuts default Day-0 root help cognitive load by 70% (`80 -> 24` grouped commands) while preserving 100% of CLI functionality and discoverability.
- Zero breaking changes for scripts, automation, shell completions, command-spec parity, or help golden tests (`TestHelpMenuParity`).
- Deterministic fail-closed regression guard prevents future top-level command additions from re-bloating the default help surface.

### Trade-Offs

- Newly added top-level commands appear automatically under `zqk help --all`, but require an explicit allowlist update (and ceiling check `<= 25`) in `cmd/zqk/app/help_surface.go` to appear in default `zqk --help`.
- Scripts parsing `zqk --help` to enumerate the full command tree should invoke `zqk help --all` instead.

---

## Related Documents

- [`CLI_COMMAND_TAXONOMY_STANDARDS.md`](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [`ORPHAN_VERBS_RETIREMENT_AND_CANONICAL_DOMAIN_MAPPING.md`](./ORPHAN_VERBS_RETIREMENT_AND_CANONICAL_DOMAIN_MAPPING.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md) (`F-UX-007`)
