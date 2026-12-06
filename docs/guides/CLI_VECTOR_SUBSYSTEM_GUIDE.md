# CLI Vector Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Evaluation Vector subsystem** (`zqk vector`), covering first-class evaluation vectors, prioritized ranking, Codebase Evaluation Framework (CEF) execution, direct delta and natural-language steering, and structured `-f json` / `-f yaml` output.

---

## 1. Architectural Overview & Design Principles

The **ZQK Vector Subsystem** (`cmd/zqk/vector`) exposes the Knowledge Kernel's first-class quality dimensions—including security, governance, reliability, capability, readability, efficiency, and portability—as inspectable, evaluatable, and steerable operational objects.

```mermaid
flowchart TD
    Operator["Human Operator / Agent"] --> Root["zqk vector (cmd/zqk/vector/vector.go)"]
    Root --> List["zqk vector list (--prioritized)"]
    Root --> Eval["zqk vector evaluate (--all)"]
    Root --> Steer["zqk vector steer (delta or NL)"]

    List -->|reads registry| Registry["Kernel Vector Registry"]
    Eval -->|consumes CEF evidence| CEF["Codebase Evaluation Framework (CEF)"]
    CEF -->|emits| EvalEvents["vector.evaluated / vector.threshold_breached"]
    Steer -->|adjusts weight/rank/threshold| Metabolizer["pkg/steer Metabolizer"]
    Metabolizer -->|emits| SteerEvent["vector.steered"]
    List --> Formatter["Table / JSON / YAML Formatter"]
    Eval --> Formatter
    Steer --> Formatter
```

### Core Design Principles

1. **First-Class Multi-Dimensional Quality**: Quality dimensions are tracked explicitly with priority rank, dimension category, weight, threshold, and live status rather than implicit heuristics.
2. **Evidence-Backed Evaluation**: `zqk vector evaluate` consumes Codebase Evaluation Framework (CEF) evidence levels and dispatches `vector.evaluated` and `vector.threshold_breached` events when regressions cross configured thresholds.
3. **Dual Steering Modes**: `zqk vector steer` accepts both explicit vector delta notation (e.g., `"VEC-SECURITY=+0.1"`) and natural-language steering intents (e.g., `"prioritize reliability strictly"`).
4. **Full Structured Output Parity**: All subcommands (`list`, `evaluate`, `steer`) support `-f json` and `-f yaml` alongside human-readable `table`/`text` output.

---

## 2. Package & File Layout

```
cmd/zqk/vector/
├── vector.go           # 'zqk vector' parent and list/evaluate/steer subcommands
├── vector_test.go      # Unit and edge-case tests for all subcommands
└── yaml_format_test.go # Structured -f yaml output parity verification
```

---

## 3. Command Reference

### 3.1 `zqk vector list`

Lists registered evaluation vectors with their priority rank, dimension, weight, threshold, and current status. Invoking bare `zqk vector` defaults to listing registered vectors.

```bash
# List all registered vectors in table format
zqk vector list

# Sort vectors descending by priority rank and weight
zqk vector list --prioritized

# Emit structured JSON or YAML output
zqk vector list --prioritized -f json
zqk vector list --prioritized -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--prioritized` | `false` | Sort vectors descending by priority rank and weight. |
| `-f, --format` | `table` | Output format: `table`, `json`, or `yaml`. |

### 3.2 `zqk vector evaluate`

Evaluates the current repository and Knowledge Kernel state against registered vectors using Codebase Evaluation Framework (CEF) evidence levels, emitting `vector.evaluated` and `vector.threshold_breached` events.

```bash
# Evaluate active vectors against the current codebase
zqk vector evaluate

# Evaluate all registered vectors with structured output
zqk vector evaluate --all -f json
zqk vector evaluate --all -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--all` | `false` | Evaluate all registered vectors. |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml`. |

### 3.3 `zqk vector steer "<directive>"`

Adjusts the weight, rank, or threshold for designated vectors and emits `vector.steered` events. Supports both explicit delta notation and natural language directives.

```bash
# Adjust a specific vector weight by delta
zqk vector steer "VEC-SECURITY=+0.1"

# Steer vectors using natural language
zqk vector steer "prioritize reliability strictly"

# Emit structured JSON or YAML output
zqk vector steer "VEC-RELIABILITY=+0.05" -f json
zqk vector steer "VEC-RELIABILITY=+0.05" -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-f, --format` | `text` | Output format: `text`, `json`, or `yaml`. |

---

## 4. Related Guides & Subsystems

- **Natural Language Steering (`zqk steer`)**: See [CLI_STEER_SUBSYSTEM_GUIDE.md](CLI_STEER_SUBSYSTEM_GUIDE.md) for workspace-wide natural language steering, `--dry-run` previews, and `zqk steer reset`.
- **CLI Command Taxonomy**: See [CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md](CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md) for global `--context` profiles and output formatting flags.
