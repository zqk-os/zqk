# ADR: Defensive Boundary Hardening & Fail-Closed Invariants

**Status**: Accepted  
**Date**: 2026-12-06  
**Scope**: Core Go packages (`pkg/`, `cmd/`, `internal/`), release/CI shell scripts (`scripts/`), and static verification gates (`pkg/vet`)

---

## Context

Systematic security, concurrency, and reliability audits across the kernel packages, static verification engine, and release scripts surfaced five recurring defect classes that bypass boundary enforcement when left to ad-hoc per-package conventions:

1. **Subprocess Flag Injection**: Passing untrusted or user-derived arguments (repository URLs, branch names, search patterns) directly to `git clone`, `git grep`, or other subprocesses without `--` / `-e` delimiters allows `-`-prefixed values (such as `--upload-pack=...`) to be parsed as CLI flags.
2. **Symlink & Path Containment Gaps**: Checking `strings.HasPrefix(rel, "..")` produces false positives on legitimate filenames starting with `..` (e.g. `..workflow.yml`), while failing to canonicalize both root and target via `filepath.EvalSymlinks` breaks containment checks on symlinked roots (e.g. macOS `/var` -> `/private/var`). Similarly, unvalidated IDs containing path separators or `..` allow directory traversal.
3. **Fail-Open Verification & Cryptographic Drift**: Timing-sensitive digest comparisons using `==`, partial reference verification (skipping unloaded member work units or unverified manifest entries), silently ignoring YAML/git execution errors (`git grep` exit code `>1`), and case-sensitive governance checks allow integrity and policy gates to fail open.
4. **Data Races, Aliasing & Nil Panics**: Returning internal maps/slices/struct pointers without defensive cloning (`maps.Clone`, `slices.Clone`), holding mutexes across blocking I/O, or indexing `strings.Fields(...)[0]` on whitespace-only strings causes races and runtime panics under concurrent load.
5. **Silent Scanner Truncation & Non-Atomic Persistence**: Default 64 KiB `bufio.Scanner` buffers silently truncate long lines in WAL logs, git grep output, and markdown scrutiny scans; direct `WriteFile` overwrites risk partial-write corruption on crash.

---

## Decision

All kernel packages, CLI commands, verification gates, and release scripts must uphold five mandatory **Fail-Closed Boundary Invariants**:

### 1. Subprocess & Serialization Injection Defense
- Always separate positional arguments from options using `--`, and pass regex/search patterns explicitly via `-e <pattern>`.
- Reject leading `-` and ASCII control characters (`< 0x20`, `0x7f`) on repository URLs, branch names, and ref arguments before invoking `git`.
- Escape structured output formats according to their grammar (W3C Turtle `IRIREF` percent-encoding and single literal escaping, XML escaping for LaunchAgent plists, YAML escaping for manifests).

### 2. Canonical Path Containment & Destructive-Op Guards
- Validate containment by canonicalizing both root and target via `filepath.EvalSymlinks` (falling back to parent canonicalization for not-yet-created targets) and checking `rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))`.
- Reject path separators, `..`, and control characters in identifier-derived filenames (message IDs, metric names, seat keys, port names).
- Guard destructive shell operations (`rm -rf`, `shutil.rmtree`) against empty paths, `/`, `$HOME`, repository root, and repository ancestor directories.

### 3. Fail-Closed Cryptographic, Lifecycle & Gate Verification
- Compare cryptographic hashes, digests, and HMACs using `crypto/subtle.ConstantTimeCompare`.
- Enforce complete coverage in promotion and integrity gates (every referenced `BacklogItemRef` verified loaded and promoted; every `DataCell.Manifest` entry verified against `Objects`).
- Treat execution errors in security/release gates (e.g. `git grep` exit code `>1`, `git ls-files` non-zero, malformed YAML specs) as hard failures, never as clean passes.
- Normalize status, risk, and policy identifiers (`strings.ToLower(strings.TrimSpace(...))`) before matching.

### 4. Concurrency, Defensive Cloning & Nil Safety
- Protect shared package/registry state with `sync.RWMutex` and perform filesystem or network I/O outside lock critical sections.
- Clone returned or ingested slices, maps, and timestamp pointers (`slices.Clone`, `maps.Clone`, value copy) so caller mutations cannot race with or corrupt internal state.
- Guard nil receivers, nil configs (`DefaultConfig()` fallback), typed-nil interface values, and empty `strings.Fields` slices across public entrypoints.

### 5. Bounded Scanning & Atomic Persistence
- Configure `bufio.Scanner` buffers with named package constants (e.g. 64 KiB initial / 4 MiB max) wherever scanning WAL streams, subprocess output, or repository files.
- Persist mutable state, caches, heartbeats, and generated scaffolds via `fileutil.WriteFileAtomic` (or temp-file + `os.Rename` in shell/Python scripts).

---

## Consequences

- **Positive**: Eliminates entire classes of RCE/flag-injection, path-traversal, RDF/XML injection, fail-open gate, data-race, and crash-corruption bugs across the codebase with deterministic, `-race`-verified unit tests.
- **Trade-off**: Public helpers perform lightweight upfront input validation and defensive copies; the negligible allocation cost is far outweighed by fail-closed security and concurrency guarantees.
