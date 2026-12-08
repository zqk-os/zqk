# CLI Scenario Evaluation Subsystem Operational & Architectural Guide

> **Subsystem**: `cmd/zqk/eval`, `pkg/eval`  
> **Primary Commands**: `zqk eval run`, `zqk eval matrix`, `zqk eval validate`, `zqk eval llm-scrutiny`  
> **Output Formats**: `table`, `json`, `yaml`, `markdown` (`md`)

---

## 1. Purpose & Architecture

The `zqk eval` subsystem provides deterministic, fast-path structural and lexical evaluation against declarative YAML eval templates. It powers three complementary verification workflows:

1. **Fast-Path Go AST & Hygiene Audits (`zqk eval run`)**: Evaluates Go packages or files against weighted quality dimensions (`DOCSIG`, `EFFPERF`, `ERRHYG`, `HCODE`) and policy rules (including `POL-CODE-006` filesystem abstraction enforcement). Optionally auto-mints `technical_debt` objects in the Knowledge Kernel when scores drop below threshold (`--auto-mint=true`, disable with `--auto-mint=false` in read-only CI checks).
2. **Convergence Session Matrix Scoring (`zqk eval matrix`)**: Links an active or archived convergence session (`--session-id`) to an evaluation template, computing dimension scores and recording verifiable results into the convergence matrix.
3. **LLM Transcript & Swarm Scrutiny (`zqk eval llm-scrutiny`)**: Analyzes agent transcripts, swarm traces, and telemetry logs to compute per-model correctness rankings and prompt-tuning feedback loops.
4. **Template Schema Validation (`zqk eval validate`)**: Enforces strict schema invariants (dimension weights, threshold bounds `1.0–5.0`, target globs, and fast-path rule definitions) before templates are committed.

---

## 2. Command Reference

### `zqk eval run`

Execute an evaluation template against a target package or directory:

```bash
# Evaluate a Go package with structured YAML output (read-only, no auto-minting)
zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml --target pkg/eval --auto-mint=false -f yaml

# Emit deterministic Markdown scorecard for GitHub Actions job summaries
zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml --target pkg/federation --auto-mint=false -f markdown >> "$GITHUB_STEP_SUMMARY"

# Emit machine-readable JSON scorecard
zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml --target pkg/validation --auto-mint=false -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-t, --template` | *(required)* | Path or template ID (e.g., `.zqk/eval/templates/go-ast-hygiene.yaml`). |
| `-p, --target` | template default | Target file or directory override. |
| `--auto-mint` | `true` | Automatically mint kernel `technical_debt` objects on threshold failure. Pass `--auto-mint=false` for read-only CI or dry runs. |
| `-f, --format` | profile default | Output format: `table`, `json`, `yaml`, `markdown` (`md`). |
| `--json` | `false` | Shorthand flag to force JSON scorecard output. |

### `zqk eval matrix`

Score a convergence session against a declarative template:

```bash
zqk eval matrix --session-id CVS-001 --template .zqk/eval/templates/go-ast-hygiene.yaml -f yaml
zqk eval matrix --session-id CVS-001 --template .zqk/eval/templates/go-ast-hygiene.yaml -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-s, --session-id` | *(required)* | Convergence session identifier. |
| `-t, --template` | *(required)* | Path or identifier of the eval template. |
| `-f, --format` | profile default | Output format: `table`, `json`, `yaml`. |
| `--json` | `false` | Shorthand flag to force JSON output. |

### `zqk eval llm-scrutiny`

Rank model correctness and inspect failure categories across agent transcripts and swarm logs:

```bash
# Default table summary across last 7 days (168h)
zqk eval llm-scrutiny

# Filter to last 24h and emit structured YAML
zqk eval llm-scrutiny --since 24h --top 5 -f yaml

# Emit Markdown report from a custom log directory
zqk eval llm-scrutiny --logs .zqk/logs/ -f markdown
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-l, --logs` | auto-discover | Path to log file or directory. |
| `-m, --model` | *(all)* | Filter scrutiny to a specific model name. |
| `-s, --since` | `168h` | Only scrutinize logs modified within this duration. |
| `--top` | `10` | Limit report to top `N` ranked models. |
| `-f, --format` | `table` | Output format: `table`, `json`, `yaml`, `markdown`. |

### `zqk eval validate`

Validate a template specification before committing:

```bash
zqk eval validate --file .zqk/eval/templates/go-ast-hygiene.yaml
```

---

## 3. `POL-CODE-006` Filesystem Abstraction Scope

The Go AST hygiene template (`EVAL-GO-AST-HYGIENE-V1`) enforces `POL-CODE-006`, requiring direct filesystem I/O operations (`os.ReadFile`, `os.WriteFile`, `os.Stat`, `os.ReadDir`, `os.MkdirAll`, `os.Remove`, `os.Rename`, `os.OpenFile`, etc.) to route through `pkg/utils/fileutil` so test-isolation guards and atomic-write invariants remain universally enforced. Non-filesystem process and environment calls (`os.Getpid`, `os.Getuid`, `os.Environ`, `os.Getenv`) are intentionally excluded to eliminate false positives.

---

## 4. Related Documentation

- [Generic Scenario Evaluation Framework](../architecture/GENERIC_SCENARIO_EVALUATION_FRAMEWORK.md)
- [Scenario Convergence Matrix Engine](../architecture/SCENARIO_CONVERGENCE_MATRIX_ENGINE.md)
- [CLI System Subsystem Guide](./CLI_SYSTEM_SUBSYSTEM_GUIDE.md)
