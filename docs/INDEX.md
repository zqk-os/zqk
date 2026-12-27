# ZQK Core Documentation Index

Welcome to the canonical documentation for **ZQK Core**, the Cellular Knowledge Operating System for autonomous AI agent swarms and human engineering teams.

---

## 🚀 Onboarding & First-Run

| Guide | Description |
| :--- | :--- |
| **[Community First-Run](./onboarding/COMMUNITY_FIRST_RUN.md)** | Complete first-run walkthrough: build, initialize, agent-onboard, MCP setup, and DAG discovery. |
| **[Quickstart & MCP](./onboarding/QUICKSTART.md)** | Fast onboarding cheatsheet and Model Context Protocol (MCP) server configuration. |
| **[AI Agent Onboarding](./onboarding/AI_AGENT_ONBOARDING.md)** | Mandatory directives, workspace seating, and continuous autonomous loop discipline for AI agents. |
| **[First-Run Object Tutorial](./onboarding/FIRST_RUN_OBJECT_TUTORIAL.md)** | Step-by-step tutorial: creating, querying, and updating kernel objects (`question`, `task`, `plan`). |
| **[Edge & Headless Mode](./onboarding/EDGE_HEADLESS_FIRST_RUN.md)** | Headless daemon startup, edge node runtime, and CLI-only autonomous operation. |
| **[Brownfield Repo Onboard](./onboarding/BROWNFIELD_REPO_ONBOARD.md)** | Turnkey `onboard-repo` for existing repos: seats, AST prime, fail-closed credential safety. |
| **[Package README Catalog Drift](./guides/PACKAGE_README_CATALOG_DRIFT_AND_SYNC_GUIDE.md)** | Sync stale `pkg/` / `internal/` catalogs; clear `zqk-vet -suite docs` package README drift. |
| **[Getting Started Pointer](./getting-started.md)** | High-level index and roadmap pointer for new contributors. |

---

## 🏛️ Core Architecture & Foundation

| Specification | Description |
| :--- | :--- |
| **[Architecture Overview](./architecture/README.md)** | Core system architecture, Knowledge Kernel data plane, and daemon topology. |
| **[Lifecycle State Machines](./architecture/LIFECYCLE_STATE_MACHINE.md)** | Visual finite state machines, check-valves, roles, and cryptographic quality gates. |
| **[Ambient Signal Action Rubric](./architecture/AMBIENT_SIGNAL_ACTION_RUBRIC.md)** | Anti-thrashing precedence hierarchy (P0–P5) and deterministic CLI action gates for agents. |
| **[Modular Pack Composition](./architecture/PACK_COMPOSITION_AND_EXTENSIBILITY.md)** | Pack manifests (`pack.yaml`), builder codegen (`bldr_cli_cmd_v1`), and composition root. |
| **[Cellular Membrane Mode B](./architecture/CELLULAR_MEMBRANE_MODE_B_CONFIGURATION.md)** | Privileged writer configuration, membrane isolation, and security guardrails. |
| **[CLI Command Taxonomy](./architecture/CLI_COMMAND_TAXONOMY_STANDARDS.md)** | Canonical taxonomy standards, verb-noun structures, and AST verification rules. |
| **[Tiered Storage Lifecycle](./architecture/TIERED_STORAGE_AND_ARCHIVAL_LIFECYCLE.md)** | Storage compaction, subtree flattening, and historical capsule archival. |
| **[Tray Cryptographic Security](./architecture/TRAY_COMMAND_CRYPTOGRAPHIC_SECURITY.md)** | HMAC envelopes, payload attestation, and secure indirect command execution. |
| **[ADR: Polyglot AST Call-Graph & Impact Engine](./architecture/ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md)** | Zero-CGO 9-language caller/callee lookup, transitive impact analysis, and Mermaid/DOT call-graph rendering in `zqk grep`. |
| **[ADR: Unified Operator Diagnostics & Self-Healing](./architecture/ADR_OPERATOR_DIAGNOSTICS_AND_SELF_HEALING.md)** | Architecture of `zqk system doctor`, `zqk system self-test`, `zqk system upgrade`, and `zqk daemon top`. |
| **[ADR: 19-Gate Main Protection & Multi-Surface Release Parity](./architecture/ADR_MAIN_BRANCH_PROTECTION_AND_MULTI_SURFACE_RELEASE_PARITY.md)** | Fail-closed 19-check `main` branch protection, zero-bypass rulesets, and synchronized 4-surface release parity (`GitHub Releases`, `Homebrew Tap`, `docs.zqk.dev`, `zqk.dev`). |
| **[ADR: CodeQL Threat Model & SARIF Cache Governance](./architecture/ADR_CODEQL_THREAT_MODEL_AND_SARIF_CACHE_GOVERNANCE.md)** | Evaluation of CodeQL `remote` vs. `local` threat models across CLI, daemon IPC, MCP, and HTTP boundaries, compensating local guards, and PR SARIF cache trust invariants. |
| **[Polyglot AST Search Roadmap](./architecture/POLYGLOT_AST_SEARCH_ROADMAP.md)** | In-process Tree-sitter architecture, cross-language symbol taxonomy, and token budgeting for `zqk grep`. |
| **[Pack Composition Root](../PACK-COMPOSITION.md)** | Architecture, manifests, and CLI tool generation contracts. |

