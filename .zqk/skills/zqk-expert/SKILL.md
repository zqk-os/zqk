---
name: zqk-expert
description: >-
  Expert guidance for ZQK Knowledge Kernel operations: CLI-only process data, VDS done-gates,
  zqk test run health, agent feed/MCP mesh, TPM Gantt matrix (roadmap/workstream/plan),
  plan-scoped branch collaboration, CLI command DNA, and convergence discipline.
  Use when operating zqk CLI, claiming work done, orchestrating swarm seats, touching .zqk/process,
  or aligning agent workflows with current system standards.
seal_hash: 885f78f598596531b82b33663fe878b071a5bdf7176c92245c51d6a181a267ef
seal_companions_hash: 744db38ac4dcadf52578048637ebec11a5ffb4b4e3e05fbab608f7a88532f832
seal_version: 1.2.0
seal_issuer: system:cli
seal_date: 2027-01-02T00:01:29-08:00
---

# ZQK Expert

Mandatory operating skill for swarm and IDE agents. Prefer **re-runnable evidence** over narrative.
When this file disagrees with live CLI help or an active `POL-*` object, **trust the kernel + CLI**.

**Canonical path:** `.zqk/skills/zqk-expert/` (keep `skills/zqk-expert/` in sync).


**Kernel registration:** orchestration loads `agent_skill` (`ASK-*`) objects, not filesystem packs alone. Core approved skills:
- `ASK-COMMUNITY-ZQK-EXPERT` — ZQK Expert Operating Protocol (`[orchestration-boot]`)
- `ASK-COMMUNITY-TPM-ORCHESTRATION` — Technical Program Management & Orchestration Protocol
- `ASK-COMMUNITY-ARCH-DESIGN` — System Architecture & Package Boundary Protocol
- `ASK-COMMUNITY-CODE-CRAFTSMAN` — Software Engineering & Code Craftsmanship Protocol
- `ASK-COMMUNITY-QA-VERIFICATION` — QA Audit & Traceability Verification Protocol
- `ASK-COMMUNITY-OBJECT-STEWARD` — Kernel Object Stewardship Protocol
- `ASK-DEFAULT-FEED-CORRESPONDENCE` — Agent Feed Correspondence Protocol

Personas (e.g. `PER-DEFAULT-AGENT`, `PER-DEFAULT-OPERATOR`) link these via `agent_skill_refs`. Keep SKILL.md and ASK `instructions` in sync when refreshing.

**Trust / seal:** skills should be cryptographically sealed (hash + version/date + issuer) before swarm load (REQ-SYM-021). Periodic skill refresh follows kernel maintenance policies. Until seals enforce fail-closed, treat skill text as advisory against live CLI/POL objects.


## 1. High-Value Object Posture & Anti-Inflation Discipline

Kernel objects represent durable, version-controlled architecture assets—not ephemeral scratch notes. You must thoughtfully, scrupulously, and appropriately maximize the value and benefit of every kernel object:

- **Strict Prohibition of 1:1 Object Inflation**: Never create a 1:1 constellation of every object kind (1 goal → 1 milestone → 1 workstream → 1 plan → 1 BLI → 1 REQ → 1 CRIT → 1 TC) for minor tasks. That produces epistemic bloat, high ceremony, and negative adoption.
- **Appropriate Altitude & Grouping**:
  - `goal` & `milestone`: Anchors major strategic initiatives and deliverables.
  - `priority_plan` (`PRI-*`): Groups a cohesive, deliverable capability or architectural phase.
  - `backlog_item` (`BLI-*`): Encapsulates an end-to-end unit of real engineering value. Cluster findings and related refactors (target ratio: ≥ 5:1 findings-to-BLI).
  - `criteria` (`CRIT-*`): Defines the objective, verifiable Definition of Done boundary for the backlog item, not trivial line-by-line micro-tasks.
  - `test_case` (`TC-*`): Re-runnable, automated specification tests.

