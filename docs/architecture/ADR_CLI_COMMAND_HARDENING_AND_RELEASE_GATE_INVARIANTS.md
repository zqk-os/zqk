# ADR: CLI Command Hardening and Fail-Closed Release Gate Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `cmd/zqk/*`, `pkg/docman`, `pkg/quality`, `scripts/open-core/*`

## Context

Systematic security and reliability audits across `cmd/zqk/*` subcommands, supporting verification packages (`pkg/docman`, `pkg/quality`), and open-core release gate scripts (`scripts/open-core/*`) uncovered recurring classes of defects that bypass fail-closed guarantees or introduce non-determinism:

1. **Path Traversal & Unsafe Root Operations (CWE-22):**
   - Relative or external absolute artifact/hook paths joined via `filepath.Join` without containment checks (`cmd/zqk/system/sync_git_hooks.go`, `cmd/zqk/validate/completion.go`, `pkg/docman/verifier.go`).
   - Sibling-directory prefix bypasses using raw `strings.HasPrefix` instead of directory-boundary matching (`pkg/docman/verifier.go`).
   - Shell prune/overlay/install scripts lacking guards against `/` or `$HOME` targets, or truncating files in-place via `>"$dst"` (`scripts/open-core/{prune-community-onboarding,apply-community-source,install-community-sku}.sh`).
2. **YAML Injection & Unbounded I/O:**
   - Constructing YAML payloads via `fmt.Sprintf` with unquoted fields (`cmd/zqk/matrix/remediation.go`) instead of `yaml.Marshal`.
   - Unbounded `io.ReadAll` on stdin/file inputs (`cmd/zqk/query`, `cmd/zqk/feed/bridge_ingest.go`) and default 64 KiB `bufio.Scanner` limits on JSON-RPC / REPL streams.
3. **Context Cancellation, Timer & Shutdown Hygiene:**
   - Long-running TCP/stream loops ignoring `ctx.Done()` (`cmd/zqk/feed/watch.go`, `cmd/zqk/system/audit_stream.go`).
   - Debounce timers failing to re-arm `debounceCh` after first fire and leaking on exit (`cmd/zqk/state/stream.go`).
   - Passing an already-canceled signal context to `server.Shutdown` (`cmd/zqk/ui/ui.go`).
4. **Fail-Open Release Gates:**
   - Swallowing tool execution errors (`rg`, `git grep`, `tar -tzf`) via `|| true` or unvalidated mode parameters (`scripts/open-core/{check-g15-studio-id-scrub,check-ee-packaging-boundary}.sh`).
5. **Determinism, Constant-Time Hashes, and UTF-8 Safety:**
   - Unsorted map iteration in CLI output (`cmd/zqk/state`, `cmd/zqk/validate/tree.go`, `cmd/zqk/matrix/verify.go`, `cmd/zqk/query`).
   - Raw byte slicing (`s[:N]`) corrupting multi-byte UTF-8 text (`cmd/zqk/state/{journal,stream,tsdb}.go`).
   - Non-constant-time SHA-256 digest comparisons (`cmd/zqk/validate/completion.go`).

## Decision

All CLI subcommands, verification helpers, and open-core release scripts MUST enforce the following invariants:

1. **Path Containment & Root Guards:**
   - Every user- or object-supplied path under a project root MUST be resolved through `safepath.JoinUnderRoot` and reject NUL bytes and blank inputs.
   - Subtree filters MUST check directory boundaries (`rel == sub || strings.HasPrefix(rel, sub+"/")`).
   - Destructive or overlay shell scripts MUST reject `/` and `$HOME` targets and write transformed files atomically via `mktemp` + `mv -f`.
2. **Structured Serialization & Bounded Reads:**
   - Generated YAML/JSON payloads MUST use `yaml.Marshal` / `json.Marshal`, never string interpolation templates.
   - Stdin and payload file reads MUST be bounded via `io.LimitReader` (2–4 MiB ceiling), and streaming `bufio.Scanner` instances MUST configure explicit multi-MiB buffer ceilings.
3. **Context-Aware Loops & Bounded Shutdown:**
   - Blocking network/stream readers MUST close or unblock promptly when `ctx.Done()` fires, using `goroutinelabels.NewGoroutine` for cancellation watchers.
   - Graceful server shutdowns MUST derive a fresh bounded `context.WithTimeout` rather than reusing the canceled signal context.
   - Debounce timers MUST drain/stop on all exit paths and re-arm their channel on every reset.
4. **Fail-Closed Release Gate Exit Codes:**
   - Search-based gates (`rg`, `git grep`) MUST distinguish exit code `1` (no matches) from `>= 2` (tool execution failure -> fail closed).
   - Archive inspection gates MUST verify `tar -tzf` exit status before scanning entries and validate explicit mode enums.
5. **Deterministic, UTF-8-Safe, Constant-Time Verification:**
   - Map keys emitted in CLI output MUST be sorted via `slices.Sort`.
   - Display truncation MUST operate on `[]rune` boundaries rather than raw bytes.
   - Cryptographic hash comparisons MUST use `crypto/subtle.ConstantTimeCompare`.

## Consequences

- Eliminates silent fail-open paths in release gates and CLI validation commands.
- Prevents panics on nil contexts, nil storage providers, unchecked type assertions, and malformed ASTs.
- Guarantees reproducible CLI output across runs and safe handling of non-ASCII titles, paths, and summaries.
