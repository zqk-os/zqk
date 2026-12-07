# ADR: Authenticated Credentials & Out-of-Tree Signing Key Hardening

## Status

Proposed (Tracking GitHub Issue #1918)

## Context

`pkg/authcred` resolves the active operator or agent identity by reading `.zqk/credentials` (falling back to `$HOME/.zqk/credentials` when no project-local file exists). While `zqk capability authorize` already ignores environment-variable spoofing (`ZQK_MCP_ACCOUNT_ID`, `ZQK_AGENT_ID`), the credentials file itself currently contains an unauthenticated bare account identifier (for example `ACC-SYSTEM`).

Any local process or agent seat with write access to the workspace can execute `echo ACC-SYSTEM > .zqk/credentials` and immediately assume full administrative permissions. Furthermore, a freshly initialized workspace defaults to `ACC-SYSTEM`, leaving RBAC enforcement reliant on cooperative callers rather than cryptographic proof of identity.

## Architectural Decision

We will harden `.zqk/credentials` from a bare plaintext account ID into an authenticated, tamper-evident credential envelope backed by an out-of-tree signing key, with fail-closed verification in `pkg/authcred` and tamper detection in `zqk system check`.

```mermaid
flowchart TD
    Key["Out-of-Tree Signing Key (OS Keychain / User Keystore)"]
    Init["zqk system init / zqk account login"]
    CredFile[".zqk/credentials (Mode 0600, Signed Envelope)"]
    Auth["pkg/authcred.ResolveIdentity"]
    SysCheck["zqk system check (Layer 0 Integrity)"]

    Key -->|"HMAC-SHA256 / Ed25519 sign"| Init
    Init -->|"atomic write (0600)"| CredFile
    CredFile -->|"verify signature + project root binding"| Auth
    Key -->|"verify key"| Auth
    CredFile -->|"detect out-of-band rewrite"| SysCheck
    Key -->|"verify signature"| SysCheck
```

## Core Design Invariants

1. **Out-of-Tree Root of Trust:** The credential signing key MUST live outside the project repository tree (OS keychain on macOS/Linux via `pkg/crypto` or `$HOME/.zqk/keystore/cred_signing.key` with `0600` permissions), never inside `.zqk/` under the workspace root.
2. **Signed Credential Envelope:** `.zqk/credentials` transitions to a versioned, signed payload containing:
   - `version`: envelope schema version (`v1`)
   - `account_id`: bound account identifier (e.g., `ACC-AGENT-CODER` or `ACC-SYSTEM`)
   - `project_root_hash`: SHA-256 of the canonical project root (prevents cross-project credential copy/replay)
   - `issued_at` and optional `expires_at` (enables bounded session tokens for subagent seats)
   - `signature`: cryptographic MAC/signature computed over the canonical payload using the out-of-tree key
3. **Least-Privilege Default & Write Protection:**
   - Credential files are written atomically with `0600` permissions via `fileutil.WriteSecureFile`.
   - Subagent seats receive scoped, non-admin seat credentials minted by the orchestrator rather than inheriting `ACC-SYSTEM`.
4. **Fail-Closed Verification & Migration Compatibility:**
   - When an out-of-tree signing key is present, `pkg/authcred` MUST reject unsigned or tampered `.zqk/credentials` files and fail closed instead of falling back to `ACC-SYSTEM`.
   - During the migration window, an explicit legacy-compatibility flag or warning mode may ease upgrades for existing repositories before enforcing strict signed-only verification by default.
5. **Integrity Surface (`zqk system check`):**
   - `zqk system check` validates `.zqk/credentials` against the out-of-tree signing key and emits a Layer 0 integrity violation whenever the file was modified out-of-band (for example via shell redirection `echo ACC-SYSTEM > .zqk/credentials`).

## Consequences

- **Security:** Closes the trivial local privilege-escalation vector where any workspace writer can self-promote to `ACC-SYSTEM`, aligning file-based identity with the existing env-var anti-spoofing guarantees in `zqk capability authorize`.
- **Operational Ergonomics:** Existing CLI flows (`zqk system init`, `zqk account login`, `zqk system agent-onboard`) remain seamless because key generation and envelope signing are handled transparently by `pkg/authcred`.
- **Testing Isolation:** Hermetic test suites using `ZQK_TEST_ROOT` must provision a per-test temporary signing key under `t.TempDir()` so tests never depend on or mutate the developer's `$HOME` keystore.