## 2. Low-Friction Execution: The Single-Command Loop (`zqk do`)

Prefer the modern, low-friction single-command execution pipeline over archaic multi-step manual ceremony:

```bash
# Execute intent atomically with automated preflight, locking, execution, and verification
zqk do "implement BLI-101: add criteria validation check-valves"
```

`zqk do` automatically enforces the complete 5-phase execution engine:
1. **Intent Resolution**: Resolves target objects and dependencies.
2. **Preflight**: Validates git hygiene, locks, and active policies.
3. **Lock Lease**: Acquires atomic leases in `.zqk/lock/` with automatic heartbeat protection.
4. **Action Execution**: Stages mutations and intercepts execution telemetry.
5. **Verification**: Executes `zqk-vet`, runs tests, validates CAS hashes, and rolls back atomically on failure.

For manual/scripted operations where `zqk do` is not used, wrap work in strict critical sections:
- Acquire lock: `./bin/zqk agent claim <task_id>`
- Execute with `--atomic --skip-parallel`
- On error: force lock release and propagate failure.
- Finally: `./bin/zqk agent release <task_id>`

## 3. Fail-Closed Compliance & Deterministic Checks

- **Deterministic Evaluation**: Before claiming success on any kernel object mutation, you MUST run deterministic checks (e.g. `zqk test run --all` or `make verify` with exit code 0). Narrative assertions or chat claims of completion are strictly forbidden.
- **Fail-Closed Operations**: If any command returns a non-zero exit code, timeout, or validation error, emit an explicit JSON failure payload and halt: `{"status": "FAIL_CLOSED", "cause": "<specific_cause>", "context": "<command_executed>"}`.
- **Modern Ergonomic Primitives**: Always prefer the most capable, low-friction tooling:
  - `zqk do`: Autonomous execution loop.
  - `zqk workflow whats-next`: Next priority plan & convergence resolution.
  - `zqk grep`: Fast trigram-indexed and polyglot AST code search (`--ast` across Go, C, C++, Rust, Java, Python, TypeScript, Vue.js, React; `--roi --since` compliance scorecard).
  - `zqk intake`: Direct semantic requirement intake.
  - `zqk explain <TERM>` (alias `zqk glossary`): Resolve kernel acronyms (`BLI`, `PRI`, `VDS`, `CAP`, `CEF`, etc.) and ontology terms (`zqk explain list`, `--scheme VOC-KERNEL-ARCHITECTURE`).

## 4. Native-First / Anti-Reinvention Rule (Check `zqk --help` First)

Before writing any custom Python or shell harness, ALWAYS check `zqk --help` (`eval`, `gate`, `test`, `new object-spec`, `pack`) and use the native kernel primitive:

| Need | Native ZQK Command | Do NOT Reinvent |
|------|--------------------|-----------------|
| Autonomous CAP loop & wakeup | `zqk agent cap start\|status\|wait\|stop` | Synthetic sleep/polling timers or ad-hoc watch loops |
| Unified spec, hook, job & policy sync | `zqk sync [all\|specs\|hooks]` | Manual spec copies or stale built-in job edits |
| Daemon supervision & binary upgrades | `zqk daemon status\|recycle\|restart\|service` | Backgrounding bare daemons or killing PIDs manually |
| Plan branch & worktree isolation | `zqk plan branch` (creates ref/worktree without primary checkout) | Switching branches in primary tree under live daemons |
| Subagent context hydration | `zqk agent prepare-context` (base layer, breadth profiles, hash) | Cold-launching unhydrated subagents |
| Evaluation & scoring rubrics | `zqk eval validate\|run\|matrix` (declarative YAML templates) | Custom Python scoring/rubric scripts |
| Human-in-the-loop SHA-256 approval & tamper gates | `zqk gate stage\|review\|approve\|reject` | Custom JSON receipt / approval scripts |
| Test registration, lineage binding & execution | `zqk test discover`, `zqk test bind`, `zqk test run --all`, `zqk test dashboard` | Unbound `python3 -m unittest` / ad-hoc runners |
| Custom domain schemas & packs | `zqk new object-spec`, `zqk pack` | Ad-hoc schema/validator scripts |
| Project-scoped secrets | `zqk secret set\|get\|list\|delete` | Plaintext keys in `.zqk/`, config, or git |
| Project CA & agent mTLS | `zqk ca init\|status`, `zqk agent cert issue\|inspect\|revoke` | Self-signed ad-hoc certs or plaintext CA keys |
| Seat identity binding & lookup | `zqk agent seat bind\|whoami` | Guessing seat from host env or stale session IDs |
| Scheduler job enable/disable | `zqk scheduler toggle\|enable\|disable <SCH-id>` | Hand-editing scheduler job YAML |
| Kernel glossary & acronym lookup | `zqk explain <TERM>` / `zqk explain list --scheme ...` | Guessing acronym meanings or stale docs |

