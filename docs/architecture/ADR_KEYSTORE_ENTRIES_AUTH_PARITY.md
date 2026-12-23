# ADR: Keystore Entries Authentication Parity Across CLI and MCP

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `pkg/authcred/keystore_cache.go`, `pkg/authcred/resolve.go`, `pkg/mcp/server_handlers_auth.go`, `pkg/authcred/keystore_entries_parity_test.go`, `pkg/mcp/keystore_entries_auth_parity_test.go`

---

## Context

`zqk keystore issue --account-id <ACC-*> --title <title>` persists newly issued `keystore_entry` objects through canonical Content-Addressable Storage (CAS) under `.zqk/process/keystore_entries/<sha256>.yaml` alongside `.keystore_entry.index`. Legacy layouts and older test fixtures stored keystore entries under `.zqk/process/keystore/<key-id>.yaml`.

In GitHub Issue #3152, operators issuing valid API keys with `zqk keystore issue` observed two authentication parity gaps:

1. CLI requests carrying `ZQK_API_KEY=<issued_key>` and long-lived MCP processes needed consistent discovery, status enforcement, and immediate cache invalidation across both `.zqk/process/keystore_entries/` and legacy `.zqk/process/keystore/`.
2. MCP TCP `initialize` handshakes presenting the issued key in `capabilities.api_key` failed unconditionally with `authentication failed: no valid credentials provided`.

---

## Root Cause

End-to-end tracing from `cmd/zqk/keystore/issue.go` through `pkg/authcred` and `pkg/mcp` surfaced four concrete gaps:

1. **Unwired MCP `capabilities.api_key` Dispatch:** `pkg/mcp/server_init_helpers.go` recognized `initParams.Capabilities["api_key"] != nil` as explicit credentials on TCP listeners and routed into `handleCredentialAuthentication` -> `validateCredentialsAndResolveAccount`. However, `validateCredentialsAndResolveAccount` in `pkg/mcp/server_handlers_auth.go` checked only `clientInfo` fields (`keystore_key_id`, `username`, `oauth_token`, `personal_access_token`) and never extracted `capabilities.api_key`, causing every `capabilities.api_key` handshake to fall through to `no valid credentials provided`.
2. **Stale Cache Stamp Under Dual Directories & In-Place Mutations:** `pkg/authcred.ListKeystoreRecords` previously used `stampmemo.OfAll(legacyDir, issuedDir)` (`max(mtime(legacyDir), mtime(issuedDir))`). On POSIX filesystems, overwriting an existing `.yaml` file in place (for example revoking a key) does not change the parent directory's mtime, and taking the maximum of two directory mtimes masks mutations or directory removals in the older directory.
3. **Incomplete Status & Timestamp Enforcement:** `KeystoreRecord` and MCP's `validatePersonalAccessToken` checked `revoked: true` (and `revoked`/`archived` in `authcred`), but did not uniformly reject non-active lifecycle statuses (such as `inactive`, `originated`, `conceptual`, or `error`). In addition, `validatePersonalAccessToken` only checked string-typed `expires_at` values with `time.RFC3339`, missing `time.Time` values produced by `yaml.v3` for unquoted timestamps and `time.RFC3339Nano`.
4. **CAS-Unsafe `updateKeystoreEntry`:** `Server.updateKeystoreEntry` only looked in `.zqk/process/keystore/<key-id>.yaml`, missing entries stored in `.zqk/process/keystore_entries/` and risking in-place mutation of immutable `<sha256>.yaml` CAS blobs when no storage provider was attached.

---

## Decision

We unify keystore authentication across CLI (`pkg/authcred`) and MCP (`pkg/mcp/server_handlers_auth.go`) with four invariants:

1. **Combined Dual-Directory + Per-Entry Stamp (`pkg/authcred/keystore_cache.go`):**
   - Expose `KeystoreEntriesDirPath(projectRoot)` and retain `FilePath` on `KeystoreRecord`.
   - Replace `stampmemo.OfAll` with `keystoreDirsStamp(issuedDir, legacyDir)`, which computes a deterministic 63-bit FNV-1a stamp across both directories' existence, directory mtimes, `.keystore_entry.index`, and every non-dot `*.yaml` entry's name, size, and mtime. Any creation, deletion, index update, or in-place revocation invalidates the cache immediately without manual `InvalidateKeystore` calls.
   - Deduplicate `keystore_entries/` records using `.keystore_entry.index` when present so the live CAS blob shadows unindexed orphan blobs, and merge with legacy `keystore/` so `keystore_entries/` is authoritative for rotated keys while any revoked/inactive copy fails closed.
2. **Uniform Fail-Closed Active Status & Expiration Enforcement (`pkg/authcred/resolve.go`, `pkg/mcp/server_handlers_auth.go`):**
   - Add `KeystoreRecord.Status()` and `KeystoreRecord.IsActive()` rejecting `revoked: true` and any non-empty status other than `active`.
   - Align `validateUsernamePassword`, `finalizeKeystoreEntryAuth`, and `validatePersonalAccessToken` via shared `isKeystoreEntryRevokedOrInactive` and `isKeystoreEntryExpired` helpers handling both `RFC3339Nano` strings and `yaml.v3` `time.Time` values.
