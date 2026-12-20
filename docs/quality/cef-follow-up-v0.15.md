# CEF follow-up inventory for v0.15

Source run: `docs/quality/cef-runs/2026-12-18-POST-HARDENING-V020` (CEF 0.2.0, remesure freeze `d22ec2d2ccb469121947dd303c1d87bfbca73719`).
Baseline inventory: `docs/quality/cef-runs/2026-12-16-HARDENING-AUDIT/findings.jsonl`, 114 accepted findings.
Backlog item: `BLI-1797744025568468000-c58ddf02`. Plan: `PRI-1797743975437960000-215aebf2`.

The post-hardening handoff lists 20 closed driver families and no accepted or waived findings. The other 94 baseline findings are classified below against branch `task/BLI-1797744025568468000-c58ddf02`, based on release commit `332f8a2a9`.

The remesure raised the envelope minimum from 1 to 3, below the historical launch floor of 4.5. This inventory records dispositions; it does not claim a new score.

Dispositions:

- **Applied**: the recommendation is implemented on this branch, either before this follow-up or by this follow-up.
- **Still open**: the issue remains and is a bounded follow-up that this change did not complete.
- **Intentionally deferred**: the recommendation is a broad refactor, migration, or behavior change that is too large or risky for this release cut.

## Summary

| Disposition | Count |
| --- | ---: |
| Applied | 52 |
| Still open | 23 |
| Intentionally deferred | 39 |
| Total | 114 |

## Inventory

