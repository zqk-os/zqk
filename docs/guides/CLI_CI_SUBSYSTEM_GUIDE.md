# CLI Local CI Subsystem & Ephemeral Worktree Execution Guide

## Overview

The ZQK CLI Local CI subsystem (`cmd/zqk/ci` and `pkg/localci`) provides isolated, reproducible, and deterministic test execution in ephemeral git worktrees. By decoupling test execution from the operator's active working directory, Local CI eliminates test contamination from unstaged modifications, untracked artifacts, or dirty state.

Local CI is implemented in pure Go (`pkg/localci`), completely eliminating legacy shell script dependencies (`scripts/local-ci-*.sh`) and providing cross-platform parity across macOS and Linux environments.

```mermaid
flowchart TD
    subgraph Host["Developer Host / Workspace"]
        Repo["Git Repository Root"]
        Dirty["Working Directory (Uncommitted Changes)"]
    end

    subgraph CLI["CLI CI Subsystem (cmd/zqk/ci)"]
        CmdCI["zqk ci"]
        CmdCheckout["zqk ci checkout"]
        CmdRun["zqk ci run"]
        CmdStatus["zqk ci status"]
        CmdDemote["zqk ci demote"]
        CmdInit["zqk ci init"]
        CmdPreflight["zqk ci release-preflight"]
    end

    subgraph Engine["Local CI Engine (pkg/localci)"]
        WorktreeMgr["Worktree & Swing Manager"]
        ArchiveMgr["Archive & Retention Engine"]
        StateTracker["Pointer & State Tracker"]
    end

    subgraph Storage[".zqk/local-ci Ephemeral Store"]
        Trees[".zqk/local-ci/trees/<short_sha>"]
        Workdir[".zqk/local-ci/workdir (Symlink)"]
        Archives[".zqk/local-ci/archives/ (Tars + Hashes)"]
        Pointers["SOURCE_SHA / PROMOTED_AT / CURRENT.env"]
    end

    subgraph TestRunner["Kernel Test Runner (cmd/zqk/test)"]
        TestCmd["zqk test run --all"]
    end

    CmdCI --> CmdCheckout
    CmdCI --> CmdRun
    CmdCI --> CmdStatus
    CmdCI --> CmdDemote
    CmdCI --> CmdInit
    CmdCI --> CmdPreflight

    CmdCheckout --> WorktreeMgr
    CmdRun --> WorktreeMgr
    CmdRun --> TestCmd

    WorktreeMgr -->|"git worktree add --detach"| Trees
    WorktreeMgr -->|"atomic symlink swing"| Workdir
    WorktreeMgr --> StateTracker
    StateTracker --> Pointers

    CmdCheckout --> ArchiveMgr
    ArchiveMgr -->|"git archive + sha256"| Archives

    CmdStatus --> StateTracker
    CmdDemote -->|"cleanup worktrees & pointers"| Storage
```

---

## Architectural Taxonomy & Core Components

```
cmd/zqk/ci/
├── ci.go                                      # Cobra CLI command builders, flag definitions, and execution dispatch
├── ci_command_checkout_test.go                # Ephemeral worktree checkout and dirty-tree verification tests
├── ci_test.go                                 # Core lifecycle, hierarchy, and unset status verification tests
├── release_preflight.go                       # Automated release pre-flight verification gates and parity checks
├── release_preflight_test.go                  # Release pre-flight gate, flag, and parity verification tests
└── status_format_test.go                      # Structured -f json and -f yaml output parity tests for zqk ci status

pkg/localci/
├── localci.go                                 # Local CI directory resolution, options, and archive retention logic
├── checkout.go                                # Pure-Go worktree creation, symlink swing, archive generation, and skip check
├── demote.go                                  # Worktree removal, symlink removal, and pointer file cleanup
├── git.go                                     # Managed git command execution with context cancellation
├── localci_test.go                            # Git worktree lifecycle and dirty tree rejection tests
└── extra_coverage_test.go                     # Environment variable overrides, archive pruning, and edge case coverage
```

---

## Command Taxonomy & Ergonomics

The CI interface exposes six primary subcommands under `zqk ci`:

### 1. `zqk ci checkout`

Checks out a specific commit or `HEAD` into an isolated git worktree under `.zqk/local-ci/trees/<short_sha>` and atomically points `.zqk/local-ci/workdir` to it:

