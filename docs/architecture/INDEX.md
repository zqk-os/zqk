# ZQK Knowledge Kernel Architecture Index

<!-- tags: architecture, index, storage, membrane, governance, cli, daemons, orchestration, security -->

Welcome to the architectural specifications and design documents for the **ZQK Knowledge Operating System (KOS)**. This index categorizes all core design documents, invariants, threat models, and subsystem specifications.

---

## 1. Storage & Membrane Architecture
Documents governing Content-Addressable Storage (CAS), append-only WAL streams, memory isolation, and privileged filesystem access.

- **[Cellular Membrane Mode B Configuration](./CELLULAR_MEMBRANE_MODE_B_CONFIGURATION.md)**: Mode A (developer standalone) vs Mode B (cellular membrane lockdown with isolated `PrivilegedWriterDaemon` and UNIX domain socket IPC).
- **[Cellular Specialization Tiers & Rubber Room](./CELLULAR_SPECIALIZATION_TIERS.md)**: Biological organ specialization tiers (`Neuron`, `Muscle`, `Heart`, `Lung`) and sandboxed side-effect execution in the Rubber Room (`ModeShielded` / `ShadowSpine`).
- **[Tiered Storage and Archival Lifecycle](./TIERED_STORAGE_AND_ARCHIVAL_LIFECYCLE.md)**: Three-tier storage hierarchy: hot active CAS, warm index layers, and cold compressed stream archives.
- **[Storage Write Queue & Observer Governance](./STORAGE_WRITE_QUEUE_OBSERVER_GOVERNANCE.md)**: Non-blocking asynchronous event queues, observer fan-out, and memory hygiene.
- **[Observer Stream Schema Consolidation & Path Helper Delegation ADR](./ADR_OBSERVER_STREAM_SCHEMA_CONSOLIDATION.md)**: Shared `StreamEventCommon` wire schema, overflow-safe `ToRecord()` conversion, and single-source `paths.ObserverStreamEventsPath` delegation (`F-ARCH-009`).
- **[Stream Chain Tip Orphan GC & Eviction Sidecar Unlinking ADR](./ADR_STREAM_CHAIN_TIP_ORPHAN_GC.md)**: Single-source `paths.StreamChainTipPathForSegment` mapping, proactive `.tip` unlinking on stream segment eviction/compaction/GC, and fail-closed orphan `.tip` reclamation under `.zqk/state` file budgets.
- **[Logs Total-Budget Tail-Truncation Fallback ADR](./ADR_LOGS_TOTAL_BUDGET_TAIL_TRUNCATION.md)**: Deterministic largest-first newline-aligned tail-truncation fallback for `.zqk/logs` under the 16 MiB Layer 0 budget, protecting `agent_chat_channel.jsonl`, `issues.json`, `*-summary.json`, locks/PIDs, non-log files, and symlinks via `safepath` + `Lstat`.
- **[Project-Scoped Reverse Reference Index](./PROJECT_SCOPED_REVERSE_REFERENCE_INDEX_AND_THREAD_SAFE_CACHES.md)**: Caching and reverse referencing mechanisms.
- **[Strict RWMutex Synchronization Discipline for `pkg/objectidcache.ObjectIDCache` ADR](./ADR_OBJECTIDCACHE_THREAD_SAFETY.md)**: Eliminates concurrent `getProcessDir`, `byKind`, `AddEntriesFromBuild`, `readCacheFilePath`, `getEnsureRunner`, and hook races with fail-closed lock propagation and Three-Fold Proof `-race` regression guards.

---

## 2. Mutation & Data Integrity Governance
Documents governing state transitions, provenance enforcement, and fail-closed validation.