## Session boot (do this first)

```bash
./bin/zqk workflow whats-next --format json          # mission / PRI / cues; add --agent-id <seat>
./bin/zqk system policy-interrupts list              # before high-stakes work
# Kernel health (do not stop at summary.blocking / error_status_objects):
#   ./bin/zqk system check --details --verbose --layer 1   # Layer 1 + draft plane; do not --clear-cache as routine
#   ./bin/zqk system check all --auto-remedy               # safely apply hygiene/precondition fixes (stale locks, orphaned tmp, unseeded essentials)
#   Spot-check residual fuel: system check <BLI-id> on holding-column items
# Optional refresh snapshot:
#   docs/architecture/AGENT_CONTEXT_REFRESH.md
```

Infer next work from **whats-next JSON**, not from chat memory. Active `convergence_session` (`CVS-*`) contracts beat improvised priorities.

**Pristine ≠ summary green.** Layer 1 membership mismatches (e.g. `validated` BLI on `active` plan), draft-plane piles, and empty-`description` CAS objects can hide while `error_status_objects=0`. TRACK: `BLI-KERNEL-CHECK-UNBLIND-MEMBERSHIP-001`.

## Hard rules (non-negotiable)

| Rule | Do | Do not |
|------|----|--------|
| Process data | `zqk object create\|update\|promote\|bulk …` | Edit instance YAML under `.zqk/process/` by hand |
| Kind formalization | Use `StageCrossMembrane` and cite snag catalog | Hand-edit `id_prefixes` / advertise kinds missing a storage membrane |
| Done claims | `zqk workflow vds evaluate` (+ evidence) | Mark BLI/CVS/CAP done from chat alone |
| Tests | `zqk test run --all` or `make test-cases` | Foreground `go test ./…` / multi-minute waits |
| CLI surface | Edit `.zqk/cli/specs/…` then regenerate builders | Hand-edit `pkg/cli/bldr_cli_cmd_v1/*_command_builder.go` |
| Kernel vs IDE | Author intent in POL/GLS/BLI; project vendors | Treat `.cursor/rules/*.mdc` as SSOT |
| MCP configuration | Keep MCP strictly project-local (`.mcp.json` / `.cursor/mcp.json`); external hosts use minimal 18-tool core, local `zqk agent execute` seats auto-use `full` write profile | Pin global `~/.cursor/mcp.json` (causes cross-project node hijacking) |
| Daemon lifecycle | Run `ambient`, `privileged-writer`, `scheduler`, `steward` under overseer (`zqk daemon recycle` after binary rebuilds) | Leave unsupervised or stale-binary daemons running |
| Three planes (checkout / kernel / correspondence) | Exec cwd may be the worktree; feed + daemons stay on the seated kernel (`POL-AGENT-KERNEL-ROOT-BINDING-001`) | Collapse git cwd, CAS, and feed home into one env; guess CAS epoch from cwd |
| 3-plan Gantt runway | 1 execution lead + ≥2 grooming columns (`POL-AGENT-THREE-PLAN-RUNWAY-001`) | Poach another PRI; remint orch on a sealed lead; align-cache as a substitute for objectify |
| Code search | `zqk grep` / `zgrep` (in-process AST & trigram queries) | External slow shell binaries / brittle regex scans |
| Public publish | Human ACK + `scripts/check-public-release-payload.sh` | Push unpublished trees to public orgs |

