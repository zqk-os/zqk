# ADR: Non-Blocking Stream Observer, Interpreter Persona & Struggle-to-Policy Loop

**Status:** Accepted

## Context

Long autonomous orchestration sessions can hit repeating, avoidable friction that the primary orchestrator rarely pauses to diagnose while focused on the task:

- Calling `zqk object promote` repeatedly without `--to <status>` walks an object past its intended lifecycle state.
- Retrying timed-out commands without inspecting `config/command_timeouts.yaml` or adjusting `--timeout`.
- Encountering lifecycle guard rejections multiple times without running `zqk object requirements <id>`.
- Leaving built-in safety primitives (`--dry-run`, snapshots, rollback checkpoints) unused until an avoidable error occurs.

An external observer that watches conversation and tool traffic through host hooks can surface timely, high-leverage `zqk` command recommendations without adding latency to the primary agent, while gradually distilling recurring advice into static policies and error hints so the interpreter's workload shrinks over time.

## Decision

### 1. Opt-In, Non-Blocking Stream Tee (`pkg/observer/stream_tee.go`)

- **Default Off, Zero Overhead:** Stream observation is strictly opt-in (`stream_observer.enabled: false` by default, or explicit env/config opt-in). When disabled, hook handlers return immediately with zero allocations, zero channel sends, and zero disk I/O.
- **Bounded Non-Blocking Ring + Drop-Oldest Counter:** Hook invocations enqueue compact `StreamEvent` records (timestamp, host vendor, hook phase, command/tool name, sanitized args/error summary, exit/decision status) into a bounded in-memory ring buffer. If full or flush falls behind, the oldest queued entry is evicted and an atomic `dropped_oldest` counter is incremented so hook callers never block or fail the primary agent.
- **Secret Redaction Before Persistence:** Every string field in `StreamEvent` is scrubbed before hitting the WAL using `pkg/security/secretpatterns` canonical token/key detectors alongside bearer, authorization header, webhook, and URL credential scrubbers.
- **Restrictive Local Storage & Retention:** Persisted events are written under `.zqk/streams/observer/events.jsonl` with `0600` file permissions (`paths.FilePerm600`) and bounded retention (`max_events`, `max_age`), keeping sensitive traffic strictly local.

### 2. Cursor-Driven `zqk-stream-interpreter` Advisor (`pkg/observer/stream_interpreter.go`)

- **Incremental Sequence Cursor:** `StreamInterpreter` maintains a durable per-consumer cursor (last processed `seq` + byte offset + compact rolling failure counters) under `.zqk/state/stream_interpreter_cursor.json`. Re-invocations seek past already processed bytes and read only newly appended events (`seq > cursor.LastSeq`), enforcing a hard per-pass `max_events_per_run` budget (`100` by default).
- **Pluggable, Explainable Detectors:** Detectors emit structured `StreamRecommendation` records citing exact evidence sequence numbers, detected pattern ID, recommended `zqk` command, and rationale:
  - `bare_promote_loop` -> suggest `zqk object promote <id> --to <status>` and `zqk object requirements <id>`.
  - `repeated_timeout_retry` -> suggest inspecting `config/command_timeouts.yaml` / raising `--timeout`.
  - `lifecycle_guard_blind_retry` -> suggest `zqk object requirements <id>`.
  - `repeated_command_failure` -> suggest `--dry-run` / diagnostic flags.
- **Advisory-Only Channel & `whats-next` Boundary Integration:** Recommendations are written solely to the local advisory channel (`.zqk/state/stream_recommendations.json`, `0600`) and surfaced as active `stream_advisories` in `zqk workflow whats-next` (`pkg/workflow/whatsnext`). The interpreter never executes state-changing commands.
- **Persona Definition (`PER-SYSTEM-STREAM-INTERPRETER` / `zqk-stream-interpreter`):** Seeded with read-only tool permissions (`Read, Grep, Glob, Bash`) and advisory-only output scope.

### 3. Struggle-to-Policy Learning & Self-Suppression Loop

- Recurring recommendations that are acknowledged/accepted (`zqk observer interpret --accept <pattern_id>`) increment pattern occurrence and acceptance counters.
- Once a pattern crosses its promotion threshold or is explicitly promoted (`zqk observer interpret --promote <pattern_id>`), `zqk-stream-interpreter` records a policy/error-hint coverage entry (`promoted_policies`); active promoted patterns are automatically suppressed from future interpreter scans and omitted from `whats-next` `stream_advisories` so the advisor's workload converges downward as rules become built-in kernel guards.

## Consequences

- Agent hosts (`antigravity`, `claude_code`, `cursor`) can safely opt into hook telemetry without risking timeouts or secret exposure.
- Long autonomous sessions receive high-signal CLI course corrections at natural `whats-next` decision boundaries while recurring failure modes graduate into permanent policies.
