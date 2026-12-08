# CLI Capability Subsystem Guide (`zqk capability`)

The `zqk capability` command evaluates whether a named capability may proceed under the active deny-by-default RBAC and policy contract. Unknown and forbidden actions return a typed policy rejection (`ErrPolicyRejected`) so autonomous agents can recover cleanly to an allowed execution path.

## Command Synopsis

```bash
zqk capability <subcommand> [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `authorize` | Authorize a named capability under deny-by-default policy evaluation. |
| `list` | List built-in demo capabilities (`demo:safe`, `demo:forbidden`). |

## Subcommand Reference

### `zqk capability authorize`

Looks up a capability by name and evaluates its policy in the context of the calling agent. Unknown names and denied policies fail closed with `ErrPolicyRejected`.

```bash
# Authorize an allowed demo capability
zqk capability authorize --name demo:safe --agent-id stranger

# Observe typed policy denial for a forbidden capability
zqk capability authorize --name demo:forbidden --agent-id stranger

# Structured JSON or YAML output
zqk capability authorize --name demo:safe --agent-id stranger -f json
zqk capability authorize --name demo:safe --agent-id stranger -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--name <cap>` | | `""` | Capability name to authorize (for example `demo:safe`). |
| `--agent-id <id>` | | `""` | Optional agent identifier recorded in the evaluation context. |
| `--format <fmt>` | `-f` | `"table"` | Output format (`table`, `json`, `yaml`). |

### `zqk capability list`

Lists the built-in stranger-facing demo capabilities and their expected authorization outcomes.

```bash
zqk capability list
zqk capability list -f json
zqk capability list -f yaml
```

## See Also

- [CLI Agent Subsystem and Seating Guide](./CLI_AGENT_SUBSYSTEM_AND_SEATING_GUIDE.md)
- [CLI Validate Subsystem Guide](./CLI_VALIDATE_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
