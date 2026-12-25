# ADR: Wave 4 Storage Nil-Index & RBAC Preflight Safety Fixes, Cross-OS Zero-Skip Discipline & 24-Package Core/CLI Coverage Hardening

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3435` (`06f1923c6`), `#3436` (`693d29693`), `#3437` (`c513994f7`), `#3438` (`ec5cb79d0`), `#3439` (`59012eb30`), `#3440` (`09006a605`), `#3441` (`05c238b06`), `#3442` (`03a280650`)

---

## Context

During the fourth wave of `v0.15.5` `-race` statement coverage hardening (24 additional Tier-0 storage, Tier-1 core, and `cmd/zqk` CLI command packages), boundary testing and cross-OS Linux CI execution exposed **three production/runtime safety defects** and **two cross-OS test portability invariants** that must remain permanently enforced:

1. **FileCAS Nil-Index Dereference (`pkg/storage/filecas/content_addressable_storage_types.go`, PR `#3439`):** `SetIndexMappingInMemory` and `removeIndexMappingInMemory` cleared negative-miss caches and locked `&cas.index.Mu` without guarding `cas == nil || cas.index == nil`. Because `updateNewObjectLocked` invoked `SetIndexMappingInMemory` prior to its explicit `if cas.index == nil` check, updating an object on an uninitialized index panicked.
2. **Dead RBAC Preflight Error Unwrapping (`cmd/zqk/mutate/mutate.go`, PR `#3442`):** The CLI mutation preflight path failed to unwrap typed authorization errors cleanly before formatting denial diagnostics, hiding actionable RBAC preflight feedback behind dead unwrapping branches.
3. **Cross-OS Stamping & Ambient Daemon Boundary Hardening (`internal/stamping/stamp.go` PR `#3435`, `cmd/zqk/ambient/daemon.go` PR `#3442`):** Edge-case error handling and injectable test seams were tightened to keep stamping at `100.0%` coverage and ambient daemon lifecycle tests deterministic without sleeping.
4. **POSIX `/bin/sh` (`dash`) Frame Handling in Subprocess Probes (`pkg/mcp`, PR `#3437`):** Ubuntu CI executes `/bin/sh` via `dash`, whereas macOS uses `bash`/`zsh`. Subprocess stdio fixtures must consume pipelined frames using strict POSIX `IFS= read -r` and `printf '%s\n'` semantics rather than shell-specific `echo` behavior.
5. **Zero Error-Conditioned `t.Skip`/`t.Skipf` & Package README Catalog Parity (`pkg/quality`, PR `#3438`):** Error-conditioned skips (`if err != nil { t.Skipf(...) }`) are strictly rejected by `TestErrorConditionedSkips_Wave4`, and adding any `*_test.go` file under `pkg/` requires synchronizing `pkg/README.md` via `zqk system sync-package-readme-index --target pkg` to keep `zqk-vet -suite docs` green.

---

## Decision

1. **Codify Production Safety & Cross-OS Verification Invariants:**
   - **Nil-Safe Storage Index Mutators:** In-memory CAS index mutators (`SetIndexMappingInMemory`, `removeIndexMappingInMemory`) MUST guard `cas == nil || cas.index == nil` before acquiring index locks or mutating miss caches.
   - **Typed RBAC Preflight Unwrapping:** CLI mutation commands (`cmd/zqk/mutate`) MUST unwrap structured RBAC preflight errors through a live, test-covered error-formatting path so permission denials surface deterministic operator guidance.
   - **Zero Error-Conditioned Test Skips:** Platform-sensitive write-error tests MUST select deterministic OS-native failing sinks (e.g., `/dev/full` on Linux, closed-read-end pipe via `/dev/fd` on Darwin) and fail closed with `require.NoError` instead of error-conditioned `t.Skipf`.
   - **Local Pre-Push Verification Expansion:** Every coverage elevation PR MUST run `go test -count=1 ./pkg/quality`, `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police`, `GOOS=linux go vet`, `GOOS=linux go test -c`, and `golangci-lint` prior to push.

2. **Maintain Wave 4 `-race` Coverage Floors Across All 24 Hardened Packages:**

| PR | Packages Hardened | Elevated `-race` Coverage | Production / Cross-OS Fix |
|---|---|---:|---|
| `#3435` (`06f1923c6`) | `pkg/cli/ux`, `pkg/testrunner`, `internal/stamping` | `98.3%–100.0%` | `internal/stamping/stamp.go` robustness hardening |
| `#3436` (`693d29693`) | `pkg/systemcheck/congruence`, `pkg/systemcheck/autofix`, `pkg/systemcheck/policy` | `95.0%–99.2%` | None (pure boundary tests) |
| `#3437` (`c513994f7`) | `pkg/bootstrap`, `pkg/mcp`, `pkg/scenario` | `92.1%–96.3%` | POSIX `printf` frame handling for `dash` `/bin/sh` probes; zero added sleeps |
| `#3438` (`ec5cb79d0`) | `pkg/security/secretpatterns`, `pkg/validation`, `pkg/scheduler/clusterstatus` | `93.4%–97.6%` | Zero-skip cross-OS failing-sink tests (`/dev/full` Linux, `/dev/fd` Darwin) |
| `#3439` (`59012eb30`) | `pkg/storage/id_generation`, `pkg/storage/filecas`, `pkg/storage/migration` | `94.8%–95.4%` | `filecas` nil-receiver/nil-index dereference fix |
| `#3440` (`09006a605`) | `cmd/zqk/bundle`, `cmd/zqk/daemon`, `cmd/zqk/skill` | `95.6%–98.0%` | None (pure boundary tests) |
| `#3441` (`05c238b06`) | `cmd/zqk/router`, `cmd/zqk/precommit`, `cmd/zqk/ops` | `95.4%–100.0%` | None (pure boundary tests) |
| `#3442` (`03a280650`) | `cmd/zqk/mutate`, `cmd/zqk/healthchk`, `cmd/zqk/ambient` | `98.1%–98.8%` | `cmd/zqk/mutate` dead RBAC preflight unwrapping fix + `ambient` daemon test seam |

---

## Consequences

- **Zero-Panic Tier-0 FileCAS Paths:** In-memory index mapping updates during early object writes or recovery are now panic-free when `cas.index` is nil.
- **Accurate CLI RBAC Diagnostics:** Permission denials in `cmd/zqk/mutate` now unwrap and display actionable preflight diagnostics deterministically.
- **Cross-OS CI Reliability:** Eliminating shell-dependent probe behavior and error-conditioned test skips keeps macOS and Ubuntu Linux CI shards congruent without weakening verification rigor.
