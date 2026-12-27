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
- `pkg/cli`: tables (`RenderTable`, `RenderTableWithTitle`) and the colour palette.
- `pkg/cliapp`: `-f` output formats (json, yaml, csv, table).

---

## Migration waves

1. `strutil.Truncation` plus the `pkg/` truncation helpers.
2. `cmd/zqk` truncation helpers and a hash/ID prefix helper.
3. Byte sizes, durations and plurals moved into `strutil` as named presets.
4. Status glyph constants and one JSON/YAML writer for the duplicated `printJSON` / `printYAML`.
5. Local table renderers onto `pkg/cli.RenderTable`.
6. A `zqk-vet` guard that flags new private `truncate*` / `format*` string helpers.

Output must not change: existing unit tests and help/output goldens pass without regeneration. Byte cuts that can split a multi-byte rune (for example `pkg/vds`, `pkg/cliapp/errorsuggest`, `pkg/datacell`, `pkg/logging`) stay until a deliberate, documented fix, because moving them to the UTF-8-safe cut changes output for multi-byte text.

---

## Consequences

- One place defines how text is shortened, so markers and UTF-8 handling stay consistent.
- Existing helper unit tests now exercise the shared presets with unchanged assertions, which proves each migration preserves behaviour.
- `pkg/strutil/ast_audit_guard_test.go` keeps the package free of high and medium `ASTAuditor` findings.
