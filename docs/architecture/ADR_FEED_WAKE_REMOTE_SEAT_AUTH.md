# ADR: Append-Only `zqk feed wake` Remote-Seat Auth Contract

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `.zqk/cli/specs/feed/wake_command.yaml`, `.zqk/cli/specs/agent/feed/wake_command.yaml`, `pkg/cli/bldr_cli_cmd_v1/feed_wake_command_builder.go`, `pkg/cli/bldr_cli_cmd_v1/agent_feed_wake_command_builder.go`, `cmd/zqk/feed/wake.go`, `cmd/zqk/feed/wake_remote_seat_3153_test.go`

---

## Context

In GitHub Issue #3153 follow-up testing on a freshly initialized project, running `zqk feed wake` from a second host or container environment failed project-wide credential verification in both common remote states:

1. **Key-less second host (no out-of-tree signing key):** `AuthMiddleware` attempted to verify `.zqk/credentials` and failed with `out-of-tree signing key unavailable`.
2. **Foreign-keystore second host (`auth rebind --reissue-keystore --confirm` in another clone):** `AuthMiddleware` failed with `invalid credential signature (possible tampering or foreign host keystore)`.

All `zqk feed wake` flag combinations (`--no-ack`, `--no-wake`, broadcast form without `--to-agent-id`, and directed form with `--agent-id` + `--to-agent-id` + `--await-peer-ack`) failed identically because `feed wake` inherited the default `requires_session: true` contract and invoked `withFeedRoot` -> `cli.WithProcessor`.

Unlike privileged kernel mutations (`object`, `mutate`, `feed steer`), `zqk feed wake` is a doer-safe, notify-only append to the agent chat channel JSONL log. Requiring the owner host's out-of-tree HMAC signing key to append a wake ping blocked multi-host and container peer workflows without adding a meaningful security boundary.

---

## Decision

We establish a two-tier remote-seat authentication model that unblocks append-only `zqk feed wake` while keeping explicit credentials and all privileged commands strictly fail-closed:

1. **Session-Optional, Storage-Free `zqk feed wake` Contract:**
   - Declare `requires_session: false`, `requires_storage: false`, and `requires_scheduler_check: false` in `.zqk/cli/specs/feed/wake_command.yaml` and `.zqk/cli/specs/agent/feed/wake_command.yaml`, and sync `NewFeedWakeCommandBuilder()` and `NewAgentFeedWakeCommandBuilder()`.
   - Resolve the project root and logging profile directly in `cmd/zqk/feed/wake.go` (`resolveFeedWakeRootAndProfile`) without initializing CAS `ObjectStorageProvider`, keeping `feed wake` lightweight and storage-free.
   - When `ZQK_API_KEY` is unset/empty, `zqk feed wake` appends the typed `wake` event (and optional self-ACK / peer-ack await) directly to the agent chat channel JSONL without verifying `.zqk/credentials` or touching the out-of-tree signing key.

2. **Fail-Closed Explicit `ZQK_API_KEY` Verification (`verifyExplicitFeedWakeAPIKey`):**
   - Whenever a caller explicitly sets `ZQK_API_KEY`, `runFeedWake` validates it fail-closed via `authcred.VerifyPresentedCredential(root)` before appending any feed event.
   - Valid per-seat API keys stored in CAS `.zqk/process/keystore_entries/` (or legacy `.zqk/process/keystore/`) authenticate cleanly from key-less or foreign-keystore hosts without requiring the owner's signing key.
   - Blank whitespace, unknown, revoked (`revoked: true`), inactive (`status != active`), expired (`expires_at` in the past), or bare `ACC-*` values in `ZQK_API_KEY` are rejected fail-closed with `unauthorized` and append zero rows.

3. **Authenticated Paths for Privileged Remote-Seat Operations:**
   - All session-requiring commands (`feed steer`, `mutate`, `object`, `workflow`, etc.) remain unchanged and continue to reject key-less and foreign-keystore callers fail-closed.
   - Remote seats that need full kernel access authenticate via either:
     - **Per-Seat API Key (CLI and MCP):** Issue a scoped seat key on the owner host with `zqk keystore issue --account-id <ACC-*> --title <seat>` and export `ZQK_API_KEY=<issued_key>` on the second environment (validated directly against CAS `.zqk/process/keystore_entries/`).
     - **MCP TCP with mTLS + `capabilities.api_key`:** Connect long-lived remote IDE/container agents to `zqk mcp serve --transport tcp` presenting mutual TLS client certificates and the issued per-seat key in `capabilities.api_key`.

