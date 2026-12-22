# ADR: Typed Contracts for `pkg/mcp.Server`

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/mcp/server.go`, `pkg/mcp` CLI bridge and access-control paths, `cmd/zqk` MCP host wiring
- **Finding:** CEF `F-ARCH-008` (`docs/quality/cef-follow-up-v0.15.md`)

---

## Context

`pkg/mcp.Server` previously stored four core runtime dependencies as type-erased `any` fields:

- `secCtx` (expected `*pkgctx.SecurityContext`)
- `rootCommand` (expected `*cobra.Command`)
- `permissionCache` (expected `*PermissionCache`)
- `specAccessControl` (expected `*SpecAccessControl`)

These fields were originally type-erased to hedge against perceived package import cycles. In practice, that erasure created concrete engineering and security risks:

1. **Runtime-only type safety:** Callers and internal methods relied on scattered `.(...)` type assertions, allowing nil or mismatched values to compile cleanly and fail only at runtime.
2. **Inconsistent synchronization:** `permissionCache` and `specAccessControl` lacked dedicated lock-guarded getters and setters, exposing concurrent multi-client reads and writes to data races.
3. **Unnecessary abstraction debt:** `pkg/mcp` already depended directly on `pkg/context` and `github.com/spf13/cobra`, and both `PermissionCache` and `SpecAccessControl` are declared inside `pkg/mcp` itself. None of the four types introduced an import cycle.

CEF finding `F-ARCH-008` flagged these type-erased fields for replacement with explicit typed contracts.

---

## Decision

### 1. Replace Type-Erased Fields with Concrete Typed Contracts

`pkg/mcp.Server` declares explicit, compile-time-checked types and synchronized accessors for all four dependencies:

| Field | Typed Contract | Synchronization | Typed Accessors |
| :--- | :--- | :--- | :--- |
| `secCtx` | `*pkgctx.SecurityContext` | `secCtxMu sync.RWMutex` | `GetSecurityContext()`, `SetSecurityContext(*pkgctx.SecurityContext)` |
| `rootCommand` | `*cobra.Command` | `rootCommandMu sync.RWMutex` | `GetRootCommand()`, `SetRootCommand(*cobra.Command)` |
| `permissionCache` | `*PermissionCache` | `accessControlMu sync.RWMutex` | `GetPermissionCache()`, `SetPermissionCache(*PermissionCache)` |
| `specAccessControl` | `*SpecAccessControl` | `accessControlMu sync.RWMutex` | `GetSpecAccessControl()`, `SetSpecAccessControl(*SpecAccessControl)` |

Key invariants:

- **Thread-safe accessors:** All getters acquire `RLock()` and all setters acquire `Lock()`. `resolveCanonicalFlagKey` acquires `rootCommandMu.Lock()` around `rootCommand.Find(...)` because `cobra.Command.Find` lazily mutates parent flag sets.
- **Nil-receiver safety:** Calling any typed getter (`GetRootCommand`, `GetSecurityContext`, `GetPermissionCache`, `GetSpecAccessControl`) on a nil `*Server` returns `nil` without panicking.
- **Zero import cycles:** `pkg/mcp` depends downward on `pkg/context` and `github.com/spf13/cobra`, and internally on `PermissionCache` and `SpecAccessControl`. Upward host concerns remain decoupled via `StorageProvider` and `InProcessCLIRunner`.

```mermaid
flowchart TD
    Host["cmd/zqk Host Wiring"] --> Server["pkg/mcp.Server"]
    Server -->|"secCtx (secCtxMu)"| SecCtx["pkg/context (*SecurityContext)"]
    Server -->|"rootCommand (rootCommandMu)"| Cobra["github.com/spf13/cobra (*Command)"]
    Server -->|"permissionCache (accessControlMu)"| PermCache["pkg/mcp (*PermissionCache)"]
    Server -->|"specAccessControl (accessControlMu)"| SpecAC["pkg/mcp (*SpecAccessControl)"]
    Server -->|"storageProvider (interface)"| StorageIface["pkg/mcp.StorageProvider"]
    Server -->|"inProcessCLIRunner (func)"| RunnerIface["pkg/mcp.InProcessCLIRunner"]
