# CLI Scenario Evaluation Subsystem Operational & Architectural Guide

> **Subsystem**: `cmd/zqk/eval`, `pkg/eval`  
> **Primary Commands**: `zqk eval run`, `zqk eval matrix`, `zqk eval validate`, `zqk eval llm-scrutiny`, `zqk eval parity`, `zqk eval reduce`  
> **Output Formats**: `table`, `json`, `yaml`, `markdown` (`md`)

---

## 1. Purpose & Architecture

The `zqk eval` subsystem provides deterministic, fast-path structural and lexical evaluation against declarative YAML eval templates as well as blind rubric parity and skill reduction workflows:

1. **Fast-Path Go AST & Hygiene Audits (`zqk eval run`)**: Evaluates Go packages or files against weighted quality dimensions (`DOCSIG`, `EFFPERF`, `ERRHYG`, `HCODE`) and policy rules (including `POL-CODE-006` filesystem abstraction enforcement). Optionally auto-mints `technical_debt` objects in the Knowledge Kernel when scores drop below threshold (`--auto-mint=true`, disable with `--auto-mint=false` in read-only CI checks).
2. **Convergence Session Matrix Scoring (`zqk eval matrix`)**: Links an active or archived convergence session (`--session-id`) to an evaluation template, computing dimension scores and recording verifiable results into the convergence matrix.
3. **LLM Transcript & Swarm Scrutiny (`zqk eval llm-scrutiny`)**: Analyzes agent transcripts, swarm traces, and telemetry logs to compute per-model correctness rankings and prompt-tuning feedback loops.
4. **Template Schema Validation (`zqk eval validate`)**: Enforces strict schema invariants (dimension weights, threshold bounds `1.0–5.0`, target globs, and fast-path rule definitions) before templates are committed.
5. **Import Parity Evaluation (`zqk eval parity`)**: Compares original prompt-driven skills or personas (Arm A) against imported kernel graph objects (Arm B) on identical scenarios using blind rubric grading, reporting delivery diffs and persisting parity gate records.
6. **Skill Reduction & Baseline Probes (`zqk eval reduce`)**: Measures behavioral effect over baseline (`--baseline-probe`), verifies shorter candidate skill text on held-out scenarios with repeated-run ambiguity checks, preserves recoverable snapshots, and enforces parity gating on imported skills.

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

