# CLI Vector Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Evaluation Vector subsystem** (`zqk vector`), covering first-class evaluation vectors, prioritized ranking, Codebase Evaluation Framework (CEF) execution, N-Vector evaluation telemetry, direct delta and natural-language steering, fail-closed negative boundary diagnostics, canonical CLI alias hygiene, and structured `-f json` / `-f yaml` output.

---

## 1. Architectural Overview & Design Principles

The **ZQK Vector Subsystem** (`cmd/zqk/vector`) exposes the Knowledge Kernel's first-class quality dimensions—including security, governance, reliability, capability, readability, efficiency, and portability—as inspectable, evaluatable, and steerable operational objects.

```mermaid
flowchart TD
    Operator["Human Operator / Agent"] --> Root["zqk vector (cmd/zqk/vector/vector.go)"]
    Root --> List["zqk vector list (--prioritized)"]
    Root --> Eval["zqk vector evaluate (VEC-ID | --all)"]
    Root --> Steer["zqk vector steer (delta or NL)"]

    List -->|reads registry| Registry["Kernel Vector Registry"]
    Eval -->|consumes CEF evidence| CEF["Codebase Evaluation Framework (CEF)"]
    CEF -->|emits| EvalEvents["vector.evaluated / vector.threshold_breached"]
    CEF -->|computes| Telemetry["N-Vector Telemetry (breach_delta, steering_offset)"]
    Steer -->|adjusts weight/rank/threshold| Metabolizer["pkg/steer Metabolizer"]
    Metabolizer -->|emits| SteerEvent["vector.steered"]
    List --> Formatter["Table / Text / JSON / YAML Formatter"]
    Telemetry --> Formatter
    Steer --> Formatter
```

### Core Design Principles

1. **First-Class Multi-Dimensional Quality**: Quality dimensions are tracked explicitly with priority rank, dimension category, weight, threshold, and live status rather than implicit heuristics.
2. **Evidence-Backed N-Vector Telemetry**: `zqk vector evaluate` consumes Codebase Evaluation Framework (CEF) evidence levels, computes structured per-vector `breach_delta` and `steering_offset` telemetry alongside aggregate health scores, and dispatches `vector.evaluated` and `vector.threshold_breached` events when regressions cross configured thresholds.
3. **Dual Steering Modes**: `zqk vector steer` accepts both explicit vector delta notation (e.g., `"VEC-SECURITY=+0.1"`) and natural-language steering intents (e.g., `"prioritize reliability strictly"`).
4. **Full Structured Output Parity**: All subcommands (`list`, `evaluate`, `steer`) support `-f json` and `-f yaml` alongside human-readable `table`/`text` output.
5. **Fail-Closed Negative Boundaries**: Invalid formats, unknown vector or vocabulary scheme IDs, and malformed steering directives fail closed with zero state mutation and actionable usage fix hints.

---

## 2. Package & File Layout

```
cmd/zqk/vector/
├── vector.go                     # 'zqk vector' parent and list/evaluate/steer subcommands
├── vector_test.go                # Unit and edge-case tests for all subcommands
├── yaml_format_test.go           # Structured -f yaml output parity verification
├── boundary_coverage_test.go     # Negative boundary and fail-closed validation tests
└── vector_safety_test.go         # Safety and input sanitization verification
```

---

## 3. Command Reference

### 3.1 `zqk vector list`

Lists registered evaluation vectors with their priority rank, dimension, weight, threshold, current score, active steering offset, and current status. Invoking bare `zqk vector` defaults to listing registered vectors.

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
| `-f, --format` | `table` | Output format: `table`, `text`, `json`, or `yaml` (`yml`). |

### 3.2 `zqk vector evaluate [VEC-ID]`

Evaluates the current repository and Knowledge Kernel state against registered vectors (or a single target `VEC-ID`) using Codebase Evaluation Framework (CEF) evidence levels, emitting N-Vector evaluation telemetry and dispatching `vector.evaluated` and `vector.threshold_breached` events.

```bash
# Evaluate active vectors against the current codebase (text telemetry summary)
zqk vector evaluate

# Evaluate a single vector by ID
zqk vector evaluate VEC-SECURITY

# Evaluate all registered vectors with structured telemetry output
zqk vector evaluate --all -f json
zqk vector evaluate --all -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--all` | `false` | Evaluate all registered vectors (mutually exclusive with positional `VEC-ID`). |
| `-f, --format` | `text` | Output format: `text`, `table`, `json`, or `yaml` (`yml`). |