- **[Membrane Mutation Governance & Integrity Specification](./MUTATION_GOVERNANCE.md)**: System provenance fields (`created_at`, `cas_address`, `hash`), directed state graph transitions, audited `--override` elevation, and interactive TTY friction controls.
- **[Lifecycle State Machine Architecture](./LIFECYCLE_STATE_MACHINE.md)**: Formal lifecycle definitions, state transitions, and precondition verification engines.
- **[Verifiable Decomposition Spine (VDS)](./VERIFIABLE_DECOMPOSITION_SPINE.md)**: Done-gates, requirement-to-criteria traceability cascades, Definition of Done enforcement, and three-fold proof invariants.
- **[CEF Hardening Program ADR](./ADR_CEF_HARDENING_PROGRAM.md)**: Post-truth-map hardening runway and Diamond Scale baseline intake for CEF v0.1.0.
- **[CEF v0.2.0 Diamond Scale Scorecard ADR](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)**: Publication contract for the post-hardening CEF v0.2.0 scorecard and baseline delta (see [quality report](../quality/CEF_V020_DIAMOND_SCALE_SCORECARD.md)).
- **[Shared Repository & Go AST Scan Cache for `zqk-vet` (`F-PERF-008`)](./ADR_VET_SHARED_AST_SCAN_CACHE.md)**: Thread-safe `RepoScanCache` singleflight deduplication, 256-file bounded-memory chunk eviction under the 300 MiB soft limit, and backward-compatible `pkg/vet` hygiene checks.
- **[Merge-Aware Gate 0b (`POL-WORKFLOW-003`) & Signature-Aware QA AST Auditor](./ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md)**: Worktree-safe `MERGE_HEAD` ancestry exemption for trunk-sync merges, signature-aware fail-closed `ASTAuditor.auditSwallowedErrors`, and typed `resolvedScanPath` return values in `pkg/vet`.
- **[Duplicated Helper Consolidation & `dup_exemptions` Burn-Down ADR](./ADR_DUPLICATED_HELPER_CONSOLIDATION.md)**: Canonical consolidation of broker, LLM CLI, rune-truncation, completion, rolling-writer, and storage helpers (`F-CQ-007`) and `config/gates.yaml` `dup_exemptions` reduction from 29 to 7 entries.
- **[Oversized `pkg/` File Decomposition & 1,500-Line Ceiling (`F-CQ-011`)](./ADR_OVERSIZED_PKG_FILE_DECOMPOSITION.md)**: Behavior-preserving decomposition of `pkg/traversal/parser.go`, `pkg/scheduler/lifecycle_coordination.go`, and `pkg/validation/go_validator.go` under 1,500 lines with a regression guard test.
- **[Fail-Closed Error Propagation](./FAIL_CLOSED_ERROR_PROPAGATION.md)**: Core error handling and propagation strategy.
- **[Fail-Closed Error Propagation & Transaction Resilience](./FAIL_CLOSED_ERROR_PROPAGATION_AND_TRANSACTION_RESILIENCE.md)**: Fail-closed boundary guarantees across storage, networking, and validation boundaries.
- **[Fail-Closed Panic Resilience](./FAIL_CLOSED_PANIC_RESILIENCE.md)**: Subprocess and thread isolation preventing daemon crashes and unhandled panic propagation.
- **[Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening ADR](./ADR_FAIL_CLOSED_TEST_STUBS.md)**: Fail-closed `cosign` and `docker` test stub contracts (CEF `F-TST-007`), release workflow OIDC identity alignment, and explicit nil `specLoader` guards in `PermissionCache`.
- **[Fail-Closed Test Skips Wave 1 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md)**: Eliminates 33 error-conditioned `t.Skip`/`t.Skipf` calls across Wave 1 core kernel, operational, CLI, and skill-mutation tests, repairs masked `object create` lifecycle-origin fixtures, and enforces zero regressions via `pkg/testkit/error_skip_guard_wave1_test.go`.
- **[Fail-Closed Test Skips Wave 2 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md)**: Converts 39 error-conditioned skips (51 total assertion-masking skips across 21 test files) to fail-closed assertions across `pkg/agentrules`, `pkg/quality`, `cmd/zqk/scheduler`, `pkg/git`, `pkg/bootstrap`, and `pkg/zqkdev` with AST guard `pkg/quality/error_skip_guard_wave2_test.go`.
- **[Fail-Closed Test Skips Wave 3 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE3.md)**: Eliminates 43 error-conditioned skips (53 net skips removed across 34 test files) across `pkg/storage`, `pkg/storage/cas`, `cmd/zqk/object`, `cmd/zqk/automation`, `pkg/zqkcli`, and `pkg/zqktime` with AST guard `pkg/quality/error_skip_guard_wave3_test.go`.
- **[Deterministic Test Synchronization Wave 2 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)**: Replaces 109 sleep-based synchronization calls (`122 -> 13`) across `pkg/storage`, `pkg/graph`, `pkg/runtime`, `pkg/orchestration`, and `pkg/liveness` with deterministic channels/tickers/barriers and enforces a fail-closed AST sleep budget guard (CEF `F-TST-011` Wave 2).
- **[Deterministic Test Synchronization Wave 3 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)**: Replaces 152 sleep-based synchronization calls (`153 -> 1`) across `pkg/scheduler`, `pkg/scheduler/transceiver`, `pkg/validation`, and `cmd/zqk/utility` with deterministic channels/clocks/polling and enforces a fail-closed AST sleep budget guard (CEF `F-TST-011` Wave 3).
- **[Deterministic Test Synchronization Wave 4 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md)**: Replaces sleep-based synchronization across `pkg/mcp` (`78` grep / `74` AST -> `6` AST calls, `-34%` `-race` runtime) with channels, `testkit.Eventually`, and timestamp backdating, enforced fail-closed by `pkg/mcp/sleep_budget_wave4_test.go` (CEF `F-TST-011` Wave 4).

