# ZQK Core Architecture

ZQK Core is the foundational system kernel for sovereign human-agent software engineering. It provides an offline-first, mathematically auditable operating system designed to orchestrate autonomous AI agents alongside human developers.

---

## Architectural Foundations

The architecture is built on four core pillars:

1. **Knowledge Kernel & Graph System of Record**:
   - Process states, roadmaps, workstreams, requirements, acceptance criteria, and backlog items are represented as first-class, semantically typed system objects.
   - Objects maintain explicit cryptographic integrity and lineage tracking via Content-Addressable Storage (CAS).

2. **The Cellular Membrane**:
   - Enforces isolation between autonomous agent operations and persistent system state.
   - Mutations pass through the Semantic Intake Reasoner (`zqk intake` / `zqk object create`) to guarantee schema validation and prevent unauthorized state drift.

3. **Deterministic Scheduler & Task DAG**:
   - High-performance, concurrent scheduler daemon (`zqk scheduler`) manages background loops, maintenance tasks, and automated test-bundle sweeps.
   - Fail-closed execution semantics ensure tasks cannot silently fail or corrupt system state.

4. **Native Agent Mesh & MCP Integration**:
   - Implements native Model Context Protocol (MCP) server endpoints (`zqk mcp`) for seamless bidirectional pairing with IDE agents (Cursor, Claude Code, Cline, Windsurf).
   - Agent seating, role specialization, and workspace directive synchronization (`zqk system agent-onboard`) bridge local workspaces and kernel memory.

---

## Architectural Specifications

