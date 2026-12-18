# Onboarding (ZQK Community)

**CLI:** default executable token. Live binary is `brand.executable_name` in `config/zqk-local.yaml` (wins) then `config/zqk.yaml`. Project YAML SSOT is `config/`. Kernel data stays under `.zqk/` (not a second config tree).

## Read this, in order

1. **[Community first-run](./COMMUNITY_FIRST_RUN.md)** — build, init (`--lite` or full), agent-onboard, MCP, `object list`, `whats-next`.
2. **[Quickstart / MCP](./QUICKSTART.md)** — printed by `./bin/zqk quickstart`. The object-first tutorial is `./bin/zqk system start-here`.
3. **[First-run object tutorial](./FIRST_RUN_OBJECT_TUTORIAL.md)** — create / get / update a small `question`.
4. **[Brownfield repo onboard](./BROWNFIELD_REPO_ONBOARD.md)** — existing repos: `onboard-repo` seats + AST prime with fail-closed credential safety.
5. **[Zero-bloat `zgrep`-first & Pilot ROI](../guides/ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md)** — `zqk init --lite` progressive disclosure and `zqk reports roi --benchmark --repos` fleet ROI ([Buyer ROI Guide](../guides/BUYER_ROI_AND_PR_DONE_GATE.md)).
6. **[Edge / headless](./EDGE_HEADLESS_FIRST_RUN.md)** — appliances and `--headless` (optional).

## Architecture & Advanced Protocols

- **[AI Agent Onboarding](./AI_AGENT_ONBOARDING.md)** — Directives and conventions for autonomous AI agents operating on ZQK Core.
- **[Per-Vendor Asset Location Matrix](./VENDOR_LOCATION_MATRIX.md)** — Where `agent-onboard` writes directives, hooks, subagents, MCP configs, and `.zqk/skills/` symlinks across every supported host.
- **[Core Architecture](../architecture/README.md)** — Foundational architecture, Knowledge Kernel, and daemon topology.
- **[Scheduler & Maintenance](../howto/SCHEDULER_AND_MAINTENANCE.md)** — Daemon operation: `./bin/zqk scheduler start|stop|status`. Standard CRUD commands work offline without daemons.

## Session start

```bash
make
./bin/zqk --version
./bin/zqk system agent-onboard --format json
./bin/zqk object list
./bin/zqk workflow whats-next --format json
./bin/zqk explain            # schema-grouped glossary (alias: zqk glossary; --scheme VOC-KERNEL-*)
```