### 3.3 `zqk vector steer "<directive>"`

Adjusts the weight, rank, or threshold for designated vectors and emits `vector.steered` events. Supports both explicit delta notation and natural language directives.

```bash
# Adjust a specific vector weight by delta
zqk vector steer "VEC-SECURITY=+0.1"

# Set an explicit weight value using '=' or ':'
zqk vector steer "VEC-SECURITY:0.95"

# Steer vectors using natural language
zqk vector steer "prioritize reliability strictly"

# Emit structured JSON or YAML output
zqk vector steer "VEC-RELIABILITY=+0.05" -f json
zqk vector steer "VEC-RELIABILITY=+0.05" -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-f, --format` | `text` | Output format: `text`, `table`, `json`, or `yaml` (`yml`). |

---

## 4. N-Vector Evaluation Telemetry Schema

Across `text`, `json`, and `yaml` formats, `zqk vector evaluate` emits structured N-Vector evaluation telemetry so operators and autonomous agents can diagnose threshold breaches and active steering adjustments without scraping unstructured prose.

| Field | Scope | Type | Description |
| :--- | :--- | :--- | :--- |
| `overall_health_score` | Top-level | `float64` | Weighted aggregate health score across evaluated vectors (`0.00` to `1.00`). |
| `total_evaluated` | Top-level | `int` | Total number of vectors evaluated in the run. |
| `breached_count` | Top-level | `int` | Count of evaluated vectors whose score fell below configured `threshold`. |
| `breached_vector_ids` | Top-level | `[]string` | Deterministic list of vector IDs currently breaching their threshold (empty array when all pass). |
| `active_steering_offsets` | Top-level | `map[string]float64` | Map of vector IDs with non-zero weight steering offsets relative to their default baseline weight. |
| `results` | Top-level | `[]EvaluationResult` | Raw per-vector CEF evaluation results (`vector_id`, `dimension`, `score`, `threshold`, `breached`, `status`, `evaluated_at`). |
| `telemetry` | Top-level | `[]VectorTelemetry` | Per-vector N-Vector diagnostic telemetry entries. |
| `telemetry[].breach_delta` | Entry | `float64` | Signed distance between `score` and `threshold` (`score - threshold`); negative values quantify the breach deficit, non-negative values indicate headroom. |
| `telemetry[].steering_offset` | Entry | `float64` | Active weight steering offset applied to the vector relative to its baseline default weight (`0.00` when unsteered). |

---

## 5. Telemetry Output Examples (`text`, `json`, `yaml`)

### 5.1 `text` Output

```text
📊 Vector Evaluation Results:
─────────────────────────────────────────────────────────────────
  • VEC-SECURITY     (security    ): 0.78 / 0.85  [✗ BREACH]  delta=-0.07  steering=+0.10
  • VEC-RELIABILITY  (reliability ): 0.91 / 0.85  [✓ PASS]    delta=+0.06  steering=+0.00
─────────────────────────────────────────────────────────────────
Overall Weighted Health Score: 0.84 / 1.00 (Breached: 1/2)
Breached Vectors: VEC-SECURITY
Active Steering Offsets: VEC-SECURITY=+0.10
✓ Dispatched event 'vector.evaluated' (2 evaluations)
⚠️  Dispatched event 'vector.threshold_breached' (1 breaches)
```

### 5.2 `json` Output (`zqk vector evaluate --all -f json`)

```json
{
  "overall_health_score": 0.84,
  "total_evaluated": 2,
  "breached_count": 1,
  "breached_vector_ids": [
    "VEC-SECURITY"
  ],
  "active_steering_offsets": {
    "VEC-SECURITY": 0.1
  },
  "telemetry": [
    {
      "vector_id": "VEC-SECURITY",
      "dimension": "security",
      "score": 0.78,
      "threshold": 0.85,
      "breached": true,
      "breach_delta": -0.07,
      "steering_offset": 0.1
    },
    {
      "vector_id": "VEC-RELIABILITY",
      "dimension": "reliability",
      "score": 0.91,
      "threshold": 0.85,
      "breached": false,
      "breach_delta": 0.06,
      "steering_offset": 0
    }
  ],
  "results": [
    {
      "vector_id": "VEC-SECURITY",
      "dimension": "security",
      "score": 0.78,
      "threshold": 0.85,
      "breached": true,
      "status": "breached"
    }
  ]
}
```

### 5.3 `yaml` Output (`zqk vector evaluate --all -f yaml`)

