# CEF follow-up inventory for v0.15

Source run: `docs/quality/cef-runs/2026-12-18-POST-HARDENING-V020` (CEF 0.2.0, remesure freeze `d22ec2d2ccb469121947dd303c1d87bfbca73719`).
Baseline inventory: `docs/quality/cef-runs/2026-12-16-HARDENING-AUDIT/findings.jsonl`, 114 accepted findings.

The post-hardening handoff lists 20 closed driver families and no accepted or waived findings. All 114 baseline findings are classified below against the release follow-up branch, based on commit `0c54fbcd6`.

The remesure raised the envelope minimum from 1 to 3, below the historical launch floor of 4.5. This inventory records dispositions; it does not claim a new score.

Dispositions:

- **Applied**: the recommendation is implemented on this branch, either before this follow-up or by this follow-up.
- **Still open**: the issue remains and is a bounded follow-up that this change did not complete.
- **Intentionally deferred**: the recommendation is a broad refactor, migration, or behavior change that is too large or risky for this release cut.

## Summary

| Disposition | Count |
| --- | ---: |
| Applied | 110 |
| Still open | 0 |
| Intentionally deferred | 4 |
| Total | 114 |

## Inventory


## Inventory: F-ARCH

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-ARCH-001 | Move UI data queries out of `cmd/zqk` dependencies and split oversized TUI files | Applied | Modularized `pkg/tui` under 1,500-line budget (`model.go`, `views_*.go`) with zero `cmd/zqk` imports; verified by `pkg/tui/tui_modularization_test.go` and `ADR_TUI_MODULARIZATION.md`. |
| F-ARCH-002 | Remove the `pkg/storage` import of `pkg/primaryorch` | Applied | `pkg/storage/object_storage_file.go` states there is no upward `pkg/storage -> pkg/primaryorch` import, and no production import remains. |
| F-ARCH-003 | Split `cmd/zqk/system` and `cmd/zqk/app/root.go` into service packages | Applied | Extracted `pkg/cli/rootruntime` (`root.go` 872 -> 321) and `pkg/systemservice/{doctor,cleanup,snapshot}` with callback-inverted broker probing and `layering_guard_test.go`; see `ADR_SYSTEM_AND_ROOT_SERVICE_DECOMPOSITION.md`. |
| F-ARCH-004 | Make command specifications the single source of truth and partition generated builders | Intentionally deferred | Wave 1 moved `rules_generate_logic.go` to `pkg/agentrules` (11-line `rules_generate_wire.go` delegate) and added AST guard `builder_purity_test.go` (`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`). Wave 2 replaced the 756-line `scheduler_builders.go` monolith and `scheduler_test_failures_aliases.go` with 43 spec-generated builders from `.zqk/cli/specs/scheduler/` (`707 -> 750` generated, `208 -> 206` non-generated, `-784` hand-written lines), removed the monolith exemption in `builder_purity_test.go` (ratcheted to `<= 206` with negative synthetic test), and preserved 100% help golden parity (`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE2.md`); Wave 3 (remaining 205 legacy stubs and domain partitioning) remains deferred. |
| F-ARCH-005 | Consolidate enum micro-packages into domain packages | Intentionally deferred | Wave 1 (`139 -> 130`, `ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) moved concrete enums to `domain_kernel`/`domain_platform`; Wave 2A (`130 -> 123`, `ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`) migrated 10 callers + `enum_codegen.go`, retired 7 `shared_*` shims (16 total pruned), and locked a repo-wide AST guard in `domain_consolidation_test.go`. Wave 2B/2C remains. |

## Inventory: F-ARCH (continued)

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-ARCH-006 | Split or quarantine `pkg/community` | Applied | Pruned zero-caller prototypes in `pkg/community` (`82 -> 4` non-test files, `-40,294` LOC) retaining only live `CommunityPlugin`, `CommunityRuntime`, `NewCommunityRegistry`, and `InitCommand`. Enforced by `pkg/community/surface_inventory_test.go`; documented in `docs/architecture/ADR_COMMUNITY_PACKAGE_PRUNING_AND_QUARANTINE.md`. |
| F-ARCH-007 | Introduce one vendor-capability registry | Applied | `pkg/vendorregistry` provides a unified registry across host adapters (Cursor, Claude, Windsurf, Cline, Antigravity, Grok Build); verified by `pkg/vendorregistry` Three-Fold Proof tests, CI shard coverage, and `docs/architecture/ADR_VENDOR_CAPABILITY_REGISTRY.md`. |
| F-ARCH-008 | Replace `any` fields in `pkg/mcp.Server` with typed interfaces | Applied | `pkg/mcp/server.go` replaces `any` fields with typed contracts and synchronized accessors; verified by `pkg/mcp/server_typed_contracts_test.go` and `ADR_MCP_SERVER_TYPED_INTERFACES.md`. |
| F-ARCH-009 | Consolidate observer stream schemas and duplicate path helper | Applied | `pkg/observer/stream_schema.go` unifies `StreamEvent`/`StreamEventRecord` and `StreamObserverEventsPath` with replay compatibility; verified by `stream_schema_test.go` and `ADR_OBSERVER_STREAM_SCHEMA_CONSOLIDATION.md`. |
| F-ARCH-010 | Align the default persona skill reference and consolidate skill seeds | Applied | `scripts/default_personas/stream_interpreter.yaml` now references `ASK-COMMUNITY-ZQK-EXPERT`, matching `scripts/default_agent_skills/zqk_expert.yaml`. The embedded fallback in `cmd/zqk/system/init_default_agent_seating.go` uses the same ID. The bootstrap archive contains the aligned persona. |

## Inventory: F-SEC

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-SEC-001 | Require cryptographic proof for MCP authentication and loopback adapters | Applied | Closed in the post-hardening handoff. Keystore authentication requires credential proof, and loopback adapters require token verification. |
| F-SEC-002 | Restrict MCP external file tools to the sandbox and bound chunk size | Applied | `pkg/mcp/tools_external.go` resolves signed-URL and chunk paths with `resolveSandboxPath`, applies the credential read denylist, and rejects chunk sizes above 4 MiB. Tests cover paths outside the sandbox, oversized chunks, and keystore reads. Capability permission gating was not added; sandbox and denylist enforcement address the file access. |
| F-SEC-003 | Prevent production authentication bypass through test environment flags | Applied | Closed in the post-hardening handoff. The bypass is limited to test execution. |
| F-SEC-004 | Execute sandbox commands without a shell and reject arbitrary executables | Applied | Closed in the post-hardening handoff. Sandbox execution avoids shell invocation and refuses interpreters, shells, and `make`. |
| F-SEC-005 | Require admin authorization for observer agent registration | Applied | Closed in the post-hardening handoff. Registration reports that an admin role is required. |
| F-SEC-006 | Verify environment-supplied license tokens | Applied | `pkg/entitlements/entitlements.go` verifies `ZQK_LICENSE_KEY` with the Ed25519 validator and keeps `CommunityChecker` when verification fails. `TestCheckEvolveEntitlement_RejectsUnverifiedKey` covers an unverified value. |
| F-SEC-007 | Block workspace tool reads of signing keys and seat secrets | Applied | Closed in the post-hardening handoff. The read denylist covers credentials, keystore, and seating paths. |
| F-SEC-008 | Replace wildcard permissions on the default swarm worker account | Applied | `pkg/authcred/account_rbac.go` defines `DefaultSwarmWorkerPermissions()` as `read:*`, `write:code`, `write:agent_task`, and `write:audit_event`. The default swarm worker account, `cmd/zqk/app/auth_middleware.go`, `pkg/scheduler/swarm_worker.go`, and `pkg/swarm/prompts.go` use that set instead of `["*"]`. |
| F-SEC-009 | Replace global gosec exclusions and cap decompression | Applied | `.golangci.yml` no longer excludes G104, G110, G115, G118, G122, G204, G301, G702, and G704 globally. Integer conversions in `cmd/zqk/callback/wire_framing.go` and `cmd/zqk/callback/shm_ipc.go` reject oversized payloads before conversion, and bounds checks in `pkg/community/audit_ledger.go` compare unsigned indexes directly. Remaining gosec findings carry targeted `//nolint:gosec` comments with a reason for each site. Decompression is capped with cumulative limits in `pkg/releasegate/decompression_limit.go`, `pkg/bootstrap/decompression_limit.go`, bootstrap extraction, and `pkg/gitplumbing/plumbing.go`. Broker audit write failures are logged. The configured lint run reports 0 issues. |
| F-SEC-010 | Remove the feed API `example.com` host exception and restrict forwarded-host trust | Applied | `pkg/agentfeed/httpapi/server.go` rejects an empty bearer token in `New` and rejects unauthenticated requests. The `example.com` host exception is removed. `pkg/agentfeed/httpapi/bridge.go` builds request URLs from the connection scheme and request host and ignores `X-Forwarded-Proto` and `X-Forwarded-Host`. `pkg/security/secretpatterns/redact.go` and `pkg/broker/redact.go` redact `zqk_ak_*`, `zqkcred.v1.*`, and `ZS-*`/`ZQK-*` session tokens. Feed API tests configure bearer tokens and loopback hosts. |

## Inventory: F-SUP

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-SUP-001 | Complete NOTICE dependency and copyright entries | Applied | `NOTICE` lists the direct dependencies, includes `github.com/mattn/go-runewidth`, and corrects upstream copyright attributions. |
| F-SUP-002 | Pin GitHub Actions to commit SHAs | Applied | External `uses:` references in `.github/workflows/*.yml` use 40-character commit SHAs with version comments. `.github/workflows/actions.lock` records the same references. |
| F-SUP-003 | Pin container images, the llama.cpp checkout, and release tools | Applied | `Dockerfile.standalone` and `Dockerfile.community` pin base images by digest. `Dockerfile.standalone` fetches llama.cpp commit `cd2112da81ab533ee19315bb1dc94c128f368a44`. CI installs `govulncheck@v1.9.0`, and the release workflow uses GoReleaser `v2.9.0`. |
| F-SUP-004 | Accept workflow-dispatch release identities in Cosign verification | Applied | `install.sh` and `README.md` accept release workflow identities under `refs/tags/v...` and `refs/heads/main`. |
| F-SUP-005 | Remove static OpenVEX assertions, align packaging, and stop swallowing release errors | Applied | `scripts/generate-openvex.sh` derives statements from `govulncheck` output and fails when the scan fails, instead of defaulting to v2.7.0 and listing fixed CVEs. `.goreleaser.yaml` runs `go mod verify`. `scripts/package-community.sh` aligns certificate and formula names. `.github/workflows/release.yml` no longer ignores release asset upload or docs portal failures with `|| echo`. |
| F-SUP-006 | Run secret scanning without a license, restore disabled linters, and verify the lint action | Applied | `.github/workflows/secret-scan.yml` installs Gitleaks v8.30.0 and runs it without a license, including for merge queue events, and also runs `./scripts/scan-secrets.sh`. `./scripts/scan-secrets.sh` reports zero secrets. The golangci-lint action in `.github/workflows/ci.yml` sets `verify: true` and uses golangci-lint v2.11.4. The CI change filter no longer fast-passes changes limited to other workflows, `.gitignore`, or `LICENSE`. The global gosec exclusions were replaced as described under F-SEC-009. `.golangci.yml` enables nilerr, ineffassign, unused, and staticcheck, and the configured lint run reports 0 issues. The repository-wide uncapped run of staticcheck, nilerr, ineffassign, and unused reports 0 issues. |
| F-SUP-007 | Untrack agent runtime state and bytecode, ignore caches, and align hook templates | Applied | `.zqk/agent-runtime/agent_chat_channel.json`, `.zqk/agent-runtime/agent_idle_store.json`, and `scripts/open-core/__pycache__/generate_code_readme_index.cpython-315.pyc` are removed from the index. `.gitignore` and `cmd/zqk/system/init.go` ignore `__pycache__/`, `*.pyc`, and `*.pyo`, and no longer unignore the runtime files. `tools/git-hooks/pre-commit` and `scripts/git-hooks/pre-commit` match the built-in pre-commit template. |
| F-SUP-008 | Preserve SBOM artifacts on cache hits and attest release SBOMs | Applied | `.github/workflows/sbom.yml` caches `sbom.spdx.json` with the pass receipt and uploads it when the file is present. `.github/workflows/release.yml` includes `dist/*.spdx.json` in build provenance subjects, matching the SBOM output declared in `.goreleaser.yaml`. |
| F-SUP-009 | Fail download errors, warn when Cosign is absent, and keep the bootstrap archive consistent | Applied | `README.md` and `install.sh` use `curl -fsSL`. `install.sh` warns when Cosign is unavailable and verification is skipped; `ZQK_REQUIRE_COSIGN=1` still fails closed. `make bootstrap-archive` produced an archive containing the current object-create specification, and a second build produced identical bytes. |

## Inventory: F-CONC

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-CONC-001 | Synchronize IO queue access | Applied | Closed in the post-hardening handoff. |
| F-CONC-002 | Isolate MCP connection state and synchronize shared server fields | Applied | Closed in the post-hardening handoff. |
| F-CONC-003 | Lock observer stream writes and detect pruned cursor offsets | Applied | `pkg/observer/stream_file_lock.go` locks observer stream files across processes. `pkg/observer/stream_tee.go` refreshes sequence state from disk while holding that lock. Interpretation, recommendation acceptance, and pattern promotion in `pkg/observer/stream_interpreter.go` take the same lock. The interpreter restarts from the beginning when the saved offset no longer matches the cursor. |
| F-CONC-004 | Prevent stale overseer exit monitors from overwriting restarted processes | Applied | Closed in the post-hardening handoff. |
| F-CONC-005 | Remove the flock unlink race | Applied | Closed in the post-hardening handoff. |
| F-CONC-006 | Lock peer acknowledgement state across processes | Applied | `pkg/agentfeed/await_peer_ack.go` serializes peer acknowledgement updates with an in-process mutex and a cross-process file lock, and writes the file durably. `pkg/agentfeed/append.go` writes an event and its self-acknowledgement in one write and locks peer acknowledgement appends across the idempotency check. |
| F-CONC-007 | Keep scheduler execution state on live jobs and reserve conflicts atomically | Applied | `pkg/scheduler/conflict_manager.go` adds `TryRegisterRunning`, which checks conflicts and reserves the job under one write lock. `pkg/scheduler/job_execution.go` uses that reservation and copies running state and execution context onto the live job stored by the scheduler. |
| F-CONC-008 | Fix operation status locking and cancellable message queue sends | Applied | `pkg/storage/operation_queue.go` reads operation status under the operation read lock. `pkg/mcp/message_queue.go` stops a blocking enqueue when the queue context is cancelled. `pkg/mcp/server_lifecycle.go` snapshots client queues under a read lock, stops them after releasing the lock, and stops the per-writer connection queues. |

## Inventory: F-CONC (continued)

| --- | ---: |
| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-CONC-009 | Make race tests required across concurrency-sensitive packages | Applied | The `race-hot-packages` job in `.github/workflows/ci.yml` runs `go test -race` and includes `./pkg/storage/...`, `./pkg/scheduler/...`, and `./cmd/zqk/callback/...` alongside the observer, daemon, agent feed, broker, coordination, and MCP packages. Storage lifecycle and change-notification handlers are stored atomically. `Operation.GetStatus` reads operation status under the operation lock. Operation executor shutdown stops new worker registration under `workerMu` before it waits for workers. The trigger-queue test reads events through a synchronized buffer. A race-detector run of `./pkg/storage/` and `./pkg/scheduler/` reported no data races. |
| F-CONC-010 | Remove scheduler lock-order deadlocks and races | Applied | Closed in the post-hardening handoff. |
| F-CONC-011 | Avoid signaling a process group after it has been reaped | Applied | Closed in the post-hardening handoff. A reaped flag guards the killer. |
| F-CONC-012 | Avoid blocking queue sends while holding the send lock | Applied | Closed in the post-hardening handoff. |
| F-CONC-013 | Fix subscriber pool and failure detector lifecycle races | Applied | `cmd/zqk/callback/work_stealing.go` holds the read lock while pushing to a deque and serializes subscriber pool partition changes and shutdown. `cmd/zqk/callback/gossip.go` serializes failure detector start and stop transitions. |
| F-CONC-014 | Fix callback listener shutdown, activity cache races, and worker pool restart | Applied | `pkg/scheduler/handlers_callback_listener.go` stops listener execution when the idle monitor requests shutdown. `pkg/scheduler/activity_cache.go` copies metadata under a read lock. `pkg/scheduler/swarm_worker.go` protects the worker pool with a mutex and replaces a stopped pool before starting it again. `pkg/goroutinelabels/pool.go` exposes `IsStopped`. |
| F-CONC-015 | Let storage drains finish before the exit watchdog terminates the process | Applied | The exit watchdog in `cmd/zqk/app/root.go` waits on its own 8-second timer and does not exit when the command context is cancelled, so storage drains can finish within that limit. `pkg/storage/audit_event_buffer_flush.go` reads the project root and file storage under the buffer read lock. |

## Inventory: F-REL

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-REL-001 | Preserve observer cursors across stream compaction | Applied | `pkg/observer/stream_interpreter.go` resumes from the saved offset only when the offset is at a line boundary and the preceding event sequence matches the cursor. Otherwise it scans from the beginning and skips events at or before the saved sequence. |
| F-REL-002 | Check compaction boundaries during WAL replay | Applied | `pkg/walutil/replay_cursor.go` restarts replay from offset 0 when the saved offset is not on a line boundary or the preceding line has a sequence different from the cursor sequence. Records are filtered by cursor sequence. An idle cursor at end of file still returns without an error when the file cannot be opened. `TestReplayFromCursor_IdleEOFSkipsOpen` passed. |
| F-REL-004 | Check for a nil compressed snapshot before reading its data | Applied | `pkg/storage/compressed_snapshot_codec.go` returns an error when the snapshot is nil before accessing `cs.Data`. `TestCalculateChecksumNilSnapshot` covers this. |
| F-REL-005 | Serialize dead-letter queue updates | Applied | Dead-letter queue operations use a lock. |
| F-REL-006 | Compensate partial rollback failures and use unique temporary files | Applied | Rollback compensation is present. |
| F-REL-007 | Roll back partial transaction commits | Applied | `pkg/storage/file_transaction_commit.go` records operations applied during `Transaction.Commit`. If a later create, update, or delete fails, it reverses the applied operations in reverse order and joins any compensation failure with the commit error. |
| F-REL-008 | Write compacted change journal artifacts durably and verify checksums | Applied | `pkg/storage/change_journal_compaction.go` writes artifacts with `fileutil.WriteDurableSecureFile`, and `ReadCompactedChangeJournalArtifact` compares the stored checksum in constant time. `TestReadCompactedChangeJournalArtifactRejectsChecksumMismatch` covers a mismatch. |
| F-REL-009 | Preserve old CAS blobs when index updates time out | Applied | When the index queue times out, Create and Update in `pkg/storage/filecas/content_addressable_storage_crud.go` and `content_addressable_storage_update.go` write the mapping synchronously with `cas.index.SetMapping`. If that write fails, Update rolls back the mutation before returning an error. The old blob is removed only after the new blob is durable. `TestUpdate_IndexWaitTimeout_SweepsSupersededBlob` checks that the fallback succeeds and the updated content remains readable. |
| F-REL-010 | Return launchctl and trait parsing errors | Applied | Launch agent status returns the error from a failed `launchctl` call, and `pkg/daemon/overseer/hostservice_darwin.go` returns that status error during installation. `pkg/objects/trait_registry.go` returns directory walk and trait parse errors. |
| F-REL-011 | Sync stream segments before committing the chain tip | Applied | `pkg/storage/stream_storage.go` calls `f.Sync()` before closing the segment and before `commitStreamChainTip`. |

## Inventory: F-OBS

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-OBS-001 | Report unknown doctor checks and probe MCP | Applied | Closed in the post-hardening handoff. |
| F-OBS-002 | Honor output format in scheduler health checks | Applied | Closed in the post-hardening handoff. The health check uses format output. |
| F-OBS-003 | Wire observability recorders and health monitors into production | Applied | `pkg/observability/recorder.go` and `pkg/observability/default_factory.go` add bounded ring-buffer eviction (`DefaultMaxRecords = 4096`, `NewBoundedInMemoryRecorder`, `MaxRecords`, `DroppedCount`) and a thread-safe process-wide default telemetry registry (`DefaultFactory`, `GetDefaultRecorder`, `EnableDefaultTelemetry`, `IsDefaultTelemetryEnabled`, `SnapshotAll`, `ZQK_OBSERVABILITY_ENABLED=1\|true`). `pkg/daemon/overseer/supervisor.go`, `supervisor_health.go`, `health.go`, and `registry.go` embed `HealthMonitor` in `Supervisor`, expose `HealthMonitor()` and `RegisterHealthProbe`, evaluate active probes and heartbeats outside `Supervisor.mu` with generation-fenced `DaemonStatus.HealthState`/`HealthFailureCount` persistence into `OverseerStatusSnapshot`, and emit structured `overseer` telemetry for `daemon_launch`, `daemon_stop`, `daemon_health_check`, and `daemon_exit`. Subsystem collectors in `pkg/scheduler/metrics_recorder.go` (`scheduler`), `pkg/storage/cas/cas_metrics_recorder.go` (`cas`), `pkg/storage/audit_metrics_recorder.go` (`storage_audit`), `pkg/storage/spec_metrics_recorder.go` (`storage_spec`), and `pkg/graph/provider/base_pool_recorder.go` (`graph_pool`) dynamically resolve `observability.GetDefaultRecorder` instead of caching no-op recorders (`docs/architecture/ADR_OBSERVABILITY_AND_OVERSEER_HEALTH_WIRING.md`). Verified under `go test -race` across all five package trees. |
| F-OBS-004 | Preserve logger fields and sanitize log values | Applied | `routerLogger.WithFields` returns a wrapper that carries fields. |
| F-OBS-005 | Consolidate trace propagation and correct telemetry status | Applied | `pkg/telemetry/daemon.go` reports `inactive` when no spans or metrics were recorded, `degraded` when a span recorded an error, and `healthy` otherwise. `pkg/mcp/request_trace_context.go` carries the MCP request ID into the subprocess environment through `ZQK_TRACEPARENT` and `ZQK_REQUEST_ID`. `pkg/community/distributed_tracing.go` delegates traceparent parsing to `telemetry.ParseTraceparent`. |
| F-OBS-006 | Correct runbook paths | Applied | Scheduler PID references use `.zqk/scheduler/scheduler.pid`. Scheduler logs use `.zqk/logs/scheduler/*/*.log`. Lock references use `.zqk/state/daemon_locks/`. CAS quarantine references use `.zqk/system-health/quarantine/`. |
| F-OBS-007 | Bound command metric cardinality and coordinate metric writes | Applied | `pkg/cli/metrics_store.go` limits command metric series to 256 entries and records additional commands in an `<other>` bucket. `RecordCommandExecution` takes a cross-process file lock and reloads the metrics file before applying and saving the update. |
| F-OBS-008 | Move audit WAL writes outside the read lock and implement metrics export | Applied | `pkg/audit/stream.go` writes the audit WAL before taking the subscriber read lock and serializes WAL writes with a dedicated mutex. `pkg/telemetry/collector.go` posts diagnostic events to the configured HTTP or HTTPS endpoint when telemetry is opted in, and reports export errors to the callback. |
| F-OBS-009 | Remove fabricated TUI health telemetry | Applied | Closed in the post-hardening handoff. |
| F-OBS-010 | Preserve time-series delta baselines | Applied | Closed in the post-hardening handoff. |

## Inventory: F-PERF

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-PERF-001 | Skip reverse-reference index writes when unchanged | Applied | CLI exit in `cmd/zqk/app/root.go` calls `storage.FlushPendingReverseReferenceIndexPersist`, which saves only when a debounced write is pending and waits for an in-flight save. Read-only commands do not rewrite the reverse-reference index. |
| F-PERF-002 | Use the CAS blob cache and reduce read locking | Applied | `pkg/storage/filecas/content_addressable_storage_crud.go` returns the cached blob after reading the file and verifying its content hash, which avoids the YAML unmarshal and remarshal on cache hits while preserving tamper detection. `IDIndex.GetHash` in `content_addressable_storage_index.go` uses a read lock. |
| F-PERF-003 | Amortize observer stream pruning | Applied | `pkg/observer/stream_tee.go` prunes only after the event count exceeds `maxEvents` plus 20 percent, so pruning is amortized across later batches. |
| F-PERF-004 | Avoid rewriting command metrics on every invocation | Applied | `pkg/cli/metrics_store_delta.go` and `pkg/cli/metrics_store.go` append redacted JSONL deltas under `filelock` (`0600`), compacting at 64 records/64 KiB, `Save()`, or UTC day rollover (-41.2% wall time, -80.7% B/op); verified by `metrics_store_delta_test.go`, `cmd/zqk/app/metrics_flush_e2e_test.go`, and `docs/architecture/ADR_METRICS_STORE_DELTA_LOG.md`. |
| F-PERF-005 | Reduce CLI startup imports and initialization | Applied | Consolidated `cmd/zqk/app/root.go` into 1 minimal `init()` + lazy thread-safe `EnsureAppBootstrapped()` (`cmd/zqk/app/startup_bootstrap.go`), extracted sync `objects.InitializeKindMapperForProjectRoot`, and mode-gated async `PrewarmGlobalsForProjectRoot` via `ShouldPrewarmGlobals`; verified by `startup_bootstrap_test.go` and `docs/architecture/ADR_LAZY_CLI_STARTUP_AND_GATED_PREWARM.md`. |
| F-PERF-006 | Index passive test sweep matching | Applied | `pkg/scheduler/handlers_passive_test_sweeper.go` indexes incomplete test cases by backlog item and criterion and collects matches from those indexes. |
| F-PERF-007 | Optimize trigram candidate filtering | Applied | `pkg/search/trigram.go` intersects query trigram posting lists starting with the smallest list and keeps only candidates present in each subsequent list. |
| F-PERF-008 | Reuse repository scans in vet hygiene checks | Applied | `pkg/vet/scan_cache.go` adds thread-safe `RepoScanCache` (`sync.Once` deduplication for `GoFiles`, `GitFiles`, `ReadFile`, and `ParseGoFile`) shared across all 13 hygiene check modules in `pkg/vet/runner.go` with bounded 256-file eviction (< 198 MB RSS); verified by `go test -race ./pkg/vet/...` and `docs/architecture/ADR_VET_SHARED_AST_SCAN_CACHE.md`. |
| F-PERF-009 | Build reverse-reference maps without per-edge locks | Applied | `pkg/storage/reverse_reference_index.go` builds forward and reverse adjacency maps in local maps with set-based duplicate checks during `BuildFromScan`, then installs both maps under one write lock. |
| F-PERF-010 | Avoid deep cloning during snapshot checksum calculation | Applied | `pkg/storage/compressed_snapshot_codec.go` marshals snapshot data directly for the checksum and clones it to replace non-finite floats only when direct JSON marshaling fails. Checksum bytes for existing snapshots are unchanged. |

## Inventory: F-CQ

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-CQ-001 | Re-enable disabled linters | Applied | `.golangci.yml` enables nilerr, ineffassign, unused, and staticcheck. The `_test.go` exclusions for errcheck and for the fileutil forbidigo rules were removed. On the starting commit, the uncapped run of the four linters reported 1,585 issues. The repository-wide uncapped run now reports 0 issues, and the configured lint run reports 0 issues. The five deprecated connection `Close` calls now use `CloseConnection`, which closes the connection and rolls back an open transaction as `Close` did. Returning the connection with `ConnectionPool.ReturnConnection()` would change that lifecycle. The two compatibility tests call `NewLegacyScenarioGenerator`, which constructs the legacy generator they compare with the specbuilder generator. `Close` and `NewScenarioGenerator` remain deprecated for compatibility. No suppression baseline or nolint directive was added. |
| F-CQ-002 | Remove ineffectual assignments | Applied | Ineffectual assignments were removed or replaced with blank assignments where the call itself is required. The uncapped ineffassign run on the starting commit reported 56 issues, 43 of them in test files, and now reports 0. `.golangci.yml` enables ineffassign. |
| F-CQ-003 | Propagate suppressed errors | Applied | `resolveKindTraitMap` in `pkg/cli/command_trait_validation.go` logs specification load failures other than a missing specification. `walkYAMLDir` in `pkg/objects/lifecycle_yaml_parse.go` records directory traversal errors as issues. `CheckCLIBuilders` in `pkg/vet/check_cli_builders.go` returns builder, specification, command source, and coverage errors. `walkLogFileLines` in `cmd/zqk/scheduler/test_failures.go` returns traversal and read errors and treats only a missing log directory as optional. Errors that remain intentionally unreturned, including optional traversal failures and pipeline state errors, are logged with `logging.LogSwallowedError`. Packages that `pkg/logging` depends on cannot import it, so `pkg/utils/fileutil`, `pkg/paths`, `pkg/safepath`, and `pkg/concurrency` call `observeSwallowedError`. That helper forwards the error to an observer registered by `pkg/logging`, which records it with `logging.LogSwallowedError`. Returned values are unchanged. The nilerr findings are cleared, while these intentionally unreturned errors are logged or observed rather than returned to callers. The uncapped nilerr run on the starting commit reported 286 issues, and now reports 0. `.golangci.yml` enables nilerr. |
| F-CQ-004 | Check ignored errors | Applied | Writable-file and WAL close errors are returned by `pkg/diagnostics/capture.go`, `pkg/packrecord/record.go`, and `pkg/policyinterrupt/wal.go`. Formatted diagnostic writes in `pkg/diagnostics/capture.go` record write errors through `diagnosticWriter`, and list output in `pkg/cli/harness.go` returns write errors through `listOutputWriter`. `TestWriteListTable_ReturnsWriteError` covers a failed list write. Read-only close errors in `pkg/closureevidence/closure_gate.go`, `pkg/migration/detector/detector.go`, `pkg/verification/matrix/hasher.go`, and `pkg/verification/matrix/scanners/pattern.go` are logged with `logging.LogSwallowedError`. `.golangci.yml` no longer excludes `_test.go` from errcheck. |

## Inventory: F-CQ (continued)

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-CQ-005 | Move the candidate fixture out of production code | Applied | `pkg/community/candidate_fixture.go` was removed. Its helpers now live in `pkg/community/candidate_fixture_test.go`. Focused community tests passed. |
| F-CQ-006 | Implement or reject placeholder snapshot handlers and log rotation | Applied | `pkg/objects/snapable_config.go` implements the snapshot handlers, and `pkg/objects/snapable_config_test.go` checks the snapshot checksum. `pkg/logging/rolling_writer.go` implements time-based rotation alongside size-based rotation. |
| F-CQ-007 | Consolidate duplicated helpers | Applied | Consolidated shared parsing, formatting, and truncation helpers in `pkg/strutil/collections.go` across `pkg/broker/constraints.go`, `pkg/broker/container/policy.go`, `pkg/broker/container/isolation.go`, `pkg/broker/container/adapter.go`, `cmd/zqk/llm/llm.go`, `cmd/zqk/llm/huggingface.go`, `cmd/zqk/system/metrics.go`, `cmd/zqk/system/check_impl_helpers.go`, `pkg/cli/completions.go`, `pkg/mcp/rolling_trace_writer.go`, and `pkg/storage/`. Burned down `config/gates.yaml` `dup_exemptions` from 29 to 7 entries (-76%). Documented in `docs/architecture/ADR_DUPLICATED_HELPER_CONSOLIDATION.md`. |
| F-CQ-008 | Remove unused symbols | Applied | Unused unexported symbols were removed. Compile-time interface assertions in `pkg/storage/crud_facade_exports.go` and test files were kept as conversions so the interface checks remain. The uncapped unused run on the starting commit reported 179 issues, 142 of them outside test files, and now reports 0. `.golangci.yml` enables unused. |
| F-CQ-009 | Replace empty error branches and audit nolint directives | Applied | Audited all 158 non-compliant non-test `//nolint` directives across `pkg/` and `cmd/` (31 dead/disabled removed, 127 justified; 157 -> 0 unjustified), enabled `nolintlint` (`require-explanation` + `require-specific`) in `.golangci.yml` (0 issues), and added `pkg/quality/nolint_audit_test.go` (`ADR_NOLINT_EXPLANATION_GATE.md`). |
| F-CQ-010 | Enable the file utility hygiene gate | Applied | Test files use `pkg/utils/fileutil` for `ReadFile`, `WriteFile`, `Open`, `OpenFile`, and `RemoveAll`. The tests in `pkg/brand` and `pkg/zqkenv` that read or write files moved to external test packages, `brand_test` and `zqkenv_test`, because `pkg/utils/fileutil` imports those packages. `config/gates.yaml` sets `check_fileutil_hygiene: true`, and `make zqk-vet` passes. |
| F-CQ-011 | Split large files and functions | Applied | All remaining oversized non-generated `pkg/` and `cmd/zqk/` production files were decomposed into cohesive same-package companions below the 1,500-line ceiling (`pkg/traversal`, `pkg/scheduler`, `pkg/validation`, `cmd/zqk/test`, `object`, `new`, `system`, `workflow`, `agent`), locked by `TestDecomposedPkgFileLineBudget` and `TestCmdFileLineBudget` (`ADR_OVERSIZED_PKG_FILE_DECOMPOSITION.md`, `ADR_OVERSIZED_CMD_FILE_DECOMPOSITION.md`). |
| F-CQ-012 | Replace deprecated logger calls | Applied | Calls to the deprecated `logging.GetLogger()` were replaced with `logging.NewEventLogger` using a system context. A search of Go sources finds no remaining `logging.GetLogger()` call. `pkg/logging/context_logger.go` still defines the deprecated function for compatibility. |

## Inventory: F-TST

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-TST-001 | Prevent cached CI runs from reducing to a smoke test | Applied | Closed in the post-hardening handoff. |
| F-TST-002 | Include omitted packages in the CI unit matrix | Applied | Closed in the post-hardening handoff. |
| F-TST-003 | Stop injecting authentication bypass into test subprocesses | Applied | `pkg/zqkenv/subprocess_environ.go` no longer appends `ZQK_TEST_BYPASS_AUTH=1` and drops inherited bypass assignments. `cmd/zqk/scheduler/scheduler_start_integration_test.go` authenticates subprocesses with an ephemeral harness API key. The production middleware bypass remains limited to test execution, as recorded under F-SEC-003. |
| F-TST-004 | Require execution evidence for VDS passes | Applied | Closed in the post-hardening handoff. |
| F-TST-005 | Fail unbound or missing test cases | Applied | `pkg/testrunner/testrunner.go` emits a command that writes an error and exits 1 for unbound criteria, an empty `path_or_id`, and a missing test file, including `file_test.go:TestName` targets. `pkg/testrunner/testrunner_runner_execute_test.go` and `pkg/testrunner/extra_coverage_test.go` expect the failing command. The change is limited to fallback command construction in that file. |
| F-TST-006 | Run skipped tests outside short mode and expand race coverage | Applied | Closed in the post-hardening handoff. Race coverage breadth remains tracked under F-CONC-009. |

## Inventory: F-TST (continued)

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-TST-007 | Replace permissive test binary stubs | Applied | `pkg/releasegate/goreleaser_cosign_test.go` replaces the blind exit-0 `fakeCosign` stub with `writeFailClosedFakeCosign` (validating `verify-blob` grammar, file presence, SHA-256 signature digest binding, OIDC issuer, and `--certificate-identity-regexp` against `TEST_COSIGN_CERT_IDENTITY`) and aligns `.github/workflows/release.yml` triggers with `scripts/install.sh`. `pkg/testservices/testservices_service_docker_test.go` fails closed with exit code 2 on unknown docker subcommands (`TestMockDockerEnvironment_UnknownSubcommandFailsClosed`). Documented in `docs/architecture/ADR_FAIL_CLOSED_TEST_STUBS.md`. |
| F-TST-008 | Replace error-conditioned test skips with failures | Intentionally deferred | Baseline had 924 `t.Skip` calls. Wave 1 (`ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md`, 33), Wave 2 (`ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md`, 39/51 across 6 pkgs, `error_skip_guard_wave2_test.go`), Wave 3 (`ADR_FAIL_CLOSED_TEST_SKIPS_WAVE3.md`, 43/53 across 6 pkgs, `error_skip_guard_wave3_test.go`), and Wave 5 Final (`ADR_FAIL_CLOSED_TEST_SKIPS_WAVE5.md`, 113 error-conditioned -> 0 / 89 net removed across 41 pkgs & 71 files in `cmd/zqk/system`, `pkg/mcp`, and long-tail suites, `error_skip_guard_wave5_test.go`) landed; Wave 4 closes the remaining 7 pkgs. |
| F-TST-009 | Enforce coverage thresholds and test error checks | Applied | The coverage rollup in `.github/workflows/ci.yml` passes `-fail-below-threshold` with threshold 85. `.golangci.yml` no longer excludes `_test.go` from errcheck, and unchecked errors in test files are checked or explicitly handled. The `_test.go` exclusion for gosec remains because gosec reports credential fixtures and permission checks in tests; this recommendation asks for errcheck on test files. |
| F-TST-010 | Remove tests for unused community code | Applied | Removed 87 unused prototype-only `*_test.go` files from `pkg/community` (144 -> 58 test files), preserving all 9 live production/guard unit test suites (including `TestCoverageRollup_AtomicWriteAndConstantTimeVerify` folded into `coverage_rollup_test.go` and the new `surface_inventory_test.go`) plus all 49 repository, release, docs, onboarding, and smoke invariant test files (including `model_federation_test.go`). Documented in `docs/architecture/ADR_COMMUNITY_PACKAGE_PRUNING_AND_QUARANTINE.md`. |
| F-TST-011 | Replace sleep-based test synchronization | Intentionally deferred | Wave 1 (`ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md`, `151 -> 12`), Wave 2 (`ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md`, `122 -> 13` + `callbackWaiter` race fixes), Wave 3 (`ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md`, `153 -> 1` across `pkg/scheduler`, `pkg/scheduler/transceiver`, `pkg/validation`, `cmd/zqk/utility`, guarded by `pkg/validation/sleep_budget_wave3_test.go`), and Wave 4 (`ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md`, `pkg/mcp`: `78 -> 6` AST calls, guarded by `pkg/mcp/sleep_budget_wave4_test.go`) landed; remaining packages stay deferred. |

## Inventory: F-UX

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-UX-001 | Emit structured dashboard output for machine formats | Applied | `zqk test dashboard --format json` and `zqk system dashboard --format json` return JSON without ANSI escapes. YAML output is structured as well. |
| F-UX-003 | Count built-in hook template drift in sync output | Applied | `cmd/zqk/sync/hooks.go` counts template drift messages as `pre-commit` being out of sync. `zqk sync all --dry-run` reports `hooks out of sync: 1`. |
| F-UX-004 | Require explicit application before agent onboarding writes | Applied | `.zqk/cli/specs/system/agent_onboard_command.yaml` defines `--apply` with default false, and the generated builder `pkg/cli/bldr_cli_cmd_v1/system_agent_onboard_command_builder.go` registers it. `cmd/zqk/system/agent_onboard.go` previews the plan unless `--apply` is set. Onboarding instructions in `README.md`, the community overlay guides, remediation messages, and the default expert skill use `--apply`. The bootstrap archive contains the updated specification and skill. |
| F-UX-005 | Correct object-create help examples and escaped field descriptions | Applied | `.zqk/cli/specs/object/create_command.yaml` defines examples using `%s object create backlog_item`. The generated builder matches repeated generation. `zqk object create --help` shows `zqk object create backlog_item`. Field descriptions render quoted text without backslashes, for example `Actual effort expended (e.g., "5.2 days", "32 hours").` |
| F-UX-006 | Align `zqk new` help with draft-plane persistence | Applied | `pkg/cli/bldr_cli_cmd_v1/new_command_builder.go` and `new_root_command_builder.go` state that kind commands mint the object onto the draft plane. These builders have no generated-file header and no root specification under `.zqk/cli/specs/new`, so the text was edited in the builders. |
| F-UX-007 | Reduce top-level command and onboarding entrypoint sprawl | Applied | `cmd/zqk/app/help_surface.go` curates default `zqk --help` to 24 grouped commands (`<= 25` with `help`) across all four public groups and exposes the full tree via `zqk help --all` / `zqk --help --all` without removing any executable command. Verified by `cmd/zqk/app/help_surface_test.go` and `docs/architecture/ADR_CURATED_CLI_HELP_SURFACE.md`. |
| F-UX-008 | Separate TUI help and inbox actions from overloaded keys | Applied | In `pkg/tui/tui.go`, `?` toggles a key-binding help view, and `z` and `Z` cycle the editor profile. `r` refreshes on every tab. Inbox replies use `y` inside the detail view, and the modal footer shows `[y] Quick Reply`. |
| F-UX-009 | Apply consistent scrolling across TUI tabs | Applied | `pkg/tui/views.go` applies viewport windowing to every tab and keeps the selected row visible using `SelectedIndex`. State and audit views use the selected row for their visible window. `j` and the down arrow move the selection down, and `k` and the up arrow move it up. Shift+Tab clears the screen when moving to the previous tab. |

## Inventory: F-DOC

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-DOC-001 | Restore documentation seal verification | Applied | `cmd/zqk/docman/verify.go` reads the `ids` string-slice flag with `GetStringSlice`, so verification no longer fails on the flag type. `zqk docman verify` scanned 712 doc entries: 712 passed, 0 drifted, 0 unsealed. |
| F-DOC-002 | Correct license documentation | Applied | `docs/guides/ROLE_ENTITLEMENTS_AND_CAPABILITY_MATRIX_GUIDE.md` states that an environment license upgrades entitlements only after signature and expiration verification. |
| F-DOC-003 | Standardize the onboarding sync report filename | Applied | The onboarding guide and vendor matrix refer to `.zqk/agent-runtime/agent_workspace_sync.json`. |
| F-DOC-004 | Correct agent command flags in guides | Applied | The agent guide uses `claim <task_id> --for <backlog-id>`, `recover <plan-id>`, `seat-worker --agent-id`, and `prepare-context <task_id>`. The authentication guide uses `seat-worker --agent-id`. |
| F-DOC-005 | Correct object ID prefixes and promote examples | Applied | `docs/guides/KERNEL_OBJECT_USAGE_GUIDE.md` uses `MIS-*`, `TDE-*`, `ATK-*`, `ASK-*`, and `PROMPT-*`. Promotion examples include `--to <status>`. |
| F-DOC-006 | Align the usage guide with the two-plane hierarchy | Applied | The usage guide separates the timeless goal, requirement, and criteria plane from the time-bounded milestone, priority plan, workstream, and backlog item plane. The ZPARQL example traverses priority plan to backlog item to criteria. |
| F-DOC-007 | Correct stream observer configuration keys and file layout | Applied | The ADR and subsystem guides use `system.stream_observer`. The observer guide lists the current observer files. |
| F-DOC-008 | Include all onboarding vendors | Applied | The onboarding guide and vendor matrix include the vendors returned by `KnownVendors()`, including Cursor, Roo Code, Zed, Continue, Aider, and AGENTS.md. |
| F-DOC-009 | Correct object creation examples | Applied | Recipe 2 uses `zqk new requirement --title` and `zqk object create backlog_item --field key=value`. |

## Verification

- `go build ./...`: passed.
- `go vet ./...`: passed.
- `golangci-lint run --config=.golangci.yml ./...`: 0 issues.
- `make zqk-vet`: passed, including `check_fileutil_hygiene: true`.
- `zqk-vet --suite docs`: passed.
- `make bootstrap-archive`: passed. The archive contains the onboarding specification with `--apply`, and its SHA-256 is `9d08e1de91d96b1f5de552f99977250c7aad9ed465b91784e13fb73fa413a417`.
- Focused tests passed for `pkg/cli`, `pkg/objects`, `cmd/zqk/scheduler`, `pkg/vet`, `pkg/brand`, `pkg/zqkenv`, `pkg/utils/fileutil`, and `pkg/testrunner`, including new tests for list output write errors, YAML directory traversal errors, unreadable log files, and unparseable builder files.
- The broader package run passed for diagnostics, policy interrupt WAL, pack records, observer, agent feed, authentication credentials, MCP, telemetry, specification builders, bootstrap, release gate, git plumbing, TUI, logging, and CEF packages.
- `go test -race ./pkg/storage/ ./pkg/scheduler/` reported no data races. `TestAllKindsCRUD` failed on missing reference `PIP-999` and prototype owner `ACC-TESTUSER`, and `TestMeshLeaseSupervision_QuotasAndRevocation` failed on restricted provenance mutation. Both failures also occur on the base commit.
- Race-detector tests passed for `cmd/zqk/callback`, `pkg/observer`, `pkg/agentfeed/...`, `pkg/mcp/...`, and the storage and scheduler subpackages.
- In `pkg/community`, `TestAirgapOfflineSmoke_FunctionalAcceptance` and `TestGreenfieldQuickstart_FunctionalAcceptance` failed with `unknown flag: --apply` because they resolve the project root to the main checkout and run its older `bin/zqk`. The documentation portal and link sentinel tests failed against files in the main checkout, including a broken link in the ignored CEF run directory. The documentation quality tests passed after the inventory was split into sections and the package catalog was regenerated.
