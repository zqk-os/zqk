# Daemon Singleton Mutual Exclusion & Non-Nested Project Roots

## Executive Summary
In distributed agent workflows and autonomous continuous loop executions, multiple background processes operate against the local Knowledge Kernel. To prevent cross-project state corruption, race conditions, and duplicate background tasks, ZQK enforces two fundamental kernel invariants:
1. **Singleton Daemon Instances Per Project Root**: Exactly one instance of any daemon role (`ambient`, `privileged-writer`, `kernel steward`, `overseer`, `scheduler`, and `mcp-daemon`) may execute per project root.
2. **Non-Nested Project Roots**: Project roots (`.zqk/`) cannot be nested within another project root directory hierarchy.

---

## Architecture & Implementation

### 1. Kernel Advisory Locking (`pkg/daemon/singleton`)
Rather than relying on fragile PID files or Unix domain sockets that can race during startup or leave orphaned files after a sudden crash, daemon mutual exclusion is enforced via non-blocking POSIX kernel advisory file locks (`syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)`).

- **Lock Path**: `.zqk/state/daemon_locks/<role>.lock`
- **Ownership Lifetime**: The file descriptor is held open for the entire process duration.
- **Fail-Closed Behavior**: If another daemon instance attempts to start, `syscall.Flock` immediately fails with `EWOULDBLOCK` / `EAGAIN`. The duplicate process exits immediately with a diagnostic message without clobbering state.
- **Automatic Kernel Cleanup**: If a process terminates abnormally (e.g., SIGKILL, panic, power loss), the operating system kernel automatically releases all file locks held on the descriptor.
- **Lifecycle Helpers**:
  - `singleton.AcquireDaemonLock(projectRoot, daemonName)`
  - `singleton.Guard(projectRoot, daemonName)` returning a `defer release()` func.
  - `singleton.RunGuarded(projectRoot, daemonName, fn)` for scoped execution blocks.

### 2. Non-Nested Project Roots Invariant (`pkg/paths/project_root_nesting.go`)
Allowing nested `.zqk` project directories causes ambiguous context resolution, conflicting caches, and cross-project pollution.

- **Ancestor & Descendant Validation**: When locating or validating a project root, the system inspects directory ancestors and descendants to ensure no parent or child directory also contains `.zqk` (excluding `$HOME` user config and system temporary directories).
- **Automated Policy Enforcement**: The `ProjectNestingGate` runs as part of `zqk system check-policy project-nesting` and system integrity validations to fail closed if a nested project root is introduced.

### 3. Resource Hygiene & Telemetry Isolation
- **Telemetry Protection**: Daemon locks under `.zqk/state/daemon_locks/` are permanent singleton mutual exclusion targets and are exempt from ephemeral stale lock cleanup.
- **Active Holder Verification**: `pkg/resourcehygiene.InspectIOResources` tests active lock status via non-blocking flocks to prevent flagging actively running processes as stale.

---

## Project-Authority Wake Leases & Single-Flight CAP Wake Isolation

To prevent hung headless wakes (such as `agy --conversation <id> --print` or `agentapi send-message`) from piling up or colliding across concurrent heartbeats while strictly preserving sibling projects and interactive sessions, ZQK enforces project-scoped wake leases:

### 1. Project-Scoped Wake Lease Registry (`pkg/process/wake_lease.go`)
- **Lease Path**: `.zqk/agent-runtime/wake_leases/<pid>.json` (mode `0600`, written atomically).
- **Recorded Authority Metadata**: Each lease records the child `pid`, canonical `project_root`, `conversation_id`, `agent_id`, `adapter`, `command`, OS creation fingerprint (`start_time`), `started_at`, and `expires_at` (default 10-minute TTL).
- **Single-Flight Conversation Guard (`pkg/primaryorch/wake_lease.go`)**: Before spawning a headless wake targeting `(project_root, conversation_id)`, `primaryorch` checks for an active, unexpired lease whose PID is still alive and matches its recorded OS start time. If one is already running, the duplicate wake is suppressed (`skipped: true`, `skip_reason: active_wake_lease`). Dead or PID-recycled lease files are automatically pruned so they cannot wedge future wakes.

### 2. Authority-Safe Stale PID Reaping (`pkg/resourcehygiene/reaper.go`)
`ReapOrphanedProcesses` inspects both reparented (`PPID == 1`) `zqk` orphans and expired project wake leases under `.zqk/agent-runtime/wake_leases/`, enforcing fail-closed isolation boundaries before signaling any process:
- **Exact Canonical Project Root Match**: Leases whose canonical `project_root` does not exactly match the target workspace (including sibling prefixes, parents, or child subprojects) are never touched.
- **OS Start-Time Verification (PID-Reuse Immunity)**: Before terminating an expired lease, the reaper verifies the live process start time (`/proc/<pid>/stat` field 22 on Linux, `ps -o lstart=` on Unix) matches the recorded lease `start_time`. Missing or mismatched start times fail closed and prune the stale lease file without signaling the PID.
- **Active Daemon & Ancestor Session Protection**: Processes holding active singleton locks under `.zqk/state/daemon_locks/` and any PID in the caller's ancestor chain (such as an interactive shell or IDE session) are strictly exempt from termination.

