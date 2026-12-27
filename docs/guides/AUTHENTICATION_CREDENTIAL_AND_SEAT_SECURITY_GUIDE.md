# Authentication Credential, RBAC Account Resolution & Seat Security Subsystem Operational Architecture Guide

## 1. Executive Architectural Summary

The **Authentication Credential, RBAC Account Resolution & Seat Security Subsystem** (`pkg/authcred`) provides the foundational identity, authentication, and access control plane for the **ZQK Knowledge Kernel**. In a multi-agent autonomous runtime where human operators, background daemons, and autonomous AI swarms interact with kernel graphs, Content-Addressed Storage (CAS), and Model Context Protocol (MCP) services, hardened, tamper-resistant access boundaries are mandatory.

The subsystem enforces five core security guarantees:

1. **Deterministic Credential Resolution & Safe Hashing:** Resolves opaque API keys and personal access tokens to concrete account records via cryptographic SHA-256 fingerprinting. Taint tracking is severable via lookup tables (`SanitizeDigest`) to eliminate false-positive password hashing alerts in static analyzers.
2. **High-Performance Memory & CAS Listing Caching:** Memoizes keystores, auth strategies, persona vocabularies, and account bindings against filesystem modification timestamps (mtime) using stamp-memoization tables, ensuring sub-millisecond authentication decisions without disk thrashing.
3. **Strict Planner vs. Doer Lane Separation (POL-AGENT-PLANNER-DOER-001):** Enforces asymmetric privilege boundaries between strategic planning seats (authorized for orchestration, roadmap writes, and peer steering) and implementer doer seats (authorized for code modification, task updates, but explicitly forbidden from strategic mutations).
4. **Fail-Closed Prototype Rejection Invariant:** Rejects prototype, mock, dev, or sandbox account identifiers in production execution contexts, preventing test scaffolding from escaping test harnesses into persistent kernel ledgers.
5. **Seat Directory Isolation & Hermetic Environment Injection:** Provisions local 0600-permissioned seat credentials, bounds environment inheritance (`WithSeatAPIKeyEnv`) to prevent secret leakage from parent processes into subagents, and binds execution strictly to the seated kernel root.

---

## 2. Component Topology & Subsystem Architecture

The `pkg/authcred` package sits directly between incoming CLI/MCP invocation boundaries and underlying kernel storage structures:

```mermaid
flowchart TD
    subgraph Clients["Subsystem Callers"]
        CLI["CLI Commands & AuthMiddleware\n(cmd/zqk)"]
        MCP["MCP Server & Agents\n(cmd/zqk/app/mcp)"]
        Swarm["Autonomous Swarm Runner\n(pkg/orchestration)"]
    end

    subgraph AuthCredSubsystem["Auth & Seat Subsystem (pkg/authcred)"]
        CredResolver["Credential Resolver\n(ResolveCredentialPath, ResolveAPIKey)"]
        KeystoreCache["Keystore Cache\n(ListKeystoreRecords, InvalidateKeystore)"]
        CASListing["CAS Listing & Index Cache\n(LookupBoundAccount, AccountYAML)"]
        PlannerDoer["Planner vs Doer Membrane\n(ClassifyLane, MayOrchestratePeers)"]
        DiscoveryMembrane["Discovery Membrane\n(FilterKindsForDiscovery)"]
        PrototypeGuard["Prototype Rejection Sentinel\n(ValidateOwnerRefProduction)"]
        SeatDirectory["Seat Directory Engine\n(NewDiskSeatDirectory, MemoryDirectory)"]
    end

    subgraph StoragePlane["Kernel Storage Plane"]
        ProcessKeystore[".zqk/process/keystore/*.yaml"]
        ProcessAccounts[".zqk/process/accounts/*.yaml"]
        AccountIndex[".account.index JSON"]
        SeatingCreds[".zqk/seating/credentials/* (0600)"]
    end

    Clients -->|"Token / API Key"| CredResolver
    Clients -->|"Object Discovery"| DiscoveryMembrane
    Clients -->|"Task Execution"| PlannerDoer
    CredResolver -->|"Verify Hashes"| KeystoreCache
    CredResolver -->|"Resolve Account ID"| CASListing
    KeystoreCache -->|"Read Entries"| ProcessKeystore
    CASListing -->|"Index Lookup"| AccountIndex
    CASListing -->|"Read CAS Object"| ProcessAccounts
    PlannerDoer -->|"Evaluate Roles"| SeatDirectory
    DiscoveryMembrane -->|"Check Lanes"| PlannerDoer
    Clients -->|"Inspect Owner"| PrototypeGuard
    SeatDirectory -->|"Load Credentials"| SeatingCreds
```