---

## 📜 Declarative Languages & Specifications

| Technical Specification | Description |
| :--- | :--- |
| **[ZPARQL Graph Traversal Grammar](./specs/SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md)** | Declarative graph query language for pattern matching and relationship traversal. |
| **[ZPARQL Query Planner](./specs/SPEC-ZPARQL-QUERY-PLANNER.md)** | Index-accelerated query planner, cycle-safe traversal engine, and AST optimizer. |
| **[ZPARQL Indexed Query Planner](./specs/SPEC-ZPARQL-INDEXED-QUERY-PLANNER.md)** | IndexSeek/KindScan/EdgeExpand pushdown contract, $O(K)$ complexity bound, and recursion negatives. |
| **[ZPARQL Streaming & Result Envelopes](./specs/SPEC-ZPARQL-RESULT-STREAMING.md)** | Portable result envelopes, reactive streaming, and backpressure protocols. |
| **[ZPARQL Portable Envelopes Architecture](./architecture/ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md)** | Package boundaries, $O(1)$ backpressure, and fail-closed `EOS_FINALIZED` integrity. |
| **[ZQL Declarative Mutation Grammar](./specs/SPEC-ZQL-DECLARATIVE-MUTATION-GRAMMAR.md)** | Declarative ACID mutation language grammar, variable resolution, and AST. |
| **[ZQL Preflight Validation](./specs/SPEC-ZQL-PREFLIGHT-VALIDATION.md)** | In-memory preflight validation, constraint checking, and diagnostic receipts. |
| **[ZQL ACID Transaction Execution](./specs/SPEC-ZQL-TRANSACTION-EXECUTION.md)** | Staged transaction isolation, atomic commits, rollback journals, and CAS writes. |
| **[Interactive Object Inspector Spec](./specs/SPEC-OBJECT-INSPECTOR-CONSOLE-001.md)** | Interactive console specification, TUI navigation, and live Policy Studio. |

---

## 📖 Reference Manuals & Guides