The template is validated before any target is scanned, and failed runs persist their remediation records; see [section 3](#3-template-validation--remediation-records).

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
| `-f, --format` | profile default | Output format: `table`, `json`, `yaml`, `markdown` (`md`). |
| `--json` | `false` | Shorthand flag to force JSON output. |

Session lookup is read-only and resolves the same planes `zqk object get` reads: the draft plane (`.zqk/object_drafts/`, where a freshly created session lands), the CAS index, the stream overlay, and plain `.zqk/process` YAML. It never opens `.zqk/wal/object.wal`. An unknown session ID fails with `session <ID>: object not found` and a non-zero exit.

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
| `--include-user-logs` | `false` | Include user-level / machine-wide agent harness logs outside the project root. |
| `-f, --format` | `table` | Output format: `table`, `json`, `yaml`, `markdown` (`md`). |

### `zqk eval validate`

Validate a template specification before committing:

```bash
zqk eval validate --file .zqk/eval/templates/go-ast-hygiene.yaml
```

Rejected templates exit non-zero; see [section 3](#3-template-validation--remediation-records) for the rules.

---

## 3. Template Validation & Remediation Records

### Rule-set validation

Validation is fail-closed: `zqk eval validate` exits non-zero, and `zqk eval run` / `zqk eval matrix` refuse to load the template, when:

| Condition | Typed error (`pkg/eval`) |
| :--- | :--- |
| A `fast_path.rules` entry names a rule the engine does not implement | `ErrUnknownFastPathRule` |
| A `fast_path.rules` entry is blank, or a known rule has a missing or malformed argument (for example `line_limit: many`) | `ErrInvalidFastPathRule` |
| The template declares no `fast_path.rules` and no `rubric_items` (an empty rule set would score every target 5.0) | `ErrEmptyRuleSet` |

Supported `fast_path.rules` forms:

| Rule | Checks |
| :--- | :--- |
| `no_raw_os_calls` | `POL-CODE-006` direct `os.*` filesystem calls in Go targets. |
| `text_present:<pattern>` / `text_absent:<pattern>` | The pattern appears in at least one target file, or appears in none. Regexes match against the whole file, so per-line `^`/`$` anchors require `(?m)`. |
| `line_limit:<n>` / `word_limit:<n>` | Each target file stays within `n` lines or words (`n` must be a positive integer). |
| `new_file_matching:<glob>` | At least one target file matches the glob. |
| `file_unchanged:<path>[:<sha256>]` | The file matches `target.baseline_dir` or the given hash. |

### Remediation records

With `--auto-mint` (the default), a failed `zqk eval run` writes one `technical_debt` object (`status: originated`, `debt_type: maintainability`, `impact_assessment` from `remediation.priority`, defaulting to `high`) through kernel storage. Its id appears under **Minted Remediations** (`remediations` in JSON/YAML) only after it has been read back, so `zqk object count technical_debt` always includes every listed id. If nothing could be written, the run lists no id and prints **Remediation Not Recorded** (`remediation_error`) with the reason. The run still exits non-zero.

---

## 4. Import Parity & Skill Reduction Commands

### `zqk eval parity`

Compare Arm A (original prompt-driven markdown files) against Arm B (imported `agent_skill` or `persona` objects delivered from the kernel graph) on identical scenarios:

```bash
# Evaluate import parity and emit structured YAML
zqk eval parity --targets SKILL-001 --original-dir ./skills --scenario-set ./scenarios.yaml -f yaml

# Evaluate multiple targets in JSON format
zqk eval parity --targets SKILL-001,PER-001 --original-dir ./skills --scenario-set ./scenarios.yaml -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-t, --targets` | *(required)* | Comma-separated imported skill or persona IDs (or file paths) to evaluate. |
| `--original-dir` | `""` | Path to original prompt-driven markdown file or directory. |
| `-s, --scenario-set` | *(required)* | Path to scenario set YAML file or directory. |
| `--runs-dir` | `""` | Optional directory containing pre-executed arm run folders. |
| `--prepared-context-file` | `""` | Optional file containing prepared context text for Arm B. |
| `--min-samples` | `3` | Minimum paired item samples required before declaring parity. |
| `--save-gate` | `true` | Persist parity gate record for downstream reduction/edit workflows. |
| `-f, --format` | `table` | Output format: `table`, `json`, `yaml`. |

### `zqk eval reduce`

Probe baseline vs. with-skill behavioral lift or evaluate a shorter candidate skill text on held-out scenarios with repeated-run ambiguity checking:

```bash
# Run a baseline probe (no skill vs with_skill) in structured YAML
zqk eval reduce --skill SKILL-001 --scenario-set ./scenarios.yaml --baseline-probe -f yaml

# Evaluate a shorter candidate skill text with 3 repeats and JSON output
zqk eval reduce --skill SKILL-001 --scenario-set ./scenarios.yaml --candidate-file ./candidate.md --repeats 3 -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--skill` | *(required)* | Skill ID or path to skill markdown/YAML file. |
| `-s, --scenario-set` | *(required)* | Path to scenario set YAML file or directory. |
| `--baseline-probe` | `false` | Run baseline (no skill) vs. `with_skill` probe and report moved rubric items. |
| `--candidate-file` | `""` | Path to shorter candidate skill text file to verify against held-out scenarios. |
| `--runs-dir` | `""` | Optional directory containing pre-executed arm run folders. |
| `--repeats` | `1` | Repeated runs per scenario (`>= 2` enables ambiguity disagreement check); reads 1-based `run-1..run-N` folders under `--runs-dir` (base folder is not repeat 0). |
| `--imported` | `false` | Treat skill as imported (requires `parity_shown` gate before reduction). |
| `--force` | `false` | Bypass reduction guardrails (permitted only for non-imported skills). |
| `--save-snapshot` | `true` | Preserve a versioned recoverable snapshot of earlier skill text when accepted (defaults off outside a `.zqk` project; fails if explicitly set outside one). |
| `-f, --format` | `table` | Output format: `table`, `json`, `yaml`. |

Notes on `--runs-dir`, repeats, and exit codes:
- Repeat folders use 1-based numbering (`<arm>/<scenario>/run-1` .. `run-N`), even at `--repeats 1`. The base folder `<arm>/<scenario>` is graded by `--baseline-probe`, not as repeat 0.
- Missing repeat or base folders under `--runs-dir` fail closed with an explicit error, and grading never descends into nested `run-<n>` subfolders.
- `--baseline-probe` grades one run per arm and rejects `--repeats > 1`.
- Rejected or non-shorter candidates exit non-zero (pass `--force` for non-imported skills to override the length check).
- `text_present` / `text_absent` regex patterns match against the whole file, so per-line `^` and `$` anchors require `(?m)`.

---

## 5. `POL-CODE-006` Filesystem Abstraction Scope

The Go AST hygiene template (`EVAL-GO-AST-HYGIENE-V1`) enforces `POL-CODE-006`, requiring direct filesystem I/O operations (`os.ReadFile`, `os.WriteFile`, `os.Stat`, `os.ReadDir`, `os.MkdirAll`, `os.Remove`, `os.Rename`, `os.OpenFile`, etc.) to route through `pkg/utils/fileutil` so test-isolation guards and atomic-write invariants remain universally enforced. Non-filesystem process and environment calls (`os.Getpid`, `os.Getuid`, `os.Environ`, `os.Getenv`) are intentionally excluded to eliminate false positives.

---

## 6. Related Documentation

- [Generic Scenario Evaluation Framework](../architecture/GENERIC_SCENARIO_EVALUATION_FRAMEWORK.md)
- [Scenario Convergence Matrix Engine](../architecture/SCENARIO_CONVERGENCE_MATRIX_ENGINE.md)
- [CLI System Subsystem Guide](./CLI_SYSTEM_SUBSYSTEM_GUIDE.md)