### Component Responsibilities

| Component | Primary API / Types | Architectural Responsibility |
| :--- | :--- | :--- |
| **Credential Resolver** | `ResolveCredentialPath`, `ResolveAPIKey`, `HashAPIKey`, `SanitizeDigest` | Discovers credential tokens, verifies SHA-256 digests against keystore entries, and manages credential normalization. |
| **Keystore Cache** | `KeystoreRecord`, `ListKeystoreRecords`, `InvalidateKeystore` | Memoizes parsed keystore YAML files keyed by project root, indexed by modification timestamps. |
| **CAS Listing Cache** | `LookupBoundAccount`, `AccountYAML`, `WalkAccountYAML`, `casMappings` | High-efficiency JSON listing index reader with object CAS content-addressable storage lookup and memoized unmarshaling. |
| **Planner/Doer Membrane** | `ClassifyLane`, `MayOrchestratePeers`, `HasWriteCode`, `DenyOrchestrateIfDoer` | Enforces behavioral boundary segregation between strategic orchestrators and execution workers. |
| **Discovery Membrane** | `ResolveDiscoveryLane`, `FilterKindsForDiscovery`, `KindAllowedInDiscovery` | Restricts object kind discoverability based on authenticated security context to conserve agent token budgets. |
| **Prototype Rejection Guard** | `ValidateOwnerRefProduction`, `IsPrototypeAccount`, `PrototypeAccountError` | Fail-closed validator rejecting development or fixture accounts during production execution. |
| **Seat Directory & Seating** | `SeatDirectory`, `NewDiskSeatDirectory`, `WriteSeatKey`, `LoadSeatCredential` | Manages role/account bindings and handles isolated local 0600 seating credential files. |

---

## 3. Credential Resolution, Keystore & CAS Listing Cache Lifecycle

Authentication flows follow a multi-stage verification pipeline from presented token to resolved security context:

```mermaid
sequenceDiagram
    autonumber
    actor Caller as Agent / CLI Caller
    participant Resolver as Credential Resolver (ResolveAPIKey)
    participant Keystore as Keystore Cache (ListKeystoreRecords)
    participant CAS as CAS Listing Cache (LookupBoundAccount)
    participant Disc as Discovery Membrane (FilterKindsForDiscovery)

    Caller->>Resolver: ResolveAPIKey(projectRoot, rawKey)
    alt Empty key or empty root
        Resolver-->>Caller: Error (Fail Closed)
    end
    Resolver->>Resolver: NormalizeCredentialHash(HashAPIKey(rawKey))
    Resolver->>Keystore: ListKeystoreRecords(projectRoot)
    Keystore-->>Resolver: []KeystoreRecord (Memoized)
    loop Each Keystore Record
        Resolver->>Resolver: Check KeyType (api_key / personal_access_token)
        Resolver->>Resolver: Check Revocation & Expiration Status
        Resolver->>Resolver: Compare Credential Hash
    end
    alt Match Found
        Resolver-->>Caller: Match{AccountID, KeyID}
    else No Match
        Resolver-->>Caller: Error (Credential Not Found)
    end

    Caller->>CAS: LookupBoundAccount(projectRoot, AccountID)
    CAS->>CAS: Read & Cache .account.index JSON
    CAS->>CAS: Retrieve Content-Addressed Hash
    CAS->>CAS: Parse Account YAML (Roles, Permissions, PersonaRef)
    CAS-->>Caller: BoundAccount

    Caller->>Disc: FilterKindsForDiscovery(secCtx, allKinds, false)
    Disc->>Disc: ClassifyLane (Admin / Planner / Doer)
    Disc-->>Caller: Filtered Kinds Catalog
```

