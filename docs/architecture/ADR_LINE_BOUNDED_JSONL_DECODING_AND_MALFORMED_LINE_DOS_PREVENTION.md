# ADR: Line-Bounded JSONL Decoding & Malformed-Line DoS Prevention

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** All JSON Lines (`.jsonl`) readers across `pkg/` and `cmd/zqk/`

## Context

During adversarial negative-boundary verification of `pkg/systemcheck/snapshot`, injecting a single truncated or syntactically malformed JSONL line (`{bad-json\n`) into a check-snapshot file caused both `LoadCheckResults` (`pkg/systemcheck/snapshot/diff.go`) and `ExpandCheckSnapshotBackground` (`pkg/systemcheck/snapshot/expand.go`) to enter an **infinite 100% CPU-spin loop** that never terminated.

### Root Cause

Go's `encoding/json.Decoder` is a streaming token parser, not a line-delimited reader. When `decoder.Decode(&v)` encounters a `*json.SyntaxError`, the internal scanner **does not advance past the offending bytes**. Any loop of the form:

```go
for {
    if err := decoder.Decode(&v); err != nil {
        if err == io.EOF {
            break
        }
        continue // BUG: re-reads the exact same invalid byte forever!
    }
}
```

spins indefinitely on the same byte offset, pinning a CPU core and starving background workers (such as `ExpandCheckSnapshot` goroutines) until process kill.

## Decision

1. **Prohibit `json.NewDecoder(...).Decode` + `continue` loops on `.jsonl` files.**
   A `json.Decoder` may only be used for single-value decoding (e.g., HTTP request/response bodies or single-object reads) where any non-`io.EOF` error immediately returns or breaks out of the loop.
2. **Standardize on line-bounded reading (`bufio.Reader.ReadBytes('\n')` + `bytes.TrimSpace` + `json.Unmarshal`) or `pkg/walutil` for all `.jsonl` streams.**
   - Using `bufio.Reader.ReadBytes('\n')` avoids the 64 KiB line-length limit of `bufio.Scanner` while guaranteeing forward progress on every iteration.
   - Blank lines are skipped cleanly; malformed lines increment a skip counter (logging once at warn level when appropriate) and advance deterministically to the next newline.
   - `io.EOF` is handled after processing any trailing non-empty final line without a trailing newline.
3. **Require negative adversarial malformed-line tests** for every `.jsonl` reader, verifying that a file containing valid + corrupt + valid lines completes promptly under `go test -race` and recovers all valid records.

## Consequences

- **Reliability & DoS Resilience:** Corrupt or partially flushed `.jsonl` snapshots (e.g., after a crash or power loss) can no longer wedge `zqk system check` or background snapshot expanders into infinite CPU loops.
- **Large-Line Safety:** Arbitrarily large JSONL records decode cleanly without hitting `bufio.ErrTooLong`.
- **Codebase Audit:** A full codebase sweep (`zqk grep "json.NewDecoder"`) confirmed `pkg/systemcheck/snapshot/diff.go` and `pkg/systemcheck/snapshot/expand.go` were the only `.jsonl` loops exhibiting this anti-pattern; all other `json.NewDecoder` call sites return immediately on decode error.