| ID | Recommendation | Disposition | Evidence |
| --- | --- | --- | --- |
| F-ARCH-001 | Move UI data queries out of `cmd/zqk` dependencies and split oversized TUI files | Intentionally deferred | `pkg/tui` no longer imports `cmd/zqk`, but `pkg/tui/model.go` is still 2,466 lines. Splitting the TUI is a structural change beyond this release cut. |
| F-ARCH-002 | Remove the `pkg/storage` import of `pkg/primaryorch` | Applied | `pkg/storage/object_storage_file.go` states there is no upward `pkg/storage -> pkg/primaryorch` import, and no production import remains. |
| F-ARCH-003 | Split `cmd/zqk/system` and `cmd/zqk/app/root.go` into service packages | Intentionally deferred | Monolithic command packages remain. Decomposition changes package boundaries across initialization and sync. |
| F-ARCH-004 | Make command specifications the single source of truth and partition generated builders | Intentionally deferred | `pkg/cli/bldr_cli_cmd_v1` still contains 941 files, including hand-written builders. The new object-create spec follows the generated path, but repository-wide consolidation is deferred. |
| F-ARCH-005 | Consolidate enum micro-packages into domain packages | Intentionally deferred | Enum definitions remain distributed across legacy micro-packages. Migration touches generated code across the repository. |
| F-ARCH-006 | Split or quarantine `pkg/community` | Intentionally deferred | `pkg/community` still has 82 non-test Go files. Removing or relocating them needs a dependency review. |
| F-ARCH-007 | Introduce one vendor-capability registry | Intentionally deferred | Vendor-specific logic remains in orchestration and agent code. A registry migration changes host adapters. |
| F-ARCH-008 | Replace `any` fields in `pkg/mcp.Server` with typed interfaces | Intentionally deferred | `pkg/mcp.Server` still uses type-erased fields to avoid import cycles. |
| F-ARCH-009 | Consolidate observer stream schemas and duplicate path helper | Intentionally deferred | `StreamEvent` and `StreamEventRecord` both remain, and `pkg/observer/stream_interpreter.go` still defines `StreamObserverEventsPath`. |
| F-ARCH-010 | Align the default persona skill reference and consolidate skill seeds | Applied | `scripts/default_personas/stream_interpreter.yaml` now references `ASK-COMMUNITY-ZQK-EXPERT`, matching `scripts/default_agent_skills/zqk_expert.yaml`. The embedded fallback in `cmd/zqk/system/init_default_agent_seating.go` uses the same ID. The bootstrap archive contains the aligned persona. |
| F-SEC-001 | Require cryptographic proof for MCP authentication and loopback adapters | Applied | Closed in the post-hardening handoff. Keystore authentication requires credential proof, and loopback adapters require token verification. |
| F-SEC-002 | Restrict MCP external file tools to the sandbox and bound chunk size | Applied | `pkg/mcp/tools_external.go` resolves signed-URL and chunk paths with `resolveSandboxPath`, applies the credential read denylist, and rejects chunk sizes above 4 MiB. Tests cover paths outside the sandbox, oversized chunks, and keystore reads. Capability permission gating was not added; sandbox and denylist enforcement address the file access. |
| F-SEC-003 | Prevent production authentication bypass through test environment flags | Applied | Closed in the post-hardening handoff. The bypass is limited to test execution. |
| F-SEC-004 | Execute sandbox commands without a shell and reject arbitrary executables | Applied | Closed in the post-hardening handoff. Sandbox execution avoids shell invocation and refuses interpreters, shells, and `make`. |
| F-SEC-005 | Require admin authorization for observer agent registration | Applied | Closed in the post-hardening handoff. Registration reports that an admin role is required. |
| F-SEC-006 | Verify environment-supplied license tokens | Applied | `pkg/entitlements/entitlements.go` verifies `ZQK_LICENSE_KEY` with the Ed25519 validator and keeps `CommunityChecker` when verification fails. `TestCheckEvolveEntitlement_RejectsUnverifiedKey` covers an unverified value. |
| F-SEC-007 | Block workspace tool reads of signing keys and seat secrets | Applied | Closed in the post-hardening handoff. The read denylist covers credentials, keystore, and seating paths. |
| F-SEC-008 | Replace wildcard permissions on the default swarm worker account | Still open | `pkg/authcred/account_rbac.go` still grants `Permissions: []string{"*"}` to the default swarm worker account. Narrowing it changes worker authorization and needs a permission inventory. |
| F-SEC-009 | Replace global gosec exclusions and cap decompression | Still open | `.golangci.yml` still excludes G104, G110, and other gosec rules globally. |
| F-SEC-010 | Remove the feed API `example.com` host exception and restrict forwarded-host trust | Still open | `pkg/agentfeed/httpapi/server.go` still accepts the host `example.com`. |
| F-SUP-001 | Complete NOTICE dependency and copyright entries | Applied | `NOTICE` lists the direct dependencies, includes `github.com/mattn/go-runewidth`, and corrects upstream copyright attributions. |
| F-SUP-002 | Pin GitHub Actions to commit SHAs | Applied | External `uses:` references in `.github/workflows/*.yml` use 40-character commit SHAs with version comments. `.github/workflows/actions.lock` records the same references. |
| F-SUP-003 | Pin container images, the llama.cpp checkout, and release tools | Applied | `Dockerfile.standalone` and `Dockerfile.community` pin base images by digest. `Dockerfile.standalone` fetches llama.cpp commit `cd2112da81ab533ee19315bb1dc94c128f368a44`. CI installs `govulncheck@v1.9.0`, and the release workflow uses GoReleaser `v2.9.0`. |
| F-SUP-004 | Accept workflow-dispatch release identities in Cosign verification | Applied | `install.sh` and `README.md` accept release workflow identities under `refs/tags/v...` and `refs/heads/main`. |
| F-SUP-005 | Remove static OpenVEX assertions, align packaging, and stop swallowing release errors | Still open | `scripts/generate-openvex.sh` still defaults to `v2.7.0` and lists fixed CVEs. `.goreleaser.yaml` still runs `go mod tidy`. `.github/workflows/release.yml` still uses `|| echo` for release asset and docs portal steps. |
| F-SUP-006 | Run secret scanning without a license, restore disabled linters, and verify the lint action | Still open | The secret scan runs `scripts/scan-secrets.sh` when `GITLEAKS_LICENSE` is absent. The golangci-lint action now uses `verify: true`. `.golangci.yml` still disables nilerr, staticcheck, ineffassign, and unused. An uncapped run of those four linters reported 1,770 issues: staticcheck 906, unused 569, nilerr 277, ineffassign 18. Enabling them would fail the lint gate until those issues are fixed. The configured lint run reports 0 issues. |
| F-SUP-007 | Untrack agent runtime state and bytecode, ignore caches, and align hook templates | Applied | `.zqk/agent-runtime/agent_chat_channel.json`, `.zqk/agent-runtime/agent_idle_store.json`, and `scripts/open-core/__pycache__/generate_code_readme_index.cpython-315.pyc` are removed from the index. `.gitignore` and `cmd/zqk/system/init.go` ignore `__pycache__/`, `*.pyc`, and `*.pyo`, and no longer unignore the runtime files. `tools/git-hooks/pre-commit` and `scripts/git-hooks/pre-commit` match the built-in pre-commit template. |
| F-SUP-008 | Preserve SBOM artifacts on cache hits and attest release SBOMs | Applied | `.github/workflows/sbom.yml` caches `sbom.spdx.json` with the pass receipt and uploads it when the file is present. `.github/workflows/release.yml` includes `dist/*.spdx.json` in build provenance subjects, matching the SBOM output declared in `.goreleaser.yaml`. |
| F-SUP-009 | Fail download errors, warn when Cosign is absent, and keep the bootstrap archive consistent | Applied | `README.md` and `install.sh` use `curl -fsSL`. `install.sh` warns when Cosign is unavailable and verification is skipped; `ZQK_REQUIRE_COSIGN=1` still fails closed. `make bootstrap-archive` produced an archive containing the current object-create specification, and a second build produced identical bytes. |
| F-CONC-001 | Synchronize IO queue access | Applied | Closed in the post-hardening handoff. |
| F-CONC-002 | Isolate MCP connection state and synchronize shared server fields | Applied | Closed in the post-hardening handoff. |
| F-CONC-003 | Lock observer stream writes and detect pruned cursor offsets | Intentionally deferred | Observer stream locking and cursor generation tracking change cross-process file coordination. |
| F-CONC-004 | Prevent stale overseer exit monitors from overwriting restarted processes | Applied | Closed in the post-hardening handoff. |
| F-CONC-005 | Remove the flock unlink race | Applied | Closed in the post-hardening handoff. |
| F-CONC-006 | Lock peer acknowledgement state across processes | Intentionally deferred | Peer acknowledgement persistence needs cross-process locking and idempotency changes. |
| F-CONC-007 | Keep scheduler execution state on live jobs and reserve conflicts atomically | Intentionally deferred | Scheduler snapshot and conflict reservation changes affect job execution semantics. |
| F-CONC-008 | Fix operation status locking and cancellable message queue sends | Intentionally deferred | Queue locking changes require race-tested concurrency review. |
| F-CONC-009 | Make race tests required across concurrency-sensitive packages | Still open | `.github/workflows/ci.yml` runs `go test -race` in the hot-package job, which does not cover every concurrency-sensitive package. |
| F-CONC-010 | Remove scheduler lock-order deadlocks and races | Applied | Closed in the post-hardening handoff. |
| F-CONC-011 | Avoid signaling a process group after it has been reaped | Applied | Closed in the post-hardening handoff. A reaped flag guards the killer. |
| F-CONC-012 | Avoid blocking queue sends while holding the send lock | Applied | Closed in the post-hardening handoff. |
| F-CONC-013 | Fix subscriber pool and failure detector lifecycle races | Intentionally deferred | Lifecycle synchronization changes span callback and membership components. |
| F-CONC-014 | Fix callback listener shutdown, activity cache races, and worker pool restart | Intentionally deferred | Scheduler lifecycle changes require dedicated concurrency tests. |
| F-CONC-015 | Let storage drains finish before the exit watchdog terminates the process | Intentionally deferred | Exit watchdog timing affects shutdown of storage and CAS drains. |
| F-REL-001 | Preserve observer cursors across stream compaction | Intentionally deferred | Cursor recovery depends on the observer stream locking work in F-CONC-003. |
| F-REL-002 | Check compaction boundaries during WAL replay | Still open | WAL replay still lacks a verified compaction-boundary fallback. |
| F-REL-004 | Check for a nil compressed snapshot before reading its data | Applied | `pkg/storage/compressed_snapshot_codec.go` returns an error when the snapshot is nil before accessing `cs.Data`. `TestCalculateChecksumNilSnapshot` covers this. |
| F-REL-005 | Serialize dead-letter queue updates | Applied | Dead-letter queue operations use a lock. |
| F-REL-006 | Compensate partial rollback failures and use unique temporary files | Applied | Rollback compensation is present. |
| F-REL-007 | Roll back partial transaction commits | Intentionally deferred | Transaction rollback changes storage semantics for all transaction callers. |
| F-REL-008 | Write compacted change journal artifacts durably and verify checksums | Applied | `pkg/storage/change_journal_compaction.go` writes artifacts with `fileutil.WriteDurableSecureFile`, and `ReadCompactedChangeJournalArtifact` compares the stored checksum in constant time. `TestReadCompactedChangeJournalArtifactRejectsChecksumMismatch` covers a mismatch. |
| F-REL-009 | Preserve old CAS blobs when index updates time out | Still open | Index timeout handling still needs a synchronous fallback or rollback. |
| F-REL-010 | Return launchctl and trait parsing errors | Still open | Launch agent status still treats a failed `launchctl list` as a clean result. |
| F-REL-011 | Sync stream segments before committing the chain tip | Applied | `pkg/storage/stream_storage.go` calls `f.Sync()` before closing the segment and before `commitStreamChainTip`. |
| F-OBS-001 | Report unknown doctor checks and probe MCP | Applied | Closed in the post-hardening handoff. |
| F-OBS-002 | Honor output format in scheduler health checks | Applied | Closed in the post-hardening handoff. The health check uses format output. |
| F-OBS-003 | Wire observability recorders and health monitors into production | Intentionally deferred | Wiring or removing observability facades changes production telemetry. |
| F-OBS-004 | Preserve logger fields and sanitize log values | Applied | `routerLogger.WithFields` returns a wrapper that carries fields. |
| F-OBS-005 | Consolidate trace propagation and correct telemetry status | Still open | `pkg/telemetry/daemon.go` still reports a hardcoded `healthy` status. |
| F-OBS-006 | Correct runbook paths | Applied | Scheduler PID references use `.zqk/scheduler/scheduler.pid`. Scheduler logs use `.zqk/logs/scheduler/*/*.log`. Lock references use `.zqk/state/daemon_locks/`. CAS quarantine references use `.zqk/system-health/quarantine/`. |
| F-OBS-007 | Bound command metric cardinality and coordinate metric writes | Intentionally deferred | Metrics storage changes need cardinality and concurrency design. |
| F-OBS-008 | Move audit WAL writes outside the read lock and implement metrics export | Intentionally deferred | Audit stream persistence and export changes affect event delivery. |
| F-OBS-009 | Remove fabricated TUI health telemetry | Applied | Closed in the post-hardening handoff. |
| F-OBS-010 | Preserve time-series delta baselines | Applied | Closed in the post-hardening handoff. |
| F-PERF-001 | Skip reverse-reference index writes when unchanged | Intentionally deferred | Persistence optimization needs dirty-state tracking across index mutations. |
| F-PERF-002 | Use the CAS blob cache and reduce read locking | Intentionally deferred | CAS read-path optimization changes caching and locking. |
| F-PERF-003 | Amortize observer stream pruning | Intentionally deferred | `pkg/observer/stream_tee.go` still prunes when `lineCount > maxEvents`. Rotation changes interact with cursor handling. |
| F-PERF-004 | Avoid rewriting command metrics on every invocation | Intentionally deferred | Metrics persistence redesign is deferred with F-OBS-007. |
| F-PERF-005 | Reduce CLI startup imports and initialization | Intentionally deferred | Startup dependency reduction is a broad refactor. |
| F-PERF-006 | Index passive test sweep matching | Intentionally deferred | Sweep indexing changes scheduler matching logic. |
| F-PERF-007 | Optimize trigram candidate filtering | Intentionally deferred | Search index optimization needs performance validation. |
| F-PERF-008 | Reuse repository scans in vet hygiene checks | Intentionally deferred | Hygiene runner restructuring spans multiple checks. |
| F-PERF-009 | Build reverse-reference maps without per-edge locks | Intentionally deferred | Index construction changes concurrency behavior. |
| F-PERF-010 | Avoid deep cloning during snapshot checksum calculation | Intentionally deferred | Checksum optimization must preserve existing checksum values. |
| F-CQ-001 | Re-enable disabled linters | Still open | `.golangci.yml` disables nilerr, staticcheck, ineffassign, and unused. The 1,770 findings listed under F-SUP-006 remain. The linters were left disabled so the gate was not weakened with new exclusions. |
| F-CQ-002 | Remove ineffectual assignments | Still open | The uncapped lint run reports 18 ineffassign issues. |
| F-CQ-003 | Propagate suppressed errors | Still open | The uncapped lint run reports 277 nilerr issues. |
| F-CQ-004 | Check ignored errors | Still open | Error-check exemptions and ignored close errors remain. |
| F-CQ-005 | Move the candidate fixture out of production code | Applied | `pkg/community/candidate_fixture.go` was removed. Its helpers now live in `pkg/community/candidate_fixture_test.go`. Focused community tests passed. |
| F-CQ-006 | Implement or reject placeholder snapshot handlers and log rotation | Still open | `pkg/objects/snapable_config.go` and `pkg/logging/rolling_writer.go` still contain TODO placeholders. |
| F-CQ-007 | Consolidate duplicated helpers | Intentionally deferred | Deduplication spans LLM setup, truncation, and broker parsing. |
| F-CQ-008 | Remove unused symbols | Still open | The uncapped lint run reports 569 unused issues. |
| F-CQ-009 | Replace empty error branches and audit nolint directives | Intentionally deferred | The volume of suppressions needs case-by-case review. |
| F-CQ-010 | Enable the file utility hygiene gate | Intentionally deferred | `config/gates.yaml` keeps `check_fileutil_hygiene: false`. Enabling it requires migrating test file operations. |
| F-CQ-011 | Split large files and functions | Intentionally deferred | File decomposition is a structural refactor. |
| F-CQ-012 | Replace deprecated logger calls | Still open | Production command paths still call `logging.GetLogger()`. |
| F-TST-001 | Prevent cached CI runs from reducing to a smoke test | Applied | Closed in the post-hardening handoff. |
| F-TST-002 | Include omitted packages in the CI unit matrix | Applied | Closed in the post-hardening handoff. |
| F-TST-003 | Stop injecting authentication bypass into test subprocesses | Still open | Scheduler integration tests still append `ZQK_TEST_BYPASS_AUTH=1`. |
| F-TST-004 | Require execution evidence for VDS passes | Applied | Closed in the post-hardening handoff. |
| F-TST-005 | Fail unbound or missing test cases | Still open | `pkg/testrunner/testrunner.go` still emits `echo 'Verifying %s'` for fallback verification. |
| F-TST-006 | Run skipped tests outside short mode and expand race coverage | Applied | Closed in the post-hardening handoff. Race coverage breadth remains tracked under F-CONC-009. |
| F-TST-007 | Replace permissive test binary stubs | Intentionally deferred | Stub replacement spans many test files. |
| F-TST-008 | Replace error-conditioned test skips with failures | Intentionally deferred | Skip migration spans hundreds of call sites. |
| F-TST-009 | Enforce coverage thresholds and test error checks | Still open | Coverage rollup supports `-fail-below-threshold`, but CI does not require it. Test files remain exempt from errcheck and gosec. |
| F-TST-010 | Remove tests for unused community code | Intentionally deferred | Depends on the `pkg/community` restructuring in F-ARCH-006. |
| F-TST-011 | Replace sleep-based test synchronization | Intentionally deferred | Sleep migration spans a large test suite. |
| F-UX-001 | Emit structured dashboard output for machine formats | Applied | `zqk test dashboard --format json` and `zqk system dashboard --format json` return JSON without ANSI escapes. YAML output is structured as well. |
| F-UX-003 | Count built-in hook template drift in sync output | Applied | `cmd/zqk/sync/hooks.go` counts template drift messages as `pre-commit` being out of sync. `zqk sync all --dry-run` reports `hooks out of sync: 1`. |
| F-UX-004 | Require explicit application before agent onboarding writes | Still open | `zqk system agent-onboard` offers `--dry-run` and `--detect-only`, and has no `--apply` flag. Default execution still writes workspace files. |
| F-UX-005 | Correct object-create help examples and escaped field descriptions | Applied | `.zqk/cli/specs/object/create_command.yaml` defines examples using `%s object create backlog_item`. The generated builder matches repeated generation. `zqk object create --help` shows `zqk object create backlog_item`. Field descriptions render quoted text without backslashes, for example `Actual effort expended (e.g., "5.2 days", "32 hours").` |
| F-UX-006 | Align `zqk new` help with draft-plane persistence | Applied | `pkg/cli/bldr_cli_cmd_v1/new_command_builder.go` and `new_root_command_builder.go` state that kind commands mint the object onto the draft plane. These builders have no generated-file header and no root specification under `.zqk/cli/specs/new`, so the text was edited in the builders. |
| F-UX-007 | Reduce top-level command and onboarding entrypoint sprawl | Intentionally deferred | Command curation changes the public command surface. |
| F-UX-008 | Separate TUI help and inbox actions from overloaded keys | Still open | `?` still cycles profiles, and `r` on the swarm tab still responds to inbox items. |
| F-UX-009 | Apply consistent scrolling across TUI tabs | Still open | Scroll offsets still apply only to selected tabs. |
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

- `go build -o /tmp/cef-bin/zqk ./cmd/zqk`: passed.
- Focused tests passed for `pkg/cli`, `cmd/zqk/test`, `pkg/storage`, `pkg/mcp`, `pkg/entitlements`, `cmd/zqk/object`, `cmd/zqk/sync`, `pkg/community`, and `cmd/zqk/docman`.
- The full `pkg/community` suite timed out after 10 minutes in `TestAirgapReproBuild_BoundaryAndErrorHandling` while another race-test run was active. The focused community tests passed.
- Command builder generation ran twice from `.zqk/cli/specs`. Both outputs matched, and the generated object-create builder matched the committed file. All 552 generated files matched the committed copies where both exist.
- `golangci-lint run --config=.golangci.yml ./...`: 0 issues.
- `zqk docman verify`: 712 passed, 0 drifted.
