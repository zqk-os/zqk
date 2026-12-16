# CLI Bundle Subsystem Guide (`zqk bundle`)

The `zqk bundle` command manages modular language bundles and process packs installed in a workspace. Bundles encapsulate declarative AST hygiene policies, static verification gates, anti-pattern rules, and agent directives for downstream consumer repositories.

## Command Synopsis

```bash
zqk bundle <subcommand> [args] [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `list` | List all language bundles installed in the active workspace. |
| `info <bundle-name>` | Inspect the full manifest and verification pack metadata for an installed language bundle. |
| `add --file <manifest>` | Validate and install a modular language bundle manifest (YAML or JSON) into the workspace registry. |
| `remove <bundle-name>` | Uninstall a language bundle from the workspace registry. |
| `validate --file <manifest>` | Validate a language bundle manifest (YAML or JSON) before installation and compute its canonical SHA-256 digest. |
| `verify` | Audit all installed bundles under `.zqk/bundles/` for manifest validity, directory-name parity, path containment, and SHA-256 digests. |

## Subcommand Reference

### `zqk bundle list`

Lists all language bundles currently installed in the workspace.

```bash
# Human-readable table (default)
zqk bundle list

# Structured JSON output
zqk bundle list -f json

# Structured YAML output
zqk bundle list -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

### `zqk bundle info <bundle-name>`

Inspects the full manifest and verification pack metadata for a single installed bundle.

```bash
# JSON manifest (default)
zqk bundle info go

# YAML manifest
zqk bundle info go -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"json"` | Output format: `json` or `yaml`. |

### `zqk bundle add`

Validates and installs a language bundle from a local YAML or JSON manifest file into the workspace registry.

```bash
zqk bundle add --file ./bundle.yaml
# Short flag
zqk bundle add -b ./bundle.yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--file <path>` | `-b` | `""` | Path to the language bundle manifest (YAML or JSON). |

### `zqk bundle remove <bundle-name>`

Removes an installed language bundle by name from the workspace registry.

```bash
zqk bundle remove go
```

## Validation & Integrity Verification

### `zqk bundle validate`

Performs a read-only pre-installation audit of a language bundle manifest file (YAML or JSON). Computes the canonical SHA-256 digest of the manifest bytes and validates required fields (`schema_version`, `name`, `language`, `version`), dependency invariants (no blank entries or circular self-dependencies), and path containment rules (rejecting `..` traversal, absolute paths, null bytes, and `.git/` writes).

```bash
# Validate in human-readable table format (default)
zqk bundle validate --file ./bundle.yaml

# Structured JSON validation report
zqk bundle validate --file ./bundle.yaml -f json

# Structured YAML validation report
zqk bundle validate --file ./bundle.yaml -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--file <path>` | `-b` | `""` | Path to the language bundle manifest (YAML or JSON). Required. |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

#### JSON Output Schema (`zqk bundle validate -f json`)

```json
{
  "path": "./bundle.yaml",
  "name": "lang-go",
  "language": "go",
  "version": "1.2.0",
  "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "status": "pass",
  "valid": true
}
```

On failure, `status` is `"fail"`, `valid` is `false`, `errors` contains all structured validation findings, and the command exits non-zero.

### `zqk bundle verify`

Audits every entry inside `.zqk/bundles/` in deterministic sorted order without mutating workspace state. Unlike `zqk bundle list` (which skips unreadable packs), `zqk bundle verify` inspects every bundle directory and never silently drops corrupted packs.

```bash
# Audit installed bundles in table format (default)
zqk bundle verify

# Structured JSON audit report for CI gates
zqk bundle verify -f json

# Structured YAML audit report
zqk bundle verify -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

#### JSON Output Schema (`zqk bundle verify -f json`)

```json
{
  "total": 2,
  "valid": 1,
  "failed": 1,
  "bundles": [
    {
      "name": "lang-go",
      "path": ".zqk/bundles/lang-go/bundle.json",
      "language": "go",
      "version": "1.2.0",
      "sha256": "a1b2c3d4...",
      "status": "pass"
    },
    {
      "name": "corrupt-pack",
      "path": ".zqk/bundles/corrupt-pack/bundle.yaml",
      "sha256": "f0e1d2c3...",
      "status": "fail",
      "error": "failed to parse manifest as YAML or JSON: ..."
    }
  ]
}
```

## Corruption Detection Guarantees & Exit Codes

| Condition | Exit Code | Behavior |
| --- | --- | --- |
| Manifest valid (`validate`) or all installed bundles pass (`verify`, including empty workspace) | `0` | Prints structured report (`status: "pass"`). |
| Missing `--file`, unsupported `--format`, unreadable file, or `.zqk/bundles` I/O error | Non-zero | Fails closed immediately with explicit diagnostic error. |
| Malformed YAML/JSON, missing required fields, path traversal (`..`, absolute, `.git/`, null byte), symlinked bundle directory, missing manifest file, or directory-name/manifest-name mismatch | Non-zero | Prints full structured report (`status: "fail"` with `sha256` and `error`/`errors`) and exits non-zero for CI fail-closed enforcement. |

## See Also

- [CLI Pack Subsystem Guide](./CLI_PACK_SUBSYSTEM_GUIDE.md)
- [CLI Validate Subsystem Guide](./CLI_VALIDATE_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
