# ADR: Native AST Refactor and Impact Engine

**Status:** Accepted

## Context

Agents and humans need safe, type-aware code changes: rename a symbol, move a
declaration, apply a structured edit, and understand the blast radius of a change
before making it. Text search and regex replacement cannot distinguish
declarations from same-named identifiers in other packages, and they offer no
guarantee that the result still compiles.

`zqk grep` already provides trigram and polyglot AST search (see the
[polyglot AST search roadmap](POLYGLOT_AST_SEARCH_ROADMAP.md)). It is read-only.
This ADR adds the write side and a dedicated impact analysis, without adding any
external dependency or shelling out to a third-party refactoring tool.

## Decision

Introduce `pkg/refactor`, an in-process engine built on the Go standard library
(`go/ast`, `go/parser`, `go/types`) behind a language-provider registry.

- **Registry.** `refactor.Registry` maps canonical languages (`go`, `typescript`,
  `python`, plus aliases `ts`, `tsx`, `js`, `jsx`, `javascript`, `py`, `python3`)
  and file extensions to a `LanguageProvider`. `refactor.DefaultRegistry()` ships
  with `GoProvider`, `TypeScriptJSProvider`, and `PythonProvider` registered.
  When both `--lang` and hint file path are omitted, `ResolveForRoot` inspects
  workspace files to auto-detect the target language.
- **Provider contract.** A provider implements `PlanRename`, `PlanMove`,
  `PlanEdit` and `AnalyzeImpact`. Planning is pure: it returns a `Plan` holding
  the changes, a diff preview and diagnostics, and never writes to disk.
- **Dry-run by default.** The registry writes files only when the request sets
  `Apply`. The CLI and MCP surfaces expose this as `--apply`, an explicit opt-in.
- **Typed diagnostics.** Failures are `RefactorError` values carrying a kind, a
  stable code (for example `RENAME_NO_MATCH`), a source position and remediation
  hints. Callers convert them with `refactor.ToDiagnostic`.
- **Type-aware resolution.** Go renames load and type-check the affected
  packages with `go/types`, so only references bound to the declared object are
  rewritten; a workspace that does not type-check fails with
  `RENAME_TYPECHECK_FAILED` instead of producing a partial rename. Moves and
  edits re-parse source files and reject unparseable input with
  `GO_PARSE_FAILED`, and rewritten files are re-printed with `go/format`.
- **Polyglot lexical & AST extraction.** `TypeScriptJSProvider` (`.ts`, `.tsx`,
  `.js`, `.jsx`, `.mjs`, `.cjs`) and `PythonProvider` (`.py`, `.pyi`) reuse
  `pkg/search` zero-dependency AST extractors and stateful comment/string
  sanitizers (`//`, `/* */`, `` `...` ``, `#`, `"""..."""`, `'''...'''`) so
  renames and impact scans never mutate comments or string literals, and `move`
  extracts brace-delimited (TS/JS) or indent-delimited (Python) declaration blocks.

- **Root confinement.** Every file a plan touches is resolved inside the
  requested root; anything outside fails with `PATH_OUTSIDE_ROOT`.

## Surfaces

| Surface | Entry point |
|---------|-------------|
| CLI | `zqk refactor rename`, `zqk refactor move`, `zqk refactor edit` |
| CLI | `zqk impact <symbol>` |
| MCP (native) | `zqk_refactor_rename`, `zqk_refactor_move`, `zqk_impact` |
| MCP (CLI bridge) | `zqk_refactor_edit` |

The CLI commands are declared as command specs under `.zqk/cli/specs/` and use
the generated command builders in `pkg/cli/bldr_cli_cmd_v1`.

The three native MCP tools are registered in-process by `pkg/mcp` and call the
same `refactor.DefaultRegistry()` as the CLI, with no subprocess. They follow
the same safety rules:

- `apply` defaults to `false`. Only an explicit boolean `true` writes files; any
  other value (missing, a string, a number) is treated as a dry-run.
- The optional `dir` argument is resolved relative to the MCP server's project
  root. Traversal (`../..`) and symlink escapes are rejected.
- Missing required arguments return an elicitation error naming the argument.

The CLI bridge also derives tools from the cobra tree, which would produce the
same names. A CLI-derived tool never overwrites a native tool that already has
an in-process handler, so the native implementation always wins.
`zqk_refactor_edit` has no native counterpart and is served by the bridge.

The native tools are part of the `kernel` and `full` MCP profiles. They are not
added to the lean `minimal` default profile, whose size is fixed.

## Consequences

- One implementation serves humans, scripts and agents.
- Nothing is written without `--apply`, so previews are safe to run repeatedly.
- Output is available as `json`, `yaml` or `table`. On failure, structured
  formats print an `error` envelope with the diagnostic before the command exits
  non-zero.
- Adding a language means implementing one interface and registering it.
- The engine has no new third-party modules, which keeps the dependency surface
  of the open-core build unchanged.
