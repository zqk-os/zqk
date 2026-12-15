# CLI Steer Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Natural Language Steering subsystem** (`zqk steer`), covering intent parsing, intensity multipliers, persistent vector weight metabolism, dry-run previews, active offset and audit history inspection (`zqk steer status` / `zqk steer history`), structured `-f json` / `-f yaml` output, and baseline resets.

---

## 1. Architectural Overview & Design Principles

The **ZQK Steer Subsystem** (`cmd/zqk/steer` backed by `pkg/steer`) translates natural language operator directives into deterministic adjustments across Knowledge Kernel evaluation vectors, priority queue ordering, and scheduler weights. Rather than mutating ephemeral chat prompts, every steering action is parsed, metabolized into bounded vector offsets, persisted to the workspace steering state file, and emitted as a `steering.applied` event.

```mermaid
flowchart TD
    Operator["Human Operator / Autonomous TPM"] -->|zqk steer directive| CLI["cmd/zqk/steer (steer.go)"]
    CLI -->|parse intent| Parser["pkg/steer/parser.go (Intent & Intensity Extractor)"]
    Parser -->|parsed targets & multipliers| Metabolizer["pkg/steer/metabolizer.go (Weight & Queue Metabolizer)"]
    Metabolizer -->|--dry-run| Preview["Structured Preview (text / json / yaml)"]
    Metabolizer -->|apply| StateFile["Persistent Steering State (.zqk/steer_state.json)"]
    Metabolizer -->|emit| EventBus["Kernel Event Bus (steering.applied)"]
    CLI -->|zqk steer reset| Resetter["Reset Offsets to Kernel Defaults"]
    Resetter --> StateFile
```

### Core Design Principles

1. **Deterministic Natural Language Metabolism**: Directives such as `"prioritize security urgently"` or `"strictly harden reliability and tests"` map deterministically to registered evaluation vectors (`VEC-SECURITY`, `VEC-RELIABILITY`, `VEC-EFFICIENCY`, etc.) and bounded intensity multipliers.
2. **Non-Destructive Preview (`--dry-run`)**: Operators and CI automation can inspect the exact parsed intent, target vectors, and resulting weight deltas before mutating persistent workspace state.
3. **Reversible Baseline (`zqk steer reset`)**: Active steering offsets can be cleared back to baseline kernel defaults in a single atomic operation.
4. **Structured Output Parity (`-f text|json|yaml`)**: Both `zqk steer` and `zqk steer reset` support human-readable text as well as machine-parseable JSON and YAML output for scripting and agent workflows.

---

## 2. Package & File Layout

```
cmd/zqk/steer/
├── steer.go                     # 'zqk steer', 'status', 'history', and 'reset' Cobra commands
├── steer_route.go               # Agent feed routing, peer wake dispatch, and dry-run preview
├── steer_observability.go       # Active offset inspection ('status') and bounded receipt history ('history')
├── steer_test.go                # End-to-end CLI command and format tests
├── steer_ergonomics_test.go     # Single-command NL ergonomics and flag parity tests
├── steer_feed_audit_test.go     # Feed routing, chat-plane immutability, and AST audit tests
├── steer_observability_test.go  # Status/history filtering, format parity, boundary, and AST audit tests
└── steer_reset_coverage_test.go # Reset edge cases and structured output coverage

pkg/steer/
├── model.go                     # SteeringState, Directive, and Offset data models
├── parser.go                    # Natural language intent and intensity parser
├── metabolizer.go               # Offset computation, state persistence, and reset logic
├── audit.go                     # Durable STR-* audit receipt generation and JSONL persistence
├── audit_test.go                # Audit receipt and dry-run immutability tests
└── steer_test.go                # Unit and boundary tests for parser and metabolizer
```

---

## 3. Command Reference

### 3.1 `zqk steer "<directive>"`

Parses a natural language steering directive, extracts intensity multipliers, updates vector and scheduler weight offsets, routes the directive onto the agent chat feed with optional peer wake, emits the `steering.applied` event, and persists a durable `STR-*` audit receipt.

