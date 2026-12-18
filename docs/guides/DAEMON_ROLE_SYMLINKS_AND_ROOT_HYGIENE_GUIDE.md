# Daemon Role Symlinks & Root Artifact Hygiene Guide

Operator guide for `bin/` role-differentiated daemon symlinks and safe project-root artifact sweep. Keeps process tables readable and the workspace free of stale coverage/test leftovers without harming tracked sources or live binaries.

---

## 1. Why Role Symlinks Exist

Long-running workers (scheduler, ambient, privileged writer, overseer, MCP adapters) share one compiled product binary. Role symlinks under `bin/` point at that binary so `ps`/`top`, host supervisors (launchd/systemd), and MCP client configs show distinct names instead of a single generic executable.

Example layout after `zqk system init` or `zqk mcp ensure`:

```text
bin/zqk                      # product binary (regular file)
bin/zqk-sched           -> zqk
bin/zqk-amb             -> zqk
bin/zqk-pw              -> zqk
bin/zqk-overseer        -> zqk
bin/zqk-mcp-daemon      -> zqk
bin/zqk-mcp-ide-adapter -> zqk
```

Under a custom brand (`acme`), names become `acme-sched`, `acme-amb`, `acme-mcp-ide-adapter`, and so on. Upstream `zqk-*` fallbacks remain discoverable for white-label installs.

---

## 2. Canonical Role Map

| Role key | Primary basename (default brand) | Typical consumer |
| :--- | :--- | :--- |
| `sched` | `zqk-sched` (`zqk-scheduler` alias) | Scheduler host unit / daemon child |
| `amb` | `zqk-amb` (`zqk-ambient` alias) | Ambient compute daemon |
| `pw` | `zqk-pw` (`zqk-privileged-writer` alias) | Privileged writer / object daemon |
| `overseer` | `zqk-overseer` | Process-group overseer supervisor |
| `mcp` / `mcp-daemon` | `zqk-mcp-daemon` | MCP server process display |
| `ide-adapter` | `zqk-mcp-ide-adapter` | IDE `mcp.json` command path |
| `proxy` | `zqk-mcp-proxy` | MCP proxy role link |

Service roles are ensured together via `EnsureAllServiceRoleSymlinks` (`pkg/scheduler/hostservice`) during project init. IDE-facing MCP links are refreshed by `EnsureMCPIDERoleSymlinks` / `EnsureMCPRoleSymlink` (`pkg/mcp`) on `zqk mcp ensure` and related install paths.

---

## 3. Naming Invariant (No Double-Suffix)

MCP role basenames are always `<brand>-mcp-<role>`. When the process already runs through a role symlink (`argv0` = `zqk-mcp-ide-adapter`), role helpers strip existing packaging/role suffixes **before** appending `-mcp-<role>`.

| Running as | Requested role | Result |
| :--- | :--- | :--- |
| `zqk` | `ide-adapter` | `zqk-mcp-ide-adapter` |
| `zqk-mcp-ide-adapter` | `ide-adapter` | `zqk-mcp-ide-adapter` |
| `zqk-mcp-proxy` | `proxy` | `zqk-mcp-proxy` |

Never expect `zqk-mcp-ide-adapter-mcp-ide-adapter`. Brand channel suffixes (`-stable`, `-dev`, …) are normalized the same way so env prefixes stay stable.

---

## 4. Operator Recipes

```bash
# Rebuild product binary, then refresh role links via init / MCP ensure
go build -o bin/zqk ./cmd/zqk
zqk system init          # ensures service role suite when bin/<brand> exists
zqk mcp ensure           # refreshes daemon + ide-adapter MCP role links

# Confirm distinguishable process names
ps aux | grep -E 'zqk-(sched|amb|pw|overseer|mcp-)'
```

Do not replace a role symlink with a second compiled binary copy; keep one regular `bin/<brand>` and let role names remain symlinks. Host service resolution prefers role names in `bin/` before falling back to the generic binary.

---

## 5. Root Artifact Hygiene Sweep

Coverage profiles, package test binaries, and ad-hoc archives often land in the **project root** during local verification (`coverage.out`, `pkg.test`, `bundle.tar.gz`). Maintenance and doctor paths sweep those stale **untracked** root artifacts so they do not accumulate across agent worktrees.

### Sweep targets (project root only)

- `*.out` — coverage and tool dump files
- `*.test` — Go package test binaries left after `go test -c`
- `*.tar.gz` — ephemeral archives not part of the tree

### Negative boundaries (must never delete)

- Git-**tracked** files of any extension
- Active `bin/` product binaries and role **symlinks**
- Paths outside the project root

Always prefer a dry-run / doctor inspection pass before destructive cleanup when operating on a dirty worktree. Related `.zqk` lock/temp retention remains under `zqk system resource-hygiene` (see [Resource Hygiene Guide](./RESOURCE_HYGIENE_AND_LEAK_DETECTION_GUIDE.md)).

---

## 6. Related Surfaces

| Surface | Responsibility |
| :--- | :--- |
| `pkg/brand` | Role differentiator names and suffix stripping |
| `pkg/scheduler/hostservice` | Service role symlink ensure + daemon binary resolution |
| `pkg/mcp` | MCP role symlink ensure + process basename invariant |
| `zqk system resource-hygiene` | `.zqk` lock/temp/log retention (companion hygiene) |
| [Branding Guide](./BRANDING_SUBSYSTEM_GUIDE.md) | Channel/role normalization deep dive |
| [CLI Daemon Guide](./CLI_DAEMON_SUBSYSTEM_GUIDE.md) | Overseer supervision taxonomy |
