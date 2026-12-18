# CLI Object List `--plan` Filter Guide

## Overview

`zqk object list` accepts `--plan <PRI-*>` to return only objects whose
`priority_plan_ref` matches a priority plan. Use it for plan-scoped backlog and
task queries without hand-writing filter expressions.

Applies to plan-linked kinds such as `backlog_item` and `agent_task`.

---

## Usage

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

`--plan` is a first-class shorthand for filtering on `priority_plan_ref`.
Equivalent explicit form (when you need other fields too):

```bash
zqk object list backlog_item --filter priority_plan_ref=PRI-EXAMPLE-001
```

`priority_plan_ref=current` still resolves to the in-progress (else best active)
plan via `--filter`. Prefer `--plan <PRI-*>` when the plan ID is already known.

---

## Fail-Closed Behavior

| Input | Result |
| :--- | :--- |
| Existing `PRI-*` with linked objects | Matching rows only (empty set is success) |
| Unknown / missing `PRI-*` | Non-zero exit, clear error; no partial rows |
| Malformed plan ID | Non-zero exit; reject before listing |

Unknown plans never return an empty success envelope. Agents must treat a
non-zero exit as a hard stop, not as “no work under this plan.”

---

## JSON / Table Parity

`-f json`, `-f yaml`, and `-f table` share the same filtered membership and
ordering. Format changes presentation only; projection (`--fields`), sort, and
pagination apply after the plan filter.

```bash
# Count under a plan (no row bodies)
zqk object list backlog_item --plan PRI-EXAMPLE-001 --count -f json
```

---

## Related Guides

- [CLI Object Subsystem Operational Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [Kernel Object Model & Usage Guide](./KERNEL_OBJECT_USAGE_GUIDE.md)