```mermaid
flowchart TD
    Caller["Remote seat runs CLI command"] --> IsWake{"Command is zqk feed wake?"}
    IsWake -->|"No (feed steer, mutate, object)"| MW["AuthMiddleware (requires_session=true)"]
    MW -->|"Valid ZQK_API_KEY or host-signed .zqk/credentials"| AllowPriv["Allow with bound RBAC SecurityContext"]
    MW -->|"Key-less / foreign keystore / bad key"| DenyPriv["Fail closed: unauthorized"]
    IsWake -->|"Yes (requires_session=false)"| HasKey{"Explicit ZQK_API_KEY set?"}
    HasKey -->|"No (unset/empty)"| Append["Append notify-only wake JSONL (+ optional self-ACK / peer-ack await)"]
    HasKey -->|"Yes"| Verify["authcred.VerifyPresentedCredential(root)"]
    Verify -->|"Active CAS keystore_entries/ match"| Append
    Verify -->|"Blank / revoked / inactive / expired / unknown / bare ACC-*"| DenyWake["Fail closed: unauthorized (0 rows appended)"]
```

---

## Consequences

- **Positive:**
  - `zqk feed wake` works out of the box from key-less containers and foreign-keystore clones across broadcast, `--no-ack`, `--no-wake`, and directed (`--agent-id` + `--to-agent-id` + `--await-peer-ack`) modes without touching or rebinding `.zqk/credentials`.
  - Callers who pass an explicit `ZQK_API_KEY` never experience silent credential downgrade: invalid, revoked, inactive, expired, blank, or bare-account keys fail closed before any disk mutation.
  - Avoiding `cli.WithProcessor` in `runFeedWake` aligns execution with `requires_storage: false` and removes unnecessary CAS initialization overhead.
  - Privileged commands (`feed steer`, `mutate`, `object`) keep full `AuthMiddleware` RBAC enforcement.
- **Trade-off:**
  - Any process with filesystem write access to the project's `.zqk/logs/` directory can append notify-only `wake` events without a host signing key. Because a process with local filesystem write access could already write to that log file directly, this introduces no privilege escalation while preserving strict RBAC on steering and kernel CAS mutations.

---

## Verification

All three proof layers are enforced hermetically under `-race` with zero `time.Sleep` calls and zero error-conditioned `t.Skip` calls in `cmd/zqk/feed/wake_remote_seat_3153_test.go`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestFeedWake_RemoteSeatAuth3153/static_floor_spec_and_builder_session_optional_contract` | `NewWakeCmd`, `NewFeedCmd/wake`, `NewFeedWakeCommandBuilder`, `NewAgentFeedWakeCommandBuilder`, `root.Find(feed wake / agent feed wake)`, and both YAML specs declare `requires_session=false`, `requires_storage=false`, and `requires_scheduler_check=false`, while `feed steer` and `mutate` remain session-required. |
| **Operational Dynamic** | `TestFeedWake_RemoteSeatAuth3153/operational_dynamic_proof_second_env_keyless_foreign_and_seat_key` | End-to-end execution through `app.NewRootCommand()` (`AuthMiddleware` + `runFeedWake`) succeeds across broadcast, `--no-ack`, `--no-wake`, and directed (`--await-peer-ack`) modes from (a) key-less empty `HOME`, (b) foreign-keystore `HOME`, and (c) valid CAS `keystore_entries/` per-seat `ZQK_API_KEY`, without creating a signing key on key-less hosts. |
| **Negative Boundary** | `TestFeedWake_RemoteSeatAuth3153/negative_adversarial_boundary_explicit_bad_key_and_protected_commands` | Explicit unknown, revoked, inactive, expired, bare `ACC-*`, and blank `ZQK_API_KEY` values fail closed on `feed wake` with zero rows appended; directed wake without `--await-peer-ack` still fails closed; and `feed steer` and `mutate` still fail closed on both key-less and foreign-keystore hosts. |

- **Commands verified:**
  - `go test -race -count=1 ./cmd/zqk/feed/... ./cmd/zqk/app/... ./pkg/cli/bldr_cli_cmd_v1/...`
  - `go vet ./cmd/zqk/feed/... ./cmd/zqk/app/... ./pkg/cli/bldr_cli_cmd_v1/...`
  - `go run ./cmd/zqk-vet -suite docs`
