# ADR: `pkg/community` Production Surface Pruning, Prototype Removal, and Fail-Closed Inventory Guard

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/community/`, `.golangci.yml`, `pkg/README.md`, `docs/quality/cef-follow-up-v0.15.md`
- **Findings:** CEF `F-ARCH-006` and `F-TST-010` (`docs/quality/cef-follow-up-v0.15.md`)

---

## Context

`pkg/community` accumulated 82 non-test Go source files and 144 test files (226 Go files total). A repository-wide import and AST closure audit revealed that the vast majority of non-test files were self-contained speculative prototypes (Byzantine fault-tolerant consensus, CRDTs, differential-privacy gossip, Merkle DAG sync, Raft leader election, zero-knowledge attestations, speculative telemetry/webhook engines, and provider sharding) with zero external callers anywhere in `cmd/`, `pkg/`, `scripts/`, or CI workflows.

Carrying 78 unreferenced prototype files and 87 prototype-only test files created concrete engineering drag:

1. **Blurred package boundary:** Readers and release gates could not distinguish live production contracts imported by CLI/scheduler/release packages from unreferenced speculative experiments.
2. **Inflated test and lint surface:** 87 test files existed solely to exercise zero-caller prototypes, inflating build times, coverage denominators, and static-analysis noise (including dedicated `.golangci.yml` carve-outs for unused files such as `privacy_guard.go`).
3. **Transitive dead-code drag:** Two unreferenced helper functions in `pkg/community/coverage_rollup.go` (`CoverageRollupToStageMetric` and `(*RepoResolverConvergenceSession).IngestCoverageRollup`) bridged only to zero-caller prototype types (`PipelineStageMetric` and `RepoResolverConvergenceSession`), transitively coupling a live package file to five dead prototype files.

CEF findings `F-ARCH-006` (split or quarantine `pkg/community`) and `F-TST-010` (remove tests for unused community code) track remediating both the unreferenced production surface and its dead test suite.

---

## External Caller Audit

A repository-wide `git grep` across `cmd/`, `pkg/`, `scripts/`, `config/`, and `.github/` verified every external import and symbol reference targeting `pkg/community`:

| Live File | Exported Contract Used Externally | Verified External Callers |
| :--- | :--- | :--- |
| `cap_governor.go` | `CAPGovernor`, `CAPGovernorOptions`, `CAPGateState`, `CAPGateStartOptions`, `CAPGateStopOptions`, `NewCAPGovernor`, `NormalizeCAPDispatchMode`, `CAPGateStateFileName`, `CAPHeartbeatLastFileName`, `CAPDispatchModeAgentFeed`, `DefaultCAPGateVendor` | `cmd/zqk/agent/cap.go`, `cmd/zqk/agent/cap_wait.go`, `cmd/zqk/agent/continuation_hook.go`, `pkg/scheduler/handlers_cap_heartbeat.go` (and their test suites) |
| `coverage_rollup.go` | `CoverageRollupReport`, `DefaultCoverageThresholdPct`, `CoverageArtifactFilename`, `ParseCoverProfile`, `ParseCoverProfileBytes`, `WriteVerifiedCoverageArtifact`, `VerifyCoverageArtifact` | `pkg/coverage/merger.go`, `pkg/coverage/coverage_test.go`, `scripts/open-core/coverage-rollup/main.go`, `scripts/open-core/coverage-rollup/main_test.go` |
| `distribution.go` | `TargetPlatform`, `SupportedPlatforms`, `ValidateReleaseTag`, `ParseChecksumManifest`, `FormatArchiveName` | `pkg/releasegate/public_payload_check.go`, `pkg/releasegate/releasegate_public_payload_test.go`, plus CLI examples in `cmd/zqk/matrix/{evaluate,stamp,verify}.go` |
| `export_gate.go` | `RunExportGate`, `ExportGateResult`, `Violation` | `cmd/zqk/system/export_gate.go` |

None of the remaining 78 non-test Go files in `pkg/community` had any external caller across the repository.

---

## Decision

### 1. Prune `pkg/community` to the 4 Audited Live Production Files

We retain exclusively the four live production non-test Go files (`cap_governor.go`, `coverage_rollup.go`, `distribution.go`, `export_gate.go`) and remove all 78 zero-caller speculative prototype `.go` files.

In `coverage_rollup.go`, we remove only the two zero-caller prototype bridge functions (`CoverageRollupToStageMetric` and `(*RepoResolverConvergenceSession).IngestCoverageRollup`) and their unreferenced step-name constant (`CoverageRollupStepName`), eliminating the transitive AST dependency on `pipeline_telemetry.go`, `repo_resolver_convergence.go`, `repo_resolver_issue_management.go`, `telemetry.go`, and `webhook.go` without altering any symbol consumed by `pkg/coverage` or `scripts/open-core/coverage-rollup`.

We also remove the obsolete `pkg/community/privacy_guard.go` exclusion from `.golangci.yml`.

### 2. Before / After Inventory Counts

| Category | Before | Removed | Added | After |
| :--- | ---: | ---: | ---: | ---: |
| Non-test Go files (`pkg/community/*.go`) | 82 | 78 | 0 | 4 |
| Test Go files (`pkg/community/*_test.go`) | 144 | 87 | 1 | 58 |
| Total Go files (`pkg/community`) | 226 | 165 | 1 | 62 |

### 3. Retained Test Categories (`58` files)

Every retained test file compiles and passes cleanly with zero dependencies on removed prototypes:

1. **Live Production Unit & Guard Tests (9 files):**
   - `cap_governor_test.go`, `coverage_rollup_test.go` (including `TestCoverageRollup_AtomicWriteAndConstantTimeVerify` preserved from the removed `rollup_sync_mesh_safety_test.go`), `distribution_channels_test.go`, `export_gate_test.go`, `community_repo_bootstrap_test.go`, `multiplatform_packaging_test.go`, `quickstart_smoke_test.go`, `tag_distribution_test.go`, and the new `surface_inventory_test.go`.
2. **Repository, Release, Docs, Onboarding, and CI Invariant Tests (49 files):**
   - Smoke and model discovery invariants (`model_federation_test.go`, invoked by `scripts/open-core/llm-community-discovery-smoke.sh`, `airgap_*_test.go`, `greenfield_quickstart_test.go`, `self_onboarding_test.go`, `zero_install_adoption_test.go`).
   - Release, packaging, container, and security invariants (`clean_repo_test.go`, `candidate_fixture_test.go`, `checkout_root_test.go`, `container_distribution_test.go`, `standalone_container_test.go`, `notarization_gate_test.go`, `openvex_attestation_test.go`, `release_*_test.go`, `security_sla_test.go`, `telemetry_anonymizer_test.go`, `teleology_antigaming_test.go`, `module_path_sync_test.go`).
   - Documentation, governance, SDK, and CI invariants (`ci_anti_idle_test.go`, `cli_manual_test.go`, `client_sdk_test.go`, `openapi_sdk_test.go`, `docs_portal_test.go`, `docs_quality_test.go`, `docs_quality_gate_test.go`, `glossary_discovery_docs_test.go`, `launch_docs_test.go`, `link_sentinel_test.go`, `readme_adoption_test.go`, `contributing_*_test.go`, `devcontainer*_test.go`, `github_action_done_gate_test.go`, `installer_completion_test.go`, `swarm_autopilot_test.go`, `workspace_projection_test.go`, `test_hygiene_cycle38_test.go`, `test_hygiene_normalization_test.go`, `defect_remediation_*_test.go`, `changelog_notes_test.go`, `community_templates_test.go`, `post_release_telemetry_test.go`).

### 4. Removed Zero-Caller Prototype Inventory

All 78 removed non-test prototype files and their 87 corresponding prototype-only test files fall into six unused domains:

- **Consensus, BFT & Distributed State (16 files):** `bft_consensus.go`, `bft_relay.go`, `byzantine_detector.go`, `byzantine_leader_election.go`, `crdt_convergence.go`, `merkle_dag_sync.go`, `partition_detector.go`, `partition_reconciler.go`, `peer_gossip.go`, `raft_leader.go`, `snapshot_sync.go`, `state_replication.go`, `transaction_journal.go`, `vector_clock.go`, `verification_mesh.go`, `bounded_history.go`.
- **Cryptographic Attestation & Privacy Prototypes (8 files):** `attestation.go`, `attestation_notary.go`, `audit_ledger.go`, `differential_privacy_gossip.go`, `privacy_guard.go`, `workload_attestation.go`, `zk_attestation.go`, `zk_proof_exchange.go`.
- **Telemetry, Webhook & Resolver Prototypes (9 files):** `distributed_tracing.go`, `gh_dispatch.go`, `pipeline_notify.go`, `pipeline_telemetry.go`, `repo_resolver_convergence.go`, `repo_resolver_issue_management.go`, `runway_governor.go`, `telemetry.go`, `webhook.go`.
- **Provider Mesh, Scheduling & Resource Prototypes (29 files):** `adapter_sandboxing.go`, `capability_negotiation.go`, `chaos_harness.go`, `circuit_breaker.go`, `cost_accounting.go`, `deadlock_detector.go`, `degradation_coordinator.go`, `dynamic_agent_synthesizer.go`, `dynamic_mesh.go`, `ecosystem_extensibility.go`, `egress_gateway.go`, `epistemic_bridge.go`, `federated_exchange.go`, `fleet_heartbeat.go`, `interceptor_pipeline.go`, `lock_lease.go`, `node_drain.go`, `provider_discovery.go`, `provider_eventmesh.go`, `provider_lifecycle.go`, `provider_metrics.go`, `provider_sharding.go`, `rate_limiter.go`, `resource_autoscaler.go`, `resource_governor.go`, `tenant_namespace.go`, `work_stealing.go`, `worker_supervisor.go`, `workflow_assembler.go`.
- **Semantic, Compaction & Local Tooling Prototypes (16 files):** `autocompletion.go`, `bundle_gate.go`, `cas_compactor.go`, `changelog.go`, `config.go`, `config_validation.go`, `doc_server.go`, `doctor.go`, `intent_ast.go`, `knowledge_pruner.go`, `plugin.go`, `semantic_dedup.go`, `semantic_matcher.go`, `semantic_router.go`, `shell_env.go`, `upgrade_daemon.go`.

Removed prototype tests include the 1:1 companion `*_test.go` files plus standalone prototype safety/coverage suites (`bft_epistemic_consttime_test.go`, `crdt_convergence_safety_test.go`, `doc_server_plugin_safety_test.go`, `merkle_state_consttime_test.go`, `release_coverage_extra_*_test.go`, `rollup_sync_mesh_safety_test.go`, `webhook_and_notify_safety_test.go`).

### 5. Fail-Closed Surface Inventory Regression Guard

`pkg/community/surface_inventory_test.go` locks the pruned production boundary against regression:

```mermaid
flowchart LR
    Scan["listCommunityProductionFiles()"] --> Validate["validateCommunityProductionSurface()"]
    Manifest["approvedCommunityProductionFiles (4 files, ceiling <= 10)"] --> Validate
    Validate -->|"exact match"| Pass["PASS (TestCommunityProductionSurfaceInventory)"]
    Validate -->|"unapproved / missing / > 10"| Fail["FAIL CLOSED (named violation error)"]
```

- `TestCommunityProductionSurfaceInventory` enumerates all non-test `.go` files in `pkg/community`, enforces the ceiling (`<= 10`), and asserts exact equality with the sorted four-file manifest (`cap_governor.go`, `coverage_rollup.go`, `distribution.go`, `export_gate.go`).
- `TestCommunityProductionSurfaceInventory_RejectsUnapprovedFile` exercises the negative adversarial boundary by verifying `validateCommunityProductionSurface` fails closed on a synthetic unapproved prototype file (`speculative_bft_proto.go`), on missing approved files, and on counts exceeding the ceiling.

---

## Consequences

- **Auditable package surface:** `pkg/community` non-test files drop from 82 to 4 (95% reduction), and total Go files drop from 226 to 62 (73% reduction), with zero broken external imports or API regressions.
- **Fail-closed regression resistance:** Any new non-test file added to `pkg/community` without updating the audited manifest and proving live external callers fails `TestCommunityProductionSurfaceInventory`.
- **Catalog and CEF parity:** `pkg/README.md` reflects `4+58` files for `pkg/community`, and both `F-ARCH-006` and `F-TST-010` move from `Intentionally deferred` to `Applied` in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md).

---

## Related Documents

- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`ADR_PACKAGE_README_CATALOG_DRIFT_DETECTION.md`](./ADR_PACKAGE_README_CATALOG_DRIFT_DETECTION.md)
- [`VERIFIABLE_DECOMPOSITION_SPINE.md`](./VERIFIABLE_DECOMPOSITION_SPINE.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