- **[Cellular Membrane Configuration](./CELLULAR_MEMBRANE_MODE_B_CONFIGURATION.md)**: Privileged Writer barrier and UNIX domain socket intake topology.
- **[CLI Command Taxonomy & Standards](./CLI_COMMAND_TAXONOMY_STANDARDS.md)**: Unified CLI taxonomy, argument validation, and automated spec verification.
- **[Tiered Storage & Capsule Archival](./TIERED_STORAGE_AND_ARCHIVAL_LIFECYCLE.md)**: 4-tier lifecycle (Hot → Warm → Cold → Abyss) and immutable Semantic Capsules.
- **[Tray Cryptographic Security](./TRAY_COMMAND_CRYPTOGRAPHIC_SECURITY.md)**: P-256 ECDSA mutual handshake and HMAC-SHA256 authentication for privileged operations.
- **[Polyglot AST Code Search Roadmap](./POLYGLOT_AST_SEARCH_ROADMAP.md)**: In-process Tree-sitter architecture, cross-language symbol taxonomy, and token budgeting for `zqk grep`.
- **[Zero-CGO Polyglot AST Call-Graph & Impact Engine ADR](./ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md)**: Bidirectional 1-hop caller/callee resolution, multi-hop transitive impact traversal, and Mermaid/DOT rendering across 9 languages.
- **[Unified Operator Diagnostics & Post-Upgrade Self-Healing ADR](./ADR_OPERATOR_DIAGNOSTICS_AND_SELF_HEALING.md)**: Layered diagnostic surface (`zqk system upgrade`, `doctor`, `health-digest`, `self-test`, `daemon top`), project-local MCP isolation, and SHA-256 stale-binary verification.
- **[Full-Matrix Main Branch Protection & Multi-Surface Release Parity ADR](./ADR_MAIN_BRANCH_PROTECTION_AND_MULTI_SURFACE_RELEASE_PARITY.md)**: Fail-closed 19-gate `main` branch protection and automated 4-surface release parity verification (`pkg/releasegate`, `zqk ci release-preflight`).
- **[Deterministic Test Isolation, Host-Global Config Guards & LIFO TempDir Teardown ADR](./ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md)**: Fail-closed `go test` guards preventing host-global MCP pollution, `HOME`/`XDG_CONFIG_HOME` test isolation, and LIFO `t.Cleanup` draining.
- **[Deterministic Test Synchronization — Wave 1 ADR (`F-TST-011`)](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE1.md)**: Eliminates 139 sleep-based synchronization calls (`151 -> 12`, 92.1% reduction) across 6 core concurrency and event packages with channels, `sync.WaitGroup`, `testkit.Eventually`, and a fail-closed AST sleep-budget guard.
- **[Fail-Closed Test Skips Wave 1 ADR](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md)**: Converts 33 error-conditioned test skips to fail-closed `t.Fatalf` assertions across Wave 1 packages and enforces zero regressions with a `go/ast` guard (`F-TST-008`).
- **[Fail-Closed Test Skips Wave 2 ADR](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md)**: Converts 39 error-conditioned skips (51 total assertion-masking skips) across six Wave 2 packages to fail-closed assertions with `pkg/quality/error_skip_guard_wave2_test.go` AST enforcement (`F-TST-008`).
- **[Fail-Closed Test Skips Wave 3 ADR](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE3.md)**: Eliminates 43 error-conditioned skips (53 net skips removed across 34 test files) across six Wave 3 packages with `pkg/quality/error_skip_guard_wave3_test.go` AST enforcement (`F-TST-008`).
- **[Lazy CLI Startup Bootstrap & Mode-Gated Prewarm ADR](./ADR_LAZY_CLI_STARTUP_AND_GATED_PREWARM.md)**: Consolidates `cmd/zqk/app` initialization into an explicit `sync.Once` `EnsureAppBootstrapped()` composition root with one canonical 300 MiB `SetMemoryLimit` and mode-gated background prewarm (`F-PERF-005`).
- **[Test Resource Governance & Fork-Bomb Prevention ADR](./ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md)**: Bounded test process concurrency, process-group reaping, and `zqk daemon top` host telemetry guardrails.
- **[Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening ADR](./ADR_FAIL_CLOSED_TEST_STUBS.md)**: Fail-closed `cosign` and `docker` test binary stubs (CEF `F-TST-007`), release workflow OIDC identity alignment, and nil-`specLoader` guards in `pkg/mcp/permission_cache.go`.
- **[Deterministic Test Synchronization Wave 2 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE2.md)**: Replaces sleep-based test synchronization (`122 -> 13`) across `pkg/storage`, `pkg/graph`, `pkg/runtime`, `pkg/orchestration`, and `pkg/liveness` with deterministic primitives and a fail-closed Go AST budget guard (CEF `F-TST-011` Wave 2).
- **[Operational Hygiene Rollup ADR](./ADR_OPERATIONAL_HYGIENE_ROLLUP.md)**: Calibrated `plan prune` explicit timeout exemption, VDS `launch-go-module-canonical` budget scoping, `-short` starter lifecycle fixture optimization, and fail-closed allowlisted root artifact cleanup (`pkg/resourcehygiene`).
- **[Stream Chain Tip Orphan GC & Eviction Sidecar Unlinking ADR](./ADR_STREAM_CHAIN_TIP_ORPHAN_GC.md)**: Canonical `paths.StreamChainTipPathForSegment` contract, proactive `.tip` sidecar unlinking during stream eviction/GC/merge, and fail-closed orphan `.tip` reclamation in `.zqk/state` budget sweeps.
- **[Logs Total-Budget Tail-Truncation Fallback ADR](./ADR_LOGS_TOTAL_BUDGET_TAIL_TRUNCATION.md)**: Deterministic newline-safe tail-truncation fallback for `.zqk/logs` when multi-file footprints exceed the 16 MiB Layer 0 budget, with `safepath` + `Lstat` symlink guards and fail-closed error propagation.
- **[Content-Addressed Diff-Only Test Verification ADR](./ADR_CONTENT_ADDRESSED_DIFF_ONLY_TEST_VERIFICATION.md)**: `zqk test impacted --diff` transitive package selection, content-addressed pass receipts, and fail-open boundaries for missing refs / config churn.
- **[Indexed QueryPlanner CLI Contract ADR](./ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md)**: `zqk query` MUST execute via QueryPlanner IndexSeek/KindScan/pushdown physical plans with $O(K)$ complexity and cycle/depth guards.
- **[Continuous CAP Loop Lifecycle Governor & Zero-Idle Progression ADR](./ADR_CAP_LOOP_LIFECYCLE_GOVERNOR_AND_ZERO_IDLE_PROGRESSION.md)**: Autonomous CAP loop progression, strict anti-polling discipline, and fail-closed post-merge self-continuation.
- **[Uniform Structured YAML (`-f yaml`) CLI Output Parity ADR](./ADR_STRUCTURED_YAML_CLI_PARITY.md)**: Standardizes `-f json` and `-f yaml` structured output parity across all `zqk` CLI subsystems with identical Go struct schemas, clean stdout, help-golden synchronization, and `-race` verification.

