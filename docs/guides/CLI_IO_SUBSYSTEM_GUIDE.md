# CLI IO Subsystem Guide (`zqk io`)

The `zqk io` command provides the Universal External Respiration Gateway and Content-Addressed Storage (CAS) scraping cache for fetching external HTTP URLs, extracting clean Markdown/plaintext (stripping scripts, styles, navigation, and footers), computing cryptographic SHA-256 digests, and persisting content-addressed cache blobs with semantic diffing.

## Command Synopsis

```bash
zqk io <subcommand> [args] [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `fetch <url>` | Fetch HTTP URL content, extract clean Markdown/plaintext, compute SHA-256 digest, and optionally cache or diff via CAS. |

## Subcommand Reference

### `zqk io fetch <url>`

Fetches an external URL with domain rate-limiting and zero-waste HTML stripping so multi-agent swarms can consume external documentation safely without blowing up token budgets.

```bash
# Fetch a URL and extract clean Markdown
zqk io fetch https://example.com/api-docs

# Fetch and persist raw + clean blobs into the Knowledge Kernel CAS
zqk io fetch https://example.com/spec --cache-cas

# Fetch and emit a semantic diff against the previously cached fetch
zqk io fetch https://example.com/spec --diff --cache-cas

# Structured JSON or YAML output
zqk io fetch https://example.com/spec -f json
zqk io fetch https://example.com/spec -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--cache-cas` | | `false` | Store raw and extracted clean content into CAS keyed by SHA-256 hash. |
| `--diff` | | `false` | Output a semantic diff against the previous cached fetch if available. |
| `--raw` | | `false` | Output the raw fetched response body instead of extracted clean text. |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |
| `--json` | | `false` | Shorthand to output the result in JSON format. |
| `--timeout <duration>` | | `"30s"` | HTTP request timeout duration. |

## See Also

- [CLI Docman Subsystem Guide](./CLI_DOCMAN_SUBSYSTEM_GUIDE.md)
- [CLI Grep Subsystem Guide](./CLI_GREP_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
