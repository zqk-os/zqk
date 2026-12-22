# ADR: Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening

**Status**: Accepted  
**Date**: 2026-12-22  
**Scope**: `pkg/releasegate`, `pkg/testservices`, `pkg/mcp`, CEF `F-TST-007`

---

## Context

Permissive test binary stubs and unguarded nil dependencies can silently mask integration regressions or convert contract violations into runtime panics:

1. **Blind Exit-0 Cosign Stub (`pkg/releasegate/goreleaser_cosign_test.go`)**: Under CEF finding `F-TST-007`, the installer checksum-verification test used a permissive `fakeCosign` shell stub that unconditionally returned `exit 0`. It did not verify the `verify-blob` subcommand, flag syntax, file presence, cryptographic digest binding between `checksums.txt` and `.sig`, OIDC issuer, or certificate SAN identity matching against `scripts/install.sh` and `.github/workflows/release.yml`.
2. **Wildcard Exit-0 Mock Docker Stub (`pkg/testservices/testservices_service_docker_test.go`)**: The `setupMockDockerEnvironment` shell stub terminated its subcommand `case` statement with `*) exit 0`, causing any unexpected or newly introduced `docker` subcommand invocation to succeed silently instead of surfacing a test contract mismatch.
3. **Unguarded Nil `specLoader` in MCP `PermissionCache` (`pkg/mcp/permission_cache.go`)**: `(*PermissionCache).BuildPermissionCache` checked `secCtx == nil` but did not guard against a nil receiver (`pc == nil`) or an uninitialized `pc.specLoader == nil`, risking a nil-pointer dereference panic. In addition, the inactive-user branch discarded the error returned by `concurrency.RunInLockWithLogger`.

---

## Decision

All external-binary test stubs and permission-cache initialization paths MUST enforce **fail-closed contracts**:

### 1. Fail-Closed Cosign Stub & Release Identity Alignment (`pkg/releasegate/goreleaser_cosign_test.go`)

- **`writeFailClosedFakeCosign`**: Replaces the permissive `exit 0` stub with a strict shell verifier that:
  - Enforces the `verify-blob` subcommand and rejects unknown or malformed flags with exit code `2`.
  - Verifies target (`checksums.txt`), `--signature` (`.sig`), and `--certificate` (`.pem`) file existence and non-emptiness.
  - Computes the SHA-256 digest of the target file and compares it against the expected digest in `.sig`, failing with exit code `1` on tampered blobs.
  - Enforces `--certificate-oidc-issuer` equality against `https://token.actions.githubusercontent.com` and matches `--certificate-identity-regexp` against the simulated certificate SAN identity supplied via `TEST_COSIGN_CERT_IDENTITY`.
- **Negative & Operational Proof Subtests (`verifyChecksumsSignatureFailClosedSubtests`)**: Verifies fail-closed behavior for missing `.pem`, missing `.sig`, tampered checksums, mismatched OIDC identities, missing `cosign` binary under `ZQK_REQUIRE_COSIGN=1`, invalid subcommands/flags, and passing verification for valid tag (`refs/tags/v*`) and `refs/heads/main` release identities.
- **Workflow-to-Installer Contract Test (`verifyReleaseWorkflowInstallerIdentityAlignment`)**: Parses `.github/workflows/release.yml` and `scripts/install.sh` to assert that workflow release triggers (`push.tags: v*`, `workflow_dispatch` restricted to `refs/heads/main`, SemVer tag validation) stay strictly aligned with the installer's `--certificate-identity-regexp`.

### 2. Fail-Closed Mock Docker Subcommand Dispatch (`pkg/testservices/testservices_service_docker_test.go`)

- Replaces the wildcard `*) exit 0` catch-all in `setupMockDockerEnvironment` with an explicit diagnostic (`unexpected mock docker subcommand: $*` on stderr) and `exit 2`.
- Adds `TestMockDockerEnvironment_UnknownSubcommandFailsClosed` covering unknown subcommands (`exec`), unhandled subcommands (`inspect`), and empty invocations to prove exit code `2` fail-closed behavior.

### 3. MCP `PermissionCache` Nil-Guards & Lock Error Propagation (`pkg/mcp/permission_cache.go`, `pkg/mcp/permission_cache_test.go`)

- Adds explicit fail-closed guards at the entry of `(*PermissionCache).BuildPermissionCache`:
  - `pc == nil` returns `"permission cache is required"`.
  - `pc.specLoader == nil` returns `"spec loader is required"`.
- Propagates the error returned by `concurrency.RunInLockWithLogger` on the inactive-user path instead of discarding it with `_ =`.
- Adds `TestBuildPermissionCache_NilGuardsAndOperationalProof` proving fail-closed errors for nil receiver, nil `specLoader`, and nil `SecurityContext`, plus active-to-inactive lifecycle verification with a valid loader.

---

## Verification

- `go test -race ./pkg/releasegate/... ./pkg/testservices/... ./pkg/mcp/...`: PASS (zero data races).
- `golangci-lint`: 0 issues across modified packages.
- `zqk-vet` (including `zqk-vet --suite docs`): 0 errors, 0 warnings.
- `scripts/open-core/check-public-release-payload.sh`: PASS.

---

## Consequences

- **Positive**: Regressions in installer signature verification, release workflow OIDC identity regexes, Docker CLI wrapper subcommands, or `PermissionCache` initialization fail immediately and deterministically rather than passing vacuously or panicking at runtime.
- **Trade-off**: Introducing new `docker` or `cosign` CLI invocations in production code now requires updating the corresponding fail-closed test stub contract explicitly, which is the intended guardrail against unverified command drift.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [ADR: Test Resource Governance & Fork-Bomb Prevention](./ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md)
- [Fail-Closed Error Propagation](./FAIL_CLOSED_ERROR_PROPAGATION.md)
- [Fail-Closed Panic Resilience](./FAIL_CLOSED_PANIC_RESILIENCE.md)