```

### 2. Fail-Closed Nil-Receiver and Nil-Provider Semantics

Every authorization, discovery, and bridge boundary fails closed deterministically when a receiver or typed dependency is absent or invalid:

- **Nil `rootCommand`:** `handleCLIOntology`, `BootstrapCLITools`, and `bootstrapCLIToolsForServerWithConfig` return structured errors; `shouldBootstrapCLITools` returns `false`; `ListExposedTools` exposes no CLI tools.
- **Nil `secCtx`:** `BootstrapCLITools`, `executeCLICommandWithContext`, `HandleToolCall`, and `CheckFormatPermission` reject the request before invoking any CLI runner or command.
- **Multi-client isolation:** When `multiClient` is enabled, `effectiveSecurityContext(ctx)` resolves exclusively from per-connection context/state and never falls back to the shared `Server.secCtx`.
- **Inactive accounts and denied permissions:** Deactivated accounts, disallowed client output formats, unauthorized streaming formats, blocked CLI commands, unauthorized write operations, and unallowlisted tools are rejected before command dispatch and enforced across object/field filtering in `PermissionCache` and `SpecAccessControl`.

---

## Verification Evidence (Three-Fold Proof)

The contract is verified across all three proof dimensions:

1. **Static Floor Invariant:**
   - `TestServer_StaticFloor_NoTypeErasedDependencyFields` in `pkg/mcp/server_typed_contracts_test.go` parses `pkg/mcp/server.go` via `go/ast`.
   - It asserts exact concrete field types for `secCtx`, `rootCommand`, `permissionCache`, and `specAccessControl`, rejects any `any` or empty `interface{}` field on `Server`, and verifies zero type-erased parameters or return types across all 8 typed accessors (commits `ca37b188b` and `5de79de6e`).
2. **Operational Dynamic Proof:**
   - `go test -race -count=1 ./pkg/mcp/...`: 809 tests PASS, 0 data races, including 16-worker concurrent mutation/read verification in `TestServer_TypedContracts_ConcurrentRaceFree` and end-to-end CLI bridge execution in `TestServer_TypedContracts_LifecycleAndCLIBridgeOperational`.
   - `golangci-lint`: 0 issues.
   - `zqk-vet ./pkg/mcp/...`: 0 errors, 0 warnings.
3. **Negative Adversarial Boundary:**
   - `TestServer_TypedContracts_GettersSettersAndNilSafety`, `TestServer_TypedContracts_NilProvidersFailClosed`, `TestServer_TypedContracts_DeniedPermissionsAndInactiveUsersFailClosed`, and `TestServer_TypedContracts_UnauthorizedToolAndCLIInvocationsFailClosed` confirm deterministic fail-closed behavior for nil `*Server` receivers, nil providers, missing multi-client connection state, denied formats, deactivated users (including admin roles), blocked commands, unauthorized writes, and unallowlisted tools.

---

## Consequences

- **Compile-time enforcement:** Type mismatches on `Server` dependencies now fail at compile time instead of surfacing as runtime assertion failures.
- **Race-free concurrency:** Multi-client servers can read and reconfigure typed providers under `-race` without lock omissions or `cobra.Command.Find` races.
- **Regression guardrail:** The AST static-floor test prevents future reintroduction of `any` or `interface{}` fields or accessor signatures on `pkg/mcp.Server`.
- **CEF closure:** `F-ARCH-008` moves from `Intentionally deferred` to `Applied` in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md).

---

## Related Documents

- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`FAIL_CLOSED_ERROR_PROPAGATION.md`](./FAIL_CLOSED_ERROR_PROPAGATION.md)
- [`VERIFIABLE_DECOMPOSITION_SPINE.md`](./VERIFIABLE_DECOMPOSITION_SPINE.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