```bash
# Prioritize security with urgent intensity
zqk steer "prioritize security urgently"

# Direct steering to a specific peer seat via --message and --to-agent-id
zqk steer --to-agent-id peer-agent-01 --message "focus on race-free tests"

# Preview parsed intent, routed feed payload/target, and audit receipt without mutating state or the chat plane
zqk steer "boost speed and tokens" --dry-run

# Emit structured JSON or YAML steering receipt for automation
zqk steer "prioritize readability" --dry-run -f json
zqk steer "prioritize readability" --dry-run -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--dry-run` | `false` | Preview parsed intent, routed feed payload/target, and audit receipt without mutating persistent state or the chat feed. |
| `-m, --message` | `""` | Natural language steering message (alternative to positional arguments). |
| `--to-agent-id` | `""` | Target peer agent seat ID for directed feed steering and wake routing. |
| `--agent-id` | `human` | Caller agent ID stamp for feed steering and `STR-*` audit receipts. |
| `--no-wake` | `false` | Suppress waking the target peer after appending to the agent chat feed. |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml`. |
| `--context` | *(global)* | Context profile (`ai-agent`, `human`, `debug`). |
| `--timeout` | `0` | Command execution timeout override (`0` = auto-calculated). |

### 3.2 `zqk steer reset`

Resets all active steering offsets, vector weight adjustments, and scheduler weights back to baseline kernel defaults.

```bash
# Reset all steering offsets to baseline defaults
zqk steer reset

# Emit machine-readable reset confirmation
zqk steer reset -f json
zqk steer reset -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml`. |

---

## 4. Steering Observability (`zqk steer status` & `zqk steer history`)

### 4.1 `zqk steer status`

Inspects active N-Vector steering offsets, the `.zqk/steer/audit.jsonl` path, total persisted audit receipt count, and the latest `STR-*` receipt. Missing or empty audit logs succeed cleanly with `total_receipts: 0` and `latest_receipt: null`.

```bash
zqk steer status
zqk steer status -f json
zqk steer status -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml` (`yml` accepted). |

**Structured Schema (`json`/`yaml`)**: `has_active_offsets` (`bool`), `active_offsets` (`map[string]float64`), `scheduler_weights` (`map[string]float64`, omitted when empty), `last_intent` (`string`), `last_applied_at` (RFC3339), `audit_log_path` (`string`), `total_receipts` (`int`), and `latest_receipt` (`SteeringReceipt` or `null`).

### 4.2 `zqk steer history`

Queries persisted `STR-*` audit receipts newest-first (`order: "newest_first"`) with bounded pagination and deterministic filtering.

```bash
zqk steer history
zqk steer history --to-agent-id seat-worker-1 --since 24h --limit 10
zqk steer history --agent-id seat-tpm --limit 50 -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--limit` | `20` | Max matching receipts to return (`1..500`). |
| `--agent-id` | `""` | Exact filter on caller `agent_id`. |
| `--to-agent-id` | `""` | Exact filter on target peer `to_agent_id`. |
| `--since` | `0` | Lookback duration from now (e.g. `30m`, `24h`); `0` disables window filtering. |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml` (`yml` accepted). |

**Structured Schema (`json`/`yaml`)**: `audit_log_path` (`string`), `order` (`"newest_first"`), `total` (`int`), `matched` (`int`), `returned` (`int`), `truncated` (`bool`), `filters` (`{limit, agent_id, to_agent_id, since}`), and `receipts` (`[]SteeringReceipt`, `[]` when empty).

### 4.3 Fail-Closed Boundary Errors

| Condition | Result |
| :--- | :--- |
| Unsupported `-f, --format` (not `text`/`json`/`yaml`/`yml`) | Fails closed with `unsupported --format` and CLI usage hint. |
| `--limit <= 0` or `--limit > 500` | Fails closed with `invalid --limit` and `1..500` bounds hint. |
| Negative `--since` (e.g. `-5m`) | Fails closed with `invalid --since` non-negative duration error. |
| Unexpected positional arguments on `status` or `history` | Rejected by `cobra.NoArgs`. |

---

## 5. Related Guides & Subsystems

- **Vector Subsystem (`zqk vector`)**: See [CLI_VECTOR_SUBSYSTEM_GUIDE.md](CLI_VECTOR_SUBSYSTEM_GUIDE.md) for direct delta-based vector steering (`VEC-SECURITY=+0.1`), ranked vector inspection, and Codebase Evaluation Framework (CEF) evaluation.
- **CLI Command Taxonomy**: See [CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md](CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md) for global context profiles and structured output conventions.
