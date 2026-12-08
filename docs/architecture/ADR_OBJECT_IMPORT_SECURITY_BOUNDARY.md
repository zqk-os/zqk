# Architectural Decision Record: Object Import Security Boundary & Privileged Kind Quarantine

> **Document ID:** `ADR-OBJECT-IMPORT-SECURITY-BOUNDARY`  
> **Status:** Accepted  
> **Scope:** Knowledge Kernel Storage Import/Export Boundary (`pkg/storage/export_import.go`, `pkg/validation/`)  
> **Domain:** Content-Addressable Storage (CAS) Security, Identity Isolation & Input Validation  

---

## 1. Context and Problem Statement

`zqk object import` (and the underlying `ImportObjects` pipeline in `pkg/storage/export_import.go`) ingests serialized Knowledge Kernel object archives (JSON/YAML bundles) into `.zqk/process/`. Because import bundles may originate from external contributors, cross-repository migrations, or untrusted agent sessions, the import path constitutes a security trust boundary equivalent to `zqk object create`.

Two security boundary regressions were identified when `ImportObjects` bypassed validation invariants enforced by `zqk object create`:

1. **Unvalidated Object Identifiers:** `ImportObjects` accepted arbitrary non-empty strings as object IDs without enforcing the canonical strict ASCII ID grammar. Payloads containing trailing newlines, Unicode homoglyphs, control characters, path separators, or shell metacharacters were persisted directly into CAS filenames and graph indices, enabling filename/path confusion and downstream shell or log injection.
2. **Privileged Identity & Security Kind Injection:** `ImportObjects` allowed importing privileged identity and access-control object kinds (such as `account`, `role`, `permission`, and `policy_binding`) that `zqk object create` explicitly refuses on the untrusted user surface. Importing an unverified `account` object with elevated privileges (e.g., an admin role) bypassed identity governance and left `zqk system check` in a blocked/inconsistent state.

---

## 2. Decision Drivers

1. **Parity Between `create` and `import`:** Every security invariant enforced on `zqk object create` MUST be enforced fail-closed on `zqk object import`. Import MUST NEVER act as a side-door around creation guards.
2. **Strict ASCII Identifier Grammar:** All imported object IDs MUST consist solely of canonical printable ASCII identifier characters (`[A-Za-z0-9._-]`, non-empty, no leading/trailing whitespace, no control characters, no path traversal tokens, no Unicode homoglyphs, and no shell metacharacters) matching the expected kind prefix grammar.
3. **Privileged Kind Quarantine:** Untrusted object import MUST refuse privileged identity/security kinds (`account`, `role`, `permission`, `policy_binding`, and any RBAC/trust-root primitives) before any CAS write occurs.
4. **Fail-Closed Atomicity:** Validation MUST execute before writing any shard or updating reverse-reference indices, ensuring rejected imports leave `.zqk/process/` and `zqk system check` completely untouched.

---

## 3. Architecture & Validation Flow

```mermaid
flowchart TD
    A["External Bundle (YAML / JSON)"] --> B["pkg/storage/export_import.go: ImportObjects"]
    B --> C{"Parse Object Envelope (id, kind)"}
    C -- Malformed --> X["Reject Bundle Entry (Zero CAS Writes)"]
    C -- Valid Envelope --> D{"Privileged Security Kind? (account, role, permission, policy_binding)"}
    D -- Yes --> Y["Refuse Import: Privileged Kind Forbidden"]
    D -- No --> E{"Strict ASCII ID Validation (No whitespace, control chars, homoglyphs, path/shell chars)"}
    E -- Invalid --> Z["Refuse Import: Invalid Object ID Format"]
    E -- Valid --> F["Persist Object to CAS Shard & Update Indices"]
```

### Key Implementation Boundaries
- **`pkg/storage/export_import.go`**:
  - Validates every candidate object's `kind` against the denied privileged security kind set before persistence.
  - Validates every candidate object's `id` against strict ASCII identifier rules (`[A-Za-z0-9._-]`, bounded length, no path separators or control/non-ASCII runes) before computing the CAS shard path.
  - Returns explicit, structured errors identifying the offending object ID/kind without leaking partial writes into `.zqk/process/`.

---

## 4. Consequences

### Positive
- Eliminates privilege escalation via crafted `zqk object import` bundles containing forged `account` or RBAC objects.
- Prevents CAS path confusion, terminal escape injection, and homoglyph spoofing via malformed imported IDs.
- Keeps `zqk system check` green after rejected import attempts because validation fails closed before persistence.

### Trade-offs & Operational Notes
- Legitimate identity or RBAC bootstrap must continue to use dedicated, audited governance commands (`zqk system init`, `zqk auth`, or privileged administrative bootstrap workflows) rather than generic `zqk object import`.
- Legacy export archives containing non-ASCII or malformed custom IDs must be sanitized before import.

---

## 5. Verification & Three-Fold Proof Matrix

| Proof Layer | Verification Mechanism | Expected Invariant |
| :--- | :--- | :--- |
| **Static Floor Invariant** | `zqk-vet` hygiene and storage boundary checks | No direct bypass of `ImportObjects` validation or raw `.zqk/process` writes. |
| **Operational Dynamic Proof** | `go test -race ./pkg/storage -run TestImport` | Valid domain objects (`goal`, `requirement`, `backlog_item`, `decision`) with canonical ASCII IDs round-trip cleanly through export/import. |
| **Negative Adversarial Boundary** | Adversarial unit tests in `pkg/storage/export_import_test.go` | Trailing newlines, Cyrillic/Unicode homoglyphs, shell metacharacters, path traversal sequences, and `account`/privileged kinds are deterministically rejected with zero CAS writes. |