---

## 3. CLI Command Taxonomy & Ergonomics
Documents governing the Cobra CLI command surface, taxonomy standards, builders, and verb mappings.

- **[CLI Command Taxonomy Standards](./CLI_COMMAND_TAXONOMY_STANDARDS.md)**: Canonical noun-verb command standards, grammar rules, YAML specification inventory, and regression guardrails.
- **[Modular Decomposition of Oversized `cmd/zqk/` Source Files (`F-CQ-011`)](./ADR_OVERSIZED_CMD_FILE_DECOMPOSITION.md)**: Package-local decomposition of the six oversized `cmd/zqk/` source files under the 1,500-line budget and the `TestCmdFileLineBudget` regression guard.
- **[Lazy CLI Startup Bootstrap & Mode-Gated Prewarm (`F-PERF-005`)](./ADR_LAZY_CLI_STARTUP_AND_GATED_PREWARM.md)**: Single minimal `init()`, explicit `sync.Once` `EnsureAppBootstrapped()` composition root, canonical 300 MiB memory limit, and mode-gated background prewarm.
- **[Auth-Gated `rootPersistentPreRunE` Storage Warmup & Deterministic Drain ADR](./ADR_ROOT_PRERUN_WARMUP_DRAIN.md)**: Gates CLI background storage warmup and file logging behind `AuthMiddleware`, drains `objectStorageReady` via `defer` on early exits, and adds project-scoped `CloseGlobalRouterForProjectRoot` teardown.
- **[Root Runtime & System Service Decomposition (`F-ARCH-003`)](./ADR_SYSTEM_AND_ROOT_SERVICE_DECOMPOSITION.md)**: Extracts `pkg/cli/rootruntime` (`cmd/zqk/app/root.go` 872 -> 321 lines) and `pkg/systemservice/{doctor,cleanup,snapshot}` with inverted `BrokerProbeFunc`, thin Cobra adapters, and AST layering guards.
- **[Polyglot AST Code Search Architecture & Roadmap (`zqk grep`)](./POLYGLOT_AST_SEARCH_ROADMAP.md)**: In-process trigram and polyglot AST code search engine with strict token budgeting.
- **[Orphan Verbs Retirement & Canonical Domain Mapping](./ORPHAN_VERBS_RETIREMENT_AND_CANONICAL_DOMAIN_MAPPING.md)**: Ergonomic root shortcuts (`zqk do`, `zqk inspect`, `zqk mutate`) mapped to canonical domain commands (`zqk workflow do`, `zqk object inspect`, etc.).
- **[Acronym Vocabulary Scheme & Progressive Disclosure](./ACRONYM_VOCABULARY_SCHEME_AND_PROGRESSIVE_DISCLOSURE.md)**: Glossary scheme for technical acronyms (CAS, VDS, DoD, BLI, REQ, CRIT) and cognitive load management.
- **[Diagnostics Auto Remedy](./ergonomics/DIAGNOSTICS_AUTO_REMEDY.md)**: Ergonomic flows for diagnosing and fixing issues.
- **[Worktree Kernel Resolution](./ergonomics/WORKTREE_KERNEL_RESOLUTION.md)**: Resolving kernel locations within git worktrees.
- **[ZQK Do Autonomous Execution](./ergonomics/ZQK_DO_AUTONOMOUS_EXECUTION.md)**: Guidelines for the `zqk do` capability.
- **[Content-Addressed Diff-Only Test Verification](./ADR_CONTENT_ADDRESSED_DIFF_ONLY_TEST_VERIFICATION.md)**: `zqk test impacted --diff` selection, receipt cache, and fail-open boundaries (see [CLI Test Subsystem Guide](../guides/CLI_TEST_SUBSYSTEM_GUIDE.md)).
- **[ZPARQL Portable Result Envelopes & EOS Integrity](./ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md)**: Header/chunk/trailer streaming, bounded-buffer backpressure, and fail-closed `EOS_FINALIZED` verification (see [SPEC](../specs/SPEC-ZPARQL-RESULT-STREAMING.md) and [operator guide](../guides/ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md)).
- **[ZPARQL Literal Projections](./ZPARQL_LITERAL_PROJECTIONS.md)**: `RETURN` projects string, number, boolean, and null literals, and malformed literal projections fail closed (see [SPEC](../specs/SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md)).
- **[Indexed QueryPlanner Physical Plans for `zqk query`](./ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md)**: CLI MUST compile ZPARQL through IndexSeek/KindScan/pushdown plans with $O(K)$ and cycle/depth guards (see [SPEC-ZPARQL-QUERY-PLANNER](../specs/SPEC-ZPARQL-QUERY-PLANNER.md), [SPEC-ZPARQL-INDEXED-QUERY-PLANNER](../specs/SPEC-ZPARQL-INDEXED-QUERY-PLANNER.md), [CLI Query Guide](../guides/CLI_QUERY_SUBSYSTEM_GUIDE.md)).
- **[ZPARQL WHERE Comparisons with Bound Variables and Properties](./ZPARQL_WHERE_VARIABLE_COMPARISON.md)**: `WHERE` comparisons accept a bound variable or property on the right-hand side, and unbound right-hand variables fail closed (see [grammar specification](../specs/SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md)).
- **[Append-Only Delta Log for CLI Command Metrics Store ADR](./ADR_METRICS_STORE_DELTA_LOG.md)**: Sibling JSONL delta log (`.deltas.jsonl`), bounded automatic compaction (64 records / 64 KiB), cross-process locking, copy-on-write reads, and crash-resilient replay for `pkg/cli.FileMetricsStore` (`F-PERF-004`).
- **[Curated Top-Level CLI Help Surface & Progressive Discovery (`F-UX-007`)](./ADR_CURATED_CLI_HELP_SURFACE.md)**: Curates default `zqk --help` to 24 grouped commands (`<= 25` with `help`) with `zqk help --all` full-tree disclosure and fail-closed `help_surface_test.go` verification.
- **[Non-Test `//nolint` Justification Audit & `nolintlint` Enforcement Gate (`F-CQ-009`)](./ADR_NOLINT_EXPLANATION_GATE.md)**: Audits all 158 non-compliant non-test `//nolint` directives (31 dead/disabled removed, 127 justified; 157 -> 0 unjustified), enables `nolintlint` in `.golangci.yml`, and adds the `pkg/quality/nolint_audit_test.go` AST floor guard.

