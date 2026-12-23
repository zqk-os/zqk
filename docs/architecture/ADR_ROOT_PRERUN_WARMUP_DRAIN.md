# ADR: Auth-Gated `rootPersistentPreRunE` Storage Warmup and Deterministic Early-Exit Drain

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `cmd/zqk/app/root.go`, `cmd/zqk/app/root_prerun_warmup_drain_test.go`, `pkg/logging/router_init.go`, `pkg/storage/project_test_teardown.go`, `cmd/zqk/feed/wake_remote_seat_3153_test.go`

---

## Context

Under `-race` test runs (notably `TestFeedWake_RemoteSeatAuth3153`), `t.TempDir()` cleanup intermittently failed with `remove .../.zqk: directory not empty`. Root-cause analysis identified two coupled lifecycle leaks in CLI pre-run bootstrap and global file logging:

1. **Pre-auth background storage warmup and missing early-exit drain (`cmd/zqk/app/root.go`):**
   - `rootPersistentPreRunE` previously invoked `rootruntime.StartBackgroundStorageWarmup(projectRoot)` and `rootruntime.InitFileLogging(...)` *before* checking `isHelpCommand` and `AuthMiddleware(cmd, projectRoot)`.
   - `objectStorageReady` was only received near the end of `rootPersistentPreRunE` with no `defer` drain. Whenever `AuthMiddleware`, context loading, or `runPreRunGuards` returned early, the background storage initialization goroutine kept creating `.zqk/process` indexes, WAL files, and locks inside `projectRoot` concurrently with test `TempDir` `os.RemoveAll` cleanup.
2. **One-shot global file logger bound to a deleted temp root (`pkg/logging/router_init.go`):**
   - `InitializeGlobalRouter` used a process-wide `sync.Once` without recording which `projectRoot` owned the open file destination. Once bound to an earlier `t.TempDir()`, the global logger could not be cleanly closed per project root during `storage.RunProjectTestTeardown` or re-initialized for subsequent roots.

---

## Decision

We enforce fail-closed auth gating before side-effectful pre-run initialization, deterministic warmup draining on every exit path, and project-scoped global log router teardown:

1. **Gate Warmup and File Logging Behind `AuthMiddleware` (`cmd/zqk/app/root.go`):**
   - `rootPersistentPreRunE` completes `isHelpCommand` handling and `AuthMiddleware(cmd, projectRoot)` before evaluating `ShouldPrewarmStorage`, calling `StartBackgroundStorageWarmup`, or calling `InitFileLogging`.
   - Unauthenticated callers fail closed without spawning storage warmup goroutines, populating `storage.GetGlobalStorageProviderCache()`, or opening `.zqk/logs/` file handles.
2. **Deterministic `defer` Drain on All Post-Auth Exits (`cmd/zqk/app/root.go`):**
   - Immediately after launching `objectStorageReady = rootruntime.StartBackgroundStorageWarmup(projectRoot)`, `rootPersistentPreRunE` registers `defer func() { if objectStorageReady != nil { <-objectStorageReady } }()`.
   - On the normal path, receiving `result := <-objectStorageReady` clears `objectStorageReady = nil` before delegating to `attachWarmupStorageProvider`. On any early return (`ctx == nil`, `runPreRunGuards` failure, or panic), the `defer` drains the warmup goroutine before `rootPersistentPreRunE` returns.
3. **Project-Scoped Global File Router Teardown (`pkg/logging/router_init.go`, `pkg/storage/project_test_teardown.go`):**
   - Replace the one-shot `sync.Once` in `pkg/logging/router_init.go` with mutex-guarded `globalRouterInitialized` and `globalRouterProjectRoot` tracking.
   - Expose `GlobalRouterProjectRoot()` and `CloseGlobalRouterForProjectRoot(projectRoot)` so `drainStorageAsyncComponents` and test cleanup hooks flush and close the global file router only when bound to the tearing-down `projectRoot`, leaving unrelated roots untouched and permitting clean re-initialization.