## Remote Access, Feed & Security ADRs

- **[Platform Executability Probe in Portable `.mcp.json` Launcher ADR](./ADR_PORTABLE_MCP_LAUNCHER_EXEC_PROBE.md)**: Adds `--version >/dev/null 2>&1 </dev/null` executability probes to `portableMCPServeCommand` and `mcp doctor` binary resolution so cross-OS bind mounts fall back cleanly to native `PATH` binaries (GitHub #3151).
- **[Keystore Entries Authentication Parity Across CLI and MCP ADR](./ADR_KEYSTORE_ENTRIES_AUTH_PARITY.md)**: Unifies CAS `keystore_entries/` and legacy `keystore/` scanning, per-entry invalidation, MCP `api_key` auth, active/expired checks, and CAS-safe updates (GitHub #3152).
- **[Verified mTLS Client Certificate Authentication for MCP TCP Listeners ADR](./ADR_MCP_MTLS_CLIENT_CERT_AUTH.md)**: Plumbs verified `tls.ConnectionState` chains into `mcpConnectionState` for CA-verified client-cert auth bound to active kernel accounts (GitHub #3153).
- **[Append-Only `zqk feed wake` Remote-Seat Auth Contract ADR](./ADR_FEED_WAKE_REMOTE_SEAT_AUTH.md)**: Makes notify-only `zqk feed wake` session-optional and storage-free for key-less and foreign-keystore environments while enforcing fail-closed explicit `ZQK_API_KEY` verification and documenting per-seat API key and MCP TCP mTLS auth for privileged operations (GitHub #3153).
- **[`mcp ensure --tcp` IDE Config Propagation and Daemon Runtime `.gitignore` Hygiene ADR](./ADR_MCP_ENSURE_TCP_AND_GITIGNORE_HYGIENE.md)**: Fail-closed `--tcp` validation, IDE MCP config sync for custom ports, and `.gitignore` rules for daemon token/PID files (GitHub #3160).
- **[Safe Stdio MCP Serve Idle-Timeout Default, Diagnostics, and Config Documentation ADR](./ADR_MCP_STDIO_IDLE_TIMEOUT_DEFAULT.md)**: Defaults unset `mcp_server.idle_timeout` to `InfiniteTimeout`, documents `idle_timeout: "0"` in `.zqk/mcp/config.yaml`, logs `[MCP_WARN]` idle shutdowns, and fails closed on invalid durations (GitHub #3161).
- **[Stdio MCP Account Verification and End-to-End RBAC Session Binding ADR](./ADR_MCP_STDIO_ACCOUNT_VERIFICATION_AND_RBAC_BINDING.md)**: Verifies claimed stdio accounts against active RBAC-ready CAS objects, strips client-claimed roles/permissions, and cryptographically binds in-process and subprocess CLI-bridged tool execution to the authenticated session `SecurityContext`.
- **[Remote MCP TCP and mTLS Client Certificate Authentication for `feed wake` and `feed watch` ADR](./ADR_FEED_WAKE_WATCH_MTLS_REMOTE.md)**: Adds shared TLS 1.3 fail-closed MCP client dialing (`--tcp`, `--tls-cert`, `--tls-key`, `--tls-ca` and `ZQK_MCP_*` env vars), per-connection multi-client `events/subscribe` binding, and authenticated mTLS `feed wake` / `feed watch` delivery (GitHub #3167).
- **[Daemonless Feed Follow Streaming & Watch ADR](./ADR_FEED_TAIL_FOLLOW_DAEMONLESS_WATCH.md)**: File-backed `pkg/agentfeed.FollowEvents`, `zqk feed tail --follow -f jsonl` with default ack suppression, and `zqk feed watch --no-daemon` (GitHub #3168).
- **[Auth-Gated `rootPersistentPreRunE` Storage Warmup & Deterministic Drain ADR](./ADR_ROOT_PRERUN_WARMUP_DRAIN.md)**: Gates CLI background storage warmup and file logging behind `AuthMiddleware`, drains `objectStorageReady` via `defer` on early exits, and adds project-scoped `CloseGlobalRouterForProjectRoot` teardown to eliminate temp-root `.zqk` cleanup races.

## CEF Hardening & Modularization ADRs

- **[CEF v0.2.0 Diamond Scale Scorecard ADR](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)**: Publication contract for the post-hardening CEF v0.2.0 Diamond Scale scorecard and baseline delta report.
- **[TUI Modularization & Data-Port Dependency Inversion ADR](./ADR_TUI_MODULARIZATION.md)**: Splits `pkg/tui/model.go` and `pkg/tui/views.go` into cohesive domain modules under the 1,500-line budget while enforcing `pkg/tui.DataPorts` dependency inversion and race-safe boundaries (`F-ARCH-001`).
- **[Observer Stream Schema Consolidation & Path Helper Delegation ADR](./ADR_OBSERVER_STREAM_SCHEMA_CONSOLIDATION.md)**: Shared `StreamEventCommon` wire schema between `StreamTee` and `StreamInterpreter`, overflow-safe `ToRecord()` conversion, and `paths.ObserverStreamEventsPath` delegation (`F-ARCH-009`).
- **[Root Runtime & System Service Decomposition ADR](./ADR_SYSTEM_AND_ROOT_SERVICE_DECOMPOSITION.md)**: Extracts `pkg/cli/rootruntime` (`cmd/zqk/app/root.go` 872 -> 321 lines) and `pkg/systemservice/{doctor,cleanup,snapshot}` with inverted broker probing, zero `cmd/zqk/*` service imports, and `TestRootRuntimeAndSystemServiceLayering_StaticFloor` (`F-ARCH-003`).
- **[Typed Contracts for `pkg/mcp.Server` ADR](./ADR_MCP_SERVER_TYPED_INTERFACES.md)**: Replaces type-erased `any` fields on `pkg/mcp.Server` with concrete typed contracts, synchronized accessors, zero import cycles, and fail-closed boundaries (CEF `F-ARCH-008`).
- **[Enum Domain Consolidation Wave 1 ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)**: Moves concrete enum ownership into `domain_kernel` and `domain_platform`, flips legacy `shared_*`/`base_object` compatibility shims to downward Go type aliases, prunes 9 zero-caller micro-packages (`139 -> 130`), and enforces AST guardrails (`F-ARCH-005`).
- **[Enum Domain Consolidation Wave 2A ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)**: Migrates 10 direct callers and `enum_codegen.go` to `domain_kernel`/`domain_platform`, retires 7 `shared_*` compatibility shims (`130 -> 123`, 16 total pruned), and adds repo-wide AST retired-import enforcement (`F-ARCH-005`).
- **[Enum Domain Consolidation Wave 2C ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2C.md)**: Consolidates 12 governance and knowledge `shared_*` shims into `domain_governance`, routes `enum_codegen.go` and 13 callers directly, and ratchets AST ceilings (`114 -> 103` subdirs, `59 -> 47` `shared_*`) (`F-ARCH-005`).
- **[Command Builder Spec Purity — Wave 1 ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)**: Relocates hand-written `rules generate` execution logic from `pkg/cli/bldr_cli_cmd_v1` into `pkg/agentrules`, adds AST-enforced builder purity guardrails (`builder_purity_test.go`), and defines the Wave 2 spec partitioning roadmap.
- **[`pkg/community` Production Surface Pruning & Inventory Guard ADR](./ADR_COMMUNITY_PACKAGE_PRUNING_AND_QUARANTINE.md)**: Prunes 78 zero-caller speculative prototypes and 87 unused prototype tests from `pkg/community` (82 -> 4 non-test files, 144 -> 58 test files), preserving all external callers and repo-invariant tests with a fail-closed surface inventory guard (`F-ARCH-006`, `F-TST-010`).
- **[Shared Repository & Go AST Scan Cache for `zqk-vet` ADR](./ADR_VET_SHARED_AST_SCAN_CACHE.md)**: Per-run `RepoScanCache` AST/file singleflight sharing, 256-file chunked eviction under the 300 MiB memory limit, and byte-identical `zqk-vet` hygiene parity (`F-PERF-008`).
- **[Merge-Aware Gate 0b & Signature-Aware QA AST Auditor ADR](./ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md)**: Worktree-safe `POL-WORKFLOW-003` merge ancestry exemption, signature-aware fail-closed `ASTAuditor.auditSwallowedErrors`, and typed `resolvedScanPath` handling in `pkg/vet`.
- **[Bounded Observability Recorders and Overseer Health Monitor Wiring ADR](./ADR_OBSERVABILITY_AND_OVERSEER_HEALTH_WIRING.md)**: Bounded ring-buffer `DefaultFactory`, dynamic `GetDefaultRecorder` wiring across `scheduler`, `cas`, `storage_audit`, `storage_spec`, `graph_pool`, and `overseer`, and lock-free `Supervisor` + `HealthMonitor` probing (`F-OBS-003`).
- **[Unified Vendor-Capability Registry ADR](./ADR_VENDOR_CAPABILITY_REGISTRY.md)**: Stdlib-only leaf package `pkg/vendorregistry` unifying vendor IDs, alias normalization, model-tier mappings, capability flags, and detection markers across host adapters (`F-ARCH-007`).
- **[Duplicated Helper Consolidation & `dup_exemptions` Burn-Down ADR](./ADR_DUPLICATED_HELPER_CONSOLIDATION.md)**: Canonical helper consolidation across `pkg/strutil`, `pkg/broker`, `cmd/zqk/llm`, `pkg/cli`, `pkg/logging`, and `pkg/storage` (`F-CQ-007`), burning down `config/gates.yaml` `dup_exemptions` from 29 to 7 entries.
- **[Oversized `pkg/` File Decomposition & 1,500-Line Ceiling ADR](./ADR_OVERSIZED_PKG_FILE_DECOMPOSITION.md)**: Same-package decomposition of `pkg/traversal/parser.go`, `pkg/scheduler/lifecycle_coordination.go`, and `pkg/validation/go_validator.go` below 1,500 lines with deterministic line-budget regression tests (`F-CQ-011`).
- **[Oversized `cmd/zqk/` Source File Decomposition ADR](./ADR_OVERSIZED_CMD_FILE_DECOMPOSITION.md)**: Splits the six remaining `cmd/zqk/` production files above 1,500 lines into cohesive same-package companions and locks the 1,500-line ceiling with `TestCmdFileLineBudget` (`F-CQ-011`).
- **[ZPARQL Portable Result Envelopes & EOS Integrity](./ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md)**: Header/chunk/trailer streaming envelopes, $O(1)$ backpressure buffers, and fail-closed end-of-stream integrity for `zqk query`.
- **[ZPARQL Literal Projections](./ZPARQL_LITERAL_PROJECTIONS.md)**: `RETURN` projects string, number, boolean, and null literals, and malformed literal projections fail closed.
- **[Append-Only Delta Log for CLI Command Metrics Store ADR](./ADR_METRICS_STORE_DELTA_LOG.md)**: Sibling append-only JSONL delta log (`.deltas.jsonl`), bounded automatic compaction (64 records / 64 KiB), striped and cross-process file locking, copy-on-write reads, and crash-resilient replay for `pkg/cli.FileMetricsStore` (`F-PERF-004`).
- **[Deterministic Test Synchronization — Wave 3 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md)**: Reduces `time.Sleep` calls across `pkg/scheduler`, `pkg/scheduler/transceiver`, `pkg/validation`, and `cmd/zqk/utility` from 153 to 1 AST call using channels, ready hooks, injectable clocks, and `require.Eventually`, guarded fail-closed by `pkg/validation/sleep_budget_wave3_test.go` (`F-TST-011`).
- **[Deterministic Test Synchronization — Wave 4 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE4.md)**: Reduces `time.Sleep` calls across `pkg/mcp` from 78 grep / 74 AST calls to 6 AST calls using channels, `testkit.Eventually`, timestamp backdating, and tickers (`-34%` `-race` runtime), guarded fail-closed by `pkg/mcp/sleep_budget_wave4_test.go` (`F-TST-011`).
- **[Curated Top-Level CLI Help Surface & Progressive Discovery ADR](./ADR_CURATED_CLI_HELP_SURFACE.md)**: Curates default `zqk --help` to 24 high-signal commands (`<= 25` including `help`) across all four public groups, adds `zqk help --all` full-tree disclosure, and locks the ceiling fail-closed in `cmd/zqk/app/help_surface_test.go` (`F-UX-007`).
- **[Non-Test `//nolint` Justification Audit & `nolintlint` Gate ADR](./ADR_NOLINT_EXPLANATION_GATE.md)**: Audits all 158 non-compliant non-test `//nolint` directives (31 dead/disabled removed, 127 justified; 157 -> 0 unjustified), enables `nolintlint` (`require-explanation` + `require-specific`) in `.golangci.yml`, and enforces the floor via `pkg/quality/nolint_audit_test.go` (`F-CQ-009`).

## CEF Hardening & Modularization ADRs (Continued)

- **[Enum Domain Consolidation Wave 2D ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2D.md)**: Introduces concrete `domain_org`, migrates `enum_codegen.go` and all 10 organization/strategy callers, deletes 10 `shared_*` micro-packages (`103 -> 94` total, `47 -> 37` `shared_*`, 48 retired), and ratchets AST ceilings (`F-ARCH-005`).
- **[Enum Domain Consolidation Wave 2E ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2E.md)**: Introduces concrete `domain_delivery`, migrates `enum_codegen.go` and all 13 delivery/pipeline callers, deletes 12 `shared_*` micro-packages (`94 -> 83` total, `37 -> 25` `shared_*`, 60 retired), and ratchets AST ceilings (`F-ARCH-005`).
- **[Enum Domain Consolidation Wave 2F Final ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2F.md)**: Consolidates the final 25 infrastructure, security, MCP, telemetry, and scheduler `shared_*` enum micro-packages into leaf package `domain_infra`, migrates 35 callers and `enum_codegen.go`, ratchets `domain_consolidation_test.go` to `<= 59` subdirs / `0` `shared_*` (85 retired), and closes `F-ARCH-005` to Applied.

- **[Strict RWMutex Synchronization Discipline for `pkg/objectidcache.ObjectIDCache` ADR](./ADR_OBJECTIDCACHE_THREAD_SAFETY.md)**: Enforces strict `sync.RWMutex` discipline across all `ObjectIDCache` field accesses, exported mutators, and package hooks with AST static-floor and high-contention `-race` regression verification.
- **[Linear-Scaling System Check & Fail-Closed Context Cancellation ADR](./ADR_SYSTEM_CHECK_LINEAR_SCALING.md)**: Eliminates >5m CPU stalls in full-workspace `zqk system check` via shared spec/lifecycle memoization, O(1) indexed reverse-reference lookups, single-pass `WalkDir` orphan scanning, and fail-closed `ctx.Err()` propagation.
- **[Command Builder Spec Purity — Wave 2 ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE2.md)**: Replaces the 756-line `scheduler_builders.go` monolith and `scheduler_test_failures_aliases.go` shim with 43 newly generated builders from `.zqk/cli/specs/scheduler/` (`707 -> 750` generated, `208 -> 206` non-generated, `-784` hand-written lines), removes all monolith exemptions in `builder_purity_test.go`, and preserves 100% help golden parity.
- **[Command Builder Spec Purity — Wave 3A ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3A.md)**: Backfills 32 `.zqk/cli/specs/object` YAML specs, regenerates all 32 `object_*` builders with zero help parity drift, and ratchets `builder_purity_test.go` (`206 -> 174`, 0 raw `object_*` files).
- **[Command Builder Spec Purity — Wave 3B ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3B.md)**: Retires all 69 hand-written `system_*` builders in `pkg/cli/bldr_cli_cmd_v1` (`174 -> 105`, `0` raw `system_*` remaining), rewires 10 live call sites to spec-generated nested builders, preserves 0-orphan `TestCommandSpecParity`, and locks the `system_*` purity guard in `builder_purity_test.go`.
- **[Command Builder Spec Purity — Wave 3C Final ADR (`F-ARCH-004`)](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3C.md)**: Backfills 27 missing CLI YAML specs, migrates 34 active callers, prunes all remaining legacy command builders (`105 -> 1` non-generated = `rules_generate_wire.go` only, `0` legacy builders), and closes `F-ARCH-004` to Applied.
- **[Enum Domain Consolidation Wave 2B ADR](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2B.md)**: Introduces concrete `domain_agent`, migrates `enum_codegen.go` and all 10 agent/team callers, deletes 10 `shared_*` micro-packages (`123 -> 114`, 26 retired total), and ratchets the AST directory cap to `<= 114` (`F-ARCH-005`).
- **[Fail-Closed Test Skips Wave 4 ADR](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE4.md)**: Converts 17 error-conditioned skips (64 total assertion-masking/missing-fixture skips) across seven Wave 4 core packages (`pkg/community`, `pkg/scheduler`, `pkg/validation`, `pkg/coordination`, `pkg/objects`, `pkg/metrics`, `pkg/releasegate`) to fail-closed assertions and hermetic fixtures with `pkg/quality/error_skip_guard_wave4_test.go` AST enforcement (`F-TST-008`).
- **[Deterministic Test Synchronization — Wave 5 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE5.md)**: Eliminates all 59 `time.Sleep` calls (`59 -> 0`) across `cmd/zqk/system` and `cmd/zqk/scheduler` using channels, `require.Eventually`, `fileutil.Chtimes`, and coordinator drains, guarded fail-closed by `cmd/zqk/system/sleep_budget_wave5_test.go` (`F-TST-011`).
- **[Deterministic Test Synchronization — Wave 6 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE6.md)**: Reduces `time.Sleep` calls across nine core runtime packages (`pkg/storage`, `pkg/objects`, `pkg/concurrency`, `pkg/testkit`, `pkg/testing`, `pkg/metrics`, `pkg/dispatch`, `pkg/batchaf`, `pkg/diagnostics`) from 66 to 2 AST calls (`-97.0%`) using injectable clocks, waiter/timer counters, explicit timestamps, channels, and bounded polling, guarded fail-closed by `pkg/quality/sleep_budget_wave6_test.go` (`F-TST-011`).
- **[Deterministic Test Synchronization — Wave 7 ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE7.md)**: Eliminates all 62 `time.Sleep` calls (`62 -> 0`, `-100.0%`) across 12 CLI and runtime support packages (`pkg/cli` excl. `bldr_cli_cmd_v1`, `cmd/zqk/automation`, `cmd/zqk/agent`, `pkg/observer`, `pkg/daemon`, `pkg/workflow`, `pkg/tpm`, `pkg/lifecycle`, `pkg/interactive`, `pkg/cleanup`, `pkg/ambience`, `pkg/adapters`), guarded fail-closed by `pkg/quality/sleep_budget_wave7_test.go` (`F-TST-011`).
- **[Deterministic Test Synchronization — Wave 8 Final ADR](./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE8.md)**: Eliminates all 109 remaining long-tail `time.Sleep` calls across 56 `cmd/zqk/*` and `pkg/*` packages (`109 -> 0`), fixes a `pkg/loader` TOCTOU double-load race exposed by deterministic barriers, locks the zero-sleep floor fail-closed in `pkg/quality/sleep_budget_wave8_test.go`, and closes `F-TST-011` to Applied.
- **[Fail-Closed Test Skips Wave 5 Final ADR (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE5.md)**: Eliminates 113 error-conditioned skips (89 net skips removed across 41 packages and 71 test files in `cmd/zqk/system`, `pkg/mcp`, and remaining long-tail suites), repairs masked fixtures, locks zero regressions with `pkg/quality/error_skip_guard_wave5_test.go`, and closes `F-TST-008` to Applied.

---

## Deterministic Testing & Race Verification

- **Race Detection & Teardown Safety**: All background test workers run with explicit lifecycle synchronization (`sync.WaitGroup`, channels, or `goroutinelabels.Pool`) rather than arbitrary sleeps.
- **Race Gate Verification**: Native verification via `zqk test run` ensures test suites execute cleanly under `-race` without memory races or orphaned goroutine leaks.

---

## Next Steps

- **[First-Run Guide](../onboarding/COMMUNITY_FIRST_RUN.md)**: Get started with installation and local configuration.
- **[First-Run Object Tutorial](../onboarding/FIRST_RUN_OBJECT_TUTORIAL.md)**: Walk through creating, inspecting, and updating kernel objects.