**Foreground `go test`:** only narrow probes (`-timeout` ≤ 60s, tight `-run`). Universal verification = **`zqk test run --all`** (legacy `scan-tests` deprecated under `REQ-TEST-BUNDLE-DEPRECATION-001`).
**Native code search:** use **`zqk grep`** (or `zgrep`). Fast trigram-indexed and Go AST search (`--ast --kind struct|func|interface`, `--ast --recv <Type>`) with token-budgeted compact payloads (`-f compact --max-tokens 2000`, or `-f json` for structured parsing).

## Verifiable Decomposition Spine (VDS)

Policy: **POL-WORKFLOW-VDS**. Culture + DSL gate for “done.”

```bash
./bin/zqk workflow vds checklist --format json
./bin/zqk workflow vds evaluate --format json          # exit non-zero on FAIL
./bin/zqk workflow vds evaluate --format agent-prompt
./bin/zqk workflow vds evaluate --apply-verify         # persist independent_verify=yes (surgical)
./bin/zqk workflow vds project --all --check           # vendor projection drift
```

Working chunks: `docs/quality/vds_chunks.yaml`. Profiles under `docs/quality/verifiable_decomposition_*.yaml`.  
Architecture: `docs/architecture/VERIFIABLE_DECOMPOSITION_SPINE.md`.  
Before claiming stage progress: name `stage` + `chunk_id`, show `rubric_ref` / `dsl_checks` / `evidence_refs` / `independent_verify`.

## Swarm / correspondence plane

```bash
./bin/zqk mcp ensure --tcp 127.0.0.1:8443
./bin/zqk feed doctor --format json                    # feed_health; peer_wake needs subscribers; add --check-discord for Discord REST/Gateway v10 probe
./bin/zqk feed bridge setup discord --bot-token "$DISCORD_BOT_TOKEN" --guild-id <id> --channel-id <id>  # stores credentials in SecretStore + metadata in .zqk/state/bridge/ (supports --webhook-url, --skip-verify)
./bin/zqk agent seat bind --agent-id <seat> --persona-ref PER-...  # bind terminal/process session to kernel seat
./bin/zqk agent seat whoami --format json                          # verify resolved seat identity & source
./bin/zqk feed watch --agent-id <seat> --persona-ref PER-DEFAULT-OPERATOR   # long-lived; use dedicated terminal (or --timeout 24h)
./bin/zqk feed steer --agent-id <from> --to-agent-id <peer> --message "…"
./bin/zqk feed ack --in-reply-to AFE-… --agent-id <seat> --persona-ref PER-…
./bin/zqk agent orchestrate                            # route PRI backlog to seats
./bin/zqk agent status --format json
```

- Pass **`--agent-id`** on whats-next / feed for inbox/outbox. Unacked inbox → ack, then continue.
- Prefer native `zqk feed …` over legacy wake shell scripts (`scripts/mesh/README.md`).
- Vendor-host subagents (Cursor Task, Antigravity `invoke_subagent`) are allowed. Cold launch is not: hydrate the initial prompt with `zqk agent prepare-context` (`POL-AGENT-SUBAGENT-CTX-001`) before any vendor or native worker.
- Mesh wake = notify/MCP only (`POL-AGENT-MESH-WAKE-001`); directed steers use `--await-peer-ack` (`POL-AGENT-ORCH-HOURGLASS-001`).

### Security, Secrets & Project PKI

