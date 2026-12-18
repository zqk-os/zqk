# CLI Object List `--plan` / `--epic` Filter Guide

## Overview

`zqk object list` accepts two first-class scope flags for plan-linked work:

| Flag | Input | Membership |
| :--- | :--- | :--- |
| `--plan <PRI-*>` | Priority plan ID | Objects whose `priority_plan_ref` equals that plan |
| `--epic <EPC-*>` | Epic ID | Objects whose `priority_plan_ref` is in the epic’s `priority_plan_refs` |

Use them for plan- or epic-scoped backlog and task queries without hand-writing
filter expressions. Applies to plan-linked kinds such as `backlog_item` and
`agent_task`.

---

## Usage: `--plan`

```bash
# Table (default human profile)
zqk object list backlog_item --plan PRI-EXAMPLE-001

# Structured parity: same membership for json and table
zqk object list backlog_item --plan PRI-EXAMPLE-001 -f json
zqk object list backlog_item --plan PRI-EXAMPLE-001 -f table

# Combine with status / projection
zqk object list backlog_item --plan PRI-EXAMPLE-001 --status in_progress \
  --fields id,title,status -f yaml
```

`--plan` is a shorthand for filtering on `priority_plan_ref`. Equivalent
explicit form (when you need other fields too):

```bash
zqk object list backlog_item --filter priority_plan_ref=PRI-EXAMPLE-001
```

`priority_plan_ref=current` still resolves to the in-progress (else best active)
plan via `--filter`. Prefer `--plan <PRI-*>` when the plan ID is already known.

---

## Usage: `--epic`

```bash
# Backlog items under any plan linked from the epic
zqk object list backlog_item --epic EPC-EXAMPLE-001

# Same membership across formats
zqk object list backlog_item --epic EPC-EXAMPLE-001 -f json
zqk object list backlog_item --epic EPC-EXAMPLE-001 -f table

# Combine with status / projection
zqk object list backlog_item --epic EPC-EXAMPLE-001 --status in_progress \
  --fields id,title,status,priority_plan_ref -f yaml
```

`--epic` loads the epic, reads its `priority_plan_refs`, and returns objects
whose `priority_plan_ref` matches any of those plans. An epic with an empty
`priority_plan_refs` list yields an empty success set (not an error).

Prefer `--epic` when operators hold an epic ID and need zero-noise membership
across every plan under that epic; use `--plan` when scoping to a single plan.

---

## Fail-Closed Behavior

| Input | Result |
| :--- | :--- |
| Existing `PRI-*` / `EPC-*` with matching objects | Matching rows only (empty set is success) |
| Unknown / missing `PRI-*` or `EPC-*` | Non-zero exit, clear error; no partial rows |
| Malformed plan or epic ID | Non-zero exit; reject before listing |

Unknown plans and unknown epics never return an empty success envelope. Agents
must treat a non-zero exit as a hard stop, not as “no work under this scope.”

---

## JSON / Table Parity

`-f json`, `-f yaml`, and `-f table` share the same filtered membership and
ordering. Format changes presentation only; projection (`--fields`), sort, and
pagination apply after the plan or epic filter.

```bash
# Count under a plan or epic (no row bodies)
zqk object list backlog_item --plan PRI-EXAMPLE-001 --count -f json
zqk object list backlog_item --epic EPC-EXAMPLE-001 --count -f json
```

---

## Related Guides

- [CLI Object Subsystem Operational Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [Kernel Object Model & Usage Guide](./KERNEL_OBJECT_USAGE_GUIDE.md)