| Reference / Guide | Description |
| :--- | :--- |
| **[Knowledge Kernel Object Model & Usage Guide](./guides/KERNEL_OBJECT_USAGE_GUIDE.md)** | Comprehensive taxonomy across all 14 ontological domains and packs (70+ kinds), standard envelopes, VDS cascade, and copy-pasteable CLI recipes. |
| **[CLI Object List `--plan` / `--epic` Filter Guide](./guides/CLI_OBJECT_LIST_PLAN_FILTER_GUIDE.md)** | Plan- and epic-scoped `zqk object list --plan <PRI-*>` / `--epic <EPC-*>` filtering, fail-closed unknown IDs, and JSON/table parity. |
| **[Plan Worktree Prune & Diff-Scoped Pre-Push Vetting Guide](./guides/PLAN_PRUNE_AND_DIFF_SCOPED_VETTING_GUIDE.md)** | `zqk plan prune` merged/clean worktree cleanup with dirty/unmerged guards, and diff-scoped pre-push probes via `zqk test impacted --diff`. |
| **[Knowledge Management, Vocabularies & Semantic Recall](./guides/KNOWLEDGE_MANAGEMENT_AND_SEMANTIC_RECALL_GUIDE.md)** | Operational glossaries, lens taxonomies, composable libraries, `docman` CAS verification, and on-demand recall protocols. |
| **[CLI Reference Manual](./manual/CLI_REFERENCE.md)** | Comprehensive CLI command flags, environment variables, and exit codes. |
| **[ZPARQL Query Language Manual](./manual/ZPARQL_QUERY_LANGUAGE.md)** | Developer manual and syntax guide for querying the Knowledge Kernel graph. |
| **[ZQL Declarative Mutations Manual](./manual/ZQL_MUTATIONS.md)** | Developer manual for crafting declarative atomic mutations and batch updates. |
| **[Object Inspector & Policy Studio](./manual/OBJECT_INSPECTOR_AND_POLICY_STUDIO.md)** | Reference manual for the interactive object inspector, keybindings, and policy testing. |
| **[Mission Control UI & Diagnostics Visual Guide](./manual/MISSION_CONTROL_UI_VISUAL_GUIDE.md)** | Complete visual walkthrough of all 8 TUI tabs, Web Studio timeline/DAG, and test dashboards with ASCII captures. |
| **[Operator Telemetry, Skill Verification & Upgrade Guide](./guides/OPERATOR_TELEMETRY_AND_UPGRADE.md)** | Unified guide to `zqk system doctor`, `zqk system health-digest`, `zqk daemon top`, `zqk agent usage`, `zqk skill verify`, and `zqk system upgrade`. |
| **[Vendor Data Purge Operator Guide](./guides/VENDOR_DATA_PURGE_OPERATOR_GUIDE.md)** | Dry-run (default) and live audit telemetry for `zqk system vendor-purge`: vendor/OS scope, never-unlink warnings, preserved-vs-purged fields (`mode`, counts, `gate_results`), and headless Claude `--no-session-persistence` guidance. |
| **[Release Operations & Multi-Surface Synchronization Runbook](./guides/RELEASE_OPERATIONS.md)** | End-to-end release runbook keeping GitHub Releases, Homebrew Tap, `docs.zqk.dev`, and `zqk.dev` synchronized. |
| **[Polyglot zgrep AST, Compliance & Pilot ROI Guide](./guides/ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md)** | Zero-bloat `zqk init --lite` → `--merge`, polyglot AST search, Day-25 ROI (`--repos`, `--since`), plus fleet `reports roi --benchmark`. |
| **[Open-Weight Inference & Local-First IDE Ecosystem Guide](./guides/OPEN_WEIGHT_AND_IDE_ECOSYSTEM_GUIDE.md)** | Canonical OpenAI-compatible open-weight presets (`Ollama`, `Together AI`, `Fireworks AI`, `Baseten`, `Groq`), Study 2 portable handoff packets, and multi-host IDE onboarding (`Cursor`, `Claude Code`, `Cline`, `Roo Code`, `Zed`, `Windsurf`, `Gemini CLI`). |
| **[Open-Source Model Harness Guide](./guides/OSS_MODEL_HARNESS_GUIDE.md)** | `zqk agent launch`: connect to an installed Ollama or OpenAI-compatible model, seat it in the kernel, resume the previous agent's work, and run it behind the shared pre-command, pre-edit, session-start and stop/CAP hooks; fails closed, never downloads models. |
| **[ZQL & ZPARQL Agent Guide](./guides/ZQL_ZPARQL_AGENT_GUIDE.md)** | Field guide for AI agents executing queries, mutating graph state, and handling errors. |
| **[ZPARQL Result Streaming Operator Guide](./guides/ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md)** | Header/chunk/trailer consumption, EOS verification, and truncation fail-closed codes. |

---

## 🚨 Operational Incident Runbooks

| Runbook | Trigger & Incident Triage |
| :--- | :--- |
| **[Incident Runbooks Overview](./runbooks/README.md)** | Directory of operational incident runbooks and triage procedures. |
| **[RB-CAS-001: CAS Corruption Recovery](./runbooks/RB-CAS-001-CAS-CORRUPTION-RECOVERY.md)** | Resolving Content-Addressed Storage hash mismatches and quarantine exhaustion. |
| **[RB-LCK-001: Lock Contention & Deadlocks](./runbooks/RB-LCK-001-LOCK-CONTENTION-DEADLOCKS.md)** | Diagnosing concurrency lock contention, stale lock cleanup, and deadlock breaking. |
| **[RB-SCH-001: Scheduler Daemon Triage](./runbooks/RB-SCH-001-SCHEDULER-DAEMON-TRIAGE.md)** | Recovering from scheduler daemon exit cascades, stuck recurring jobs, and restarts. |
| **[RB-WAL-001: WAL Compaction Failures](./runbooks/RB-WAL-001-WAL-COMPACTION-FAILURES.md)** | Triage and repair for Write-Ahead Log compaction corruption and disk saturation. |

---

## 🛠️ How-To & Tutorials

| Guide / Tutorial | Description |
| :--- | :--- |
| **[How-To Guides Overview](./howto/README.md)** | Practical, goal-oriented guides for common administrative and engineering tasks. |
| **[Inspect & Validate Objects](./howto/INSPECT_AND_VALIDATE_OBJECTS.md)** | Inspecting objects via dual TUI/JSON projections and running live policy dry-runs. |
| **[Scheduler & Maintenance Jobs](./howto/SCHEDULER_AND_MAINTENANCE.md)** | Configuring background daemons, cron intervals, and kernel self-healing jobs. |
| **[Tutorials Overview](./tutorials/README.md)** | Learning-oriented walkthroughs exploring kernel capabilities step-by-step. |
| **[Object Inspector Tutorial](./tutorials/INTERACTIVE_OBJECT_INSPECTION_TUTORIAL.md)** | Hands-on walkthrough: navigating the graph, authoring policies, and verifying constraints. |
| **[Interactive Demonstrations & Visual Showcase](./demos/README.md)** | Visual showcase with authentic terminal SVG recordings and command walk-throughs. |

