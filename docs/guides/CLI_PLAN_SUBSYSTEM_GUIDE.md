# CLI Plan Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK Priority Plan Branch & Execution Lifecycle subsystem** (`zqk plan`), covering safe `integration/<plan-id>` branch provisioning, isolated worktree creation, active-daemon checkout guards, dry-run previews, and structured `-f json` / `-f yaml` output.

---

## 1. Architectural Overview & Design Principles

The **ZQK Plan Subsystem** (`cmd/zqk/plan`) bridges Knowledge Kernel `priority_plan` objects with fail-closed git branching hygiene (`POL-WORKFLOW-003`). It guarantees that every integration branch starts from a freshly fetched trunk base ref (`origin/main`) and protects live primary working trees when supervised daemons are running.

```mermaid
flowchart TD
    Operator["Operator / Autonomous TPM"] -->|zqk plan branch <plan-id>| CLI["cmd/zqk/plan/branch.go"]
    CLI -->|unless --no-fetch| Fetch["Fetch Remote Base Ref (origin/main)"]
    Fetch --> Mode{"Provisioning Mode"}
    Mode -->|default| RefOnly["Create integration/<plan-id> Ref (No Checkout)"]
    Mode -->|--worktree <path>| Worktree["Create Isolated Git Worktree"]
    Mode -->|--checkout| Guard{"Daemon / .zqk Safety Guard"}
    Guard -->|safe or --force| Checkout["Switch Primary Working Tree"]
    Guard -->|daemons active| FailClosed["Refuse Checkout (Recommend --worktree)"]
    CLI -->|--dry-run| Preview["Structured Plan Preview (table / json / yaml)"]
```

### Core Design Principles

1. **Zero Stale-Base Branching (`POL-WORKFLOW-003`)**: Automatically fetches the detected trunk base ref (`origin/main`) before creating `integration/<plan-id>`, preventing stale-branch PR failures.
2. **Primary Working Tree Protection**: By default, `zqk plan branch <plan-id>` creates the git ref without disturbing the primary working tree. Explicit `--checkout` fails closed if project daemons are running or tracked `.zqk/` files differ, steering operators toward `--worktree <path>`.
3. **Deterministic Dry-Run Previews**: `--dry-run` prints the resolved base ref, target branch, and git commands without mutating the repository.
4. **Structured Output Parity**: Supports `-f table`, `-f json`, and `-f yaml` for programmatic swarm orchestration.

---

## 2. Package & File Layout

```
cmd/zqk/plan/
├── plan.go               # Top-level 'zqk plan' command group registration
├── branch.go             # 'zqk plan branch' ref/worktree/checkout provisioning
├── prune.go              # 'zqk plan prune' merged agent worktree cleanup
├── branch_test.go        # Branch creation, guard, and worktree unit tests
└── branch_format_test.go # Structured table/json/yaml output parity tests
```

---

## 3. Command Reference

### 3.1 `zqk plan branch <plan-id>`

Verifies that the base ref (auto-detected trunk when `--base` is omitted) is fetched and provisions the canonical `integration/<plan-id>` branch ref or isolated worktree.

```bash
# Preview planned branch and git commands without mutating the repo
zqk plan branch PRI-001 --dry-run

# Fetch trunk and create integration/PRI-001 ref without changing the working tree
zqk plan branch PRI-001

# Create integration/PRI-001 in an isolated git worktree (recommended when daemons run)
zqk plan branch PRI-001 --worktree ../wt-pri-001

# Explicitly check out integration/PRI-001 in the primary working tree
zqk plan branch PRI-001 --checkout

# Emit structured JSON or YAML output
zqk plan branch PRI-001 --dry-run -f json
zqk plan branch PRI-001 --dry-run -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--base` | *(auto trunk)* | Base git ref to branch from (fetched automatically if remote). |
| `--worktree` | `""` | Create an isolated git worktree at `<path>` on `integration/<plan-id>`. |
| `--checkout` | `false` | Check out `integration/<plan-id>` in the primary working tree (guarded). |
| `--force` | `false` | Override the `--checkout` safety guard when daemons are active or `.zqk/` differs. |
| `--dry-run` | `false` | Print planned branch and git commands without mutating the repository. |
| `--no-fetch` | `false` | Skip `git fetch` before resolving `--base`. |
| `-f, --format` | `table` | Output format (`table`, `json`, `yaml`, etc.). |

---

### 3.2 `zqk plan prune`

Removes isolated agent worktrees whose `HEAD` is merged into `--base` and whose
tree is clean. Dirty and unmerged worktrees are never pruned. Prefer
`--dry-run` first; see [Plan Prune & Diff-Scoped Vetting Guide](./PLAN_PRUNE_AND_DIFF_SCOPED_VETTING_GUIDE.md).

```bash
zqk plan prune --dry-run
zqk plan prune --base origin/main -f json
```

---

## 4. Related Guides & Subsystems

- **Plan prune & diff-scoped pre-push**: See [PLAN_PRUNE_AND_DIFF_SCOPED_VETTING_GUIDE.md](PLAN_PRUNE_AND_DIFF_SCOPED_VETTING_GUIDE.md).
- **Kernel Object Administration**: See [KERNEL_OBJECT_ADMINISTRATION.md](KERNEL_OBJECT_ADMINISTRATION.md) for `priority_plan` lifecycle rules and scope locking.
- **Daemon Supervision (`zqk daemon`)**: See [CLI_DAEMON_SUBSYSTEM_GUIDE.md](CLI_DAEMON_SUBSYSTEM_GUIDE.md) for why primary working trees remain pinned to trunk while daemons run.
