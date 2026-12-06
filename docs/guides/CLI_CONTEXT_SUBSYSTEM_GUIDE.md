# CLI Context Subsystem Guide (`zqk context`)

The `zqk context` command manages episodic context paging for long-running agent sessions: snapshotting hot session pages into the cold episodic store on soft-limit eviction and recalling archived cold episodes by session and episode identifier.

## Command Synopsis

```bash
zqk context <subcommand> [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `snapshot` | Evict a hot session page into the cold episodic store (removing the hot page). |
| `recall` | Read a previously snapshotted cold episode and print its payload. |

## Subcommand Reference

### `zqk context snapshot`

Moves a hot session page into cold episodic storage and removes the hot page.

```bash
# Snapshot a hot page
zqk context snapshot --session-id agent-a --page-id page-0

# Snapshot with an optional archival note
zqk context snapshot --session-id agent-a --page-id page-0 --note "phase 1"

# Emit structured JSON or YAML output
zqk context snapshot --session-id agent-a --page-id page-0 -f json
zqk context snapshot --session-id agent-a --page-id page-0 -f yaml
```

| Flag | Default | Description |
| --- | --- | --- |
| `--session-id <id>` | `""` | Session identifier owning the hot page. |
| `--page-id <id>` | `""` | Hot page identifier to snapshot into cold storage. |
| `--note <text>` | `""` | Optional note appended to the cold episodic payload. |

### `zqk context recall`

Reads a previously snapshotted cold episode and prints its payload.

```bash
# Recall a cold episode
zqk context recall --session-id agent-a --episode-id page-0

# Emit structured JSON or YAML output
zqk context recall --session-id agent-a --episode-id page-0 -f json
zqk context recall --session-id agent-a --episode-id page-0 -f yaml
```

| Flag | Default | Description |
| --- | --- | --- |
| `--session-id <id>` | `""` | Session identifier that owns the cold episode. |
| `--episode-id <id>` | `""` | Cold episode identifier (typically the former hot page identifier). |

## See Also

- [CLI State Subsystem Guide](./CLI_STATE_SUBSYSTEM_GUIDE.md)
- [CLI Agent Subsystem and Seating Guide](./CLI_AGENT_SUBSYSTEM_AND_SEATING_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