---

## 🔧 Maintenance, Development & Evaluation

| Document | Description |
| :--- | :--- |
| **[Development Overview](./development/README.md)** | Contributor conventions, build instructions, and local testing workflows. |
| **[Policy Governance & Durability](./development/POLICY_GOVERNANCE_AND_DURABILITY.md)** | Durability tiers, AST linters, and cryptographically verified policy packs. |
| **[Quality & Verification Gates](./quality/README.md)** | Definition of Done (DoD), Verification Done-Gates (VDS), and chunk evaluation. |
| **[Codebase Evaluation Framework (CEF)](./quality/codebase_evaluation/README.md)** | Multi-agent evaluation framework, 52 evaluation lens rubrics, and Diamond Scale grading. |
| **[System Explanation & Philosophy](./explanation/README.md)** | Architectural philosophy: why ZQK is designed as a Cellular Knowledge Operating System. |

---

## 🤖 Agent Operating Directives & Protocols

| Directive / Guide | Description |
| :--- | :--- |
| **[AI Agent Onboarding & Operating Protocol](./onboarding/AI_AGENT_ONBOARDING.md)** | Directives, MCP integration, persona seating, and continuous autonomous loop discipline. |
| **[Ambient Signal Action Rubric](./architecture/AMBIENT_SIGNAL_ACTION_RUBRIC.md)** | Anti-thrashing precedence hierarchy (P0–P5) and deterministic CLI action gates for agents. |
| **[First-Run Quality & Verification Gates](./quality/README.md)** | Definition of Done (DoD), Verification Done-Gates (VDS), and chunk evaluation. |
| **[ZQL & ZPARQL Agent Guide](./guides/ZQL_ZPARQL_AGENT_GUIDE.md)** | Field guide for AI agents executing queries, mutating graph state, and handling errors. |

---

## 📦 Kernel Subsystems & Package Architecture

| Subsystem / Package | Architectural Focus |
| :--- | :--- |
| **[Storage Subsystem](../pkg/storage/README.md)** | Unified storage abstraction, pluggable file/graph providers, and change journals. |
| **[Graph Backend](../pkg/graph/README.md)** | MemGraph P2P provider, connection pooling, and Cypher query execution. |
| **[MCP Server Architecture](../pkg/mcp/README.md)** | Model Context Protocol engine, tool dispatch, and client adapters. |
| **[Concurrency & Synchronization](../pkg/concurrency/README.md)** | Lock contention management, timeouts, and goroutine leak prevention. |
| **[Pipeline Execution Engine](../pkg/pipeline/README.md)** | Step-based mutation pipelines, stage checkpoints, and rollback handlers. |
| **[Telemetry & Diagnostics](../pkg/telemetry/README.md)** | Structured metrics, performance telemetry, and event streaming. |
| **[Bootstrap Subsystem](../pkg/bootstrap/README.md)** | Embedded tarball packaging, unpack logic, and zero-friction initialization. |
| **[CLI Kernel Architecture](../pkg/cliapp/README.md)** | Command routing, context profiles, and fail-closed CLI execution contracts. |
| **[In-Process Code Search Engine](../pkg/search/README.md)** | Pure-Go trigram inverted indexer, AST symbol search, and LLM token-budgeted output (`zqk grep`). |
| **[Screen Capture & Terminal Automation](../pkg/screencap/README.md)** | OS-level window/region capture, interactive terminal timeline recording, and visual verification. |
| **[Seat Worker Subsystem](../pkg/seatworker/README.md)** | Persistent background agent seat supervisor for launchd (macOS) and systemd (Linux). |
| **[Cellular Specialization Tiers](../pkg/specialization/README.md)** | Biological node roles (neuron, muscle, heart, lung) and shielded simulation environments. |
| **[Positional Binary Storage](../pkg/storage/binary/README.md)** | High-density binary object serialization using stable Field ID registries. |

---

## ⚖️ Open Core Governance

| Document | Description |
| :--- | :--- |
| **[Contributing Guide](../CONTRIBUTING.md)** | Developer Certificate of Origin (DCO), pull request standards, and code review rules. |
| **[Project Governance](../GOVERNANCE.md)** | Open-core boundaries, RFC process, technical steering, and maintainer roles. |
| **[Security Policy](../SECURITY.md)** | Vulnerability disclosure policy, response SLAs, and security advisories. |
| **[SOC2 Control Matrix & SOC3 Readiness](./security/SOC2_CONTROL_MATRIX.md)** | Automated SDLC, supply-chain, and runtime security controls mapped to AICPA SOC2 TSC (CC6–CC9) and SOC3 readiness. |
| **[Code of Conduct](../CODE_OF_CONDUCT.md)** | Community standards and Contributor Covenant guidelines. |
