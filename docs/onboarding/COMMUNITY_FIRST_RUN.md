# Community First-Run Guide (Agent + Human)

**Audience:** Developers and operators getting started with ZQK.  
**CLI:** Examples use the canonical executable `zqk`.  
**Kernel Directory:** `.zqk/` stores local kernel state and runtime artifacts; project configuration resides in `config/`.

## 60-second capability demo

Buyer/procurement smoke with concrete commands: [../demos/SIXTY_SECOND_CAPABILITY.md](../demos/SIXTY_SECOND_CAPABILITY.md).

## Quickstart (< 60s Brownfield or Greenfield)

You do **not** need a greenfield repo or a tracker migration to adopt ZQK. Drop it into any existing codebase in under 60 seconds with zero edits to tracked files—keep using GitHub Issues or Linear while giving your AI coding agents persistent task memory and bounded code search.

**Existing Project (Brownfield Drop-In — <60s, Zero Tracked File Edits):**
```bash
# Install once (no GITHUB_TOKEN required; see full install options below)
curl -sSL https://zqk.dev/install.sh | sh

cd your-existing-repo
zqk prime                                  # Seed local AST & trigram caches in <5s (zero git diff)
zqk sync github --repo owner/repo          # Optional: sync GitHub Issues into backlog_item objects
# Or Linear: zqk sync linear --team ENG --dry-run
zqk sync status                            # Check external tracker sync health & stats
zqk system agent-onboard                   # Detect IDE/agent host, prime rules, & seat agent
zqk workflow whats-next                    # Discover active work & shovel-ready tasks
```

**Zero-Bloat `zgrep`-First Adoption (`zqk init --lite`):**
Land with fast indexed search and Day-1 Pilot ROI telemetry without seeding `.zqk/process/` CAS objects, then expand to the full Knowledge Kernel whenever you are ready:
```bash
cd your-existing-repo
zqk init --lite                            # Minimal .zqk/{cache,logs,state}, IDE rules, trigram index (no .zqk/process CAS)
zqk init --lite --with-mcp --with-hooks    # Also wire project-scoped MCP configs + PreToolUse zgrep compliance hook
zqk grep --roi                             # View Day-1 Pilot ROI compliance scorecard
zqk init --merge                           # Expand in place to full Knowledge Kernel anytime (preserves lite artifacts)
```
A lite workspace has no Knowledge Kernel, so kernel commands such as `zqk new goal`, `zqk object list`, and `zqk system check` exit non-zero with `ZQK Lite workspace has no Knowledge Kernel` and point you to `zqk init --merge`. Search commands such as `zqk grep` keep working.

See [Polyglot `zgrep` AST Search, Agent Compliance & Pilot ROI Guide](../guides/ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md) and [Buyer ROI Telemetry & PR Done-Gate Guide](../guides/BUYER_ROI_AND_PR_DONE_GATE.md) (including `zqk reports roi --benchmark --repos` for multi-repo fleet benchmarking).

**New Project (Greenfield):**
```bash
mkdir my-project && cd my-project
zqk init                                   # Top-level alias for zqk system init (seeds starter roadmap)
zqk init --no-starter                      # Experienced/CI mode: clean kernel without starter spine (alias: --experienced)
zqk workflow whats-next                    # Discover mission & next work
zqk test-drive                             # Optional: interactive 60-second tour
zqk ui -w                                  # Launch Visual Web Studio
zqk do                                     # Autonomously claim and execute work
```
Greenfield `zqk init` defers per-file fsync barriers while it seeds the kernel and issues one durability barrier at the end. If init is interrupted before that barrier (Ctrl-C, crash, power loss), `.zqk/state/init_incomplete.json` stays behind and a plain `zqk init` rerun resumes and rewrites the init-owned files instead of failing with `project already initialized`. Writes outside init keep their per-write durability.