---

## 4. Account RBAC Binding, Persona Vocabularies & Discovery Membrane

### 4.1 Account RBAC Binding

Accounts in the ZQK Knowledge Kernel are represented by `ACC-*` records. At authorization time, `LookupBoundAccount` extracts the RBAC slice:

- **ID:** Canonical account identifier (e.g., `ACC-SWARM-WORKER`, `ACC-PRIMARY-DEV`).
- **Roles:** Assigned functional roles (e.g., `cap_orchestrator`, `swarm_worker`, `admin`).
- **PersonaRef / PersonaRefs:** Semantic persona graph references defining the agent's tone, focus, and vocabulary schemes.
- **Permissions:** Declarative permission grants, including fine-grained capabilities (`agent:orchestrate`, `write:code`) or wildcards (`write:*`, `*`).

If the account index is uninitialized and the request targets `ACC-SWARM-WORKER`, the subsystem returns a synthetic default worker context (`DefaultSwarmWorkerBoundAccount()`) to ensure bootstrap resilience.

### 4.2 Persona Vocabularies

Every persona can associate with vocabulary schemes via `VocabularySchemesForPersona`:
- Reads `.persona.index` mapping `PER-*` identifiers to CAS hashes.
- Loads and memoizes `vocabulary_scheme_refs`.
- Injects domain-specific semantic glossaries into agent prompts without bloating unrelated contexts.

### 4.3 Discovery Membrane

To prevent autonomous agents from hallucinating or becoming overwhelmed by extensive object catalogs, the **Discovery Membrane** partitions object visibility:

1. **DiscoveryLaneFull (Admin / System / write:*):** Full visibility across all 70+ kernel kinds.
2. **DiscoveryLanePlanner (Planners / Orchestrators):** Focuses on strategic and governance kinds (`priority_plan`, `goal`, `milestone`, `requirement`, `policy`, `agent_task`, `persona`, `role`, etc.).
3. **DiscoveryLaneDoer (Swarm Workers / Implementers):** Scopes enumeration strictly to task execution kinds (`agent_task`, `agent_skill`, `agent_instruction`, `criteria`, `test_case`, `technical_debt`, `backlog_item`).

---

## 5. Prototype Rejection Invariants & Seat Directory Isolation

### 5.1 Fail-Closed Prototype Rejection (POL-AGENT-PROTOTYPE-REJECTION-001)

Test fixtures and mock accounts frequently use synthetic IDs during unit testing. To prevent these from escaping into production git repositories or authoritative kernel graphs, `ValidateOwnerRefProduction` inspects owner references:

- **Prefix Invariant:** Must strictly begin with `ACC-` (case-insensitive).
- **Marker Inspection:** Rejects identifiers containing prototype substrings:
  - `proto`, `test`, `mock`, `dev`, `sbox`, `pvt`.
- **Dynamic Registry:** Supports runtime registration via `RegisterPrototypeAccountRefs` or the `PROTOTYPE_ACCOUNT_REFS` environment variable.

```go
// Production validation check
if err := authcred.ValidateOwnerRefProduction(ownerRef); err != nil {
    return errfmt.Errorf("cannot promote object: %w", err)
}
```

### 5.2 Seat Directory Isolation

Seating credentials represent active authentication keys provisioned to local processes:
- Stored exclusively under `.zqk/seating/credentials/<account_id>`.
- Permissions enforced at `0600` (read/write by owner only).
- Plaintext keys are strictly gitignored; kernel CAS ledgers store SHA-256 fingerprints only (`TokenFingerprintMeta`).
- `WithSeatAPIKeyEnv` prepares bounded process environments, stripping parent secrets while injecting `ZQK_API_KEY` and authoritative `ZQK_PROJECT_ROOT`.

