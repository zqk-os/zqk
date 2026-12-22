# ADR: Lazy CLI Startup Bootstrap & Mode-Gated Prewarm

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `cmd/zqk/app/root.go`, `cmd/zqk/app/startup_bootstrap.go`, `pkg/objects/prewarm.go`, `cmd/zqk/app/main_test.go`
- **Finding:** CEF `F-PERF-005` (`docs/quality/cef-follow-up-v0.15.md`)

---

## Context

`cmd/zqk/app/root.go` previously spread CLI startup side effects across three separate package-level `func init()` blocks:

1. **Runtime bounds & Cobra hook traversal (`init` #1):** `debug.SetMemoryLimit(300 * 1024 * 1024)` and `cobra.EnableTraverseRunHooks = true`.
2. **Root help & global storage/lifecycle callbacks (`init` #2):** Help builder application, `cli.OnStorageCreated`, cache/change/lifecycle hook wiring, and `clicontext.OnCurrentRootSet`.
3. **Filesystem config reading & flag/handler registration (`init` #3):** Reading `config/zqk.yaml` for brand metadata, resolving build version, registering persistent flags, initializing default format handlers, and initializing the global spec loader.

In addition, `cli.OnStorageCreated` unconditionally invoked `objects.PrewarmGlobalsForProjectRoot(projectRoot)`, spawning a background goroutine to parse all object specifications and load the full field registry on every short-lived CLI invocation (including `object get`, `workflow whats-next`, `system check`, and MCP tool subprocesses).

This created three operational issues flagged under CEF `F-PERF-005`:

1. **Import-time side effects:** Simply importing `cmd/zqk/app` (including during `go test` before `TestMain` isolated `HOME` and `ZQK_PROJECT_ROOT`) performed filesystem I/O and mutated global state.
2. **Scattered initialization order:** Three `func init()` blocks hid startup dependencies and risked duplicate `debug.SetMemoryLimit` calls across command packages.
3. **Unnecessary background CPU/IO churn on short-lived commands:** Spawning full spec/field prewarm goroutines for commands that exit in milliseconds wasted allocations and raced against process exit.

---

## Decision

### 1. Single Minimal `init()` + Explicit Idempotent `EnsureAppBootstrapped()`

`cmd/zqk/app/root.go` retains at most **one** minimal, side-effect-free `func init()` containing only:

- `debug.SetMemoryLimit(300 * 1024 * 1024)` (the single canonical memory-limit site across `cmd/zqk/**/*.go`)
- `cobra.EnableTraverseRunHooks = true`

All remaining composition-root setup moves to `cmd/zqk/app/startup_bootstrap.go` behind a thread-safe `sync.Once` entry point, `EnsureAppBootstrapped()`, decomposed into cohesive helpers:

- `bootstrapBrandAndVersion()` & `loadBrandConfigFromProjectRoot(...)`
- `applyRootCommandHelp(rootCmd)`
- `registerRootPersistentFlags(rootCmd)`
- `initializeRuntimeHandlers()`
- `registerStorageAndLifecycleHooks()`

`EnsureAppBootstrapped()` is invoked at every `cmd/zqk/app` entry point:

- `Execute()`
- `NewRootCommand()`
- `ensureCommandsRegistered()`
- `runWithIsolatedAppTestEnv()` in `cmd/zqk/app/main_test.go` (ensuring `config/zqk.yaml` is only read *after* `TestMain` isolates `HOME`, `XDG_CONFIG_HOME`, and `ZQK_PROJECT_ROOT`).

```mermaid
flowchart TD
    Import["Package Import (cmd/zqk/app)"] --> MinimalInit["Minimal init(): SetMemoryLimit(300 MiB) + EnableTraverseRunHooks"]
    Entry["Entrypoints: Execute / NewRootCommand / ensureCommandsRegistered / TestMain"] --> Bootstrap["EnsureAppBootstrapped() (sync.Once)"]
    Bootstrap --> Brand["bootstrapBrandAndVersion()"]
    Bootstrap --> Help["applyRootCommandHelp()"]
    Bootstrap --> Flags["registerRootPersistentFlags()"]
    Bootstrap --> Handlers["initializeRuntimeHandlers()"]
    Bootstrap --> Hooks["registerStorageAndLifecycleHooks()"]
    Hooks --> OnStorage["cli.OnStorageCreated"]
    OnStorage --> SyncMapper["objects.InitializeKindMapperForProjectRoot (always sync)"]
    OnStorage --> Gate{"ShouldPrewarmGlobals(args, env)"}
    Gate -->|Long-lived mode or ZQK_EAGER_PREWARM=1| BgPrewarm["objects.PrewarmGlobalsForProjectRoot (async)"]
    Gate -->|Short-lived CLI command| SkipPrewarm["Skip background spec/field prewarm"]
```

### 2. Synchronous Kind-Mapper Init + Mode-Gated Background Prewarm

`pkg/objects/prewarm.go` exports `InitializeKindMapperForProjectRoot(projectRoot string)` to configure directories and initialize `GetGlobalKindMapper()` synchronously without spawning background goroutines. `PrewarmGlobalsForProjectRoot(projectRoot)` delegates its synchronous step to `InitializeKindMapperForProjectRoot`.

In `cmd/zqk/app/startup_bootstrap.go`, `handleStorageCreated` always calls `objects.InitializeKindMapperForProjectRoot(projectRoot)` (and keeps `fileStorage.EnsureBucketStrategyRegistryReady`), then invokes `objects.PrewarmGlobalsForProjectRoot(projectRoot)` **only** when `ShouldPrewarmGlobals(os.Args[1:], os.Getenv)` returns `true`:

| Trigger | `ShouldPrewarmGlobals` Result | Rationale |
| :--- | :---: | :--- |
| `ZQK_EAGER_PREWARM=1` or `true` | `true` | Explicit operator/test opt-in |
| `ZQK_EAGER_PREWARM=0` or `false` | `false` | Explicit operator opt-out |
| `daemon start\|run\|overseer\|supervise` | `true` | Persistent host daemon |
| `mcp serve` | `true` | Long-lived MCP server |
| `scheduler start\|daemon\|serve` | `true` | Persistent scheduler runner |
| `observer start\|watch\|daemon` | `true` | Persistent stream observer |
| `agent cap wait` | `true` | Long-lived CAP wait loop |
| `ui` / `tui` | `true` | Interactive multi-query TUI session |
| Short-lived commands (`version`, `help`, `object get/list/create`, `workflow whats-next`, `grep`, `system check`, `feed`, `new`, MCP tool subprocesses) | `false` | Avoids wasted background parsing & GC churn |

---

## Verification Evidence (Three-Fold Proof)

The invariants are enforced across all three verification dimensions in `cmd/zqk/app/startup_bootstrap_test.go` and `pkg/objects/prewarm_test.go`:

1. **Static Floor Invariant (`TestStartupBootstrap_StaticFloorInvariant`):**
   - Parses Go AST across non-test `cmd/zqk/app/*.go` to verify `cmd/zqk/app/root.go` declares `<= 1` `func init()` and total non-test `func init()` across `cmd/zqk/app/*.go` is `<= 1`.
   - Walks non-test `cmd/zqk/**/*.go` to confirm exactly **1** canonical `debug.SetMemoryLimit` call site (`cmd/zqk/app/root.go`).
   - Asserts `cmd/zqk/app/root.go` never calls `PrewarmGlobalsForProjectRoot` and `cmd/zqk/app/startup_bootstrap.go` calls it exclusively inside an `if` branch guarded by `ShouldPrewarmGlobals`.
2. **Operational Dynamic Proof (`TestStartupBootstrap_OperationalProof`, `TestPrewarm_InitializeKindMapperSync`):**
   - Verifies 16 concurrent goroutines calling `EnsureAppBootstrapped()` complete idempotently under `-race` with all persistent flags, hooks, and callbacks initialized.
   - Verifies `ShouldPrewarmGlobals` returns `true` for all long-lived daemon/MCP/scheduler/observer/CAP-wait/TUI modes and `ZQK_EAGER_PREWARM=1|true`, and `false` for short-lived commands and MCP tool subprocesses.
   - Verifies `objects.InitializeKindMapperForProjectRoot(tmpDir)` initializes the global kind mapper synchronously without launching background prewarm goroutines.
3. **Negative Adversarial Boundary (`TestStartupBootstrap_NegativeAdversarialBoundary`):**
   - Verifies malformed `config/zqk.yaml` in an isolated temp directory, empty `projectRoot`, nil/empty `args`, and `nil` `envLookup` never panic, return `false` from `ShouldPrewarmGlobals`, and preserve the 300 MiB `debug.SetMemoryLimit(-1)` invariant.

---

## Consequences

- **Predictable startup & test isolation:** Importing `cmd/zqk/app` no longer triggers filesystem config reads or global hook registration before `TestMain` isolates the environment.
- **Lower short-lived CLI overhead:** One-shot CLI commands and MCP tool subprocesses keep immediate kind-mapper readiness without spawning background spec-loading goroutines.
- **AST-enforced regression floor:** Future changes cannot reintroduce scattered `func init()` blocks, duplicate `SetMemoryLimit` calls, or ungated background prewarm without failing `TestStartupBootstrap_StaticFloorInvariant`.
- **CEF closure:** `F-PERF-005` transitions from `Intentionally deferred` to `Applied` in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md).

---

## Related Documents

- [`ADR_VET_SHARED_AST_SCAN_CACHE.md`](./ADR_VET_SHARED_AST_SCAN_CACHE.md)
- [`ADR_MCP_SERVER_TYPED_INTERFACES.md`](./ADR_MCP_SERVER_TYPED_INTERFACES.md)
- [`CLI_COMMAND_TAXONOMY_STANDARDS.md`](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