```bash
# Project-scoped secrets (OS Keychain or Argon2id + AES-256-GCM vault; never commit plaintext)
printf '%s' "$API_KEY" | ./bin/zqk secret set llm/openai_api_key
./bin/zqk secret get llm/openai_api_key [--raw]
./bin/zqk secret list
./bin/zqk secret delete llm/openai_api_key

# Human-controlled Project CA & session-bound agent mTLS certificates
./bin/zqk ca init
./bin/zqk ca status --format json
./bin/zqk agent cert issue --session SES-123 --account ACC-456 --roles tpm,worker
./bin/zqk agent cert inspect .zqk/pki/certs/SES-123/cert.pem
./bin/zqk agent cert revoke --session SES-123
```

## TPM plane: Gantt matrix + plan branch collaboration

TPM / portfolio altitude lives here. **Plan primaries** (peers orchestrating subagents on one PRI) use **`zqk-orchestration`**: `.zqk/skills/zqk-orchestration/SKILL.md` (workstream + assigned plan; debt vs feature sequencing).
Detail (TPM): [references/tpm-orchestration.md](references/tpm-orchestration.md).

| Axis | Object | Meaning |
|------|--------|---------|
| Frame | `roadmap` | Product/system viewport around the Gantt |
| Rows (lanes) | `workstream` | Like/complementary activities; long-lived reporting lanes |
| Columns | `priority_plan` | Feature/functional bundles; may span multiple workstreams |
| Time anchors | `milestone` | Make the timeline honest |
| Cells | BLI → ATK | Work under a **locked** plan |

**Scope lock:** fill the plan shovel-ready **before** `active`/`in_progress`. Kernel membership refuses draft-plane scope creep onto execution-facing plans. Mid-flight gaps → new plan (or strategic replan), not stuffing the locked column.

**Ownership:** hand each plan to a primary (`zqk agent orchestrate <PRI>` … to completion). TPM stewards roadmaps/workstreams/conflicts and PR gates — **not** ATK babysitting / conveyor minting.

**Branch collaboration** (`POL-CODE-BRANCH-001`):

1. After any merge to `main`, fetch `origin/main`. TPM provisions **one collaboration branch per plan** from **that tip** (pre-PR trunk; e.g. `integration/pri-…`). Never mint from a feature HEAD or stale local `main`.
2. Agents work in isolated **git worktrees** off that branch — never `git checkout` between seats in the studio tree, never race `main` or peer tips.
3. Merge up into the plan branch after pedantic/build gates.
4. TPM opens the **single PR** to `main` and chooses auto-merge vs human oversight from criteria.

## Objects & CLI DNA

- **Rosetta:** `docs/onboarding/SYSTEM_OBJECTS_GUIDE.md`
- Common kinds: `roadmap`, `workstream`, `priority_plan` (PRI), `backlog_item` (BLI), `milestone` (MIL), `goal`, `policy` (POL), `glossary_term` (GLS), `convergence_session` (CVS), `scheduler_job` (SCH), `agent_task` (ATK)
- Hierarchy: BLIs need valid refs (`goal_ref`/`requirement_ref`, often `priority_plan_ref` + milestone; optional `workstream_refs`) before promote past exploring — fix linkage; don’t snap-remedy status.
- **Traceability mint:** `requirement` / `goal` / `milestone` → `zqk workflow gen-trace-pipeline <id>` before leaving conceptual (`POL-AGENT-TPM-TRACE-PIPELINE-001`). `new object` auto-runs it. Do not hand-mint 1:1 REQ→CRIT.
- **Creates** often land in lifecycle **draft/origin**; promote when criteria allow. Don’t invent status strings.
- **CLI commands:** edit `.zqk/cli/specs/<group>/*_command.yaml` →  
  `go build -o bin/zqk-admin ./cmd/zqk && ./bin/zqk-admin system generate-command-builders --overwrite` → wire `RunE` in `cmd/zqk/…` → rebuild `bin/zqk` → `./bin/zqk system validate-command-specs`.
  Do not generate from `.zqk/process/command_specs` by default (CAS slop). See `.cursor/rules/cli-command-spec-codegen.mdc`.
