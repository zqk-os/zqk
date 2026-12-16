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

- **Registry.** `refactor.Registry` maps a language (or a file extension) to a
  `LanguageProvider`. `refactor.DefaultRegistry()` ships with the Go provider.
  Other languages register additional providers without touching callers.
- **Provider contract.** A provider implements `PlanRename`, `PlanMove`,
  `PlanEdit` and `AnalyzeImpact`. Planning is pure: it returns a `Plan` holding
  the changes, a diff preview and diagnostics, and never writes to disk.
- **Dry-run by default.** The registry writes files only when the request sets
  `Apply`. The CLI and MCP surfaces expose this as `--apply`, an explicit opt-in.
- **Typed diagnostics.** Failures are `RefactorError` values carrying a kind, a
  stable code (for example `RENAME_NO_MATCH`), a source position and remediation
  hints. Callers convert them with `refactor.ToDiagnostic`.
- **Preflight type-checking.** Go renames and moves are type-checked before and
  after the planned edit; a plan that would break compilation is rejected.

## Surfaces

| Surface | Entry point |
|---------|-------------|
| CLI | `zqk refactor rename`, `zqk refactor move`, `zqk refactor edit` |
| CLI | `zqk impact <symbol>` |
| MCP | `zqk_refactor_rename`, `zqk_refactor_move`, `zqk_refactor_edit`, `zqk_impact` |

The CLI commands are declared as command specs under `.zqk/cli/specs/` and use
the generated command builders in `pkg/cli/bldr_cli_cmd_v1`. The MCP tools are
not hand-written: the CLI bridge discovers every non-hidden command in the cobra
tree and exposes it as a tool, so the CLI and MCP contracts cannot drift. Because
the flags are shared, MCP callers get the same dry-run default.

## Consequences

- One implementation serves humans, scripts and agents.
- Nothing is written without `--apply`, so previews are safe to run repeatedly.
- Output is available as `json`, `yaml` or `table`. On failure, structured
  formats print an `error` envelope with the diagnostic before the command exits
  non-zero.
- Adding a language means implementing one interface and registering it.
- The engine has no new third-party modules, which keeps the dependency surface
  of the open-core build unchanged.
