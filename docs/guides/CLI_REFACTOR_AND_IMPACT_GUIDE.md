# CLI Refactor and Impact Guide

## Overview

`zqk refactor` makes AST-aware code changes and `zqk impact` reports the blast
radius of a symbol. Built-in providers cover **Go** (`go/ast` + `go/types`),
**TypeScript / JavaScript** (`.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs`),
**Python** (`.py`, `.pyi`), and **Rust** (`.rs`) in-process with zero network
access or external tools. The design is recorded in the
[native AST refactor and impact engine ADR](../architecture/ADR_NATIVE_AST_REFACTOR_AND_IMPACT_ENGINE.md).

**Refactors are dry-run by default.** Nothing is written until you pass `--apply`.

## Shared flags

| Flag | Meaning |
|------|---------|
| `--dir` | Project root to operate in (default `.`) |
| `--lang` | Language provider (`go`, `typescript`/`ts`/`js`, `python`/`py`, `rust`/`rs`); auto-detected when omitted |
| `--format`, `-f` | `json` (default), `yaml` or `table` |
| `--apply` | Write changes (refactor commands only) |

## Rename

```bash
zqk refactor rename ComputeValue Doubled              # preview
zqk refactor rename ComputeValue Doubled --apply      # write
zqk refactor rename Run Execute --decl-file pkg/a/a.go --kind function
zqk refactor rename computeTotal sumValues --dir ./ts-app --lang typescript --apply
zqk refactor rename format_score render_score --dir ./py-app --lang python --apply
zqk refactor rename compute_total sum_values --dir ./rs-crate --lang rust --apply
```

Every reference is updated, including selector uses in other packages. If the
name is declared in several places the command fails with `RENAME_AMBIGUOUS`;
narrow it with `--decl-file` and `--kind`.

## Move

```bash
zqk refactor move Helper pkg/calc/calc.go pkg/calc/extra.go --apply
zqk refactor move EngineConfig src/engine.rs src/config.rs --dir ./rs-crate --lang rust --apply
```

Moves a top-level declaration between files of the same package (or module/crate for polyglot providers). Paths are
relative to `--dir` and must stay inside it.

## Edit

```bash
zqk refactor edit pkg/calc/extra.go --action append \
  --template 'func Added() int { return 2 }'
zqk refactor edit pkg/calc/calc.go --action replace --target 'return 2' \
  --template 'return 4'
```

Actions are `replace` and `append`. For `replace`, `--target` is the exact text
to substitute (the first occurrence is replaced); `append` adds `--template` at
the end of the file.

## Impact

```bash
zqk impact ComputeValue
zqk impact ComputeValue --format table
zqk impact computeTotal --dir ./ts-app --lang typescript
zqk impact format_score --dir ./py-app --lang python
zqk impact compute_total --dir ./rs-crate --lang rust
```

The report lists declarations, references and call sites with file, line and
column, plus a `blast_radius` summary: counts for each category and the sorted
list of affected files. `impact` never modifies files.

## Reading results

A refactor result is a plan: `dry_run`, `applied`, a list of `changes` (file,
description, diff preview) and optional `diagnostics`. Failures exit non-zero.
With `json` or `yaml` the diagnostic is printed first as an `error` object:

```json
{"error": {"code": "RENAME_NO_MATCH", "kind": "AmbiguousMatch", "message": "..."}}
```

Common codes: `RENAME_NO_MATCH`, `RENAME_AMBIGUOUS`, `MOVE_SYMBOL_NOT_FOUND`,
`MOVE_DEST_CONFLICT`, `EDIT_TARGET_NOT_FOUND`, `IMPACT_NO_DECL`,
`UNSUPPORTED_LANGUAGE`, `PATH_OUTSIDE_ROOT`.

## MCP tools

MCP clients get native, in-process tools for the same engine:

| Tool | Required arguments | Optional arguments |
|------|--------------------|--------------------|
| `zqk_refactor_rename` | `symbol`, `new_name` | `decl_file`, `symbol_kind`, `dir`, `lang`, `apply` |
| `zqk_refactor_move` | `symbol`, `from_file`, `to_file` | `dir`, `lang`, `apply` |
| `zqk_impact` | `symbol` | `decl_path`, `dir`, `lang` |

`apply` defaults to `false`. Only a boolean `true` writes files, so an agent
previews first and passes `apply: true` after reviewing the plan. `dir` is
relative to the MCP server's project root and cannot escape it. Structured edits
are available as `zqk_refactor_edit`, which is derived from the CLI command.

The native tools are included in the `kernel` and `full` MCP profiles. Start the
server with `zqk mcp serve --profile kernel` (or set `ZQK_MCP_PROFILE=kernel`) to
expose them; the default `minimal` profile keeps its small fixed tool set.

## Related

- [Polyglot AST search roadmap](../architecture/POLYGLOT_AST_SEARCH_ROADMAP.md)
  for read-only `zqk grep --refs`, `--callers` and `--impact`.
