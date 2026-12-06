# CLI Eval Subsystem Architectural Guide

## Executive Summary

The **ZQK Evaluation Subsystem (`zqk eval`)** provides deterministic, template-driven quality scoring, convergence matrix benchmarking, and LLM interaction scrutiny across the Zen Quantum Kernel (ZQK). It enables engineering teams and autonomous swarms to verify codebases, templates, and agent transcripts against falsifiable multi-dimensional thresholds—with structured `text`, `json`, `yaml`, and `markdown` output parity for CI/CD pipelines and automated remediation.

---

## Architectural Topology & Flow

```mermaid
flowchart TD
    subgraph CLI ["CLI Surface (cmd/zqk/eval)"]
        E_VAL["zqk eval validate\n(Template Schema Verification)"]
        E_RUN["zqk eval run\n(Single-Target Scenario Scoring)"]
        E_MAT["zqk eval matrix\n(Multi-Scenario Convergence Matrix)"]
        E_LLM["zqk eval llm-scrutiny\n(Transcript & Trace Model Ranking)"]
    end

    subgraph ENGINE ["Evaluation Engine (pkg/eval)"]
        LOADER["eval.LoadTemplate()\n(.zqk/eval/templates/*.yaml)"]
        RUNNER["eval.NewEngine(root).Execute()"]
        MATRIX["eval.NewMatrixEngine(root).ExecuteMatrix()"]
        SCRUTINY["eval.NewLLMScrutinyParser() +\neval.NewScrutinyEvaluator()"]
    end

    subgraph OUTPUT ["Structured Output & Persistence"]
        FMT["Formatters\n(text | json | yaml | markdown)"]
        METRICS["eval.SaveMetrics(root, report)"]
        REM["Optional Auto-Mint Remediation\n(--auto-mint)"]
    end

    E_VAL --> LOADER
    E_RUN --> LOADER --> RUNNER --> FMT
    RUNNER --> REM
    E_MAT --> LOADER --> MATRIX --> FMT
    E_LLM --> SCRUTINY --> METRICS
    SCRUTINY --> FMT
```

---

## Subsystem Layout

```
cmd/zqk/eval/
├── eval.go          # Cobra command suite: run, validate, matrix, llm-scrutiny
└── eval_test.go     # Integration tests for all subcommands and output formats

pkg/eval/
├── template.go      # EvalTemplate schema loading and validation
├── engine.go        # Single-target scenario execution, composite scoring, remediation
├── matrix.go        # Multi-scenario convergence matrix execution and variance reporting
├── scrutiny.go      # JSONL transcript and trace log parsing + model correctness ranking
└── format.go        # Markdown and table report formatters
```

---

## Command Taxonomy: `zqk eval`

### 1. `zqk eval validate`

Validates an evaluation template YAML file for required schema fields, dimension weights, and thresholds before execution.

- **Flags:**
  - `--file <path>` (required): Path to the evaluation template YAML file.
- **Example:**
  ```bash
  zqk eval validate --file .zqk/eval/templates/go-ast-hygiene.yaml
  ```

### 2. `zqk eval run`

Executes a scenario evaluation template against a target package or directory, computes per-dimension and composite scores (out of `5.0`), lists rule violations, and fails closed (non-zero exit) when the composite or dimension thresholds are not met.

- **Template Resolution:** Accepts either a direct file path or a template name resolved under `.zqk/eval/templates/<name>.yaml`.
- **Flags:**
  - `--template <path|name>` (required): Evaluation template path or name.
  - `--target <path>`: Target directory or package to evaluate.
  - `--auto-mint`: Automatically mint remediation kernel objects for detected violations (set `--auto-mint=false` for read-only CI checks).
  - `--json`: Shorthand for JSON output.
  - `-f, --format <text|json|yaml|markdown>`: Structured output format (`yaml`/`yml`, `json`, `markdown`/`md`, or default human-readable text).
- **Examples:**
  ```bash
  # Human-readable scorecard (read-only)
  zqk eval run --template go-ast-hygiene --target pkg/eval --auto-mint=false

  # Structured YAML output for CI gates
  zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml --target pkg/eval --auto-mint=false -f yaml

  # Markdown scorecard for PR comments
  zqk eval run --template go-ast-hygiene --target pkg/eval --auto-mint=false -f markdown
  ```

### 3. `zqk eval matrix`

Runs a convergence matrix evaluation bound to a session ID, aggregating pass rates, mean scores, and variance across scenarios.

- **Flags:**
  - `--session-id <id>` (required): Session identifier for the convergence matrix run.
  - `--template <path>` (required): Evaluation template path.
  - `--json`: Shorthand for JSON output.
  - `-f, --format <text|json|yaml|markdown>`: Structured output format (`json`, `yaml`/`yml`, `markdown`/`md`, or default summary line).
- **Examples:**
  ```bash
  zqk eval matrix --session-id sess-demo-001 --template .zqk/eval/templates/go-ast-hygiene.yaml -f yaml
  zqk eval matrix --session-id sess-demo-001 --template .zqk/eval/templates/go-ast-hygiene.yaml -f markdown
  ```

### 4. `zqk eval llm-scrutiny`

Parses agent transcript logs (`.jsonl`) and LLM trace logs (`.log`), ranks models by interaction correctness and efficiency, persists evaluation metrics via `eval.SaveMetrics`, and emits structured reports.

- **Flags:**
  - `--logs <path>`: Specific `.jsonl`/`.log` file or directory to scan (defaults to auto-discovering workspace logs).
  - `--model <name>`: Case-insensitive filter for a specific model name.
  - `--since <duration>`: Only include logs modified within the specified duration window.
  - `--top <n>`: Limit output to the top `N` ranked models.
  - `-f, --format <table|json|yaml|markdown>`: Output format (`table` default, `json`, `yaml`/`yml`, or `markdown`/`md`).
- **Examples:**
  ```bash
  # Rank all discovered workspace transcripts in table format
  zqk eval llm-scrutiny

  # Filter a specific transcript and emit YAML for automation
  zqk eval llm-scrutiny --logs ./logs/transcript.jsonl --top 5 -f yaml

  # Generate a Markdown ranking report for the last 24h
  zqk eval llm-scrutiny --since 24h -f markdown
  ```

---

## Structured Output Parity

All execution and scrutiny subcommands support deterministic machine-readable serialization for CI pipelines and downstream tooling:

| Subcommand | Default Output | `-f json` / `--json` | `-f yaml` / `yml` | `-f markdown` / `md` |
| :--- | :--- | :--- | :--- | :--- |
| `zqk eval validate` | Validation confirmation line | N/A | N/A | N/A |
| `zqk eval run` | ASCII scorecard with dimension scores & violations | Full `EvalResult` JSON | Full `EvalResult` YAML | Markdown scorecard table |
| `zqk eval matrix` | Single-line convergence summary | Full `MatrixResult` JSON | Full `MatrixResult` YAML | Convergence matrix table |
| `zqk eval llm-scrutiny` | Ranked ASCII table | Full scrutiny report JSON | Full scrutiny report YAML | Markdown ranking report |

---

## Fail-Closed Verification & CI Integration

1. **Non-Zero Exit on Failure:** `zqk eval run` returns an error whenever `result.Passed == false`, ensuring CI jobs fail closed on quality regressions.
2. **Read-Only CI Mode:** Pass `--auto-mint=false` in CI workflows to prevent unsolicited write mutations to `.zqk/process/`.
3. **Clean Documentation Standards:** Template IDs and session examples should use clear semantic identifiers (e.g., `go-ast-hygiene`, `sess-demo-001`). Never embed internal nanos-hex kernel identifiers in public documentation.