---

## 6. Production Configuration, Operational Patterns & Troubleshooting

### 6.1 Production Configuration

| Environment Variable | Purpose | Default |
| :--- | :--- | :--- |
| `ZQK_API_KEY` | Presented authentication token or personal access token | `""` |
| `ZQK_PROJECT_ROOT` | Authoritative root directory containing `.zqk/` | Resolved from working tree |
| `ZQK_TEST_ROOT` | Hermetic test directory for unit testing isolation | `""` |
| `PROTOTYPE_ACCOUNT_REFS` | Comma-delimited list of custom fixture accounts to reject | `""` |

### 6.2 Common Operational Patterns

#### Checking Authentication Status
Inspect the last authenticated identity snapshot persisted in `.zqk/state/identity_status.json`:
```bash
zqk system status
```
This payload is maintained best-effort by `WriteIdentityStatus` and cached via fingerprint comparisons (`identityFingerprint`) to eliminate redundant disk writes on CLI commands.

#### Seating an Agent
To provision a local worker seat credential:
```bash
zqk agent seat-worker --agent-id ACC-SWARM-WORKER
```

### 6.3 Troubleshooting & Failure Modes

| Symptom | Probable Cause | Remediation |
| :--- | :--- | :--- |
| `unauthorized: account index missing; cannot verify role+persona binding` | `.account.index` missing or corrupted under `.zqk/process/accounts` | Rebuild account index via `zqk system verify` or regenerate process index. |
| `credential not found in keystore` | Expired, revoked, or non-matching token in `.zqk/process/keystore` | Check keystore YAML entry: verify `expires_at`, `revoked: false`, and SHA-256 hash match. |
| `permission denied: doer seats cannot orchestrate peers (POL-AGENT-PLANNER-DOER-001)` | An agent with doer permissions attempted peer orchestration | Reassign role to a planner role (e.g. `cap_orchestrator`) or use a designated planner seat. |
| `owner_ref is a prototype/test account and is not allowed in production` | An object declared a test account (e.g. `ACC-TEST-USER`) in production | Use a legitimate non-prototype production account (e.g. `ACC-LEAD-ENGINEER`). |
| `project root mismatch (cross-project replay rejected)` or `project identity mismatch` | Legacy path-bound envelope after a directory rename/move, or credentials copied from another project | Preview with `zqk auth rebind --dry-run`, then rebind with `zqk auth rebind --confirm` (interactive TTYs can omit `--confirm` and type `rebind`). |
| `out-of-tree signing key unavailable` or `invalid credential signature` on a second host or container that shares the project directory | The second host does not hold the out-of-tree signing key that signed the shared `.zqk/credentials` | Authenticate that host with its own per-seat API key through `ZQK_API_KEY`. See [Second host or container access with a per-seat credential](#9-second-host-or-container-access-with-a-per-seat-credential). Rebinding on the second host re-signs the shared credentials with that host's key and stops the original host from verifying them. |
| `out-of-tree signing key unavailable` or `invalid credential signature` on the host that owns the kernel | `$HOME/.zqk/keystore/cred_signing.key` lost or rotated | Run `zqk auth rebind --dry-run`, then `zqk auth rebind --confirm` (or `zqk auth rebind --reissue-keystore --confirm` for lost-keystore disaster recovery). Reissuing the keystore key invalidates signed credentials of other repositories on the same workstation that used the previous key. |

---

## 7. Path-Agnostic Project Credentials, Repository Relocation & Keystore Disaster Recovery

Project credentials (`.zqk/credentials`) are signed HMAC-SHA256 v1 envelopes bound to a stable, init-generated project identifier persisted in `.zqk/project_id` (`zqkproj-<32-hex>`, mode `0600`) rather than the absolute filesystem path:

- **Renaming or moving a repository:** Because `.zqk/project_id` moves with the workspace, renaming or relocating a project directory (`mv /a/proj /a/proj-renamed`) preserves kernel operation immediately with no manual intervention.
- **Cross-project replay protection:** Copying `.zqk/credentials` from project A into project B still fails closed because project B has a different `.zqk/project_id` (or none at all).
- **Upgrading legacy path-bound envelopes or clones (`zqk auth rebind`):**
  1. Preview without modifying files or audit logs:
     ```bash
     zqk auth rebind --dry-run
     ```
  2. Apply interactively (prompts `Type "rebind" to confirm:`) or non-interactively in CI/automation:
     ```bash
     zqk auth rebind --confirm --reason "relocated workspace"
     ```
  - **Idempotency:** Running `zqk auth rebind` on a workspace already bound to its stable `.zqk/project_id` with the active signing key returns `action: noop` (`status: already_bound`, `changed: false`).
  - **Auditability & zero secret leakage:** Each rebind records old and new project IDs, short root-hash prefixes, target account, keystore action, and reason in `.zqk/logs/auth_rebind_audit.jsonl` (mode `0600`) and the kernel change journal. Neither CLI output nor audit records ever emit raw signing keys or signed envelope tokens.
- **Lost-keystore disaster recovery:** If `$HOME/.zqk/keystore/cred_signing.key` is lost or intentionally rotated on a workstation, run:
  ```bash
  zqk auth rebind --reissue-keystore --confirm --reason "keystore recovery"
  ```
  Existing CAS objects and journal history remain intact. Reissuing replaces the workstation key, so any other repositories on the same workstation that relied on the previous signing key must be rebound with `zqk auth rebind --confirm`.
- **Rebinding and other holders of shared credentials:** `.zqk/credentials` is shared by every host that mounts the project directory, and it is signed by one host's out-of-tree key. `zqk auth rebind` rewrites that file and signs it with the signing key of the host that runs it. If that host uses a different key, every other holder that verifies the file with the previous key, including the host that owns the kernel, can no longer verify it. `zqk auth rebind --reissue-keystore --confirm` additionally replaces `~/.zqk/keystore/cred_signing.key` on the workstation that runs it. Rebinding is therefore a recovery action for the owning host. It is not the way to give another host access; use a per-seat credential as described in section 9.
- **Least-privilege per-seat agent accounts:** Run `zqk system agent-onboard` to provision and idempotently converge scoped non-admin per-seat accounts (`ROL-AGENT-SEAT`, without `write:*` or `admin`) in `.zqk/state/agent_seats.json` and reconcile active agent worker sessions off `ACC-SYSTEM`, clearing `AGENT-SEAT-WRITE-STAR-WARNING` in `zqk system check`.

---

## 8. Verification & DoD Compliance Matrix

The `pkg/authcred` subsystem maintains strict continuous verification invariants:

| Verification Dimension | Standard Requirement | Subsystem Status | Evidence |
| :--- | :--- | :--- | :--- |
| **Statement Test Coverage** | $\ge 85.0\%$ (Target 100.0%) | **97.0%** | `go test -coverprofile=authcred_cov.out ./pkg/authcred/...` |
| **Concurrency & Race Freedom** | Zero data races | **PASS** | `go test -race ./pkg/authcred/...` |
| **Memory & Cache Hygiene** | Stamp-invalidated memoization | **PASS** | `stampmemo.Table` & `stampmemo.View` |
| **Fail-Closed Security** | Prototype rejection & lane segregation | **PASS** | `ValidateOwnerRefProduction`, `DenyOrchestrateIfDoer` |
| **Open-Core Payload Integrity** | Zero literal nanosecond IDs | **PASS** | `sh scripts/open-core/check-public-release-payload.sh .` |

---

## 9. Second Host or Container Access with a Per-Seat Credential

A second host or container that mounts the same project directory does not need the project's out-of-tree signing key `~/.zqk/keystore/cred_signing.key`. The supported way to give it access is a per-seat API key issued for a non-admin seat account. The signing key stays on the host that owns the kernel.

The project keystore stores only the SHA-256 fingerprint of each issued key. A presented `ZQK_API_KEY` is accepted only when its fingerprint matches an active, unrevoked, unexpired keystore entry, and the session then uses the account bound to that entry with that account's roles. Verification of the signed `.zqk/credentials` envelope is unchanged and still fails closed when the signing key is missing.

## 9.1 Provision the seat on the host that owns the kernel

1. Create non-admin seat accounts. Each seat gets `ROL-AGENT-SEAT`, which grants `read:*` and scoped writes and excludes `write:*` and `admin`:

   ```bash
   zqk system agent-onboard --apply --skip-prime --seats worker-a,worker-b
   zqk object list account
   ```

2. Issue one key per seat. `--no-seating-file` keeps the plaintext key out of `.zqk/seating/credentials/` inside the shared project directory. Write the command output to a private file with owner-only permissions, outside the shared project directory:

   ```bash
   umask 077
   mkdir -p "$HOME/.zqk/seat-credentials"
   zqk keystore issue --account-id ACC-AGENT-WORKER-A --title seat-worker-a --no-seating-file --format json > "$HOME/.zqk/seat-credentials/worker-a.json"
   ```

   The key is shown only once. Record the `id` of the keystore entry (`KEY-...`) so the key can be revoked or rotated later. Use shell redirection for this file. The `--output` flag refuses paths outside the project root, and a failed `--output` can still leave the issued keystore entry behind.

   `zqk system agent-onboard --skip-seat` skips the default seating seed, the peer-seat refresh, and the default per-seat accounts. Per-seat accounts from `--seats` are still provisioned (#3118, #3575).

3. Transfer only that seat's key to the second host, into a private location on that host. Do not copy the signing key, `.zqk/credentials`, or another seat's key.

Without `--no-seating-file`, the issued key is also written to `.zqk/seating/credentials/<account_id>` in the project directory. Every host that can read the shared directory can then read every seat key stored there.

## 9.2 Authenticate on the second host

On the second host, set `ZQK_API_KEY` to the seat key for that process and run kernel commands from the shared project directory:

```bash
export ZQK_API_KEY="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["api_key"])' /private/path/worker-a.json)"
zqk auth whoami -f json
zqk feed pending --agent-id worker-a -f json
zqk feed ack --in-reply-to AFE-... --agent-id worker-a --summary "received"
zqk object list backlog_item
```

When `ZQK_API_KEY` is set, authentication uses the keystore fingerprint and does not verify the shared `.zqk/credentials` file. `auth whoami`, `attest record`, and `agent hook pre-edit` report the seat account bound to the key, for example `ACC-AGENT-WORKER-A` with role `ROL-AGENT-SEAT`. An unknown, revoked, or expired key is rejected with `unauthorized: invalid API key`, including by `auth whoami`, `attest record`, and `agent hook pre-edit`. Those commands also reject a request that presents no valid credential, so they do not record or report the admin account for an unauthenticated caller.

The seat can read the kernel and write only the kinds allowed by `ROL-AGENT-SEAT`. Administrative operations remain restricted to admin accounts.

## 9.3 Revoke or rotate one seat

Each seat key is an independent keystore entry. Revoking or rotating one seat leaves the other seats and the project signing key unchanged:

```bash
zqk keystore list
zqk keystore rotate KEY-... --revoke
zqk keystore issue --account-id ACC-AGENT-WORKER-A --title seat-worker-a-rotated --no-seating-file --format json > "$HOME/.zqk/seat-credentials/worker-a.json"
```

After revocation, the second host's previous key is rejected. Give that host the replacement key.

## 9.4 What remains unsupported

Copying `~/.zqk/keystore/cred_signing.key` to the second host lets that host verify the shared credentials, and it then acts as the admin account named by those credentials. That shares administrative authority and is not the per-seat access path.