```bash
zqk ci checkout [flags]
```

**Supported Flags:**
- `--sha <sha>`: Specific git commit SHA to check out (defaults to `HEAD`). When specified, skips the dirty working directory check.
- `--allow-dirty`: Permits checking out `HEAD` even when the active working directory contains tracked uncommitted changes.
- `--no-archive`: Skips generating a `.tar` archive and SHA-256 checksum in `.zqk/local-ci/archives/` for faster turnaround.

**Idempotent Execution Guarantee:**
If the target SHA is already checked out and `.zqk/local-ci/workdir` is valid, `zqk ci checkout` skips redundant worktree recreation and outputs:
```text
local-ci checkout skipped: <sha> already checked out at <workdir>
```

### 2. `zqk ci run`

Performs an isolated checkout (identical to `zqk ci checkout`) and immediately executes the test suite in the isolated worktree:

```bash
zqk ci run [flags]
```

**Supported Flags:**
- `--sha <sha>`: Target git commit SHA to verify.
- `--allow-dirty`: Allows running from `HEAD` with uncommitted changes in the host tree.
- `--no-archive`: Bypasses archive generation.
- `--checkout-only`: Prepares the isolated worktree without executing test cases.

**Execution Flow:**
1. Resolves repository root and options.
2. Checks out the target commit into `.zqk/local-ci/trees/<short_sha>`.
3. Swings the `.zqk/local-ci/workdir` symlink to the new tree.
4. Verifies `go.mod` exists at the root of the isolated worktree.
5. Invokes `zqk test run --all` against the isolated tree, verifying all test cases.

### 3. `zqk ci status`

Displays the current state of the Local CI subsystem, including active commit pointer and workdir link, with full structured output parity (`-f json`, `-f yaml`):

```bash
zqk ci status
zqk ci status -f json
zqk ci status -f yaml
```

**Output Formats:**

*Unconfigured / Pre-checkout State (table/text):*
```text
Local CI status
  SOURCE_SHA=(not set — run: zqk ci checkout)
  workdir=(missing)
```

*Populated / Active State (table/text):*
```text
Local CI status
  SOURCE_SHA=a1b2c3d4e5f60718293a4b5c6d7e8f9012345678
  workdir=/path/to/repo/.zqk/local-ci/workdir
```

*Structured YAML Output (`-f yaml`):*
```yaml
workdir: /path/to/repo/.zqk/ci/workdir
workdir_ready: false
```

*Structured JSON Output (`-f json`):*
```json
{
  "workdir": "/path/to/repo/.zqk/ci/workdir",
  "workdir_ready": false
}
```

### 4. `zqk ci demote`

Removes all ephemeral git worktrees, symlinks, and pointer files created by Local CI without modifying repository branches or git history:

```bash
zqk ci demote
```

**Console Output:**
```text
local-ci demote: worktrees and pointer files removed
```

---

## CI Scaffolding & Release Pre-Flight

### 5. `zqk ci init`

Scaffolds a production-grade GitHub Actions audit workflow (`.github/workflows/zqk-audit.yml`) and Homebrew formula template (`Formula/zqk.rb`):

```bash
zqk ci init
zqk ci init --dry-run
zqk ci init --dry-run -f yaml
```

**Supported Flags:**
- `--dry-run`: Preview workflow and formula generation without writing files.
- `--force`: Overwrite existing workflow and formula files.
- `--workflow-path <path>`: Custom relative path for the generated workflow file.
- `--formula-path <path>`: Custom relative path for the generated Homebrew formula file.
- `-f, --format <fmt>`: Output format (`table`, `json`, `yaml`, `jsonl`, `csv`, etc.; default `table`).
- `-o, --output <path>`: Write structured output to a file.

### 6. `zqk ci release-preflight`

Runs automated release pre-flight verification gates covering semantic version format, release notes presence, public docs hygiene, workspace skill seals, git worktree cleanliness, and optional cross-surface version parity across release docs, static docs-portal HTML, marketing website, and Homebrew Tap formula:

```bash
zqk ci release-preflight --version v0.11.6
zqk ci release-preflight --version v0.11.6 -f json
zqk ci release-preflight --version v0.11.6 -f yaml
zqk ci release-preflight --version v0.11.6 --skip-git
zqk ci release-preflight --version v0.11.6 --allow-untracked-runtime
zqk ci release-preflight --version v0.11.6 --check-all
```

