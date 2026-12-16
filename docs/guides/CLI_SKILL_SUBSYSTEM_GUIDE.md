# CLI Skill Subsystem Guide (`zqk skill`)

The `zqk skill` command (alias: `skills`) manages cryptographic SHA-256 frontmatter seals and smoke evaluations for canonical kernel skill packs stored under `.zqk/skills/<name>/SKILL.md` as well as embedded bootstrap skills.

## Command Synopsis

```bash
zqk skill <subcommand> [name] [flags]
```

**Aliases:** `skill`, `skills`

### Persistent Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--project-root <dir>` | current workspace | Project root containing `.zqk/skills/`. |

### Subcommands

| Subcommand | Description |
| --- | --- |
| `verify` | Verify the cryptographic SHA-256 frontmatter seal of one or all skill packs. |
| `seal` | Generate or refresh the canonical SHA-256 frontmatter seal (`seal_hash`, `seal_version`, `seal_issuer`, `seal_date`) atomically. |
| `eval` | Run smoke-verification checks on skill seal integrity, frontmatter schema validity, and deterministic rule-trigger hygiene. |

## Subcommand Reference

### `zqk skill verify [name]`

Verifies that one or all skill packs under `.zqk/skills/<name>/SKILL.md` match their declared SHA-256 frontmatter seal. Exits non-zero if any verified skill is missing a valid seal or has a hash mismatch.

```bash
# Verify a single skill pack
zqk skill verify zqk-expert

# Verify all workspace skill packs as JSON or YAML
zqk skill verify --all -f json
zqk skill verify --all -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--all` | | `false` | Verify all skill packs under `.zqk/skills/`. |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

### `zqk skill seal [name]`

Computes the canonical SHA-256 frontmatter seal (`seal_hash`, `seal_version`, `seal_issuer`, `seal_date`) and rewrites `SKILL.md` atomically.

```bash
# Seal a single skill pack
zqk skill seal zqk-expert

# Seal with an explicit version and issuer
zqk skill seal zqk-expert --version 1.2.0 --issuer system:cli

# Seal all skill packs and emit JSON
zqk skill seal --all -f json
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--all` | | `false` | Seal all skill packs under `.zqk/skills/`. |
| `--issuer <id>` | | `"system:cli"` | Seal issuer identity written to frontmatter. |
| `--version <semver>` | | existing or `"1.0.0"` | Seal version written to `seal_version`. |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

### `zqk skill eval [name]`

Evaluates one or all workspace skill packs (or embedded bootstrap skills via `--embedded`) for SHA-256 seal integrity, frontmatter schema validity, and deterministic rule-trigger hygiene. Exits non-zero when `--strict=true` (the default) and any skill fails a check.

```bash
# Evaluate a single workspace skill pack
zqk skill eval zqk-expert

# Evaluate all workspace skill packs as JSON or YAML
zqk skill eval --all -f json
zqk skill eval --all -f yaml

# Evaluate all embedded built-in bootstrap skills
zqk skill eval --embedded -f json

# Evaluate with external YAML rule-trigger fixtures in non-strict reporting mode
zqk skill eval --all --fixtures ./skill-fixtures --strict=false
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--all` | | `false` | Evaluate all skill packs under `.zqk/skills/`. |
| `--embedded` | | `false` | Evaluate embedded built-in skills from the bootstrap archive. |
| `--fixtures <dir>` | | `""` | Optional directory containing YAML rule-trigger fixture files. |
| `--strict` | | `true` | Exit non-zero if any evaluated skill fails seal, schema, or rule checks. |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

## Multi-File Skill Packs & Companion File Sealing

A canonical skill pack under `.zqk/skills/<name>/` may be either a legacy single-file pack (`SKILL.md` only) or a multi-file skill pack carrying companion assets alongside `SKILL.md` (for example `references/*.md`, `scripts/*.sh`, or templates).

```text
.zqk/skills/<name>/
├── SKILL.md
├── references/
│   └── api.md
└── scripts/
    └── check.sh
```

### Deterministic Companion Sealing

- **Legacy Single-File Compatibility:** When no companion files exist in `.zqk/skills/<name>/`, `seal_hash` remains the SHA-256 digest of the `SKILL.md` body and no `seal_companions_hash` header is emitted.
- **Multi-File Manifest Binding:** When one or more companion files are present, `zqk skill seal <name>` sorts all canonical POSIX relative paths lexicographically, hashes each path together with its SHA-256 file digest into `seal_companions_hash`, and binds the `SKILL.md` body digest and `seal_companions_hash` into `seal_hash`.
- **Fail-Closed Verification:** `zqk skill verify <name>` (and `zqk system seal-skill --verify <name>`) validates the entire skill pack directory. Verification fails closed if any companion file is modified, deleted, added without re-sealing, uses a path-traversal or absolute path, or introduces an intra-pack symlink.

## See Also

- [CLI Docman Subsystem Guide](./CLI_DOCMAN_SUBSYSTEM_GUIDE.md)
- [CLI Pack Subsystem Guide](./CLI_PACK_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
