# ADR: Common Text Formatting Utility (`pkg/strutil`)

- **Status:** Accepted
- **Date:** 2026-12-27
- **Policy:** `POL-DOC-001`
- **Issue:** GH #3567

---

## Context

Private text formatters had spread across `cmd/` and `pkg/`. An inventory of non-test Go code at `d04ac8125` found:

| Family | Private helpers | Notes |
|---|---|---|
| Truncation / ellipsis | ~50 in 45 files | 8 behaviours: rune or byte limit, `...` / `…` / custom marker, marker inside or after the limit, limit ≤ 0 keeps or empties, trim and newline flattening |
| Hash and ID prefixes | 5 | byte prefixes of hex digests and SHAs |
| Durations | 7 | seven distinct formats, no two identical |
| Byte sizes | 3 | different spacing and precision |
| Counts and plurals | 3 | |
| Status glyphs | 1 function, ~150 files of literals | `✓ ✗ ⚠ ✅ ❌` |
| Tables | 10 local renderers, 14 `tabwriter` users | `pkg/cli.RenderTable` already exists |
| JSON / YAML printers | 4 identical `printJSON` / `printYAML` | 160+ inline `json.MarshalIndent` calls |

Copies drifted in small ways (byte vs rune slicing, `"…"` vs `"..."`, zero-limit handling), so the same kind of text looked different from command to command.

---

## Decision

`pkg/strutil` is the common text formatting utility. It already owned `TruncateRunes` and `FormatDurationMs`, it is catalogued as the text formatting package, and it imports only the standard library, so every package can depend on it without layering risk. No competing package is introduced.

- `strutil.Truncation{Marker, MarkerWithinLimit, Bytes, KeepWhenUnlimited, SingleLine, TrimSpace}.Apply(s, limit)` expresses every existing truncation behaviour. Bytes mode never splits a rune.
- Named presets: `TruncateRunes`, `TruncateRunesWithSuffix`, `TruncateRunesWithEllipsis`, `CutRunes`, `CutUTF8Bytes`; markers `Ellipsis` (`…`) and `EllipsisASCII` (`...`).
- Callers with another combination declare one package-level `strutil.Truncation` value and call `Apply`, instead of a private function.

Formatting that needs more than the standard library keeps its current owner and builds on `strutil`:

- `pkg/tui/tds`: terminal display width, ANSI-aware padding and truncation.
- `pkg/cli`: boxed tables (`RenderTable`, `RenderTableWithTitle`), `--columns` width resolution and the colour palette.
- `pkg/cliapp`: `-f` output formats (json, yaml, csv, table).

---

## Migration waves

1. `strutil.Truncation` plus the `pkg/` truncation helpers.
2. `cmd/zqk` truncation helpers and a hash/ID prefix helper.
3. Byte sizes, durations and plurals moved into `strutil` as named presets.
4. Status glyph constants and one JSON/YAML writer for the duplicated `printJSON` / `printYAML`.
5. Local table and key-value renderers onto `strutil.Table` and `strutil.KeyValueBlock`; boxed tables stay on `pkg/cli.RenderTable`.
6. A `zqk-vet` guard that flags new private `truncate*` / `format*` string helpers.

Output must not change: existing unit tests and help/output goldens pass without regeneration. Byte cuts that can split a multi-byte rune (for example `pkg/vds`, `pkg/cliapp/errorsuggest`, `pkg/datacell`, `pkg/logging`) stay until a deliberate, documented fix, because moving them to the UTF-8-safe cut changes output for multi-byte text.

---

## Tables and key-value blocks

Inventory of non-test code at `44d89ef88`:

- 14 files use `text/tabwriter`, all with padchar `' '` and flags `0`, so `tabwidth` never changes output and `minwidth` (0 or 2) never exceeds a padded cell. Only padding varies: 2 (doctor, router, mesh, skill, refactor, overseer, search index stats, grep, agent usage) or 3 (bundle, system metrics-llm). Headers are upper-case literals; metrics-llm adds a dashed underline row; mesh reconcile uses tabwriter for a key-value block.
- About 20 files lay out tables with `fmt` widths: fixed `%-Ns` columns joined by one or two spaces or ` │ `, an optional indent, an optional fixed-length `-` or `─` rule under the header, right-aligned numbers (search bench) and sometimes a padded last column (gate list). Long cells overflow; none truncate. Key-value blocks pad `Key:` to the longest key (router) or to a fixed width (llm huggingface, reports).
- `pkg/cli.RenderTable` and `StreamTable` draw boxed tables with go-pretty; `GetColumnWidth` resolves `--columns field:width`, then spec `display_length`, then a default.
- No golden pins these layouts; existing tests check substrings.

Decision:

- `strutil.Table{Headers, HeaderUnderline, HeaderRule, HeaderRuleWidth, Rows, Indent, Separator, Widths, Align, Truncation}` with `String()` and `Render(w)`, and `strutil.KeyValueBlock{Pairs, Indent, KeySuffix, Separator, KeyWidth}`.
- Fit-content columns reproduce `text/tabwriter` byte for byte, including column blocks for rows of different lengths. Fixed `Widths` reproduce `%-Ns`, `AlignRight` reproduces `%Ns`. Widths count runes, like `fmt` and tabwriter.
- Presets are separators: `DefaultColumnSeparator` (tabwriter padding 2), `WideColumnSeparator` (padding 3) and `NarrowColumnSeparator` (`%-Ns %s`).
- `pkg/cli` keeps the boxed renderer, because go-pretty is not standard library, and stays the only `--columns` parser. A plain table honours `--columns` by passing `cli.GetColumnWidth` results in `Widths` with a `Truncation` equal to `cli.TruncateString`, so `--columns` behaviour does not change.
- `pkg/strutil/table_test.go` checks every preset against a captured legacy output and against the legacy `tabwriter` or `fmt` code.

The introducing change migrates `pkg/systemservice/doctor` and `pkg/acronyms`. Other callers migrate package by package after the batch that owns the package merges.

---

## Consequences

- One place defines how text is shortened, so markers and UTF-8 handling stay consistent.
- Existing helper unit tests now exercise the shared presets with unchanged assertions, which proves each migration preserves behaviour.
- `pkg/strutil/ast_audit_guard_test.go` keeps the package free of high and medium `ASTAuditor` findings.