```yaml
overall_health_score: 0.84
total_evaluated: 2
breached_count: 1
breached_vector_ids:
  - VEC-SECURITY
active_steering_offsets:
  VEC-SECURITY: 0.1
telemetry:
  - vector_id: VEC-SECURITY
    dimension: security
    score: 0.78
    threshold: 0.85
    breached: true
    breach_delta: -0.07
    steering_offset: 0.1
  - vector_id: VEC-RELIABILITY
    dimension: reliability
    score: 0.91
    threshold: 0.85
    breached: false
    breach_delta: 0.06
    steering_offset: 0
```

---

## 6. Fail-Closed Negative Boundaries & Actionable Diagnostics

Both `zqk vector` and `zqk explain` enforce fail-closed validation on all operator inputs. When a negative boundary is triggered, the command returns a non-zero exit status, guarantees **zero state mutation** (no registry writes or kernel event dispatches), and emits an actionable fix hint formatted via `paths.CLIUsage`.

| Command | Negative Boundary Condition | Fail-Closed Behavior & Actionable Fix Hint |
| :--- | :--- | :--- |
| `zqk vector list` / `evaluate` / `steer` | Invalid `-f, --format` value (e.g., `-f xml`) | Rejects unsupported format before mutating state; lists supported formats (`table`, `text`, `json`, `yaml`) with a `zqk vector ... -f json` usage hint. |
| `zqk vector evaluate` | Unknown vector ID (e.g., `zqk vector evaluate VEC-UNKNOWN`) | Fails closed with unknown vector error and directs the operator to inspect registered IDs via `zqk vector list`. |
| `zqk vector evaluate` | Mutually exclusive `VEC-ID` + `--all` or `>1` positional arguments | Rejects ambiguous invocation with explicit usage guidance (`zqk vector evaluate --all` or `zqk vector evaluate <VEC-ID>`). |
| `zqk vector steer` | Missing/empty directive, missing target vector (`=+0.1`), or non-finite delta/weight (`NaN`, `Inf`, non-numeric) | Aborts before registry mutation and prints explicit delta/NL syntax guidance via `paths.CLIUsage("vector", "steer", ...)`. |
| `zqk vector steer` | Natural-language directive without a recognizable dimension keyword | Fails closed without guessing a target vector; prompts operator to pass a vector ID (e.g., `VEC-SECURITY=+0.1`) or valid dimension keyword. |
| `zqk explain` | Invalid `-f, --format` value (e.g., `-f csv`) | Rejects unsupported format immediately (`want table|text|json|yaml`) with actionable `zqk explain` usage hint. |
| `zqk explain` | Unknown vocabulary `--scheme` ID or empty acronym query | Fails closed without falling back silently to unrelated schemes; reports default scheme ID and usage hint. |
| `zqk explain <term>` | Unknown kernel acronym | Fails closed with closest fuzzy suggestions (`Did you mean: ...?`) and directs operator to run `zqk explain` without arguments to list all registered acronyms. |

---

## 7. Canonical CLI Alias Hygiene

To guarantee self-explaining CLI parity and zero shadowed command/alias collisions (enforced statically by `zqk-vet --suite config_sync`), operators and scripts should prefer canonical command paths over deprecated or ambiguous aliases:

| Domain | Canonical Command | Alias / Secondary Form | Notes |
| :--- | :--- | :--- | :--- |
| Object Minting | `zqk object new` | `zqk object create` (alias: `add`) | `zqk object new` is the modern ergonomic entry point; `zqk object create` retains `add` as its non-colliding alias without shadowing `new`. |
| Priority Plans | `zqk plan` | `zqk pplan` | `zqk plan` is the canonical priority plan namespace; `zqk pplan` is maintained without colliding with `plan` subcommand routing. |
| Onboarding | `zqk system start-here` | `zqk system quickstart` | `zqk system start-here` is the primary interactive onboarding command; `zqk system quickstart` operates without shadowing `start-here`. |

Run `go run ./cmd/zqk-vet --suite config_sync` to verify zero shadowed CLI command or alias collisions across the command tree.

---

## 8. Related Guides & Subsystems

- **Natural Language Steering (`zqk steer`)**: See [CLI_STEER_SUBSYSTEM_GUIDE.md](CLI_STEER_SUBSYSTEM_GUIDE.md) for workspace-wide natural language steering, `--dry-run` previews, and `zqk steer reset`.
- **CLI Command Taxonomy**: See [CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md](CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md) for global `--context` profiles, canonical command namespaces, and output formatting flags.
