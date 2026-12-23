# ADR: Stdio MCP Account Verification and End-to-End RBAC Session Binding

## Status

Accepted

## Context

Prior to this change, two privilege-escalation gaps existed along the MCP authentication and CLI-bridge execution boundary:

1. **Unverified local stdio account claims:** In single-client stdio mode (`!multiClient`), `handleAuthenticationFlow` accepted `capabilities.account_id`, `ZQK_MCP_ACCOUNT_ID`, or agent-registry mappings without checking that a non-system account existed as an active, non-revoked, RBAC-ready account in the project Content-Addressable Storage (CAS). `extractClientInfoWithEnvFallback` also copied client-supplied `capabilities.roles` and `capabilities.permissions` into `clientInfo`, allowing unverified claims to influence initialization and expose tools before failing closed.
2. **Host-credential elevation across CLI-bridged tool calls:** Both MCP execution paths lost the authenticated session `SecurityContext` before reaching `cmd/zqk/app/auth_middleware.go`:
   - The in-process runner (`newInProcessCLIRunner`) replaced the incoming context with a bare `pkgctx.NewSystemContext()`, discarding the session `SecurityContext` (and `workflowExecContext` did the same for `HandleSystemStatus` and workflow tools).
   - The subprocess CLI bridge exported `ZQK_MCP_ACCOUNT_ID`, `ZQK_MCP_ROLES`, and `ZQK_MCP_PERMISSIONS`, which `AuthMiddleware` ignored while falling back to the host's `.zqk/credentials` (`ACC-SYSTEM`, `admin`, `write_star: true`). This affected both local stdio and remote mTLS TCP sessions.

## Decision

### 1. Local Stdio Trust Boundary and CAS Account Verification

- Untrusted `capabilities.roles` and `capabilities.permissions` are never extracted in `extractClientInfoWithEnvFallback` and are unconditionally deleted at entry to `handleAuthenticationFlow` across all transport modes.
- On local single-client stdio, claiming `ACC-SYSTEM` (exact match only, never prefix) requires host-side trust: `ZQK_MCP_ACCOUNT_ID=ACC-SYSTEM` from the spawning environment, a valid `.zqk/mcp/stdio.token`, an exact `trusted_stdio_clients` / built-in IDE match, or a system client ID prefix. Untrusted clients claiming `capabilities.account_id="ACC-SYSTEM"` fail closed with `Unauthenticated`.
- When the workspace has an initialized CAS account store (`.account.index`, `.zqk/process/accounts`, or `.zqk/process`), any non-system stdio account claim (including session-object account references) must resolve via `s.loadAccountObject` to an object that:
  - has `kind` empty or `account`,
  - has `status == active` and `revoked != true`, and
  - is RBAC-ready (at least one role, plus either a `persona_ref` or the scoped non-admin `ROL-AGENT-SEAT` role checked via `authcred.PersonaLessAgentSeatAllowed`).
- Authoritative roles and permissions are loaded strictly from CAS role definitions (`authcred.PermissionsForAssignedRoles`, falling back to account permissions only when role definitions return none) and replace any registry or caller values.
- Uninitialized empty directories without CAS account stores preserve lightweight unit-test harness behavior while still stripping client-claimed roles and permissions.

### 2. Cryptographic End-to-End Session Binding Across CLI Bridges

#### In-Process CLI Runner Path

- `workflowExecContext` preserves `mcpConnectionState` and the caller's effective `SecurityContext`.
- `Server.effectiveSecurityContext` prioritizes explicit `WithDelegatedSecurityContext` contexts and authenticated per-connection (`mcpConnectionState`) or single-client server session contexts ahead of ambient `NewSystemContext()` defaults on serve lifecycles.
- `executeCLICommandWithContextForServer` binds `pkgctx.WithDelegatedSecurityContext(ctx, secCtx)` before invoking `InProcessCLIRunner`.
- `newInProcessCLIRunner` preserves the explicit `pkgctx.WithDelegatedSecurityContext` marker and `SecurityContext` on the detached execution context instead of replacing it with a bare system context.
- `AuthMiddleware` honors a `SecurityContext` only when `pkgctx.HasDelegatedSecurityContext(ctx)` is true (ambient defaults from `NewSystemContext()` never carry this marker and still undergo full delegation/credential authentication), without re-reading `.zqk/credentials` or overwriting ambient `.zqk/state/identity_status.json`.

