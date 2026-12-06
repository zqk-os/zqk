# CLI Eval Subsystem Guide

## Overview

The **ZQK CLI Eval Subsystem** (`cmd/zqk/eval` and `pkg/eval`) executes declarative scenario evaluations against repository targets, convergence sessions (CVS), and agent telemetry logs. It combines fast-path AST/regex structural checks, multi-dimensional quality scorecards, automated remediation object minting, and LLM model correctness scrutiny.

```mermaid
flowchart TD
    CmdEval["zqk eval"]
    CmdRun["zqk eval run"]
    CmdValidate["zqk eval validate"]
    CmdMatrix["zqk eval matrix"]
    CmdScrutiny["zqk eval llm-scrutiny"]

    Engine["pkg/eval (Template & Scorecard Engine)"]
    Scrutiny["LLM Transcript & Trace Analyzer"]
    Kernel["Knowledge Kernel CAS (technical_debt / CVS)"]

    CmdEval --> CmdRun
    CmdEval --> CmdValidate
    CmdEval --> CmdMatrix
    CmdEval --> CmdScrutiny

    CmdRun --> Engine
    CmdValidate --> Engine
    CmdMatrix --> Engine
    CmdScrutiny --> Scrutiny
    Engine -->|"auto-mint on threshold failure"| Kernel
```

## Subcommands & Flags

### `zqk eval run`

Runs fast-path structural/lexical checks and multi-dimensional quality evaluations against target files or directories specified in (or overridden on) an evaluation template.

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-t, --template string` | `""` | Path or identifier of the eval template |
| `-p, --target string` | `""` | Target file or directory override |
| `--auto-mint` | `true` | Automatically mint kernel `technical_debt` on threshold failure |
| `--json` | `false` | Output scorecard in JSON format |
| `-f, --format string` | profile default | Global structured output format (`json`, `yaml`, `table`) |

```bash
zqk eval run --template .zqk/eval/templates/go-hygiene.yaml --target pkg/eval
zqk eval run --template .zqk/eval/templates/go-hygiene.yaml --auto-mint=false --json
```

### `zqk eval validate`

Performs strict schema and semantic validation of an eval template, verifying dimension weights, threshold ranges (`1.0`–`5.0`), target patterns, and fast-path rules.

```bash
zqk eval validate --file ./eval_template.yaml
```

### `zqk eval matrix`

Connects an active or target convergence session (CVS) to an evaluation template, computing dimension scores and recording results into the convergence matrix.

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-s, --session-id string` | `""` | Convergence session ID (e.g. `CVS-001`) |
| `-t, --template string` | `""` | Path or identifier of the eval template |
| `--json` | `false` | Output matrix evaluation results in JSON |

```bash
zqk eval matrix --session-id CVS-001 --template ast-hygiene
```

### `zqk eval llm-scrutiny`

Scrutinizes agent transcripts, swarm traces, and telemetry logs to evaluate LLM correctness by model and produce quality rankings.

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-f, --format string` | `"table"` | Output format (`table`, `json`, `markdown`) |
| `-l, --logs string` | auto-discover | Path to log file or directory |
| `-m, --model string` | `""` | Filter scrutiny to a specific model name |
| `-s, --since duration` | `168h` | Only scrutinize logs modified within this duration |
| `--top int` | `10` | Limit report to top N ranked models |

```bash
zqk eval llm-scrutiny
zqk eval llm-scrutiny --logs .zqk/logs/ --format markdown
zqk eval llm-scrutiny --format json --top 5
```

## Verification

- Template validation fails closed on missing dimensions, out-of-range thresholds, or malformed fast-path rules.
- `cmd/zqk/eval` and `pkg/eval` are verified with `-race` unit tests and `zqk-vet --suite docs` (0 findings).
