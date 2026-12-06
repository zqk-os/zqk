# CLI Prime Subsystem Guide (`zqk prime`)

The `zqk prime` command delivers single-command brownfield repository priming that seeds in-memory and on-disk AST search caches in under 5 seconds while enforcing strict workspace isolation: zero modifications to git-tracked source files, and no stale lockfiles or orphaned state written outside `.zqk/`.

## Command Synopsis

```bash
zqk prime [path] [flags]
```

If `[path]` is omitted, `zqk prime` resolves the active project root from `--path` (if provided) or the current working directory.

## Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--path <dir>` | `-p` | `""` | Target repository path to prime (defaults to current working directory / resolved project root). |
| `--force` | | `false` | Force rebuilding and overwriting existing AST search caches. |
| `--format <fmt>` | `-f` | `"text"` | Output format: `text`, `json`, or `yaml` (`yml` alias supported). |
| `--quiet` | `-q` | `false` | Suppress detailed banner and progress output in `text` mode. |
| `--verify` | | `true` | Verify zero git modifications to tracked files and zero orphaned state outside `.zqk/`. |

Global flags (`--context`, `--timeout`) are inherited from the root `zqk` CLI.

## Common Workflows

### 1. Fast-Prime the Current Repository

```bash
zqk prime
```

Seeds the trigram and polyglot AST search caches under `.zqk/` and verifies that the git working tree has zero modifications to tracked source files.

### 2. Prime Another Repository Directory

```bash
zqk prime ./other-repo
# or explicitly via --path
zqk prime --path ./other-repo
```

### 3. Machine-Readable Output for Automation & Agents

```bash
# JSON output
zqk prime -f json

# YAML output
zqk prime -f yaml
```

Both `json` and `yaml` outputs serialize the structured prime summary (`project_root`, cache counts, duration, and verification status) directly to `stdout` without banner decoration.

### 4. Force Cache Rebuild

```bash
zqk prime --force
```

Discards existing search index caches under `.zqk/` and rebuilds them from scratch.

## Verification Boundaries

When `--verify=true` (the default), the priming engine asserts two invariants before succeeding:

1. **Zero Tracked-File Mutation:** No git-tracked source files are modified by priming.
2. **Containment Inside `.zqk/`:** No stale lockfiles, temporary index artifacts, or orphaned state files are created outside `.zqk/`.

## See Also

- [CLI Grep Subsystem Guide](./CLI_GREP_SUBSYSTEM_GUIDE.md)
- [CLI System Subsystem Guide](./CLI_SYSTEM_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