```mermaid
flowchart TD
    PreRun["rootPersistentPreRunE(cmd, args)"] --> Help{"isHelpCommand?"}
    Help -->|"Yes"| HelpReturn["Attach context & return nil"]
    Help -->|"No"| Auth{"!isInitCommand -> AuthMiddleware"}
    Auth -->|"Rejected"| Deny["Return auth error (0 warmup goroutines, 0 file loggers)"]
    Auth -->|"Allowed"| Warmup["StartBackgroundStorageWarmup + defer drain(<-objectStorageReady)"]
    Warmup --> FileLog["InitFileLogging(projectRoot)"]
    FileLog --> Guards["LoadContextOrFallback & runPreRunGuards"]
    Guards -->|"Early return / error"| DeferDrain["defer blocks on <-objectStorageReady before returning"]
    Guards -->|"Success"| NormalRecv["Receive <-objectStorageReady, clear channel, attachWarmupStorageProvider"]
    NormalRecv --> Teardown["Teardown drains storage & CloseGlobalRouterForProjectRoot(projectRoot)"]
```

---

## Consequences

- **Positive:**
  - Eliminates the race between detached `StartBackgroundStorageWarmup` goroutines and `t.TempDir()` `RemoveAll` cleanup under `-race`.
  - Unauthenticated invocations no longer perform wasted storage initialization or leave open global log handles on temp project roots.
  - Sequential tests and multi-root harnesses can cleanly close and re-initialize `logging.InitializeGlobalRouter` per project root without touching unrelated roots.
- **Trade-off:**
  - Authenticated commands now begin background storage warmup after `AuthMiddleware` completes rather than overlapping `AuthMiddleware` I/O with storage warmup. `AuthMiddleware` is fast (local credential signature or cached keystore lookup) and correctness of fail-closed auth isolation outweighs speculative pre-auth disk I/O.

---

## Verification

All three proof layers are enforced hermetically under `-race` with zero `time.Sleep` calls and zero error-conditioned skips in `cmd/zqk/app/root_prerun_warmup_drain_test.go`, `pkg/logging/logging_logger_context_test.go`, and `cmd/zqk/feed/wake_remote_seat_3153_test.go`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestRootPersistentPreRunE_AuthGatedWarmupAndDrain/static_floor_auth_before_warmup_and_defer_drain` | AST inspection of `cmd/zqk/app/root.go` verifies `AuthMiddleware` precedes both `StartBackgroundStorageWarmup` and `InitFileLogging`, no other function invokes warmup, a `defer` drains `<-objectStorageReady` before `runPreRunGuards`, and normal receive clears `objectStorageReady = nil`. |
| **Operational Dynamic** | `TestRootPersistentPreRunE_AuthGatedWarmupAndDrain/operational_dynamic_proof_warmup_drained_on_early_exit_and_repeated_runs`, `TestFeedWake_RemoteSeatAuth3153` (`-count=5 -race`) | Repeated post-auth early exits (critical policy interrupt in `runPreRunGuards`) and normal authenticated runs drain background warmup before returning, close per-root global file loggers via `CloseGlobalRouterForProjectRoot`, and remove temp `.zqk` roots cleanly. |
| **Negative Boundary** | `TestRootPersistentPreRunE_AuthGatedWarmupAndDrain/negative_adversarial_boundary_unauthenticated_no_storage_warmup` | Unauthenticated `feed steer` and `mutate` calls (key-less host, foreign keystore, invalid `ZQK_API_KEY`) fail closed without populating `GetGlobalStorageProviderCache()`, without binding `GlobalRouterProjectRoot()`, and with immediate clean temp-root removal. |

- **Commands verified:**
  - `go test -race -count=1 ./cmd/zqk/app/... ./pkg/logging/... ./pkg/storage -run 'TestRootPersistentPreRunE_AuthGatedWarmupAndDrain|TestGlobalRouter|TestProjectTeardown'`
  - `go test -race -count=1 ./cmd/zqk/app/... ./pkg/logging/...`
  - `go test -race -count=5 ./cmd/zqk/feed -run TestFeedWake_RemoteSeatAuth3153`
  - `go build ./...`
  - `go run ./cmd/zqk-vet -suite docs`