---

## 4. Daemons, Schedulers & Concurrency
Documents governing persistent host processes, background watchers, and job concurrency.

- **[Daemon Singleton Mutual Exclusion](./DAEMON_SINGLETON_MUTUAL_EXCLUSION.md)**: Cross-platform PID lock acquisition, single-instance enforcement, and automatic recovery of dead daemon leases.
- **[Seat Worker Supervisor Architecture](./SEAT_WORKER_SUPERVISOR_ARCHITECTURE.md)**: OS-level supervisor daemons (`launchd` on macOS, `systemd` on Linux) managing persistent 24/7 background agent seats.
- **[Bounded Observability Recorders and Overseer Health Monitor Wiring (`F-OBS-003`)](./ADR_OBSERVABILITY_AND_OVERSEER_HEALTH_WIRING.md)**: Fixed-capacity ring-buffer `DefaultFactory`, dynamic `GetDefaultRecorder` wiring across core subsystems, and lock-free `Supervisor` + `HealthMonitor` probe evaluation.
- **[Ambient Signal Action Rubric](./AMBIENT_SIGNAL_ACTION_RUBRIC.md)**: Ambient filesystem watcher events, heuristics evaluation, and proactive maintenance signals.
- **[Async Check Discovery Decoupling](./ASYNC_CHECK_DISCOVERY_DECOUPLING.md)**: Decoupling disk discovery from validation pipelines to prevent CLI timeout stalls.
- **[Linear-Scaling System Check & Fail-Closed Context Cancellation ADR](./ADR_SYSTEM_CHECK_LINEAR_SCALING.md)**: Eliminates >5m CPU stalls in full-workspace `zqk system check` via shared spec/lifecycle memoization, O(1) ready reverse-reference lookup, single-pass `WalkDir` orphan scanning, and fail-closed `ctx.Err()` propagation.
- **[Service Adapter Specification](./SERVICE_ADAPTER_SPECIFICATION.md)**: Unified abstraction across macOS `launchd`, Linux `systemd`, and standalone foreground runners.
- **[Zero-Copy Shared-Memory IPC and Vectorized Batch Delivery](./ZERO_COPY_SHARED_MEMORY_IPC.md)**: Zero-copy memory-mapped ring buffers, lock-free MPMC queue sequencing, cache-line isolation, and vectorized callback delivery.
- **[Universal Model Gradient Router & Scheduler Write-Through Cache Architecture](./UNIVERSAL_GRADIENT_ROUTER_AND_SCHEDULER_CACHE.md)**: In-memory write-through cache with file mtime invalidation, known-idle job tracking, Win32 native mmap, and adaptive gradient tool routing.
- **[Dynamic Subscriber Topology Partitioning & Work-Stealing](./DYNAMIC_SUBSCRIBER_WORK_STEALING.md)**: Virtual-node consistent hash rings, Chase-Lev work-stealing deques, and lossless dynamic shard rebalancing across event mesh subscribers.
- **[Dynamic Subscriber Topology Work-Stealing Specification](./DYNAMIC_SUBSCRIBER_TOPOLOGY_WORK_STEALING.md)**: Complete topological specification for subscriber work stealing and partition mapping.
- **[Distributed Gossip Membership and Peer Failure Detector](./DISTRIBUTED_GOSSIP_FAILURE_DETECTOR.md)**: SWIM protocol implementation with indirect probing, suspicion timers, incarnation monotonicity, and self-healing cluster recovery.
- **[Distributed Dead-Letter Queue (DLQ), Poison Pill Quarantine, and Automated Event Redrive Engine](./DISTRIBUTED_DEAD_LETTER_QUARANTINE_REDRIVE.md)**: Tamper-evident QuarantineEnvelope cryptographic checksums, PoisonPillQuarantine isolation vaults, and automated redrive with exponential backoff and jitter.
- **[Adaptive Backoff Exponential Jitter and Quorum Damping](./ADAPTIVE_BACKOFF_QUORUM_DAMPING.md)**: Decorrelated exponential jitter backoff, sliding-window token bucket rate limiting, and storm quorum damping.
- **[Consistent Hashing Ring Topology & Virtual Node Distribution Fabric](./CONSISTENT_HASHING_RING_FABRIC.md)**: Virtual node topology, Murmur3/FNV-1a distribution, clockwise binary search routing, multi-replica fault tolerance, and dynamic partition rebalancing.
- **[Distributed Event Mesh Telemetry Aggregation & Adaptive Backpressure Throttling](./EVENT_MESH_TELEMETRY_BACKPRESSURE.md)**: Zero-allocation bounded sliding window telemetry aggregation, credit-based backpressure protocol, and AIMD congestion control across subscriber worker pools.
- **[Event Mesh Flow Control, Token Bucket Rate Limiting, and Starvation Prevention](./EVENT_MESH_FLOW_CONTROL_TOKEN_BUCKET.md)**: Thread-safe token bucket rate limiting with burst allowances, deficit round-robin multi-tenant fair queueing, and starvation prevention across event mesh subscribers.
- **[Operational Hygiene Rollup: Verification Budgets & Allowlisted Root Artifact Cleanup](./ADR_OPERATIONAL_HYGIENE_ROLLUP.md)**: Calibrated `plan prune` explicit timeout exemption, VDS chunk budget scoping, `-short` starter lifecycle fixtures, and fail-closed allowlisted root artifact hygiene cleanup in `pkg/resourcehygiene`.
- **[Deterministic Test Synchronization — Wave 1 (`F-TST-011`)](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)**: Replaces sleep-based test synchronization across 6 core concurrency and event packages (`151 -> 12` `time.Sleep` calls, 92.1% reduction) with channels, `sync.WaitGroup`, `testkit.Eventually`, and a fail-closed Go AST sleep-budget regression guard (`pkg/testkit/sleep_budget_wave1_test.go`).