#### Subprocess CLI Bridge Path

- `pkg/authcred/mcp_delegation.go` defines a domain-separated HMAC-SHA256 delegation proof (`zqkdel.v1.<payload_b64>.<sig_b64>`), signed with the workstation's out-of-tree signing key (`$HOME/.zqk/keystore/cred_signing.key`).
- Domain separation (`zqkdel.v1.` vs `zqkcred.v1.`) ensures credential envelopes and delegation proofs cannot be substituted for one another.
- Delegation proofs carry `account_id`, `roles`, `permissions`, `persona_ref`, `project_id`, `project_root_hash`, `parent_pid`, `issued_at`, and a mandatory bounded expiry (`DefaultMCPDelegationTTL = 5m`, `MaxMCPDelegationTTL = 15m`).
- `buildCommandEnvironment` scrubs inherited `ZQK_MCP_*`, `ZQK_API_KEY`, `ZQK_SESSION_ID`, and `ZQK_PARENT_PID` variables, attaches a fresh signed `ZQK_MCP_DELEGATION_TOKEN`, and fails closed if signing fails.
- In `AuthMiddleware`, whenever `ZQK_MCP_DELEGATION_TOKEN` or `ZQK_MCP_ACCOUNT_ID` is set:
  - Missing, tampered, expired, unbound, or cross-project delegation tokens fail closed without falling back to `.zqk/credentials`.
  - Any mismatch between `ZQK_MCP_ACCOUNT_ID` and the token's `account_id` fails closed.
  - The middleware re-resolves authoritative CAS RBAC via `resolveSecurityContext(projectRoot, delegatedRef)` rather than trusting environment role strings.
- `identityStatusForStatus` reports `cmd.Context()`'s bound `SecurityContext` directly and skips updating ambient `.zqk/state/identity_status.json` under the `mcp` profile so delegated sessions never race on host status files.

### 3. Defense-in-Depth Write Authorization

- `handleToolCallWithContext` enforces `hasAnyWritePermission(secCtx)` for `write_file`, `write_code`, and likely-write CLI-bridged commands whenever no config disables write enforcement (`cfg == nil || cfg.MCPServer.Security.RequireWritePermission`).
- `HandleMutateZQL` checks `hasAnyWritePermission` and propagates the effective `SecurityContext` onto the executor context.
- `HandleCreateObjectInteractive` fails closed when `effectiveSecurityContext(ctx)` is nil or lacks write permission instead of defaulting to `NewSystemSecurityContext()`.

## Consequences

- Nonexistent, inactive, revoked, and non-RBAC-ready stdio account claims are rejected before `initialize` completes or tools are exposed.
- Both in-process and subprocess CLI-bridged tool calls (for local stdio and remote mTLS TCP sessions) execute strictly under the authenticated session's CAS-derived `SecurityContext`.
- Direct CLI invocations setting `ZQK_MCP_ACCOUNT_ID` without a valid signed `ZQK_MCP_DELEGATION_TOKEN` fail closed and cannot spoof `ACC-SYSTEM` or any other account.
- Subprocess execution requires access to the workstation signing key (`$HOME/.zqk/keystore/cred_signing.key`), matching the existing signed `.zqk/credentials` trust boundary.

## Verification

- `pkg/authcred/mcp_delegation_test.go`: unit coverage for signing, verification, tampering, expiration, missing key, cross-project replay, and domain separation.
- `cmd/zqk/mcp/stdio_rbac_binding_test.go` (`TestMCPStdioAccountVerificationAndRBACBinding`) with `cmd/zqk/mcp/stdio_rbac_mtls_helper_test.go`: end-to-end Three-Fold Proof against a real built `zqk` binary covering nonexistent/inactive/untrusted-system rejection, non-admin `zqk_system_status` binding across stdio in-process, subprocess CLI bridge, and mTLS TCP sessions, role/permission claim stripping, unauthorized write denial, and `ZQK_MCP_ACCOUNT_ID` spoofing rejection.
- `cmd/zqk/app/auth_middleware_delegation_test.go`: unit coverage for in-process `SecurityContext` binding, verified signed delegation tokens, missing token fail-closed behavior, and mismatched/tampered token rejection.
