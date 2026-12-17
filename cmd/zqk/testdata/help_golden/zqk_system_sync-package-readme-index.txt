Deterministically regenerates the auto-generated package catalog READMEs under
pkg/ and internal/ from the live filesystem. Used to clear zqk-vet docs suite
package README catalog drift. Fail-closed: never clobbers .zqk/credentials,
refuses symlinked README write targets, and --dry-run never mutates tracked
files.

Examples:
  # Rewrite both package catalog READMEs
  zqk system sync-package-readme-index
  # Dry-run drift report without mutations
  zqk system sync-package-readme-index --dry-run --format json
  # Sync only pkg/README.md
  zqk system sync-package-readme-index --target pkg

Usage:
  zqk system sync-package-readme-index [flags]

Flags:
      --dry-run[=true|false]   Report stale catalogs without rewriting README.md files
  -f, --format string          Output format (table, json, jsonl, yaml, csv, json-rpc, stream, agent-prompt, semantic-link, raw, md, html) (default "table")
  -o, --output string          Write output to file
  -q, --quiet[=true|false]     Suppress non-essential output
      --target string          Catalog target: pkg, internal, or all (default "all")
      --timeout duration       Timeout for command execution (0 = auto-calculate)
  -v, --verbose[=true|false]   Verbose output

Global Flags:
      --allow-degraded[=true|false]   Allow scheduler-dependent commands to run when scheduler daemon is not running