---

## 5. Swarms, Orchestration & Extensibility
Documents governing multi-agent coordination, bounded domain packages, and extensible modules.

- **[Pack Composition & Extensibility Architecture](./PACK_COMPOSITION_AND_EXTENSIBILITY.md)**: Architectural distinction between Go Code Packs (`packs/<domain>`) and Runtime Swarm Orchestration Packs (`swarm.yaml`), and composition rules.
- **[Kernel-to-Vendor Instruction Projection](./KERNEL_VENDOR_INSTRUCTION_PROJECTION.md)**: Automated projection of kernel directives, behavioral policies, and context into vendor-specific agent instructions (`AGENTS.md`, `.cursorrules`, `.windsurfrules`).
- **[Unified Vendor-Capability Registry (`F-ARCH-007`)](./ADR_VENDOR_CAPABILITY_REGISTRY.md)**: Stdlib-only leaf package `pkg/vendorregistry` consolidating canonical vendor IDs, alias normalization, model-tier alias mappings, adapter vendor mappings, prompt/usage capability flags, and host detection markers.
- **[Composite Execution Organizer Verification](./COMPOSITE_EXECUTION_ORGANIZER_VERIFICATION.md)**: End-to-end trace pipelines, deterministic goal hierarchy composition, and verification gates.
- **[Adaptive Task Supervision Specification](./ADAPTIVE_TASK_SUPERVISION_SPECIFICATION.md)**: Multi-agent supervisor coordination, heartbeat monitoring, and automated unsticking protocols.
- **[Adaptive Agent Disambiguation](./ADAPTIVE_AGENT_DISAMBIGUATION.md)**: Persona resolution, skill linkage, and intent disambiguation for agent execution seats.
- **[Orchestration Runtime Taxonomy](./ORCHESTRATION_RUNTIME_TAXONOMY.md)**: Classification of swarm coordinators, seat workers, and task queues.
- **[Package Consolidation Governance](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)**: Package boundary hygiene, circular import prevention, and internal vs public API separation.
- **[ADR: `pkg/community` Production Surface Pruning & Inventory Guard](./ADR_COMMUNITY_PACKAGE_PRUNING_AND_QUARANTINE.md)**: Prunes 78 zero-caller prototypes and 87 dead prototype tests from `pkg/community`, retaining the 4 live production files and 58 live/invariant tests guarded fail-closed by `surface_inventory_test.go` (CEF `F-ARCH-006`, `F-TST-010`).
- **[ADR: TUI Modularization & Data-Port Dependency Inversion](./ADR_TUI_MODULARIZATION.md)**: Cohesive domain split of `pkg/tui/model*.go` and `views*.go` under the 1,500-line budget, `pkg/tui.DataPorts` dependency inversion, and `-race` boundary invariants (`F-ARCH-001`).
- **[ADR: Typed Contracts for `pkg/mcp.Server`](./ADR_MCP_SERVER_TYPED_INTERFACES.md)**: Replaces type-erased `any` fields on `pkg/mcp.Server` with concrete typed contracts, synchronized accessors, zero import cycles, and AST-enforced fail-closed boundaries (CEF `F-ARCH-008`).
- **[ADR: Platform Executability Probe in Portable `.mcp.json` Launcher](./ADR_PORTABLE_MCP_LAUNCHER_EXEC_PROBE.md)**: Gates `.mcp.json` portable launcher and `mcp doctor` binary selection with `--version >/dev/null 2>&1 </dev/null` probes so foreign-OS bind-mounted checkouts fall back cleanly to worktree or native `PATH` binaries (GitHub #3151).
- **[ADR: Verified mTLS Client Certificate Authentication for MCP TCP Listeners](./ADR_MCP_MTLS_CLIENT_CERT_AUTH.md)**: Propagates verified TLS 1.3 `ConnectionState` chains into `mcpConnectionState`, extracts unambiguous SAN URI / CN account identities, validates active non-revoked kernel accounts, and prevents confused-deputy escalation for key-less remote MCP TCP clients (GitHub #3153).
- **[ADR: Stdio MCP Account Verification and End-to-End RBAC Session Binding](./ADR_MCP_STDIO_ACCOUNT_VERIFICATION_AND_RBAC_BINDING.md)**: Verifies claimed stdio accounts against active RBAC-ready CAS objects, strips client-claimed roles and permissions, and binds in-process and subprocess CLI-bridged tool execution to verified session `SecurityContext` via domain-separated HMAC-SHA256 delegation proofs.
- **[ADR: `mcp ensure --tcp` IDE Config Propagation and Daemon Runtime `.gitignore` Hygiene](./ADR_MCP_ENSURE_TCP_AND_GITIGNORE_HYGIENE.md)**: Fail-closed `--tcp` loopback validation, workspace IDE MCP config synchronization for custom daemon ports, and automatic `.gitignore` coverage for `.zqk/mcp/daemon.token` and `.zqk/mcp/daemon-*.pid` (GitHub #3160).
- **[ADR: Safe Stdio MCP Serve Idle-Timeout Default, Diagnostics, and Config Documentation](./ADR_MCP_STDIO_IDLE_TIMEOUT_DEFAULT.md)**: Defaults unset `mcp_server.idle_timeout` to disabled (`InfiniteTimeout`) to prevent silent ~11s stdio exits, documents `idle_timeout: "0"` in generated `.zqk/mcp/config.yaml`, emits `[MCP_WARN]` idle-shutdown diagnostics, and fails closed on invalid durations (GitHub #3161).
- **[ADR: Remote MCP TCP and mTLS Client Certificate Authentication for `feed wake` and `feed watch`](./ADR_FEED_WAKE_WATCH_MTLS_REMOTE.md)**: Shared fail-closed TLS 1.3 MCP client dialer (`--tcp`, `--tls-cert`, `--tls-key`, `--tls-ca`, `ZQK_MCP_*` env vars), per-connection multi-client `events/subscribe` binding, and authenticated mTLS `feed wake` / `feed watch` delivery (GitHub #3167).
- **[ADR: Daemonless Agent Feed Follow Streaming and Direct File Watch](./ADR_FEED_TAIL_FOLLOW_DAEMONLESS_WATCH.md)**: File-backed `pkg/agentfeed.FollowEvents` streaming with `fsnotify` + fallback tick, `zqk feed tail --follow -f jsonl` with default ack suppression, and `zqk feed watch --no-daemon` (GitHub #3168).
- **[ADR: Package README Catalog Drift Detection](./ADR_PACKAGE_README_CATALOG_DRIFT_DETECTION.md)**: Docs-suite `doc/package_readme_catalog_drift`, deterministic `pkg/packagereadme` regeneration, and `zqk system sync-package-readme-index`.
- **[ADR: Brownfield Onboard-Repo Fail-Closed Guards](./ADR_BROWNFIELD_ONBOARD_REPO_FAIL_CLOSED.md)**: Starterless `onboard-repo` with credential clobber refusal, symlink README refusal, and mutation-free `--dry-run`.

---

## 5b. Code Generation, Spec Purity & Enum Consolidation
Documents governing SpecBuilder code generation, CLI command builder spec purity, domain enum consolidation, and anti-idleness continuation contracts.

- **[SpecBuilder CodeGen & Enum Consolidation](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)**: SpecBuilder code generation, AST pruning, and domain enum aggregation.
- **[ADR: Enum Domain Consolidation Wave 1 (`F-ARCH-005`)](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)**: Concrete enum ownership in `domain_kernel`/`domain_platform`, downward compatibility alias flip, zero-caller micro-package pruning (139 -> 130), and Three-Fold Proof AST guardrails.
- **[ADR: Enum Domain Consolidation Wave 2A (`F-ARCH-005`)](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)**: Migrates all 10 direct callers and `enum_codegen.go` to `domain_kernel`/`domain_platform`, retires all 7 `shared_*` compatibility shims (`130 -> 123`, 16 pruned total), and locks a repo-wide AST retired-import guard.
- **[ADR: Enum Domain Consolidation Wave 2B (`F-ARCH-005`)](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2B.md)**: Introduces zero-dependency concrete `domain_agent`, migrates `enum_codegen.go` and all 10 agent/team per-kind callers, retires 10 `shared_*` micro-packages (`123 -> 114`, 26 retired total), and ratchets the AST directory ceiling to `<= 114`.
- **[ADR: Enum Domain Consolidation Wave 2C (`F-ARCH-005`)](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2C.md)**: Consolidates 12 governance and knowledge `shared_*` micro-packages into `domain_governance`, migrates all 13 direct callers and `enum_codegen.go`, and ratchets AST directory ceilings (`114 -> 103` standalone, `59 -> 47` `shared_*`, 38 retired total).
- **[Command Builder Spec Purity — Wave 1 ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)**: Relocates hand-written `rules generate` execution logic out of `pkg/cli/bldr_cli_cmd_v1` into `pkg/agentrules`, enforces an AST spec-purity ratchet (`builder_purity_test.go`), and scopes Wave 2 `scheduler_builders.go` decomposition and builder partitioning.
- **[Command Builder Spec Purity — Wave 2 ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE2.md)**: Decomposes the 756-line `scheduler_builders.go` monolith and 28-line `scheduler_test_failures_aliases.go` shim into 43 newly generated spec-driven builders (`707 -> 750` generated, `208 -> 206` non-generated, `-784` hand-written lines), removes the monolith AST exemption, and ratchets `builder_purity_test.go` to `<= 206` with fail-closed negative boundary coverage.
- **[Command Builder Spec Purity — Wave 3A ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3A.md)**: Backfills 32 declarative YAML specs under `.zqk/cli/specs/object/` (plus `object_command.yaml`), regenerates all 32 legacy hand-written `object_*` command builders with 100% `TestHelpMenuParity` compliance, and ratchets `builder_purity_test.go` (`206 -> 174`, 0 non-generated `object_*` builders).
- **[Command Builder Spec Purity — Wave 3B ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3B.md)**: Retires all 69 hand-written `system_*` builders in `pkg/cli/bldr_cli_cmd_v1` (`174 -> 105`, `0` raw `system_*` remaining), rewires 10 live call sites to existing spec-generated nested builders with 0 orphaned specs, and enforces a fail-closed `system_*` AST guard in `builder_purity_test.go`.
- **[Command Builder Spec Purity — Wave 3C Final ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3C.md)**: Backfills 27 missing CLI YAML specs (`healthchk*`, `utility*`, `new_*`, `graph_query`, `pre_commit*`, `validate_tree`), migrates 34 active callers, prunes remaining dead legacy builders (`105 -> 1` non-generated = `rules_generate_wire.go` only, `0` legacy command builders), and closes `F-ARCH-004` to Applied.
- **[Synthetic Constant Eradication Governance](./SYNTHETIC_CONSTANT_ERADICATION_GOVERNANCE.md)**: Elimination of stringly-typed magic constants in favor of canonical spec-derived constants.
- **[Vendor-Agnostic Anti-Idle Continuation Hook Architecture](./VENDOR_AGNOSTIC_ANTI_IDLE_CONTINUATION_HOOK.md)**: Standardized lifecycle continuation hook adapters, non-interrupting steering feeds, and fail-closed anti-idleness in autonomous CAP loops.
- **[ADR-0149: Federated Knowledge Exchange Dialect & Ontological Mapping v0.4.2](./ADR_FEDERATED_KNOWLEDGE_EXCHANGE_DIALECT_V042.md)**: Cross-cluster dialect schemas, bidirectional field mappings, and cyclic translation defense.

---

## 6. Security, Sovereign Execution & Cryptography
Documents governing cryptographic provenance, keys, sovereign local execution, and execution isolation.

- **[Sovereign Air-Gapped AI Engineering](./SOVEREIGN_AIRGAPPED_AI_ENGINEERING.md)**: Offline execution with local LLMs (Ollama / Apple Silicon), local CAS persistence, and deterministic AST verification.
- **[Keystore Security & Fallback Specification](./KEYSTORE_SECURITY_AND_FALLBACK_SPECIFICATION.md)**: Ed25519 signing keys, fail-closed key discovery, and environment variable resolution.
- **[ADR: Keystore Entries Authentication Parity Across CLI and MCP](./ADR_KEYSTORE_ENTRIES_AUTH_PARITY.md)**: Dual-directory CAS `keystore_entries/` + legacy `keystore/` scanning with combined per-entry cache invalidation, MCP `capabilities.api_key` dispatch, uniform active/expired enforcement, and CAS-safe `updateKeystoreEntry` (GitHub #3152).
- **[ADR: Append-Only `zqk feed wake` Remote-Seat Auth Contract](./ADR_FEED_WAKE_REMOTE_SEAT_AUTH.md)**: Session-optional, storage-free append-only `zqk feed wake` for key-less and foreign-keystore remote environments with fail-closed explicit `ZQK_API_KEY` verification and per-seat API key / MCP TCP mTLS guidance (GitHub #3153).
- **[ADR: Brokered Privileged Operations](./ADR_BROKERED_PRIVILEGED_OPERATIONS.md)**: GH #2916 trust model. Ed25519 capability grants (`once` / `until` / `standing`), deny-by-default `PrivilegedBroker`, unix-socket peer UID, and hash-chained audit. Operator steps: [sandbox-socket runbook](../guides/BROKERED_PRIVILEGED_OPERATIONS.md).
- **[Tray Command Cryptographic Security](./TRAY_COMMAND_CRYPTOGRAPHIC_SECURITY.md)**: Authenticated RPC protocol between background daemons and desktop tray applications.
- **[ADR-0150: Zero-Knowledge State Attestation & Succinct RSA Accumulator Membership Proofs v0.4.2](./ADR_ZK_STATE_ATTESTATION_MEMBERSHIP_PROOFS_V042.md)**: Constant-size RSA accumulator state commitments, deterministic prime representative mapping, membership/non-membership proofs, and replay-protected state attestations.