**Air-Gapped / Sovereign Offline Execution (Ollama):**
Run completely offline with zero WAN connectivity on Apple Silicon (M1–M4) or local GPU:
```bash
# Ensure local Ollama is running (127.0.0.1:11434) with e.g. qwen2.5-coder:32b
zqk system init --with-onboarding-roadmap
zqk system agent-onboard      # Detects Ollama, primes offline directives & seats personas
zqk do                        # Executes autonomous loop locally with deterministic AST gating
```
See [Sovereign Air-Gapped AI Engineering Specification](../architecture/SOVEREIGN_AIRGAPPED_AI_ENGINEERING.md).

## Install

**No `GITHUB_TOKEN` required** for the public stranger path. `scripts/install.sh` tries public release binaries, then `go install`, then source. Private/pre-release assets still accept `GITHUB_TOKEN` when you need them.

### One-liner (macOS & Linux)
```bash
# Canonical installer (global ~/.local/bin/zqk):
curl -sSL https://zqk.dev/install.sh | sh

# Project-local install into ./bin/zqk (recommended for Claude Code / isolated repos):
curl -sSL https://zqk.dev/install.sh | ZQK_INSTALL_DIR=./bin sh

# Force unauthenticated (ignore logged-in gh): ZQK_INSTALL_UNAUTH=1 … | sh
```
*(Mirror URL: `https://raw.githubusercontent.com/zqk-os/zqk/main/scripts/install.sh`.)*

### Homebrew (macOS & Linux)
```bash
brew tap zqk-os/tap
brew install zqk
```

## Project-Based vs. User-Home Setup
Once `zqk` is installed (via Homebrew or binary), choose how to scope `.zqk/`:

- **Project-Based (Recommended for teams & single repos):**
  ```bash
  cd your-repo && zqk prime && zqk system agent-onboard --apply
  ```
  Keeps `.zqk/` isolated inside each repository—smaller, focused knowledge graphs and Git-portable state across teammates and CI.
- **User-Home (Single kernel across multiple local folders):**
  ```bash
  cd ~ && zqk prime && zqk system agent-onboard --apply
  ```
  Runs one `~/.zqk/` kernel across a wider breadth of folders from one place; run `zqk system check --auto-remedy` periodically to maintain kernel hygiene and performance.

## Uninstall (Clean Removal or Selective Preservation)
To remove ZQK cleanly—or preserve specific data such as `.zqk/process/` task history, `config/`, or IDE rules:

```bash
# Interactive uninstaller (prompts what to keep):
./scripts/open-core/uninstall.sh

# Full clean wipe (make it like ZQK was never there):
curl -fsSL https://zqk.dev/uninstall.sh | sh -s -- --yes --user-home

# Keep task/requirement history (.zqk/process/) and keys, remove everything else:
./scripts/open-core/uninstall.sh --yes --keep-process --keep-config
```
Preview any removal safely first with `--dry-run` (also supports `--keep-ide-rules` and `--keep-binary`; for Homebrew, run `brew uninstall zqk`).

### GitHub Release Binaries, Checksum & Cosign Verification
Pre-compiled release archives, SHA256 checksums, and keyless Cosign signature bundles (`.sig` + `.pem`) are available at:
https://github.com/zqk-os/zqk/releases/latest

Verify downloaded release archives using SHA256 checksums and keyless Cosign OIDC verification:
```bash
# 1. Verify archive SHA256 checksum (works offline)
shasum -a 256 -c zqk_<version>_checksums.txt --ignore-missing

# 2. Verify keyless Cosign signature on the checksums manifest
cosign verify-blob \
  --certificate zqk_<version>_checksums.txt.pem \
  --signature zqk_<version>_checksums.txt.sig \
  --certificate-identity-regexp "^https://github.com/zqk-os/zqk/\.github/workflows/release\.yml@refs/tags/v" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  zqk_<version>_checksums.txt
```
*(To enforce fail-closed Cosign verification during installation, set `ZQK_REQUIRE_COSIGN=1` when running `install.sh`.)*

> **Note on `zqk grep` vs `zgrep`:** Always invoke `zqk grep` (or `./bin/zqk grep`) in scripts and agent prompts. On macOS, bare `zgrep` resolves to `/usr/bin/zgrep` (gzip-grep) unless your project `bin/` directory precedes `/usr/bin` on `PATH`.