- Output/logging: logger / `cli.FormatOutput` — never `fmt.Print*` for user-facing CLI (POL-CODE-007 / POL-CODE-015).

## Verification & convergence

```bash
./bin/zqk test run --all                               # spec-driven test_case verification
./bin/zqk scheduler test-failures
./bin/zqk scheduler toggle <SCH-id> [--enable|--disable]  # or enable / disable <SCH-id>
./bin/zqk scheduler convergence measure --session-id CVS-…
zqk-vet ./...                                          # static Go hygiene & boundary check before commit
```

- Ground truth for a remediation loop = the **`convergence_session`** hypothesis / predictions / `desired_end_state` — not agent self-ratings.
- Optional promotion helpers: `scripts/check_convergence_promotion_readiness.sh` (see `scripts/README.md`).
- Pre-commit gates include VDS vendor projection (`scripts/check-vds-vendor-project.sh`).

## Kernel → vendor projection

Intent lives in kernel objects. Vendors (Cursor `.mdc`, etc.) are **exports**:

```bash
./bin/zqk workflow vds project --all --write
./bin/zqk workflow vds project --all --check
```

Doc: `docs/architecture/KERNEL_VENDOR_INSTRUCTION_PROJECTION.md`.

## Public push (fail closed)

Do not publish unpublished Open-Core trees. Push toward public orgs requires human-written `.zqk/state/public_push_ack.json` and green `scripts/check-public-release-payload.sh`. Agents prepare commits; humans publish.

## References (progressive detail)

| Topic | Path |
|-------|------|
| Native Code Search & AST | [references/code-search.md](references/code-search.md) |
| VDS (skill-local) | [references/vds.md](references/vds.md) |
| Testing / scan-tests | [references/testing.md](references/testing.md) |
| Data cells | [references/data-cell.md](references/data-cell.md) |
| Stream storage | [references/stream-storage.md](references/stream-storage.md) |
| TPM Gantt / plan branches | [references/tpm-orchestration.md](references/tpm-orchestration.md) |
| System objects | `docs/onboarding/SYSTEM_OBJECTS_GUIDE.md` |
| Agent onboarding | `docs/onboarding/AI_AGENT_ONBOARDING.md` |
| Pre-change checklist | `docs/architecture/PRE_CHANGE_CHECKLIST.md` |
| Runtime organism narrative | `docs/architecture/DATA_CELL_RUNTIME_ORGANISM.md#data-cell-narrative` |
| Mesh ops | `scripts/mesh/README.md` |
| Context refresh (generated) | `docs/architecture/AGENT_CONTEXT_REFRESH.md` |

## Anti-patterns (swarm confusion)

- Editing CAS YAML under `.zqk/process/` then “fixing” hashes
- Equating green chat text with VDS PASS
- Blocking the session on multi-minute `go test` / sleep-polling scheduler jobs
- Treating `skills/zqk-expert` and `.zqk/skills/zqk-expert` as intentionally different (keep identical)
- Claiming peer wake live without `feed doctor` evidence
- Hand-authoring policy prose only in `.cursor/rules` without kernel + `vds project`
- TPM micro-minting ATKs / babysitting seats instead of plan ownership + orchestrate-to-completion
- Expanding an `in_progress`/`active` plan with draft-plane BLIs (scope creep)
- Agents inventing integration branches or opening many PRs to `main` instead of merging into the TPM plan branch
- Plan primaries ignoring workstream balance (e.g. never scheduling tech-debt lanes) until sequencing collapses into mayhem
- **1:1 Symptom-Mirroring (Epistemic Bloat)**: Mechanically turning a defect or evaluation finding list into a 1:1 constellation of requirements, criteria, and backlog items. Always cluster findings into root-cause work packages (target ratio: ≥ 5:1 findings-to-BLI).
- **Open-Loop Action Drift**: Executing speculative actions without formulating a target state projection hypothesis, measuring empirical delta against baseline, or feeding signals ambiently back to the kernel.

