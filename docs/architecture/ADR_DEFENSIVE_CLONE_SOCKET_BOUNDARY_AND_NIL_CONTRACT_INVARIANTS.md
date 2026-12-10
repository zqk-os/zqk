# ADR: Defensive Map Cloning, Unix Socket Removal Boundaries, and Fail-Closed Nil-Contract Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** Core Go runtime, static analyzers, RPC transport, governance gates, and workflow linters (`pkg/drifthotspots`, `pkg/graph/rpcpool`, `pkg/bridge/engine`, `pkg/workflow`, `pkg/functional`, `pkg/fitness`, `pkg/demo`, `pkg/testenvroot`)

## Context

During continuous security, concurrency, and reliability hardening of the ZQK Knowledge Kernel, a recurring set of boundary defects emerged across otherwise independent packages:

1. **In-Place Mutation of Memoized/Shared Maps (`pkg/drifthotspots`):** Callers of memoized lookups (such as `kindnames.LoadKindNamesFromSpecsDir`) mutated the returned `map[string]struct{}` directly when merging per-call overrides (`Options.ExtraKindSet`). Under concurrent execution this triggers fatal concurrent map read/write panics (`-race` failure) and permanently pollutes the process-wide memo cache for subsequent callers.
2. **Unchecked Removal of Pre-Existing Paths Before Unix Socket Bind (`pkg/graph/rpcpool`):** `StartServer` called `fileutil.Remove(socketPath)` unconditionally before `net.Listen("unix", socketPath)`. Passing a path pointing to a regular file or symlink silently destroyed it instead of failing closed.
3. **Path Traversal Through Prefix-Checked Relative Paths (`pkg/drifthotspots`):** Checking only `strings.HasPrefix(path, "pkg/")` and `strings.HasSuffix(path, ".go")` allowed inputs such as `pkg/../../outside.go` to pass validation and escape `RepoRoot` during automated file rewrites.
4. **Unsynchronized Registry Maps & Unchecked Type Assertions (`pkg/bridge/engine`, `pkg/graph/rpcpool`):** Registry structs without `sync.RWMutex` raced under concurrent register/lookup calls, and unchecked interface type assertions (`parent.(*RPCTransaction).txID`) panicked on `nil` or foreign implementations.
5. **Fail-Open Governance & Linter Boundaries (`pkg/fitness`, `pkg/workflow`, `pkg/testenvroot`):**
   - Case/whitespace variations in `kind` or `status` bypassed governance demotion guards (`AutofixMayDemoteKind`, `ShouldDemoteToError`).
   - `LintRequirementWithCriteria` accepted `nil` requirements and counted `nil` slice elements toward the Three-Fold Proof minimum of 3 criteria; `CheckShovelReadyQuality` never wrapped `ErrSuperficialContent`.
   - `SnapshotRepoState` / `VerifyNoMutations` detected added or modified tracked files but did not flag deleted files under `.zqk/process`.
6. **Nil-Callback, Nil-Receiver, and Buffered-Scanner Readahead Defects (`pkg/functional`, `pkg/demo`):** Functional combinators panicked on `nil` callbacks/options; `Showcase.Run` created a fresh `bufio.NewScanner` per interactive pause, discarding buffered lines from piped input.

## Decision

All ZQK core packages MUST enforce the following five boundary invariants:

### 1. Defensive Cloning of Shared or Memoized Collections
- Callers that augment or mutate maps/slices returned by caches or registries MUST copy them into a caller-owned allocation first (using `make(map[K]V, len(src))` or `maps.Clone`—never arithmetic `len(a)+len(b)` inside `make()`, per `hygiene/alloc_size_overflow`).
- Note: Where a test contract explicitly asserts pointer identity for an immutable memoized struct (e.g. `pkg/cleanup`), document the immutability contract rather than breaking pointer identity.

### 2. Fail-Closed Unix Domain Socket Cleanup
- Before unlinking an existing path prior to `net.Listen("unix", socketPath)`, servers MUST inspect the target via `fileutil.Lstat(socketPath)`.
- Only paths whose mode satisfies `fi.Mode()&fs.ModeSocket != 0` may be unlinked; regular files, directories, and symlinks MUST cause `StartServer` to fail closed without modifying the filesystem.

### 3. Segment-Safe Repo Containment Before File Rewrites
- Path allowlists MUST reject empty strings, absolute paths, and any `..` path segment before checking prefix allowlists (`cmd/`, `pkg/`, `internal/`).
- File writers MUST additionally verify containment via `filepath.Rel(absRoot, absPath)` and refuse any path resolving outside `absRoot`.

### 4. Synchronized Registries and Safe Type Assertions
- Every mutable in-memory registry (`TranslationEngine`, provider registries, bus subscribers) MUST guard map access with `sync.RWMutex`, lazily initialize maps on zero-value structs, and reject `nil` implementations.
- Interface downcasts MUST use two-value assertions (`v, ok := x.(*T)`) plus a `nil` check and return a structured error on mismatch.

### 5. Fail-Closed Governance, Linting, and Mutation-Snapshot Invariants
- Governance classifiers (`FamilyOfKind`, `ShouldDemoteToError`) MUST normalize inputs via `strings.ToLower(strings.TrimSpace(...))`.
- Workflow linters (`LintRequirementWithCriteria`, `CheckShovelReadyQuality`) MUST fail closed on `nil` requirements and `nil` criterion entries, count only non-nil criteria toward the 3-Fold minimum, and wrap `ErrSuperficialContent` when vague-phrase blockers fire.
- Repository-state snapshots (`pkg/testenvroot`) MUST detect additions, modifications, **and deletions** in deterministic sorted order.
- Interactive terminal flows (`pkg/demo`) MUST share a single lazily initialized `*bufio.Scanner` across prompts so piped multi-line input is preserved.

## Consequences

- **Positive:** Eliminates entire classes of `-race` panics, cache poisoning, accidental file deletion, path traversal, and governance bypasses across core packages; every invariant is backed by deterministic `-race` regression tests.
- **Trade-off:** Minor allocation cost when cloning small kind-set maps on `Analyze` calls with `ExtraKindSet`, negligible compared to AST parsing.
- **Verification:** Enforced via unit/race test suites (`go test -race -cover -count=1`) and `zqk-vet` (`hygiene` + `tree_police`, 0 errors, 0 warnings).