> **Note on `zqk new <kind>` vs `zqk object create` & Minted IDs:** Use `zqk new <kind> --title "..."` (adding `--cas` to materialize directly into CAS) for ergonomic authoring onto the draft plane; use `zqk object create|update|promote` when persisting or mutating structured YAML files directly. Newly minted IDs use timestamp-hash format (`<PREFIX>-<unix_ns>-<short_hash>`, e.g. `VIS-<unix_ns>-<hash>`, `BLI-<unix_ns>-<hash>`); shorthand IDs like `BLI-001` in examples are illustrative placeholders.

### Build from Source
```bash
make                 # → ./bin/zqk  (or ./bin/<brand.executable_name>)
./bin/zqk --version
# equivalent: ZQK_INSTALL_METHOD=source ./scripts/install.sh
```

**TTFA smoke (< 2 min):** `./scripts/open-core/ttfa-unauth-smoke.sh` — unsets `GITHUB_TOKEN`/`GH_TOKEN`, installs from local source, times `zqk init` + `zqk workflow whats-next`, fails if measured wall > 120s.

Use `zqk` (or `./bin/zqk` from this tree). **Do not** `export ZQK_PROJECT_ROOT` in your shell profile.

### 1-Click Cloud Sandbox (GitHub Codespaces)
[![Open in GitHub Codespaces](https://github.com/codespaces/badge.svg)](https://codespaces.new/zqk-os/zqk)

Launch a zero-touch development environment in under 60 seconds with zero local dependencies:
1. Click the **Open in GitHub Codespaces** badge above.
2. The container automatically compiles `./bin/zqk`, configures MCP daemon bindings, and seeds the agent host seat.
3. Start exploring right away:
   ```bash
   ./bin/zqk ui -w     # Launch Web Studio
   ./bin/zqk do        # Run autonomous swarm loop
   ```

## Fail-closed sequence

```bash
zqk test-drive                                    # Guided interactive tour of the Knowledge Kernel & swarm execution
zqk init                                          # Greenfield setup (skip if .zqk/ exists)
zqk system agent-onboard                          # Detect IDE/Ollama, prime rules, & seat agent
zqk quickstart                                    # Bootstrap walkthrough (alias: zqk quick-start)
zqk system start-here                             # Object-first onboarding tutorial
zqk workflow whats-next                           # Discover active plan and shovel-ready tasks
zqk do                                            # Autonomously claim and execute work
zqk ui -w                                         # Launch visual Web Studio (timeline & DAG)
zqk state stream --dashboard                      # Real-time ANSI visual seismograph
```

| Stage | What it does | If it fails |
|-------|----------------|-------------|
| **detect** | Find Cursor / Claude Code / Cline / Windsurf / Gemini / Ollama markers | Continue without an IDE/local agent |
| **auth** | Local system account. Leftover `~/.zqk/credentials` must not block an empty directory | `./bin/zqk system init` first, or run `./bin/zqk auth login` to create or reuse a session |
| **seat** | Idempotent `PER-DEFAULT-*` seating (same as init) | `./bin/zqk system seed-default-agent-seating` |
| **prime_workspace** | Write regenerable vendor directives into **missing** files only (`--force` to overwrite) | Fix permissions; re-run |
| **prime_kernel** | Write `.zqk/agent-runtime/agent_workspace_sync.json` | Fix `.zqk/agent-runtime` writes |
| **smoke** | Confirm directives + sync report | Re-run without `--skip-prime` |

```bash
./bin/zqk system agent-onboard --detect-only --format json
./bin/zqk system agent-onboard --dry-run --format json
```

## Greenfield

```bash
mkdir my-project && cd my-project
zqk init
```

Init **seeds the starter Gantt in-process** (org → mission → vision → goal → workstream → plan) and writes slim retention/audit jobs. Optional flags `--with-onboarding-roadmap` / `--with-maintenance-jobs` are aliases for those outcomes — they do not fail.

For experienced operators or CI automation that prefer a clean kernel without the `*-STARTER-COMMUNITY-001` onboarding spine:

```bash
# Skip starter spine seeding on a single project (alias: --experienced)
zqk init --no-starter

# Persist clean-init default across all future projects (~/.config/zqk/config.yaml)
printf 'init:\n  no_starter: true\n' > ~/.config/zqk/config.yaml

# Safely unlink and remove an existing starter spine in one atomic pass
zqk system starter-remove --dry-run
zqk system starter-remove
```

Background loops (unified overseer supervising `scheduler`, `ambient`, `steward`, and `privileged-writer`):

```bash
zqk daemon recycle             # Start (or upgrade/adopt) all project daemons under the overseer
zqk daemon status              # Inspect supervised, unsupervised, and stale-binary daemon state
zqk daemon service install     # Optional (macOS): persist project overseer as a LaunchAgent
```

> **Upgrades:** After installing a newer `zqk` binary, run `zqk daemon recycle` (or `zqk daemon restart`) to gracefully stop any standalone or stale-binary daemons for this project and restart them under the overseer on the current binary. If your IDE maintains a persistent `zqk mcp serve` connection, reconnect/reload the MCP server to pick up the new binary. Standalone `zqk scheduler start` is reserved for testing or minimal single-daemon workloads.

First-run CRUD, `object list`, and `whats-next` work without background daemons. Start the overseer when you want the organism to keep running after you close the shell.

Init's maintenance jobs are **kernel survival** (retention, object validation, caches). They are not a prompt to configure linting. Lint, policy, and integrity timers are an optional source-code pack — see [Scheduler and maintenance](../howto/SCHEDULER_AND_MAINTENANCE.md).

## Intent Discovery & The Holonic Consciousness Architecture

ZQK models multi-agent engineering not as transient LLM chat prompts, but as a persistent, self-evolving **holonic consciousness**:
- **The Intent Seed:** Every initiative begins with human operator intent objectified as persistent Vision (`VIS-*`) and Mission (`MIS-*`) objects.
- **The Nervous System & Spinal Cord:** The 5-layer cascade (`Vision/Mission` ➔ `Goals` ➔ `Priority Plans` ➔ `Requirements` ➔ `Backlog Items`) anchors high-level strategic compass points down to AST-verified code mutations.
- **The Middle-Brain Holons (Amygdala):** Ambient routines, filesystem watchers, repository branch hygiene monitors, and automated information processors operate autonomously to maintain their specific subsystem ecosystems without human micro-management.

When greenfield onboarding (`PRI-STARTER-COMMUNITY-001`) begins, the pairing agent walks the operator through intent capture before locking execution:
```bash
# Objectify the high-level intent seed
zqk new vision --title "<Your High-Level Vision>"
zqk new mission --title "<Your Active Mission>"
zqk new goal --title "<Timeless Strategic Compass>"
zqk new plan --title "<1-Cycle Bounded Batch>"

# Generate complete Three-Fold Proof traceability with one command
zqk workflow gen-trace-pipeline <REQ-ID>

# Immediately launch concurrent, token-budgeted execution
zqk do
```

## Mint Intent & Features (`zqk new <kind>`)

ZQK organizes work into an authoritative 5-layer cascade: **Vision/Mission ➔ Goals ➔ Priority Plans ➔ Requirements ➔ Backlog Items**.
Mint new objects onto the safe Draft Plane using `zqk new <kind>` (never edit `.zqk/process/` YAML directly):

```bash
# 1. High-level strategic compass (timeless intent)
zqk new goal --title "Support Dark Mode Theme"

# 2. Time-bounded 1-cycle execution batch (aimed toward a milestone)
zqk new plan --title "Dark Mode Sprint 1"             # Aliases: priority_plan, pri

# 3. Whole feature functional requirement (declares criteria)
zqk new req --title "Render dark CSS color variables" # Aliases: requirement

# 4. Atomic work unit (satisfies 1–3 criteria)
zqk new bli --title "Implement CSS token mapping"     # Aliases: backlog_item

# 5. Non-functional technical debt or test fixes
zqk new td --title "Fix theme switch test flake"      # Aliases: technical_debt
```

Link relationships across the knowledge graph with `zqk object ref add`:
```bash
zqk object ref add BLI-001 REQ-001                    # Link atomic task to parent requirement
zqk object ref add REQ-001 CRIT-001 CRIT-002          # Link acceptance criteria to requirement
```

Promote verified items from draft to authoritative CAS with `zqk object promote <id>`, or run `zqk do` to claim and execute them autonomously.
See [First-Run Object Tutorial](./FIRST_RUN_OBJECT_TUTORIAL.md) for full relational and lifecycle details.

## In-Process Code Search (`zqk grep`)

Use `zqk grep` (alias `zgrep`) instead of external `grep` or `find`. It runs in-process searches using persistent trigram indexing, compact grouped output (`-f compact`), and **13-language polyglot zero-CGO AST parsing** (Go, TypeScript/JavaScript, React, Vue.js, Python, Rust, Java, C#, C/C++, Kotlin, Swift, Ruby, PHP, and Shell) to prevent token blowup in AI agent context windows:

```bash
zqk grep "MyStruct" pkg/                                       # Trigram indexed search
zqk grep --ast --kind struct .                                 # Polyglot AST query (structs/classes across 13+ languages)
zqk grep --ast --lang python,typescript,rust --kind func .     # Language-filtered polyglot AST query
zqk grep --ast --recv Engine .                                 # AST method query (Go receiver, class, or Rust impl target)
zqk grep "error" -f compact --max-tokens 2000                  # Compact token-budgeted output for AI agents (-f json for JSON)
```

See [Polyglot AST Grep Guide](../guides/POLYGLOT_AST_GREP_GUIDE.md) and [CLI Grep Subsystem Guide](../guides/CLI_GREP_SUBSYSTEM_GUIDE.md).


## After green

1. `zqk quickstart` — bootstrap walkthrough (`zqk quick-start`). `zqk system start-here` is the separate object-first tutorial. See [`QUICKSTART.md`](./QUICKSTART.md).
2. `zqk new <kind>` — mint goals, priority plans, requirements, or atomic backlog items (`zqk new goal`, `zqk new plan`, `zqk new req`, `zqk new bli`).
3. `zqk ci init` — scaffold zero-config GitHub Actions CI/CD and Homebrew formula.
4. `zqk swarm dispatch` — one-click autonomous worker swarm dispatch with token budgeting and AST verification.
5. `zqk system agent-onboard` (primary 1-command host setup); use `zqk mcp install` if writing/updating IDE MCP JSON configs, and `zqk mcp ensure --tcp 127.0.0.1:8443` only when you want the persistent background TCP MCP daemon.
6. `zqk run <url|file>` — run a portable agent swarm package.
7. `zqk state stream --dashboard` — stream live change journal mutations and CPCP status with the visual seismograph.
8. `zqk state tree` — inspect the live knowledge graph hierarchy.
9. `zqk object list` — first-run scoreboard.
10. `zqk object inspect` — interactive object inspector, lineage radar, and live Policy Studio.
11. `zqk system dashboard` (or `zqk ui`) — Mission Control Console with dedicated Audit Tab (`--tab audit`).
12. `zqk test dashboard --check-dod` — test_case ↔ criteria lineage and 100% Definition of Done verification.
13. `zqk workflow whats-next --format json --agent-id <seat>` — inbox-aware orientation (passing `--agent-id` surfaces directed wakes).
14. `zqk explain` / `zqk glossary` — schema-grouped kernel vocabulary. Look up a term (`zqk explain CAP_LOOP_CONTRACT`), list all groups, or filter with `--scheme VOC-KERNEL-ACRONYMS|ARCHITECTURE|CLI|PROCESS` (homonyms such as CEF disambiguate by schema). See [CAP_LOOP_CONTRACT.md](../architecture/CAP_LOOP_CONTRACT.md).

ZQK Core provides the complete system kernel: object lifecycle, spec origination, command codegen, unified daemon overseer (`zqk daemon status|recycle|restart|service`), scheduler jobs (`zqk scheduler list|submit|trigger`), and Model Context Protocol (MCP) integration are fully native and offline-capable out of the box.