3. **MCP `capabilities.api_key` Resolution (`pkg/mcp/server_handlers_auth.go`):**
   - Add `extractPresentedAPIKey` (reading `capabilities.api_key`, `capabilities.personal_access_token`, and `clientInfo.api_key` without touching password fields) and dispatch it to `validatePersonalAccessToken` from `validateCredentialsAndResolveAccount`. Recognize `clientInfo["api_key"]` in `hasCredentials`.
4. **CAS-Safe `updateKeystoreEntry` (`pkg/mcp/server_handlers_auth.go`):**
   - Resolve target paths via `ListKeystoreRecords` across both `keystore_entries/` and `keystore/`.
   - When the matched file is an immutable 64-hex CAS `<sha256>.yaml` blob under `keystore_entries/`, route updates through `s.storageProvider.Update` when available and skip in-place mutation when `s.storageProvider == nil` so CAS content hashes are never corrupted.

```mermaid
flowchart TD
    Issue["zqk keystore issue"] --> CAS[".zqk/process/keystore_entries/<sha256>.yaml + .keystore_entry.index"]
    Legacy["Legacy fixtures"] --> LegDir[".zqk/process/keystore/<key-id>.yaml"]
    CAS --> Stamp["keystoreDirsStamp(issuedDir, legacyDir)"]
    LegDir --> Stamp
    Stamp --> List["authcred.ListKeystoreRecords (CAS-authoritative, fail-closed dedup)"]
    List --> CLI["CLI ZQK_API_KEY -> authcred.ResolveAPIKey"]
    List --> MCP["MCP capabilities.api_key -> validateCredentialsAndResolveAccount -> validatePersonalAccessToken"]
    CLI --> Check{"IsActive() AND !Expired AND ConstantTimeCompare?"}
    MCP --> Check
    Check -->|"Yes"| Allow["Authenticate bound active ACC-* account"]
    Check -->|"No"| Deny["Fail closed: unauthorized"]
```

---

## Consequences

- **Positive:**
  - Keys issued via `zqk keystore issue` authenticate seamlessly in both CLI `ZQK_API_KEY` and MCP TCP `capabilities.api_key` handshakes with zero manual file copying.
  - Revocations, expirations, and inactive status transitions in `keystore_entries/` take effect immediately in long-lived daemons without stale cache windows.
  - `updateKeystoreEntry` preserves CAS SHA-256 content-addressing integrity while continuing to update legacy and non-hash files cleanly.
- **Trade-off:**
  - `keystoreDirsStamp` reads directory entries and file metadata (`ReadDir` + `Info`) on cache checks; because keystore directories hold a small bounded set of credential files, this adds negligible latency while eliminating stale revocation windows.

---

## Verification

All three proof layers are verified hermetically under `-race` with zero `time.Sleep` calls and zero error-conditioned `t.Skip` calls:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestResolveAPIKey_KeystoreEntriesParity/static_floor_dual_dir_scan_dedup_and_stamp_invalidation` | `ListKeystoreRecords` scans both `.zqk/process/keystore_entries/` and `.zqk/process/keystore/`, preserves `FilePath`, prefers indexed CAS blobs over orphans and legacy rotated hashes, and invalidates immediately on creation, in-place revocation, and directory removal. |
| **Operational Dynamic** | `TestResolveAPIKey_KeystoreEntriesParity/operational_dynamic_proof_issued_cas_key_resolves_for_cli_env`, `TestMCPKeystoreEntriesAuthParity/tcp_capabilities_api_key_accepts_cas_keystore_entry_and_invalidates_on_revoke`, `TestMCPKeystoreEntriesAuthParity/update_keystore_entry_preserves_cas_blob_integrity_and_updates_non_hash_entries` | Real CAS-format `keystore_entries/` keys authenticate via CLI `ZQK_API_KEY` (`ResolveAPIKey`, `VerifyPresentedCredential`) and live MCP TCP `capabilities.api_key`, invalidate immediately on revocation, and preserve CAS blob hashes during `updateKeystoreEntry`. |
| **Negative Boundary** | `TestResolveAPIKey_KeystoreEntriesParity/negative_adversarial_boundary_rejects_revoked_inactive_expired_and_wrong_keys`, `TestMCPKeystoreEntriesAuthParity/negative_boundaries_reject_revoked_inactive_expired_and_wrong_keys` | `revoked: true`, `status: revoked`, `status: archived`, `status: inactive`, `status: originated`, past `expires_at` (quoted string and unquoted YAML `time.Time`), wrong secrets, empty credentials, and missing keystore directories all fail closed across both CLI and MCP. |

- **Commands verified:**
  - `go test -race -count=1 ./pkg/authcred/... ./pkg/mcp/... ./cmd/zqk/keystore/...`
  - `go vet ./pkg/authcred/... ./pkg/mcp/... ./cmd/zqk/keystore/...`
  - `go run ./cmd/zqk-vet -suite docs`
