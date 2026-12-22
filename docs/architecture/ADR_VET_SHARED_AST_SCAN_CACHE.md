# ADR: Shared Repository and Go AST Scan Cache for `zqk-vet` (`F-PERF-008`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/vet/scan_cache.go`, `pkg/vet/runner.go`, `pkg/vet/check_*.go`
- **CEF Finding:** `F-PERF-008` (Reuse repository scans in vet hygiene checks)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-PERF-008` identified redundant repository scanning, file I/O, and Go syntax parsing across `pkg/vet` hygiene checks.

Before this change, each hygiene check executed by `Runner.runHygiene` independently ran `collectGoFiles` (`git ls-files` with `filepath.WalkDir` fallback), read every matched Go file from disk, and parsed it through `go/parser.ParseFile` with a fresh `token.FileSet`. Across the 13 Go-scanning hygiene check modules (14 check functions invoked during a hygiene run: paths/permissions, security guards, CLI names, test subprocess and `fileutil` hygiene, command specs, CLI builders, raw goroutines, magic buffers, allocation size overflow, vendor-neutral core boundaries, AST duplication, Go formatting, and imperative blank validation), every `.go` file was discovered, read, and parsed repeatedly within a single `zqk-vet` execution.

## Decision

Introduce a per-run, thread-safe `RepoScanCache` in `pkg/vet/scan_cache.go`, instantiated once per `Runner.runHygiene` invocation in `pkg/vet/runner.go` and shared across all 13 Go-scanning hygiene check modules (14 check functions) via internal `*WithCache` helpers:

1. **Per-Entry `sync.Once` Singleflight Deduplication:**
   - `GoFiles(scanDirs []string) ([]string, error)`: Normalizes, trims, sorts, and deduplicates `scanDirs` via `normalizeScanDirsKey` so equivalent directory lists share a single `collectGoFiles` result.
   - `GitFiles() ([]string, error)`: Caches the repository-wide `collectGitFiles` listing once per cache lifetime.
   - `ReadFile(relPath string) ([]byte, error)`: Resolves relative or root-contained absolute paths via `resolvePath` into a canonical slash-separated key and caches file bytes via `readFileEntry`.
   - `ParseGoFile(relPath string, mode parser.Mode) (*token.FileSet, *ast.File, []byte, error)`: Keys parsed AST entries by `(normalizedRelPath, mode)`, reuses `readFileEntry` for underlying bytes, and caches the dedicated `*token.FileSet`, `*ast.File`, and source bytes.
   - `Stats() ScanCacheStats`: Returns a mutex-protected snapshot of `GoFileList*`, `GitFileList*`, `FileRead*`, and `ASTParse*` hit/miss counters for observability and regression testing.
2. **Defensive Cloning & Nil-Receiver Fallback:**
   - Every slice returned by `GoFiles`, `GitFiles`, `ReadFile`, and `ParseGoFile` is cloned via `slices.Clone` so callers cannot mutate shared cache memory.
   - All methods tolerate a `nil` `*RepoScanCache` receiver and fall back transparently to direct uncached operations (or zero `ScanCacheStats`).
3. **100% Backward-Compatible Exported `Check*` Signatures:**
   - All 19 exported `Check*` functions in `pkg/vet` preserve their exact public signatures and behavior. Direct callers require zero changes; each cached check delegates to its unexported `*WithCache(..., nil)` helper.
   - `CheckReferenceIntegrity` inspects kernel object reference graphs rather than Go source ASTs and remains independent of `RepoScanCache`.

## Bounded Memory & 300 MiB Soft Limit Invariant

`cmd/zqk/app/root.go` enforces a process-wide soft memory ceiling via `debug.SetMemoryLimit(300 * 1024 * 1024)` (300 MiB). Retaining all 10,718 parsed Go ASTs and source buffers simultaneously in memory exceeds 300 MiB (~450 MB) and triggers severe GC thrashing.

To stay well within the 300 MiB soft limit while preserving parse-once reuse across checks, `Runner.runHygieneWithCache` applies a bounded-memory chunked eviction invariant (`hygieneFileChunkSize = 256` + `evictPaths(chunk)` after each chunk):

- **Small Repositories (`<= 256` Go files):** Execute unchunked in a single pass across all checks with zero chunking overhead.
- **Large Repositories (`> 256` Go files):** Stream file-scoped hygiene checks in deterministic 256-file chunks. Each chunk warms `RepoScanCache` once across all file-scoped checks, accumulates findings per check slot to guarantee exact slot-ordered finding parity with unchunked execution, and invokes `evictPaths(chunk)` after the chunk finishes so parsed ASTs and file buffers are released promptly for GC.
- **Preserved Accounting & Parse-Once Semantics:** `evictPaths(chunk)` clears only the cached entries for completed paths while leaving cumulative `Stats()` hit/miss counters and single-parse guarantees intact across every check operating on that chunk.
- **Measured Footprint:** Full-repository `zqk-vet --suite all` runs remain under `< 198 MB` peak RSS, comfortably below the 300 MiB `debug.SetMemoryLimit` threshold with zero GC thrashing.

## Invariants & Fail-Closed Boundaries

1. **Byte-Identical Findings Parity:** `Runner.runHygieneWithCache(files, cache)` MUST emit byte-identical findings (check IDs, files, lines, messages, severities, and slot order) relative to uncached execution (`Runner.runHygieneWithCache(files, nil)`).
2. **Deterministic Error Propagation:** Corrupt Go syntax and unreadable files store their error on the cache entry and fail closed deterministically on every lookup without panics or partial AST exposure.
3. **Race-Free Concurrency:** Map operations and counter updates execute under `c.mu`, while I/O and parsing execute outside `c.mu` under per-entry `sync.Once` with cloned slice returns, verified under `go test -race ./pkg/vet/...`.
4. **Zero Upward Package Dependencies:** `pkg/vet/scan_cache.go` depends solely on the Go standard library and `pkg/utils/fileutil`, introducing no new upward imports or package cycles.

## Consequences

- Collapses repeated `git ls-files` scans, file reads, and `go/parser.ParseFile` invocations across the 13 hygiene check modules into per-run singleflight cache hits.
- Bounds peak heap memory below the 300 MiB `debug.SetMemoryLimit` envelope on large repositories via 256-file chunked eviction.
- External callers invoking exported `Check*` entry points require zero API changes.

## Verification

- `go test -race ./pkg/vet/...` — verifies findings parity, cache hit/miss accounting, chunked eviction parity, corrupt-syntax fail-closed handling, and zero data races.
- `golangci-lint run --config=.golangci.yml ./pkg/vet/...` — 0 lint issues.
- `zqk-vet --suite all` and `zqk-vet --suite docs` — 0 errors, 0 warnings.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
