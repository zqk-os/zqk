# ADR: Daemonless Agent Feed Follow Streaming and Direct File Watch

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `pkg/agentfeed/follow.go`, `pkg/agentfeed/follow_test.go`, `cmd/zqk/feed/tail.go`, `cmd/zqk/feed/watch.go`, `cmd/zqk/feed/tail_follow_3168_test.go`, `.zqk/cli/specs/feed/{tail,watch}_command.yaml`, `.zqk/cli/specs/agent/feed/{tail,watch}_command.yaml`, `pkg/cli/bldr_cli_cmd_v1/{feed,agent_feed}_{tail,watch}_command_builder.go`

---

## Context

Swarm seats and external editors that need to react to newly appended agent-feed events previously had only two options (GitHub Issue #3168):

1. `zqk feed tail` performed a bounded, one-shot read over `.zqk/logs/ide-hooks/agent_chat_channel.jsonl` and exited immediately, with no streaming follow mode.
2. `zqk feed watch` required a live loopback MCP daemon over TCP (`notifications/event`).

In environments where the project directory is mounted or shared across containers, VMs, or remote hosts and no MCP daemon is running or reachable, seats were forced to poll `zqk feed pending` in shell loops or hand-tail raw JSONL files without filter validation, redaction, or ack suppression.

---

## Decision

We introduce a deterministic, file-backed streaming follow engine in `pkg/agentfeed` and wire it directly into both `zqk feed tail --follow` and `zqk feed watch --no-daemon`:

1. **File-Backed Follow Engine (`pkg/agentfeed/follow.go`):**
   - `FollowEvents(ctx, projectRoot, filter, emit)` resolves the canonical feed path via `resolveTailRoot` and `datacell.EffectiveAgentChatChannelEventsJSONLPath`, honoring agent worktree bonding.
   - Watches the feed directory (or nearest existing ancestor directory until the feed directory appears) with `fsnotify`, paired with a lightweight fallback ticker (`DefaultFollowPollInterval = 100ms`) so both local filesystems and bind/network mounts deliver events promptly without polling loops.
   - `feedLineFollower` tracks exact byte offsets and file identity (`fileutil.SameFile`), buffering partial writes until `\n`, discarding oversized lines (`> MaxCorrespondenceLineSize`) without unbounded allocation, skipping corrupt JSON or untimed lines safely, and reopening cleanly from offset 0 on file truncation or inode rotation.
   - Suppresses `kernel_ack` and `peer_ack` events by default in follow mode unless `IncludeAcks` is true or `--event-type` explicitly requests an ack event type. Non-follow `TailEvents` remains 100% backward-compatible.
   - Exits cleanly with `nil` on `ctx.Done()`, closing file descriptors and `fsnotify` watchers without goroutine leaks.
2. **CLI Streaming Surface (`cmd/zqk/feed/tail.go`):**
   - Adds `--follow` and `--include-acks` to `.zqk/cli/specs/{feed,agent/feed}/tail_command.yaml` and regenerates the `pkg/cli/bldr_cli_cmd_v1` command builders.
   - In `--follow` mode, `-f jsonl` emits one compact canonical `TailEvent` JSON object per line immediately to the policy-compliant command output writer, while default `table` / `raw` formats emit concise human-readable single-line entries. Unsupported streaming formats (`json`, `yaml`, etc.) and invalid filters fail closed with `ErrTailFilter` and usage hints.
   - Bridges `SIGINT` and `SIGTERM` via `signal.NotifyContext` for clean cancellation.
3. **Daemonless Inbox Watch (`cmd/zqk/feed/watch.go`):**
   - Switches `NewWatchCmd()` to the spec-generated `NewFeedWatchCommandBuilder()` and adds `--no-daemon` across `.zqk/cli/specs/{feed,agent/feed}/watch_command.yaml`.
   - When `--no-daemon` is set, `runDaemonlessWatchLoop` never dials TCP; it arms `FollowEvents` with `SkipInitialBacklog: true` and `IncludeAcks: false`, runs the initial `processFeed` pass inside `OnReady` (closing any startup race window), and re-runs `processFeed` on each new non-ack event. Default ack suppression prevents `--auto-ack` writes from self-triggering a feedback loop.

```mermaid
flowchart LR
    FeedFile[".zqk/logs/ide-hooks/agent_chat_channel.jsonl"] --> Watcher["fsnotify + fallback tick"]
    Watcher --> Follower["feedLineFollower (offset, partial, rotation, bounded line)"]
    Follower --> Filter["Filter (agent-id, to-agent-id, event-type, default ack skip)"]
    Filter --> Tail["zqk feed tail --follow (-f jsonl | table)"]
    Filter --> Watch["zqk feed watch --no-daemon (processFeed + optional --auto-ack)"]
```

---

## Verification Evidence (Three-Fold Proof)

All three proof layers execute hermetically in `t.TempDir()` under `-race` with zero bare `time.Sleep` waits (`cmd/zqk/feed/tail_follow_3168_test.go`, `pkg/agentfeed/follow_test.go`):

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestFeedTailFollowAndDaemonlessWatch3168/StaticFloor_FlagsAndSpecBuilderParity` | YAML command specs (`feed` and `agent/feed`) and generated Cobra command builders stay in exact flag parity for `--follow`, `--include-acks`, and `--no-daemon`. |
| **Operational Dynamic** | `TestFeedTailFollowAndDaemonlessWatch3168/OperationalProof_TailFollowJSONLAndFilters`, `.../OperationalProof_WatchNoDaemonAutoAcksWithoutDaemon`, `TestFollowEvents_MissingFileCreationAndLiveStreaming` | `feed tail --follow -f jsonl` streams live events across missing-file creation, partial lines, truncation/rotation, filters, default ack suppression, `--include-acks`, explicit `--event-type peer_ack`, and human-readable output; `feed watch --no-daemon --auto-ack` processes and auto-acks directed inbox messages with no daemon running and exits cleanly on cancel. |
| **Negative Boundary** | `TestFeedTailFollowAndDaemonlessWatch3168/NegativeBoundary_CorruptOversizeAndFailClosedValidation`, `TestFollowEvents_CorruptOversizeAndValidationBoundaries` | Corrupt JSON, oversized (`> 2 MiB`), and untimed lines are safely skipped without crashing or stalling; unsupported `--follow` formats (`yaml`, `json`), invalid filters, and missing `--agent-id` fail closed immediately. |

---

## Consequences

- **Positive:**
  - Agents and supervisors on shared/mounted directories receive low-latency JSONL streaming and automated inbox processing with zero MCP daemon dependency.
  - Default ack suppression eliminates noisy ack traffic in live streams and prevents recursive self-triggers in daemonless `--auto-ack` watch loops.
  - Existing bounded `zqk feed tail` and TCP-backed `zqk feed watch` behaviors remain unchanged.
- **Trade-off:**
  - On filesystems where `fsnotify` does not propagate remote writes, event delivery latency is bounded by the `100ms` fallback ticker.

---

## Related

- [CLI Command Taxonomy & Standards](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [Seat Worker Supervisor Architecture](./SEAT_WORKER_SUPERVISOR_ARCHITECTURE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
