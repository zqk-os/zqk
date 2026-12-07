# CLI Steer Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Natural Language Steering subsystem** (`zqk steer`), covering intent parsing, intensity multipliers, persistent vector weight metabolism, dry-run previews, structured `-f json` / `-f yaml` output, and baseline resets.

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
├── steer.go                     # 'zqk steer' and 'zqk steer reset' Cobra commands
├── steer_test.go                # End-to-end CLI command and format tests
└── steer_reset_coverage_test.go # Reset edge cases and structured output coverage

pkg/steer/
├── model.go                     # SteeringState, Directive, and Offset data models
├── parser.go                    # Natural language intent and intensity parser
├── metabolizer.go               # Offset computation, state persistence, and reset logic
└── steer_test.go                # Unit and boundary tests for parser and metabolizer
```

---

## 3. Command Reference

### 3.1 `zqk steer "<directive>"`

Parses a natural language steering directive, extracts intensity multipliers, updates vector and scheduler weight offsets, and emits the `steering.applied` event.

```bash
# Prioritize security with urgent intensity
zqk steer "prioritize security urgently"

# Harden reliability and test rigor with strict intensity
zqk steer "strictly harden reliability and tests"

# Preview parsed intent and deltas without persisting state
zqk steer "boost speed and tokens" --dry-run

# Emit structured JSON or YAML output for automation
zqk steer "prioritize readability" --dry-run -f json
zqk steer "prioritize readability" --dry-run -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--dry-run` | `false` | Parse and metabolize intent without mutating persistent state. |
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

## 4. Related Guides & Subsystems

- **Vector Subsystem (`zqk vector`)**: See [CLI_VECTOR_SUBSYSTEM_GUIDE.md](CLI_VECTOR_SUBSYSTEM_GUIDE.md) for direct delta-based vector steering (`VEC-SECURITY=+0.1`), ranked vector inspection, and Codebase Evaluation Framework (CEF) evaluation.
- **CLI Command Taxonomy**: See [CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md](CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md) for global context profiles and structured output conventions.