**Supported Flags:**
- `--version <semver>`: Target semantic release version tag (e.g., `v0.11.6`).
- `--repo-root <path>`: Optional repository root path override (defaults to workspace root).
- `--skip-git`: Skip git clean worktree check (useful for offline or fixture verification).
- `--allow-untracked-runtime`: Ignore untracked local ZQK runtime and IDE onboarding files during clean worktree verification (still fails closed on tracked changes or untracked source/docs files).
- `--check-all`: Enable `--check-docs-parity` and auto-discover sibling release surfaces (`../zqkos-website`, `../homebrew-tap/Formula/zqk.rb`, and local `docs/index.html`); explicit path flags override auto-discovery.
- `--check-docs-parity`: Verify release docs, docs-portal HTML, website, and Homebrew formula version parity (auto-enabled when any surface path flag is set).
- `--docs-portal-root <path>`: Optional static docs-portal checkout root path.
- `--website-root <path>`: Optional marketing website checkout root path for version badge parity.
- `--homebrew-formula <path>`: Optional Homebrew Tap `Formula/zqk.rb` path for version and SHA-256 parity.
- `-f, --format <fmt>`: Output format (`table`, `json`, `yaml`, etc.; default `table`).

---

## Workflow Semantics & Invariants

```mermaid
sequenceDiagram
    autonumber
    participant Dev as Operator / Agent
    participant CLI as cmd/zqk/ci
    participant Engine as pkg/localci
    participant Git as Git Engine
    participant FS as Local Filesystem (.zqk/local-ci)
    participant Test as cmd/zqk/test

    Dev->>CLI: zqk ci run --sha <sha>
    CLI->>Engine: Checkout(ctx, opts)
    Engine->>FS: Read SOURCE_SHA
    alt SHA matches and workdir exists
        Engine-->>CLI: Result{Skipped: true}
        CLI-->>Dev: local-ci checkout skipped (already active)
    else New SHA or uninitialized
        Engine->>Git: rev-parse & verify clean state
        Engine->>Git: worktree add --detach trees/<short> <sha>
        Engine->>FS: swing workdir symlink -> trees/<short>
        Engine->>Git: prune stale worktrees
        Engine->>FS: write SOURCE_SHA, PROMOTED_AT, CURRENT.env
        opt Archive enabled (!no-archive)
            Engine->>Git: archive --format=tar
            Engine->>FS: write drop-<short>.tar & checksum
        end
        Engine-->>CLI: Result{Skipped: false}
        CLI-->>Dev: local-ci checkout: <sha> checked out
    end

    CLI->>FS: Verify workdir/go.mod exists
    CLI->>Test: NewRunCmd().Execute(--all)
    Test-->>CLI: Test execution outcome
    CLI-->>Dev: Complete CI run receipt
```

## 1. SHA Checkout vs. Dirty Checkout
- **Strict Cleanliness Floor:** By default, if the developer's working directory has tracked modifications (`git status --porcelain --untracked-files=no`), `zqk ci checkout` and `zqk ci run` fail closed:
  ```text
  studio has tracked changes; commit first or pass --allow-dirty / --sha <committed>
  ```
- **Explicit Bypass Modes:**
  - Passing `--sha <committed>` indicates intent to test a specific committed point in history, ignoring host working directory dirty state.
  - Passing `--allow-dirty` allows testing `HEAD` without committing in-progress work.

## 2. Symlink Swing & Worktree Pruning
- Each checked-out commit resides in its own sub-worktree: `.zqk/local-ci/trees/<short_sha>`.
- The canonical execution path `.zqk/local-ci/workdir` is an atomic symlink pointing to the active short-SHA tree.
- When swinging to a new SHA, any older worktrees under `.zqk/local-ci/trees/` are automatically pruned via `git worktree remove --force`, preventing unbounded disk consumption.

## 3. State & Pointer Tracking
The `.zqk/local-ci` directory maintains three deterministic state files:
| File | Format | Purpose |
| :--- | :--- | :--- |
| `SOURCE_SHA` | 40-character hex + `\n` | Identity of the currently active commit |
| `PROMOTED_AT` | RFC3339 UTC timestamp + `\n` | Timestamp of last checkout / promotion |
| `CURRENT.env` | Key-value pairs (`workdir`, `sha`, `short`, `tree`) | Machine-readable environment for build and test tools |

