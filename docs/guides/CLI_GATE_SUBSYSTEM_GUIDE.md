# CLI Gate Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Cryptographic Human-in-the-Loop Mutation Approval Gate** (`zqk gate`), covering CAS payload staging, SHA-256 digest verification, operator review, approval/rejection attestation, and immutable audit ledger recording.

---

## 1. Architectural Overview & Design Principles

The **ZQK Gate Subsystem** (`cmd/zqk/gate`) enforces a cryptographic human-in-the-loop boundary for critical mutations against the Knowledge Kernel. Every sensitive mutation is staged in Content-Addressed Storage (CAS) with its SHA-256 content digest, reviewed by an operator, and explicitly approved or rejected with an immutable audit ledger entry.

```mermaid
flowchart TD
    Proposer["Agent / Automation"] -->|zqk gate stage| Stage["cmd/zqk/gate/stage.go"]
    Stage -->|compute SHA-256 digest| CAS["Knowledge Kernel CAS (Staged Approval Request)"]
    Operator["Human Operator / Reviewer"] -->|zqk gate list| List["cmd/zqk/gate/list.go"]
    Operator -->|zqk gate review| Review["cmd/zqk/gate/review.go"]
    List --> CAS
    Review --> CAS
    Operator -->|zqk gate approve| Approve["cmd/zqk/gate/approve.go"]
    Operator -->|zqk gate reject| Reject["cmd/zqk/gate/reject.go"]
    Approve -->|verify SHA-256 digest| CAS
    Approve -->|record attestation| Ledger["Immutable Audit Ledger"]
    Reject -->|record rejection & rationale| Ledger
```

### Core Design Principles

1. **Tamper-Evident Digest Verification**: `zqk gate approve` recalculates and verifies the staged payload's SHA-256 digest against CAS before transitioning the request to `approved`. Any modification between staging and approval fails closed.
2. **Explicit Reviewer Accountability**: Both `approve` and `reject` require `--reviewer` identity attribution, and `reject` requires an explicit `--reason` rationale recorded to the audit ledger.
3. **Full Lifecycle Observability**: `zqk gate list --status staged|approved|rejected` and `zqk gate review <id>` let operators inspect outstanding requests, payload hashes, and previews prior to authorization.
4. **Structured Output Support**: All subcommands support machine-readable JSON (`--json` / `-f json`) and global `-f yaml` output for CI and governance automation.

---

## 2. Package & File Layout

```
cmd/zqk/gate/
├── gate.go      # Top-level 'zqk gate' command group registration
├── stage.go     # 'zqk gate stage' — CAS staging and SHA-256 digest capture
├── list.go      # 'zqk gate list' — status-filtered listing of requests
├── review.go    # 'zqk gate review' — digest and payload preview inspection
├── approve.go   # 'zqk gate approve' — digest verification and approval attestation
├── reject.go    # 'zqk gate reject' — rejection with rationale and ledger entry
└── gate_test.go # End-to-end unit and lifecycle tests
```

---

## 3. Command Reference

### 3.1 `zqk gate stage`

Reads a mutation payload file, computes its SHA-256 digest, and persists a staged approval request in CAS.

```bash
# Stage a schema or system mutation payload
zqk gate stage --type mutation --target system --payload ./patch.json

# Stage with explicit creator attribution and structured output
zqk gate stage --type mutation --target system --payload ./patch.json --created-by release-bot -f json
zqk gate stage --type mutation --target system --payload ./patch.json --created-by release-bot -f yaml
```

| Flag | Required | Description |
| :--- | :--- | :--- |
| `--type` | Yes | Category/type of approval request (e.g. `mutation`). |
| `--target` | Yes | Target subsystem or recipient of the mutation. |
| `--payload` | Yes | Path to the payload file to digest and stage. |
| `--created-by` | No | Optional creator identity attribution. |
| `--json` / `-f` | No | Output format (`json`, `yaml`, `table`). |

### 3.2 `zqk gate list`

Lists staged, approved, or rejected approval requests stored in CAS.

```bash
# List all approval requests
zqk gate list

# List only requests awaiting review
zqk gate list --status staged

# Emit machine-readable JSON
zqk gate list --status staged --json
```

| Flag | Required | Description |
| :--- | :--- | :--- |
| `--status` | No | Filter by status (`staged`, `approved`, `rejected`). |
| `--json` / `-f` | No | Output format (`json`, `yaml`, `table`). |

### 3.3 `zqk gate review <id>`

Displays a staged approval request including its ID, type, target, SHA-256 digest, and payload preview.

```bash
zqk gate review <approval-id>
zqk gate review <approval-id> --json
```

### 3.4 `zqk gate approve <id>`

Verifies request existence and payload SHA-256 integrity, marks the request `approved` with reviewer and timestamp, and records the attestation to the audit ledger.

```bash
zqk gate approve <approval-id> --reviewer operator-alice
zqk gate approve <approval-id> --reviewer operator-alice --json
```

| Flag | Required | Description |
| :--- | :--- | :--- |
| `--reviewer` | Yes | Identity of the approving reviewer. |
| `--json` / `-f` | No | Output format (`json`, `yaml`). |

### 3.5 `zqk gate reject <id>`

Marks the staged request `rejected` with reviewer identity, timestamp, and rationale, recording the decision to the audit ledger and blocking mutation execution.

```bash
zqk gate reject <approval-id> --reviewer operator-alice --reason "Payload missing invariant checks"
```

| Flag | Required | Description |
| :--- | :--- | :--- |
| `--reviewer` | Yes | Identity of the rejecting reviewer. |
| `--reason` | Yes | Explicit rejection rationale recorded to the audit ledger. |
| `--json` / `-f` | No | Output format (`json`, `yaml`). |

---

## 4. Related Guides & Subsystems

- **Autonomy Inbox (`zqk inbox`)**: See [CLI_INBOX_SUBSYSTEM_GUIDE.md](CLI_INBOX_SUBSYSTEM_GUIDE.md) for agent instruction queuing and governance review workflows.
- **Closure Evidence Gates**: See [CLOSURE_EVIDENCE_GATE_AND_VERIFICATION_GUIDE.md](CLOSURE_EVIDENCE_GATE_AND_VERIFICATION_GUIDE.md) for verification gate evidence invariants.