## State Snapshots (`.csnap`)

Use native compressed state snapshots instead of ad-hoc directory copies or hand-built YAML transfers:

```bash
zqk system state-commit                                        # capture full kernel state before risky mutations
zqk system state-diff                                          # diff live kernel state against the last committed snapshot
zqk system state-restore <snapshot.csnap>                      # merge-restore objects into this or another kernel
zqk system snapshot-scenario --output <file.csnap>             # capture a targeted/partial snapshot of chosen objects
zqk system snapshot-expand <file.csnap> --output-dir <dir>     # inspect or expand a .csnap archive
zqk system snapshot-verify <file.csnap> --max-objects 0        # verify snapshot integrity against live objects
```

- **When to commit:** Before bulk migrations, lifecycle repairs, or cross-kernel transfers.
- **What is excluded:** Ephemeral runtime state (locks, daemon PIDs, caches, and logs) is excluded; snapshots capture durable kernel objects only.

## Field notes (verified operating traps)

- **Backlog item into CAS needs a parent.** `zqk new bli --cas ...` fails with `"backlog_item crossing CAS requires a hierarchical parent"`. Fix: pass `--req <REQ-id>` or `--goal <GOAL-id>`.
- **Upgrade refresh sequence.** After replacing `bin/zqk` with a newer release, the upgrade does not automatically refresh project content. Run, in order: `zqk sync all --dry-run` (shows missing built-in policies, prompt templates, specs, stale jobs, and outdated built-in skills), `zqk sync all`, `zqk system agent-onboard --vendors claude_code` (rewrites vendor hooks, agents, and skills config), then `zqk daemon recycle`. Then reconnect the MCP server with `/mcp` (a running `zqk mcp serve` keeps the old binary).
- **Adopt standalone daemons with `zqk daemon recycle`.** It stops standalone scheduler/ambient daemons and restarts them supervised. `zqk daemon run` alone does not adopt already-running standalone daemons. Verify with `zqk daemon status` (`supervised: true`). Baseline other projects' `zqk` PIDs before and after.
- **Discard draft-plane objects with `zqk object draft sweep`.** Always `--dry-run` first with `--kind K --id-prefix ID`; apply with `--max 1 --all --dry-run=false`, plus `--force` in a local workspace without an ACC account. Never `rm` files under `.zqk/`.
- **Do not trust a promote's output alone.** After `zqk object promote`, re-read with `zqk object get <id> -f yaml | grep ^status`. A failed hop can leave a draft-plane copy beside the CAS object; `zqk system check` reports `"dual-plane split-brain"`. Report it upstream; never hand-edit `.zqk/process`.
- **Done means evidence.** Claim completion only with passing tests, `zqk system check` clean of blocking issues, and the object's status re-read.
- **Do not update one object from several processes at once.** Concurrent `zqk object update` on one CAS object can fail with `"failed to commit live CAS identity"` or lose updates. Serialize writers.
- **Skills live in the kernel.** The canonical copy is `.zqk/skills/<name>/SKILL.md`; `zqk system agent-onboard` symlinks every skill there into `.claude/skills/`, `.agent/skills/`, `.cursor/skills/`, and `.ide/skills/`. Edit only the kernel copy, re-seal it with `zqk skill seal <name>` (and verify with `zqk skill verify <name>`), then re-run `zqk system agent-onboard`. Vendor copies are derived.
- **OS/arch-scoped binary store & container coexistence.** `install.sh` and `zqk system upgrade` install binaries into `~/.zqk/<os>-<arch>/bin` and maintain `~/.zqk/bin -> <os>-<arch>/bin`. `zqk system init` and `zqk system agent-onboard` provision project `./bin/zqk*` symlinks (never clobbering real binaries); startup repair and `IsHostCompatibleBinary` keep macOS host and Linux container binaries from colliding.