## 4. Archive Dropping & Retention
- When `--no-archive` is false, Local CI creates a `.tar` snapshot of the committed tree in `.zqk/local-ci/archives/drop-<short>.tar`.
- A SHA-256 digest is calculated and recorded in `.zqk/local-ci/archive-git/`.
- Archives are automatically pruned to retain the latest drops (default: 5 archives, configurable via `LOCAL_CI_ARCHIVE_KEEP`).

## 5. Demote Teardown Lifecycle
`zqk ci demote` provides clean-slate teardown:
1. Inspects `.zqk/local-ci/workdir`: if it is a symlink or directory, removes the underlying worktree via `git worktree remove --force` and unlinks the path.
2. Iterates over all remaining entries in `.zqk/local-ci/trees/` and removes each worktree.
3. Unlinks `SOURCE_SHA`, `PROMOTED_AT`, and `CURRENT.env`.
4. Guarantees that subsequent `zqk ci status` calls return `SOURCE_SHA=(not set)`.

```mermaid
sequenceDiagram
    autonumber
    participant Dev as Operator / Agent
    participant CLI as cmd/zqk/ci
    participant Engine as pkg/localci
    participant Git as Git Engine
    participant FS as Local Filesystem

    Dev->>CLI: zqk ci demote
    CLI->>Engine: Demote(ctx, opts)
    Engine->>FS: Check workdir symlink / dir
    opt Worktree exists
        Engine->>Git: worktree remove --force <worktree>
        Engine->>FS: unlink workdir
    end
    Engine->>FS: List trees/
    loop For each tree in trees/
        Engine->>Git: worktree remove --force <tree>
        Engine->>FS: remove <tree>
    end
    Engine->>FS: unlink SOURCE_SHA, PROMOTED_AT, CURRENT.env
    Engine-->>CLI: Demote complete
    CLI-->>Dev: local-ci demote: worktrees and pointer files removed
```

---

## Verification & Statement Coverage Invariant

The Local CI subsystem is governed by automated verification gates across three proof tiers, requiring statement test coverage of `cmd/zqk/ci` to meet or exceed `>= 90.0%` (achieving `100.0%` statement coverage):

1. **Static Floor Invariant (`CRIT-STATIC-001`):**
   - Statement test coverage for `cmd/zqk/ci` is maintained at `>= 90.0%` (achieved `100.0%`).
   - Zero swallowed errors (`_ = ...` strictly prohibited in all test and implementation code).
   - AST complexity constraints: all functions strictly capped under 100 lines.
   - Clean tree hygiene: passes `./bin/zqk-vet -suite hygiene,tree` with 0 findings.

2. **Operational Dynamic Proof (`CRIT-OPERATIONAL-001`):**
   - Subcommand hierarchy verification (`checkout`, `run`, `status`, `demote`, `init`, `release-preflight`).
   - Complete lifecycle validation: `checkout` &rarr; `status` populated (including `-f json` and `-f yaml` structured output) &rarr; `demote` &rarr; `status` unset.
   - Full test pipeline execution via `run` (without `--checkout-only`) dispatching `zqk test run --all`.
   - Idempotent re-checkout branch verification (`res.Skipped == true`) displaying skipped status telemetry.
   - Status output verification under missing `go.mod` vs. directory `go.mod` anomalies.
   - Release pre-flight gate verification (`--version`, `--skip-git`, `--allow-untracked-runtime`, `--check-all`, `--check-docs-parity`, `-f json`, `-f yaml`).

3. **Negative Adversarial Boundaries (`CRIT-BOUNDARY-001`):**
   - Context cancellation handling in both `checkout` and `demote` operations returning fail-closed errors.
   - Unknown CLI flag rejection across all subcommands (`checkout`, `run`, `status`, `demote`).
   - Missing project root resolution failure propagation.
   - Invalid SHA format rejection during checkout stage.
   - Missing `go.mod` fail-closed detection before test runner dispatch.
   - Strict open-core compliance: zero studio nanosecond-hex identifiers across documentation and test fixtures.
