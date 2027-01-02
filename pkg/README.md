# Packages Directory

**Status**: Active  
**Last Updated**: AUTO-GENERATED - Do not edit manually

This directory contains Go packages for the ZQK project. Each package is a modular component with a defined boundary and contract.

**⚠️ This README is auto-generated. To update it, run:**
```bash
./scripts/open-core/generate-code-readme-index.sh pkg
```

## Packages Index

| Package | Import Path | Files | Tests | Subpackages | README | Description |
|---------|-------------|-------|-------|-------------|--------|-------------|
| [accumulator](./accumulator/) | `github.com/zqk-os/zqk/pkg/accumulator` | 4+5 | 5 | - | ❌ - | Aggregation and time-windowed rollups for execution metrics, status events, and telemetry. |
| [acronyms](./acronyms/) | `github.com/zqk-os/zqk/pkg/acronyms` | 1+5 | 5 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [adapters](./adapters/) | `github.com/zqk-os/zqk/pkg/adapters` | 4+2 | 2 | antigravity, cursor, +9 more | ❌ - | The vendor-neutral factory for host/IDE message delivery. Kernel code depends on [MessageDelivery] and [Resolve] only. Concrete... |
| [agent](./agent/) | `github.com/zqk-os/zqk/pkg/agent` | 1+3 | 3 | - | ❌ - | Cryptographic utilities, key management, and security identity primitives for agents. |
| [agentclaim](./agentclaim/) | `github.com/zqk-os/zqk/pkg/agentclaim` | 9+17 | 17 | - | ❌ - | Agent work claiming, cadence check-ins, lease acquisition, and write gating. |
| [agentdelivery](./agentdelivery/) | `github.com/zqk-os/zqk/pkg/agentdelivery` | 9+8 | 8 | adapter | ❌ - | Host-neutral delivery of messages, steers, and task notifications to agent environments. |
| [agentfeed](./agentfeed/) | `github.com/zqk-os/zqk/pkg/agentfeed` | 26+35 | 35 | bridge, httpapi | ❌ - | Bidirectional agent message feed, event streaming, human-in-the-loop correspondence, and HTTP API. |
| [agentidle](./agentidle/) | `github.com/zqk-os/zqk/pkg/agentidle` | 2+6 | 6 | - | ❌ - | Agent idle state detection, persistence, sleep management, and reactive wakeup triggers. |
| [agentonboard](./agentonboard/) | `github.com/zqk-os/zqk/pkg/agentonboard` | 20+36 | 36 | - | ❌ - | Workspace-to-kernel synchronization and agent seating for first-contact initialization. |
| [agentpack](./agentpack/) | `github.com/zqk-os/zqk/pkg/agentpack` | 1+1 | 1 | - | ❌ - | Domain object pack loader and runtime registration for agent entities. |
| [agentprompt](./agentprompt/) | `github.com/zqk-os/zqk/pkg/agentprompt` | 19+23 | 23 | - | ❌ - | Prompt assembly, template rendering, and contextual prompt injection for agent sessions. |
| [agentrules](./agentrules/) | `github.com/zqk-os/zqk/pkg/agentrules` | 2+9 | 9 | - | ❌ - | Parsing, validation, and enforcement of agent behavioral rules, directives, and constraints. |
| [aliases](./aliases/) | `github.com/zqk-os/zqk/pkg/aliases` | 2+2 | 2 | - | ❌ - | Command and object alias resolution, shorthand mapping, and synonym expansion. |
| [ambience](./ambience/) | `github.com/zqk-os/zqk/pkg/ambience` | 4+7 | 7 | - | ❌ - | Background ambient intelligence, contextual awareness, and environment state tracking. |
| [ambient](./ambient/) | `github.com/zqk-os/zqk/pkg/ambient` | 39+45 | 45 | - | ❌ - | Filesystem watcher daemon, ambient change detection, and reactive event triggering. |
| [antigaming](./antigaming/) | `github.com/zqk-os/zqk/pkg/antigaming` | 1+3 | 3 | - | ❌ - | Antigaming component and domain abstractions for ZQK Core. |
| [appledouble](./appledouble/) | `github.com/zqk-os/zqk/pkg/appledouble` | 1+2 | 2 | - | ❌ - | Sanitization and handling of AppleDouble and macOS resource fork metadata files. |
| [architecture](./architecture/) | `github.com/zqk-os/zqk/pkg/architecture` | 1+3 | 3 | - | ❌ - | Codebase architectural boundaries, layering rules, and static AST governance checks. |
| [audit](./audit/) | `github.com/zqk-os/zqk/pkg/audit` | 2+6 | 6 | - | ❌ - | High-volume audit log streaming, event persistence, and validation policies. |
| [authcred](./authcred/) | `github.com/zqk-os/zqk/pkg/authcred` | 20+26 | 26 | - | ❌ - | Secure credential storage, token management, and authentication provider integration. |
| [authprofile](./authprofile/) | `github.com/zqk-os/zqk/pkg/authprofile` | 2+1 | 1 | - | ❌ - | Manages named cloud/provider authentication profiles (~/.zqk/profiles.yaml) and OAuth 2.0 PKCE / RFC 8628 Device Flow token acq... |
| [batchaf](./batchaf/) | `github.com/zqk-os/zqk/pkg/batchaf` | 2+4 | 4 | - | ❌ - | Batch aggregation and resolution for orphaned requirements, goals, and backlog items. |
| [bootstrap](./bootstrap/) | `github.com/zqk-os/zqk/pkg/bootstrap` | 7+14 | 14 | - | ✅ [README](./bootstrap/README.md) | Embedded bootstrap archive for zqk system init. |
| [brand](./brand/) | `github.com/zqk-os/zqk/pkg/brand` | 2+6 | 6 | substitution | ❌ - | Product branding, executable names, channel flags, and environment variable namespace configuration. |
| [bridge](./bridge/) | `github.com/zqk-os/zqk/pkg/bridge` | 3+5 | 5 | engine, impl | ❌ - | Bidirectional communication bridge connecting IDEs and external tools with the kernel. |
| [broker](./broker/) | `github.com/zqk-os/zqk/pkg/broker` | 11+7 | 7 | approval, container | ❌ - | Broker component and domain abstractions for ZQK Core. |
| [bufferpool](./bufferpool/) | `github.com/zqk-os/zqk/pkg/bufferpool` | 1+3 | 3 | - | ❌ - | Reusable memory buffer pools for high-throughput zero-allocation I/O operations. |
| [bundle](./bundle/) | `github.com/zqk-os/zqk/pkg/bundle` | 3+6 | 6 | - | ❌ - | Bundle component and domain abstractions for ZQK Core. |
| [cef](./cef/) | `github.com/zqk-os/zqk/pkg/cef` | 4+7 | 7 | - | ❌ - | Critical Evidence Framework (CEF) evaluation, evidence lift tracking, and proof aggregation. |
| [ci](./ci/) | `github.com/zqk-os/zqk/pkg/ci` | 2+5 | 5 | - | ❌ - | Ci component and domain abstractions for ZQK Core. |
| [circuitbreaker](./circuitbreaker/) | `github.com/zqk-os/zqk/pkg/circuitbreaker` | 5+8 | 8 | - | ❌ - | Fault tolerance circuit breaker pattern preventing cascade failures in distributed calls. |
| [cleanup](./cleanup/) | `github.com/zqk-os/zqk/pkg/cleanup` | 12+15 | 15 | - | ❌ - | Workspace cleanup, orphaned temp file purging, and transient artifact garbage collection. |
| [cli](./cli/) | `github.com/zqk-os/zqk/pkg/cli` | 57+100 | 100 | bldr_cli_cmd_v1, commands, +4 more | ✅ [README](./cli/README.md) | This package provides the command-line interface infrastructure for zqk, following the spec-driven builder pattern established... |
| [cliapp](./cliapp/) | `github.com/zqk-os/zqk/pkg/cliapp` | 35+50 | 50 | context, errorsuggest, flagutil | ✅ [README](./cliapp/README.md) | Import path: github.com/zqk-os/zqk/pkg/cliapp. |
| [clihooks](./clihooks/) | `github.com/zqk-os/zqk/pkg/clihooks` | 2+4 | 4 | - | ❌ - | CLI execution hooks, pre/post-command intercepts, and telemetry emission. |
| [closureevidence](./closureevidence/) | `github.com/zqk-os/zqk/pkg/closureevidence` | 1+3 | 3 | - | ❌ - | Evidence collection and cryptographic verification for backlog item closure. |
| [community](./community/) | `github.com/zqk-os/zqk/pkg/community` | 4+59 | 59 | - | ❌ - | Open-source community distribution, telemetry anonymization, docs portal, and packaging. |
| [concurrency](./concurrency/) | `github.com/zqk-os/zqk/pkg/concurrency` | 13+15 | 15 | - | ✅ [README](./concurrency/README.md) | This package provides standardized concurrency primitives and patterns to ensure consistent, safe, and observable concurrent op... |
| [config](./config/) | `github.com/zqk-os/zqk/pkg/config` | 12+17 | 17 | - | ❌ - | Kernel configuration loading, YAML parsing, environment overrides, and schema validation. |
| [configsync](./configsync/) | `github.com/zqk-os/zqk/pkg/configsync` | 10+4 | 4 | - | ❌ - | Configsync component and domain abstractions for ZQK Core. |
| [consensus](./consensus/) | `github.com/zqk-os/zqk/pkg/consensus` | 6+6 | 6 | - | ❌ - | Consensus component and domain abstractions for ZQK Core. |
| [context](./context/) | `github.com/zqk-os/zqk/pkg/context` | 16+14 | 14 | - | ❌ - | Context management, security principal propagation, and request-scoped state. |
| [contextevents](./contextevents/) | `github.com/zqk-os/zqk/pkg/contextevents` | 3+3 | 3 | - | ❌ - | Event dispatching and subscription scoped to execution contexts. |
| [contractchange](./contractchange/) | `github.com/zqk-os/zqk/pkg/contractchange` | 2+4 | 4 | - | ❌ - | Tracking and auditing schema and contract mutations across kernel versions. |
| [convergence](./convergence/) | `github.com/zqk-os/zqk/pkg/convergence` | 5+6 | 6 | - | ❌ - | Target state convergence controllers, admission checks, and milestone progression. |
| [convergerollup](./convergerollup/) | `github.com/zqk-os/zqk/pkg/convergerollup` | 8+10 | 10 | - | ❌ - | Rollup reporting and outcome aggregation for convergence evaluation ticks. |
| [coordination](./coordination/) | `github.com/zqk-os/zqk/pkg/coordination` | 15+14 | 14 | - | ✅ [README](./coordination/README.md) | The coordination package provides the central event coordination system for the entire codebase. It serves as the "spinal cord"... |
| [coverage](./coverage/) | `github.com/zqk-os/zqk/pkg/coverage` | 1+3 | 3 | - | ❌ - | High-performance multi-shard Go coverprofile parsing, atomic statement deduplication, and verified package rollup aggregation f... |
| [crypto](./crypto/) | `github.com/zqk-os/zqk/pkg/crypto` | 1+5 | 5 | - | ❌ - | Ed25519 cryptographic signing, token validation, and artifact provenance verification. |
| [daemon](./daemon/) | `github.com/zqk-os/zqk/pkg/daemon` | 0+0 | 0 | overseer, singleton | ❌ - | Background daemon supervisor, process lifecycle management, and health monitoring. |
| [datacell](./datacell/) | `github.com/zqk-os/zqk/pkg/datacell` | 22+26 | 26 | - | ❌ - | Data cell coordinator membrane around stream storage and content-addressable storage nuclei. |
| [datacellregistry](./datacellregistry/) | `github.com/zqk-os/zqk/pkg/datacellregistry` | 2+4 | 4 | - | ❌ - | Registry and discovery catalog for active project data cells. |
| [decisioninbox](./decisioninbox/) | `github.com/zqk-os/zqk/pkg/decisioninbox` | 1+1 | 1 | - | ❌ - | The scoped, expiring, revocable decision inbox for approval questions so answered questions are not asked again across seats. |
| [decisionpack](./decisionpack/) | `github.com/zqk-os/zqk/pkg/decisionpack` | 1+1 | 1 | - | ❌ - | Decision domain pack registering decision object lifecycles, options, and rationale. |
| [demo](./demo/) | `github.com/zqk-os/zqk/pkg/demo` | 3+2 | 2 | - | ❌ - | Demo component and domain abstractions for ZQK Core. |
| [diagnostics](./diagnostics/) | `github.com/zqk-os/zqk/pkg/diagnostics` | 11+11 | 11 | - | ❌ - | Runtime diagnostics, stack dumps, memory profiling, and system health checks. |
| [diskmaint](./diskmaint/) | `github.com/zqk-os/zqk/pkg/diskmaint` | 12+10 | 10 | - | ❌ - | Keeps disk use bounded on machines where agents build and test Go code. It trims the Go build and golangci-lint caches by last... |
| [diskusage](./diskusage/) | `github.com/zqk-os/zqk/pkg/diskusage` | 2+4 | 4 | - | ❌ - | Storage footprint calculation, quota monitoring, and disk capacity reporting. |
| [dispatch](./dispatch/) | `github.com/zqk-os/zqk/pkg/dispatch` | 4+5 | 5 | - | ❌ - | Thread-safe execution dispatching, worker routing, and context propagation. |
| [displaypack](./displaypack/) | `github.com/zqk-os/zqk/pkg/displaypack` | 1+1 | 1 | - | ❌ - | Display and visual formatting pack for terminal rendering and UI output. |
| [dna](./dna/) | `github.com/zqk-os/zqk/pkg/dna` | 6+10 | 10 | pm | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [docman](./docman/) | `github.com/zqk-os/zqk/pkg/docman` | 5+15 | 15 | - | ❌ - | Documentation discovery, frontmatter verification, and index management. |
| [domain](./domain/) | `github.com/zqk-os/zqk/pkg/domain` | 0+0 | 0 | organizational | ❌ - | Domain-driven design entity models, value objects, and organizational boundaries. |
| [drifthotspots](./drifthotspots/) | `github.com/zqk-os/zqk/pkg/drifthotspots` | 4+7 | 7 | - | ❌ - | Detection and heatmapping of code and specification drift across the codebase. |
| [entitlements](./entitlements/) | `github.com/zqk-os/zqk/pkg/entitlements` | 1+5 | 5 | - | ❌ - | Role-based feature access control, license entitlement gates, and tier verification. |
| [envelope](./envelope/) | `github.com/zqk-os/zqk/pkg/envelope` | 1+3 | 3 | - | ❌ - | Standardized message envelope format for inter-process and network communication. |
| [errfmt](./errfmt/) | `github.com/zqk-os/zqk/pkg/errfmt` | 1+5 | 5 | - | ❌ - | Structured error formatting, actionable error reporting, and troubleshooting suggestions. |
| [eval](./eval/) | `github.com/zqk-os/zqk/pkg/eval` | 27+31 | 31 | - | ❌ - | Eval component and domain abstractions for ZQK Core. |
| [events](./events/) | `github.com/zqk-os/zqk/pkg/events` | 2+6 | 6 | - | ❌ - | Event bus, overlay event streams, and asynchronous event pub/sub routing. |
| [evolution](./evolution/) | `github.com/zqk-os/zqk/pkg/evolution` | 5+8 | 8 | - | ❌ - | Schema migration, data model version evolution, and compatibility adapters. |
| [evolutionpack](./evolutionpack/) | `github.com/zqk-os/zqk/pkg/evolutionpack` | 1+1 | 1 | - | ❌ - | Model evolution pack managing version upgrade chains and deprecation schedules. |
| [execwrap](./execwrap/) | `github.com/zqk-os/zqk/pkg/execwrap` | 5+4 | 4 | - | ❌ - | Context-aware, safe execution wrappers around operating system commands. |
| [featureflags](./featureflags/) | `github.com/zqk-os/zqk/pkg/featureflags` | 2+6 | 6 | - | ❌ - | Dynamic runtime feature toggles and progressive rollout switches. |
| [federation](./federation/) | `github.com/zqk-os/zqk/pkg/federation` | 5+5 | 5 | meshbroker | ❌ - | Cross-kernel mesh federation, remote project peering, and distributed sync. |
| [filter](./filter/) | `github.com/zqk-os/zqk/pkg/filter` | 2+4 | 4 | - | ❌ - | Lexical filter expressions, object predicate evaluation, and search query compilation. |
| [fitness](./fitness/) | `github.com/zqk-os/zqk/pkg/fitness` | 4+4 | 4 | - | ❌ - | Architecture fitness functions and automated compliance scoring. |
| [functional](./functional/) | `github.com/zqk-os/zqk/pkg/functional` | 3+3 | 3 | - | ✅ [README](./functional/README.md) | A fluent, functional-style Go API for monadic error handling, safe map operations, and telemetry-integrated execution with auto... |
| [gantt](./gantt/) | `github.com/zqk-os/zqk/pkg/gantt` | 2+5 | 5 | - | ❌ - | Gantt timeline generation, SVG visual rendering, and roadmap scheduling displays. |
| [gate](./gate/) | `github.com/zqk-os/zqk/pkg/gate` | 3+6 | 6 | - | ❌ - | Gate component and domain abstractions for ZQK Core. |
| [git](./git/) | `github.com/zqk-os/zqk/pkg/git` | 7+14 | 14 | - | ❌ - | Git operations wrapper, branch inspection, worktree management, and status reporting. |
| [gitconstants](./gitconstants/) | `github.com/zqk-os/zqk/pkg/gitconstants` | 1+1 | 1 | - | ❌ - | Centralized Git command, subcommand, flag, and option constant definitions. |
| [gitevidence](./gitevidence/) | `github.com/zqk-os/zqk/pkg/gitevidence` | 5+10 | 10 | - | ❌ - | Git commit evidence verification, trunk tip freshness, and branch validation gates. |
| [gitplumbing](./gitplumbing/) | `github.com/zqk-os/zqk/pkg/gitplumbing` | 2+4 | 4 | - | ❌ - | Gitplumbing component and domain abstractions for ZQK Core. |
| [goroutinelabels](./goroutinelabels/) | `github.com/zqk-os/zqk/pkg/goroutinelabels` | 5+7 | 7 | - | ✅ [README](./goroutinelabels/README.md) | The GoroutineBuilder provides a fluent API for creating goroutines with consistent patterns and best practices. It ensures all... |
| [gotestparse](./gotestparse/) | `github.com/zqk-os/zqk/pkg/gotestparse` | 1+5 | 5 | - | ❌ - | Streaming parser and event normalizer for go test terminal output and JSON test events. |
| [graph](./graph/) | `github.com/zqk-os/zqk/pkg/graph` | 4+7 | 7 | databook, memgraph, +4 more | ✅ [README](./graph/README.md) | This package implements the pluggable graph backend interface for the zqk knowledge kernel. |
| [grooming](./grooming/) | `github.com/zqk-os/zqk/pkg/grooming` | 0+2 | 2 | - | ❌ - | Automated backlog grooming, criteria validation, and orphaned object detection. |
| [guard](./guard/) | `github.com/zqk-os/zqk/pkg/guard` | 9+9 | 9 | - | ❌ - | Protected-path write grants, change attestation, disparity requests, and cryptographically signed overrides (Issue #2768). |
| [handslapper](./handslapper/) | `github.com/zqk-os/zqk/pkg/handslapper` | 2+4 | 4 | - | ❌ - | Path containment enforcement, directory traversal prevention, and boundary guards. |
| [healthcheck](./healthcheck/) | `github.com/zqk-os/zqk/pkg/healthcheck` | 3+11 | 11 | monitors | ❌ - | Subsystem health monitors, liveness/readiness probes, and diagnostic suites. |
| [hive](./hive/) | `github.com/zqk-os/zqk/pkg/hive` | 1+1 | 1 | capability, inbox, media | ❌ - | Multi-agent hive primitives, shared memory structures, and collective decision making. |
| [hivemind](./hivemind/) | `github.com/zqk-os/zqk/pkg/hivemind` | 3+5 | 5 | bridge, indexer, +2 more | ❌ - | Distributed agent knowledge graph, activity logging, and shared context storage. |
| [hostload](./hostload/) | `github.com/zqk-os/zqk/pkg/hostload` | 8+15 | 15 | - | ❌ - | Host machine CPU, memory, and I/O load monitoring for dynamic worker scheduling. |
| [httpheaders](./httpheaders/) | `github.com/zqk-os/zqk/pkg/httpheaders` | 6+4 | 4 | - | ❌ - | HTTP header constants, canonical header names, and utility parsers. |
| [idebridge](./idebridge/) | `github.com/zqk-os/zqk/pkg/idebridge` | 3+7 | 7 | - | ❌ - | IDE communication protocol bridge, editor command integration, and live sync. |
| [idehooks](./idehooks/) | `github.com/zqk-os/zqk/pkg/idehooks` | 1+2 | 2 | - | ❌ - | IDE lifecycle event hooks, workspace notification triggers, and editor bindings. |
| [infrastructure](./infrastructure/) | `github.com/zqk-os/zqk/pkg/infrastructure` | 4+4 | 4 | crypto, hts | ❌ - | Core infrastructure components, hardware abstraction, and cryptographic storage. |
| [ingestion](./ingestion/) | `github.com/zqk-os/zqk/pkg/ingestion` | 0+0 | 0 | adapters | ❌ - | Data ingestion pipeline, file format adapters, and document translation. |
| [integrity](./integrity/) | `github.com/zqk-os/zqk/pkg/integrity` | 4+4 | 4 | - | ❌ - | Kernel state integrity verification, hash validation, and tamper detection. |
| [interactionpolicy](./interactionpolicy/) | `github.com/zqk-os/zqk/pkg/interactionpolicy` | 11+13 | 13 | - | ❌ - | User-agent interaction constraints, confirmation prompts, and safe intervention rules. |
| [interactive](./interactive/) | `github.com/zqk-os/zqk/pkg/interactive` | 6+7 | 7 | - | ❌ - | Interactive terminal UI components, prompts, select menus, and survey wizards. |
| [interfacepack](./interfacepack/) | `github.com/zqk-os/zqk/pkg/interfacepack` | 1+1 | 1 | - | ❌ - | Interface contract and API boundary specifications pack. |
| [io](./io/) | `github.com/zqk-os/zqk/pkg/io` | 6+7 | 7 | - | ❌ - | Io component and domain abstractions for ZQK Core. |
| [kernel](./kernel/) | `github.com/zqk-os/zqk/pkg/kernel` | 4+4 | 4 | intake, mutation, +2 more | ❌ - | Knowledge Kernel bootstrap sequence, runtime lifecycle, and core state coordination. |
| [kernelcas](./kernelcas/) | `github.com/zqk-os/zqk/pkg/kernelcas` | 5+5 | 5 | compose | ❌ - | Kernel Content-Addressable Storage (CAS) integration and object hash trees. |
| [kindnames](./kindnames/) | `github.com/zqk-os/zqk/pkg/kindnames` | 2+4 | 4 | - | ❌ - | Canonical naming constants and normalization rules for kernel object kinds. |
| [kindsynonyms](./kindsynonyms/) | `github.com/zqk-os/zqk/pkg/kindsynonyms` | 2+3 | 3 | - | ❌ - | Synonym mapping, alias resolution, and plural-to-singular kind translation. |
| [librarypack](./librarypack/) | `github.com/zqk-os/zqk/pkg/librarypack` | 1+1 | 1 | - | ❌ - | Reusable component library pack registering shared traits and behaviors. |
| [license](./license/) | `github.com/zqk-os/zqk/pkg/license` | 1+3 | 3 | - | ❌ - | Open-source license compliance, copyright header verification, and SPDX tracking. |
| [lifecycle](./lifecycle/) | `github.com/zqk-os/zqk/pkg/lifecycle` | 18+37 | 37 | - | ❌ - | Kernel object lifecycle state machine, phase transitions, and validation rules. |
| [liveness](./liveness/) | `github.com/zqk-os/zqk/pkg/liveness` | 3+5 | 5 | - | ❌ - | Liveness component and domain abstractions for ZQK Core. |
| [llm](./llm/) | `github.com/zqk-os/zqk/pkg/llm` | 23+28 | 28 | semanticcache | ❌ - | LLM client abstractions, prompt completion handlers, and model provider routing. |
| [loader](./loader/) | `github.com/zqk-os/zqk/pkg/loader` | 3+4 | 4 | - | ✅ [README](./loader/README.md) | Abstract **component loader** pattern: shared state as atomics, callback on state change, configurable timeouts (default config... |
| [localci](./localci/) | `github.com/zqk-os/zqk/pkg/localci` | 4+4 | 4 | - | ❌ - | Local CI runner simulation, fast-fail checks, and pre-push verification. |
| [lockhealth](./lockhealth/) | `github.com/zqk-os/zqk/pkg/lockhealth` | 1+4 | 4 | - | ❌ - | Verified stale-lock cleanup primitives with fail-closed semantics, usable across subsystems (scheduler, file lock strategies, s... |
| [logging](./logging/) | `github.com/zqk-os/zqk/pkg/logging` | 22+19 | 19 | - | ✅ [README](./logging/README.md) | This package provides structured logging with context-aware routing, MCP protocol protection, and multi-destination support. |
| [maintenance](./maintenance/) | `github.com/zqk-os/zqk/pkg/maintenance` | 2+7 | 7 | - | ❌ - | Scheduled maintenance tasks, garbage collection, and database compaction. |
| [mcp](./mcp/) | `github.com/zqk-os/zqk/pkg/mcp` | 158+177 | 177 | ideadapter, mcp_helpers, testing | ✅ [README](./mcp/README.md) | This package provides a complete MCP server implementation that enables AI assistants and other MCP clients to interact with th... |
| [mcpkeepalive](./mcpkeepalive/) | `github.com/zqk-os/zqk/pkg/mcpkeepalive` | 2+2 | 2 | - | ❌ - | The MCP daemon keep-alive heartbeat and the LaunchAgent supervision template that keeps the MCP KeepAlive daemon supervised acr... |
| [mesh](./mesh/) | `github.com/zqk-os/zqk/pkg/mesh` | 10+15 | 15 | multimodal | ❌ - | Peer-to-peer agent mesh networking, ambient signal exchange, and distributed sync. |
| [metricpack](./metricpack/) | `github.com/zqk-os/zqk/pkg/metricpack` | 1+2 | 2 | - | ❌ - | System and agent metric definitions pack for performance tracking. |
| [metrics](./metrics/) | `github.com/zqk-os/zqk/pkg/metrics` | 25+30 | 30 | tsdb | ❌ - | Lock operation names for RunInLockWithLogger / RunInRLockWithLogger. CONSTANTS_AND_DRY_INVENTORY_PLAN Phase A. |
| [metricsrecording](./metricsrecording/) | `github.com/zqk-os/zqk/pkg/metricsrecording` | 2+7 | 7 | - | ❌ - | Centralizes whether test runs should record metrics (storage counters, pipeline sampling, metric object creation). Production b... |
| [migration](./migration/) | `github.com/zqk-os/zqk/pkg/migration` | 10+13 | 13 | detector, exporter, +6 more | ✅ [README](./migration/README.md) | This package implements the file-based to graph backend migration tools as defined in the Migration Strategy v1.0. |
| [mutation](./mutation/) | `github.com/zqk-os/zqk/pkg/mutation` | 7+20 | 20 | - | ❌ - | Atomic kernel object mutation, version incrementing, and change event publishing. |
| [nildecode](./nildecode/) | `github.com/zqk-os/zqk/pkg/nildecode` | 2+2 | 2 | - | ❌ - | Generic helpers for type assertions with non-zero checks. Kept separate from pkg/pipeline so low-level packages (e.g. pkg/objec... |
| [nodesovereignty](./nodesovereignty/) | `github.com/zqk-os/zqk/pkg/nodesovereignty` | 2+7 | 7 | - | ❌ - | Detects cross-root LaunchAgent/MCP hijacks and records intentional hops. |
| [objectcreate](./objectcreate/) | `github.com/zqk-os/zqk/pkg/objectcreate` | 0+1 | 1 | - | ❌ - | Knowledge Kernel object creation helpers and schema validation. |
| [objectget](./objectget/) | `github.com/zqk-os/zqk/pkg/objectget` | 9+7 | 7 | - | ❌ - | Object retrieval, lazy loading, dereferencing, and relationship expansion. |
| [objectidcache](./objectidcache/) | `github.com/zqk-os/zqk/pkg/objectidcache` | 11+13 | 13 | - | ❌ - | The ObjectIDCache implementation extracted from cmd/zqk/system. CLI audit, coordinator events, cache-item strategy, and project... |
| [objectrecord](./objectrecord/) | `github.com/zqk-os/zqk/pkg/objectrecord` | 1+2 | 2 | - | ❌ - | Objectrecord component and domain abstractions for ZQK Core. |
| [objects](./objects/) | `github.com/zqk-os/zqk/pkg/objects` | 92+124 | 124 | koi | ❌ - | Kernel object graph repository, schema registration, and persistence adapters. |
| [observability](./observability/) | `github.com/zqk-os/zqk/pkg/observability` | 2+4 | 4 | - | ❌ - | Telemetry, distributed tracing spans, and operational visibility. |
| [observer](./observer/) | `github.com/zqk-os/zqk/pkg/observer` | 14+17 | 17 | - | ❌ - | Event observation, AST entity extraction, and state tracking across system components. |
| [ontology](./ontology/) | `github.com/zqk-os/zqk/pkg/ontology` | 5+5 | 5 | - | ❌ - | Ontological relationship validation, semantic modeling, and hierarchy graphs. |
| [opencore](./opencore/) | `github.com/zqk-os/zqk/pkg/opencore` | 2+4 | 4 | - | ❌ - | Open core boundary enforcement, feature segregation, and open-source distribution. |
| [operational](./operational/) | `github.com/zqk-os/zqk/pkg/operational` | 6+8 | 8 | - | ❌ - | Operational congruence reporting: disk vs index vs internal counts, disparity detection, and hooks for metrics and alerts. |
| [orchestration](./orchestration/) | `github.com/zqk-os/zqk/pkg/orchestration` | 14+11 | 11 | adversarial, intent, +4 more | ❌ - | Orchestration component and domain abstractions for ZQK Core. |
| [orgpack](./orgpack/) | `github.com/zqk-os/zqk/pkg/orgpack` | 1+1 | 1 | - | ❌ - | Organizational hierarchy and team structure pack. |
| [osmosis](./osmosis/) | `github.com/zqk-os/zqk/pkg/osmosis` | 0+0 | 0 | github | ❌ - | Bi-directional state osmosis between local workspace and Knowledge Kernel graph. |
| [ossharness](./ossharness/) | `github.com/zqk-os/zqk/pkg/ossharness` | 5+6 | 6 | ossharnesstest | ❌ - | Discovers, health-checks and profiles already-installed open-source models (Ollama or any OpenAI-compatible endpoint) so `zqk a... |
| [osslaunch](./osslaunch/) | `github.com/zqk-os/zqk/pkg/osslaunch` | 0+1 | 1 | - | ❌ - | Open-source launch automation, release readiness gates, and pre-flight checks. |
| [outboundguard](./outboundguard/) | `github.com/zqk-os/zqk/pkg/outboundguard` | 5+6 | 6 | - | ❌ - | Outboundguard component and domain abstractions for ZQK Core. |
| [outputtypes](./outputtypes/) | `github.com/zqk-os/zqk/pkg/outputtypes` | 1+1 | 1 | - | ❌ - | Standardized CLI output format types, table formatters, and serialization. |
| [packagereadme](./packagereadme/) | `github.com/zqk-os/zqk/pkg/packagereadme` | 2+3 | 3 | - | ❌ - | Generates and verifies pkg/README.md and internal/README.md package catalog indexes so documentation cannot drift from the live... |
| [packaging](./packaging/) | `github.com/zqk-os/zqk/pkg/packaging` | 1+3 | 3 | - | ❌ - | Software packaging, artifact creation, and distribution archive assembly. |
| [packrecord](./packrecord/) | `github.com/zqk-os/zqk/pkg/packrecord` | 1+6 | 6 | - | ❌ - | Verifies an uploaded spec pack and records its specs so those kinds load as typed objects. Spec-only packs need no rebuild. |
| [paths](./paths/) | `github.com/zqk-os/zqk/pkg/paths` | 24+37 | 37 | - | ❌ - | Canonical project directory paths, file location resolvers, and path safety. |
| [pipeline](./pipeline/) | `github.com/zqk-os/zqk/pkg/pipeline` | 26+27 | 27 | plugins | ✅ [README](./pipeline/README.md) | This package provides a robust builder and runtime for the standardized data pipeline lifecycle, enabling structured, multi-sta... |
| [pipelinepack](./pipelinepack/) | `github.com/zqk-os/zqk/pkg/pipelinepack` | 1+1 | 1 | - | ❌ - | Pipeline and task workflow step pack. |
| [pki](./pki/) | `github.com/zqk-os/zqk/pkg/pki` | 1+1 | 1 | - | ❌ - | Human-controlled Project CA initialization and session-bound agent X.509 certificate issuance, claim extraction, and verification. |
| [pm](./pm/) | `github.com/zqk-os/zqk/pkg/pm` | 2+5 | 5 | - | ❌ - | Program and project management models, milestones, and deliverables. |
| [policy](./policy/) | `github.com/zqk-os/zqk/pkg/policy` | 2+3 | 3 | - | ❌ - | Kernel policy definitions, enforcement hooks, and rule evaluation. |
| [policyinterrupt](./policyinterrupt/) | `github.com/zqk-os/zqk/pkg/policyinterrupt` | 1+4 | 4 | - | ❌ - | Emergency policy interrupts, execution halting, and safety interlocks. |
| [precommit](./precommit/) | `github.com/zqk-os/zqk/pkg/precommit` | 1+6 | 6 | - | ❌ - | Types and logic for the pre-commit hook that reads background-check results. Category files are written by scheduler jobs (lint... |
| [predicate](./predicate/) | `github.com/zqk-os/zqk/pkg/predicate` | 2+4 | 4 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [primaryorch](./primaryorch/) | `github.com/zqk-os/zqk/pkg/primaryorch` | 5+11 | 11 | - | ❌ - | Primary agent orchestration engine, session coordination, and run tracking. |
| [prime](./prime/) | `github.com/zqk-os/zqk/pkg/prime` | 3+6 | 6 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [process](./process/) | `github.com/zqk-os/zqk/pkg/process` | 7+13 | 13 | - | ❌ - | Operating system process management, PID tracking, and graceful signal handling. |
| [processhygiene](./processhygiene/) | `github.com/zqk-os/zqk/pkg/processhygiene` | 6+18 | 18 | - | ❌ - | Workspace hygiene auditing, dead-code detection, and repository cleanliness. |
| [processing](./processing/) | `github.com/zqk-os/zqk/pkg/processing` | 2+5 | 5 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [projecttemp](./projecttemp/) | `github.com/zqk-os/zqk/pkg/projecttemp` | 3+5 | 5 | - | ❌ - | Hosts isolated temp-project teardown helpers that must not import pkg/storage (storage imports pkg/validation and other consume... |
| [qapack](./qapack/) | `github.com/zqk-os/zqk/pkg/qapack` | 1+1 | 1 | - | ❌ - | Quality assurance, test coverage, and verification pack. |
| [quality](./quality/) | `github.com/zqk-os/zqk/pkg/quality` | 13+31 | 31 | - | ❌ - | Quality component and domain abstractions for ZQK Core. |
| [quick](./quick/) | `github.com/zqk-os/zqk/pkg/quick` | 1+2 | 2 | - | ❌ - | Parsing and helpers for one-click creation of system objects from text or files. |
| [refactor](./refactor/) | `github.com/zqk-os/zqk/pkg/refactor` | 8+3 | 3 | - | ❌ - | Refactor component and domain abstractions for ZQK Core. |
| [relay](./relay/) | `github.com/zqk-os/zqk/pkg/relay` | 2+5 | 5 | - | ❌ - | Message relay, inter-process communication, and agent event forwarding. |
| [releasegate](./releasegate/) | `github.com/zqk-os/zqk/pkg/releasegate` | 8+18 | 18 | - | ❌ - | Verification gates and multi-platform compilation tests for release candidates. |
| [releasepack](./releasepack/) | `github.com/zqk-os/zqk/pkg/releasepack` | 1+2 | 2 | - | ❌ - | Release gates, artifact generation, and deployment pack. |
| [reports](./reports/) | `github.com/zqk-os/zqk/pkg/reports` | 5+4 | 4 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [reqharness](./reqharness/) | `github.com/zqk-os/zqk/pkg/reqharness` | 1+3 | 3 | - | ❌ - | The test-requirements verification harness. It closes the loop between a requirement (kernel object shape: id, claim, test_crit... |
| [resourcehygiene](./resourcehygiene/) | `github.com/zqk-os/zqk/pkg/resourcehygiene` | 11+17 | 17 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [rollback](./rollback/) | `github.com/zqk-os/zqk/pkg/rollback` | 7+8 | 8 | - | ❌ - | Lock operation names for RunInLockWithLogger / RunInRLockWithLogger. CONSTANTS_AND_DRY_INVENTORY_PLAN Phase A. |
| [rollup](./rollup/) | `github.com/zqk-os/zqk/pkg/rollup` | 3+4 | 4 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [router](./router/) | `github.com/zqk-os/zqk/pkg/router` | 11+12 | 12 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [runtime](./runtime/) | `github.com/zqk-os/zqk/pkg/runtime` | 3+6 | 6 | - | ❌ - | Runtime environment detection, OS capabilities, and hardware specs. |
| [safepath](./safepath/) | `github.com/zqk-os/zqk/pkg/safepath` | 2+6 | 6 | - | ❌ - | Builds filesystem paths confined under a root directory to mitigate directory traversal when joining untrusted or external segm... |
| [scaffold](./scaffold/) | `github.com/zqk-os/zqk/pkg/scaffold` | 0+1 | 1 | - | ❌ - | Scaffold component and domain abstractions for ZQK Core. |
| [scenario](./scenario/) | `github.com/zqk-os/zqk/pkg/scenario` | 6+11 | 11 | - | ❌ - | Convergence lifecycle end-to-end tests (storage-backed CVS updates). Coverage: measure → BuildSuggestedConvergenceSessionFields... |
| [scheduler](./scheduler/) | `github.com/zqk-os/zqk/pkg/scheduler` | 217+340 | 340 | clusterstatus, hostservice, transceiver | ❌ - | Distributed job scheduler, cron execution, maintenance tasks, and test scans. |
| [screencap](./screencap/) | `github.com/zqk-os/zqk/pkg/screencap` | 2+5 | 5 | - | ✅ [README](./screencap/README.md) | pkg/screencap provides headless and interactive terminal automation coupled with native screen, window, and rectangular region... |
| [search](./search/) | `github.com/zqk-os/zqk/pkg/search` | 32+35 | 35 | interceptor | ✅ [README](./search/README.md) | pkg/search provides an in-process, pure-Go code search engine featuring trigram inverted indexing, polyglot AST structural quer... |
| [seatworker](./seatworker/) | `github.com/zqk-os/zqk/pkg/seatworker` | 1+5 | 5 | - | ✅ [README](./seatworker/README.md) | pkg/seatworker provides OS supervisor installation and lifecycle management for persistent autonomous agent worker processes (z... |
| [secretstore](./secretstore/) | `github.com/zqk-os/zqk/pkg/secretstore` | 8+1 | 1 | - | ❌ - | A unified, zero-CGO credential storage abstraction backed by OS keychains (macOS Keychain, Linux Secret Service) with an Argon2... |
| [security](./security/) | `github.com/zqk-os/zqk/pkg/security` | 4+7 | 7 | secretpatterns | ❌ - | Security policies, credential isolation, and capability verification. |
| [semantic](./semantic/) | `github.com/zqk-os/zqk/pkg/semantic` | 5+9 | 9 | graph, translator | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [service](./service/) | `github.com/zqk-os/zqk/pkg/service` | 6+6 | 6 | - | ❌ - | Core service lifecycle, daemon startup, and background worker orchestration. |
| [sessionpaging](./sessionpaging/) | `github.com/zqk-os/zqk/pkg/sessionpaging` | 3+8 | 8 | - | ❌ - | Plane: core Cold episodic pages — durable store for facts evicted from the hot window. TRACK: https://github.com/zqk-os/zqk/pul... |
| [shellcmd](./shellcmd/) | `github.com/zqk-os/zqk/pkg/shellcmd` | 1+3 | 3 | - | ✅ [README](./shellcmd/README.md) | pkg/shellcmd converts configured command strings into safe, cross-platform argv argument lists for process execution across POS... |
| [shockwave](./shockwave/) | `github.com/zqk-os/zqk/pkg/shockwave` | 4+9 | 9 | - | ❌ - | Event shockwave propagation, reactive state invalidation, and dependent notifications. |
| [shovelready](./shovelready/) | `github.com/zqk-os/zqk/pkg/shovelready` | 5+4 | 4 | - | ❌ - | Shovel-ready work discovery, execution scoring, and backlog ranking. |
| [skill](./skill/) | `github.com/zqk-os/zqk/pkg/skill` | 6+15 | 15 | - | ❌ - | Agent skill model definitions, capability declarations, and tool bindings. |
| [skills](./skills/) | `github.com/zqk-os/zqk/pkg/skills` | 0+0 | 0 | breeding, mutation | ✅ [README](./skills/README.md) | This package tree (pkg/skills) implements autonomous agent skill maintenance, fitness-driven evolution, and generative synthesi... |
| [specbuilder](./specbuilder/) | `github.com/zqk-os/zqk/pkg/specbuilder` | 3+6 | 6 | adapters, api_builders, +21 more | ✅ [README](./specbuilder/README.md) | This package provides the core infrastructure for the Spec-Driven Builder Pattern, a reusable pattern for generating artifacts... |
| [specialization](./specialization/) | `github.com/zqk-os/zqk/pkg/specialization` | 6+6 | 6 | - | ✅ [README](./specialization/README.md) | pkg/specialization governs horizontal node segregation, component filtering, and side-effect sandboxing within ZQK swarm deploy... |
| [specorigination](./specorigination/) | `github.com/zqk-os/zqk/pkg/specorigination` | 7+8 | 8 | - | ❌ - | Stable stage names for spec origination pipelines. Wire these with pkg/pipeline.Builder.AddStage using pipeline kind PipelineKi... |
| [stampmemo](./stampmemo/) | `github.com/zqk-os/zqk/pkg/stampmemo` | 6+3 | 3 | - | ❌ - | A stamp-invalidated memo: the key is a stable identity, the stamp is the generation. There is no size limit, LRU, or TTL. Maps... |
| [steer](./steer/) | `github.com/zqk-os/zqk/pkg/steer` | 4+6 | 6 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [stewardbase](./stewardbase/) | `github.com/zqk-os/zqk/pkg/stewardbase` | 1+3 | 3 | - | ❌ - | Base interfaces and common abstractions for stream storage stewards. |
| [storage](./storage/) | `github.com/zqk-os/zqk/pkg/storage` | 349+434 | 434 | audit, binary, +11 more | ✅ [README](./storage/README.md) | This package provides a unified storage abstraction layer for zqk, supporting both file-based and graph-based storage backends... |
| [storagetesting](./storagetesting/) | `github.com/zqk-os/zqk/pkg/storagetesting` | 4+3 | 3 | - | ❌ - | Holds the minimal interfaces and option structs shared by [github.com/zqk-os/zqk/pkg/testing.SetupCompleteTestEnvironment] and... |
| [strategicalign](./strategicalign/) | `github.com/zqk-os/zqk/pkg/strategicalign` | 2+2 | 2 | - | ❌ - | Classifies goal-work alignment over the active strategic set. |
| [stringutil](./stringutil/) | `github.com/zqk-os/zqk/pkg/stringutil` | 1+2 | 2 | - | ❌ - | Stringutil component and domain abstractions for ZQK Core. |
| [strutil](./strutil/) | `github.com/zqk-os/zqk/pkg/strutil` | 15+18 | 18 | - | ❌ - | String manipulation, token extraction, and text formatting utilities. |
| [studio](./studio/) | `github.com/zqk-os/zqk/pkg/studio` | 5+9 | 9 | components | ❌ - | Visual Studio Web UI backend, asset serving, and interactive dashboard APIs. |
| [supervision](./supervision/) | `github.com/zqk-os/zqk/pkg/supervision` | 4+4 | 4 | - | ❌ - | Process supervision trees, worker restarts, and crash resilience. |
| [supply](./supply/) | `github.com/zqk-os/zqk/pkg/supply` | 1+7 | 7 | - | ❌ - | Dependency supply chain validation, vendor verification, and bill of materials. |
| [swarm](./swarm/) | `github.com/zqk-os/zqk/pkg/swarm` | 24+31 | 31 | metabolism, pack, remote | ❌ - | Multi-agent swarm coordination, task allocation, and consensus protocols. |
| [swarminit](./swarminit/) | `github.com/zqk-os/zqk/pkg/swarminit` | 6+11 | 11 | - | ❌ - | Runs configurable mesh bring-up recipes stored as kernel pipeline (PIP-*) objects. It is a mesh ops runner, not the kernel CAS... |
| [system](./system/) | `github.com/zqk-os/zqk/pkg/system` | 6+9 | 9 | - | ❌ - | System-level diagnostics, host environment inspection, and OS capabilities. |
| [systemcheck](./systemcheck/) | `github.com/zqk-os/zqk/pkg/systemcheck` | 7+8 | 8 | asynccheck, autofix, +4 more | ❌ - | Holds shared types and helpers for zqk system check / validation surfaces that used to live only in cmd/zqk/system (F-ARCH-001)... |
| [systemcheckwake](./systemcheckwake/) | `github.com/zqk-os/zqk/pkg/systemcheckwake` | 1+4 | 4 | - | ❌ - | Evaluates system-check summaries and optionally wakes a mesh seat. Opt-in only via `zqk system check --notify [agent-id]` — nev... |
| [systempeel](./systempeel/) | `github.com/zqk-os/zqk/pkg/systempeel` | 1+3 | 3 | - | ❌ - | Layered system abstraction peeling and kernel introspection tools. |
| [systemservice](./systemservice/) | `github.com/zqk-os/zqk/pkg/systemservice` | 0+0 | 0 | cleanup, doctor, snapshot | ❌ - | Systemservice component and domain abstractions for ZQK Core. |
| [tde](./tde/) | `github.com/zqk-os/zqk/pkg/tde` | 5+6 | 6 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [tdval](./tdval/) | `github.com/zqk-os/zqk/pkg/tdval` | 1+3 | 3 | - | ❌ - | Test-driven validation engines, acceptance criteria gates, and verification suites. |
| [telemetry](./telemetry/) | `github.com/zqk-os/zqk/pkg/telemetry` | 10+13 | 13 | llmtranscript | ✅ [README](./telemetry/README.md) | This package provides telemetry tracking, diagnostics hooks, and daemon synchronization capabilities to monitor Knowledge Kerne... |
| [teleology](./teleology/) | `github.com/zqk-os/zqk/pkg/teleology` | 2+4 | 4 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [testdiscovery](./testdiscovery/) | `github.com/zqk-os/zqk/pkg/testdiscovery` | 13+17 | 17 | - | ❌ - | Automated discovery of unit, integration, and criteria-linked test targets across Go, Python, and TypeScript. |
| [testdrive](./testdrive/) | `github.com/zqk-os/zqk/pkg/testdrive` | 3+3 | 3 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [testenvroot](./testenvroot/) | `github.com/zqk-os/zqk/pkg/testenvroot` | 4+10 | 10 | - | ❌ - | A minimal test project layout (.zqk/process + test-settings) without importing pkg/testing (import-cycle hygiene for packages l... |
| [testing](./testing/) | `github.com/zqk-os/zqk/pkg/testing` | 11+5 | 5 | - | ✅ [README](./testing/README.md) | This package provides test configuration support to isolate test data from actual project data. |
| [testkit](./testkit/) | `github.com/zqk-os/zqk/pkg/testkit` | 19+26 | 26 | dummy_policy, managedcmd | ❌ - | Reusable test helpers intended for extraction into a shared Go testing library later. It composes storage/CAS/audit teardown us... |
| [testpackageconcurrency](./testpackageconcurrency/) | `github.com/zqk-os/zqk/pkg/testpackageconcurrency` | 1+4 | 4 | - | ❌ - | Concurrency test fixtures, race detection harnesses, and synchronization benchmarks. |
| [testrunner](./testrunner/) | `github.com/zqk-os/zqk/pkg/testrunner` | 12+14 | 14 | - | ❌ - | Automated test runner execution, timeout management, and report generation. |
| [testservices](./testservices/) | `github.com/zqk-os/zqk/pkg/testservices` | 1+4 | 4 | - | ❌ - | Manages optional test-side services (e.g. MemGraph via Docker) without pulling in the full pkg/testing surface. |
| [testutil](./testutil/) | `github.com/zqk-os/zqk/pkg/testutil` | 4+4 | 4 | - | ❌ - | Testutil component and domain abstractions for ZQK Core. |
| [tpm](./tpm/) | `github.com/zqk-os/zqk/pkg/tpm` | 1+4 | 4 | - | ❌ - | Technical Program Management scheduling, Gantt tracking, and priority plans. |
| [tracing](./tracing/) | `github.com/zqk-os/zqk/pkg/tracing` | 1+2 | 2 | - | ❌ - | OpenTelemetry and distributed trace context propagation. |
| [translation](./translation/) | `github.com/zqk-os/zqk/pkg/translation` | 10+6 | 6 | - | ✅ [README](./translation/README.md) | Translates imported ontology/schema formats (RDF/OWL, JSON Schema, etc.) into zqk-domain structures for traceability and downst... |
| [transport](./transport/) | `github.com/zqk-os/zqk/pkg/transport` | 3+6 | 6 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [traversal](./traversal/) | `github.com/zqk-os/zqk/pkg/traversal` | 17+87 | 87 | - | ❌ - | Knowledge graph traversal algorithms, depth-bounded search, and cycle detection. |
| [tray](./tray/) | `github.com/zqk-os/zqk/pkg/tray` | 3+6 | 6 | - | ❌ - | Loads named shortcuts ("Tray") that expand to zqk argv lists. Default entries are embedded; merge with .zqk/tray.yaml (see Load... |
| [tui](./tui/) | `github.com/zqk-os/zqk/pkg/tui` | 11+11 | 11 | tds | ❌ - | Tui component and domain abstractions for ZQK Core. |
| [utils](./utils/) | `github.com/zqk-os/zqk/pkg/utils` | 0+0 | 0 | chunking, fileutil, +3 more | ❌ - | Generic cross-cutting utility functions and data structures. |
| [validation](./validation/) | `github.com/zqk-os/zqk/pkg/validation` | 73+134 | 134 | qa, scenario | ✅ [README](./validation/README.md) | This package provides object validation for zqk: instance validation (schema, lifecycle, semantic types), ID validation (prefix... |
| [vds](./vds/) | `github.com/zqk-os/zqk/pkg/vds` | 11+12 | 12 | - | ❌ - | Verifiable Decomposition Spine (VDS) verification, traceability, and done-gates. |
| [vector](./vector/) | `github.com/zqk-os/zqk/pkg/vector` | 4+5 | 5 | - | ❌ - | Vector component and domain abstractions for ZQK Core. |
| [vendorregistry](./vendorregistry/) | `github.com/zqk-os/zqk/pkg/vendorregistry` | 2+2 | 2 | - | ❌ - | The unified, thread-safe leaf registry of canonical agent and host vendor identifiers, alias normalization, model-tier alias ma... |
| [verification](./verification/) | `github.com/zqk-os/zqk/pkg/verification` | 3+7 | 7 | matrix | ❌ - | Formal verification of kernel constraints, schemas, and invariants. |
| [vet](./vet/) | `github.com/zqk-os/zqk/pkg/vet` | 25+32 | 32 | - | ❌ - | Code quality vetting, static analysis rules, and repository linting. |
| [vocabularypack](./vocabularypack/) | `github.com/zqk-os/zqk/pkg/vocabularypack` | 1+2 | 2 | - | ❌ - | Canonical domain terminology and glossary definitions pack. |
| [walutil](./walutil/) | `github.com/zqk-os/zqk/pkg/walutil` | 3+6 | 6 | - | ❌ - | Walutil component and domain abstractions for ZQK Core. |
| [when](./when/) | `github.com/zqk-os/zqk/pkg/when` | 5+6 | 6 | - | ❌ - | Use of this source code is governed by an Apache-2.0 license. |
| [workflow](./workflow/) | `github.com/zqk-os/zqk/pkg/workflow` | 4+5 | 5 | batchdag, whatsnext | ❌ - | Workflow execution engine, what's next recommendation, and step evaluation. |
| [workflowpack](./workflowpack/) | `github.com/zqk-os/zqk/pkg/workflowpack` | 1+2 | 2 | - | ❌ - | Standard workflow step execution and sequence pack. |
| [workpack](./workpack/) | `github.com/zqk-os/zqk/pkg/workpack` | 3+4 | 4 | - | ❌ - | The included planning and verification pack. The composition root links it by default. A root that passes the build tag zqk_omi... |
| [wsobs](./wsobs/) | `github.com/zqk-os/zqk/pkg/wsobs` | 1+4 | 4 | - | ❌ - | Wsobs component and domain abstractions for ZQK Core. |
| [zqkcli](./zqkcli/) | `github.com/zqk-os/zqk/pkg/zqkcli` | 30+26 | 26 | - | ❌ - | Cobra command integration, flag binding, and CLI command dispatch. |
| [zqkdev](./zqkdev/) | `github.com/zqk-os/zqk/pkg/zqkdev` | 14+7 | 7 | - | ❌ - | Developer tooling, local test fixtures, and environment setup aids. |
| [zqkenv](./zqkenv/) | `github.com/zqk-os/zqk/pkg/zqkenv` | 9+14 | 14 | agentguard | ❌ - | Environment variable configuration, test mode detection, and runtime switches. |
| [zqksession](./zqksession/) | `github.com/zqk-os/zqk/pkg/zqksession` | 8+13 | 13 | - | ❌ - | Manages persisted ZQK session lifecycle state. |
| [zqktime](./zqktime/) | `github.com/zqk-os/zqk/pkg/zqktime` | 1+4 | 4 | - | ❌ - | Deterministic UTC time helpers and RFC3339 compliance enforcement. |

## Package Structure

```
pkg/
├── accumulator/          # Aggregation and time-windowed rollups for execution metrics,
├── acronyms/          # Use of this source code is governed by an Apache-2.0 license
├── adapters/          # The vendor-neutral factory for host/IDE message delivery. Ke
│   └── antigravity/
│   └── cursor/
│   └── gemini/
│   └── golang/
│   └── huggingface/
│   └── ide/
│   └── macos/
│   └── ollama/
│   └── openai/
│   └── qwen/
│   └── sync/
├── agent/          # Cryptographic utilities, key management, and security identi
├── agentclaim/          # Agent work claiming, cadence check-ins, lease acquisition, a
├── agentdelivery/          # Host-neutral delivery of messages, steers, and task notifica
│   └── adapter/
├── agentfeed/          # Bidirectional agent message feed, event streaming, human-in-
│   └── bridge/
│   └── httpapi/
├── agentidle/          # Agent idle state detection, persistence, sleep management, a
├── agentonboard/          # Workspace-to-kernel synchronization and agent seating for fi
├── agentpack/          # Domain object pack loader and runtime registration for agent
├── agentprompt/          # Prompt assembly, template rendering, and contextual prompt i
├── agentrules/          # Parsing, validation, and enforcement of agent behavioral rul
├── aliases/          # Command and object alias resolution, shorthand mapping, and 
├── ambience/          # Background ambient intelligence, contextual awareness, and e
├── ambient/          # Filesystem watcher daemon, ambient change detection, and rea
├── antigaming/          # Antigaming component and domain abstractions for ZQK Core.
├── appledouble/          # Sanitization and handling of AppleDouble and macOS resource 
├── architecture/          # Codebase architectural boundaries, layering rules, and stati
├── audit/          # High-volume audit log streaming, event persistence, and vali
├── authcred/          # Secure credential storage, token management, and authenticat
├── authprofile/          # Manages named cloud/provider authentication profiles (~/.zqk
├── batchaf/          # Batch aggregation and resolution for orphaned requirements, 
├── bootstrap/          # Embedded bootstrap archive for zqk system init.
├── brand/          # Product branding, executable names, channel flags, and envir
│   └── substitution/
├── bridge/          # Bidirectional communication bridge connecting IDEs and exter
│   └── engine/
│   └── impl/
├── broker/          # Broker component and domain abstractions for ZQK Core.
│   └── approval/
│   └── container/
├── bufferpool/          # Reusable memory buffer pools for high-throughput zero-alloca
├── bundle/          # Bundle component and domain abstractions for ZQK Core.
├── cef/          # Critical Evidence Framework (CEF) evaluation, evidence lift 
├── ci/          # Ci component and domain abstractions for ZQK Core.
├── circuitbreaker/          # Fault tolerance circuit breaker pattern preventing cascade f
├── cleanup/          # Workspace cleanup, orphaned temp file purging, and transient
├── cli/          # This package provides the command-line interface infrastruct
│   └── bldr_cli_cmd_v1/
│   └── commands/
│   └── flagutil/
│   └── printer/
│   └── rootruntime/
│   └── ux/
├── cliapp/          # Import path: github.com/zqk-os/zqk/pkg/cliapp.
│   └── context/
│   └── errorsuggest/
│   └── flagutil/
├── clihooks/          # CLI execution hooks, pre/post-command intercepts, and teleme
├── closureevidence/          # Evidence collection and cryptographic verification for backl
├── community/          # Open-source community distribution, telemetry anonymization,
├── concurrency/          # This package provides standardized concurrency primitives an
├── config/          # Kernel configuration loading, YAML parsing, environment over
├── configsync/          # Configsync component and domain abstractions for ZQK Core.
├── consensus/          # Consensus component and domain abstractions for ZQK Core.
├── context/          # Context management, security principal propagation, and requ
├── contextevents/          # Event dispatching and subscription scoped to execution conte
├── contractchange/          # Tracking and auditing schema and contract mutations across k
├── convergence/          # Target state convergence controllers, admission checks, and 
├── convergerollup/          # Rollup reporting and outcome aggregation for convergence eva
├── coordination/          # The coordination package provides the central event coordina
├── coverage/          # High-performance multi-shard Go coverprofile parsing, atomic
├── crypto/          # Ed25519 cryptographic signing, token validation, and artifac
├── daemon/          # Background daemon supervisor, process lifecycle management, 
│   └── overseer/
│   └── singleton/
├── datacell/          # Data cell coordinator membrane around stream storage and con
├── datacellregistry/          # Registry and discovery catalog for active project data cells
├── decisioninbox/          # The scoped, expiring, revocable decision inbox for approval 
├── decisionpack/          # Decision domain pack registering decision object lifecycles,
├── demo/          # Demo component and domain abstractions for ZQK Core.
├── diagnostics/          # Runtime diagnostics, stack dumps, memory profiling, and syst
├── diskmaint/          # Keeps disk use bounded on machines where agents build and te
├── diskusage/          # Storage footprint calculation, quota monitoring, and disk ca
├── dispatch/          # Thread-safe execution dispatching, worker routing, and conte
├── displaypack/          # Display and visual formatting pack for terminal rendering an
├── dna/          # Use of this source code is governed by an Apache-2.0 license
│   └── pm/
├── docman/          # Documentation discovery, frontmatter verification, and index
├── domain/          # Domain-driven design entity models, value objects, and organ
│   └── organizational/
├── drifthotspots/          # Detection and heatmapping of code and specification drift ac
├── entitlements/          # Role-based feature access control, license entitlement gates
├── envelope/          # Standardized message envelope format for inter-process and n
├── errfmt/          # Structured error formatting, actionable error reporting, and
├── eval/          # Eval component and domain abstractions for ZQK Core.
├── events/          # Event bus, overlay event streams, and asynchronous event pub
├── evolution/          # Schema migration, data model version evolution, and compatib
├── evolutionpack/          # Model evolution pack managing version upgrade chains and dep
├── execwrap/          # Context-aware, safe execution wrappers around operating syst
├── featureflags/          # Dynamic runtime feature toggles and progressive rollout swit
├── federation/          # Cross-kernel mesh federation, remote project peering, and di
│   └── meshbroker/
├── filter/          # Lexical filter expressions, object predicate evaluation, and
├── fitness/          # Architecture fitness functions and automated compliance scor
├── functional/          # A fluent, functional-style Go API for monadic error handling
├── gantt/          # Gantt timeline generation, SVG visual rendering, and roadmap
├── gate/          # Gate component and domain abstractions for ZQK Core.
├── git/          # Git operations wrapper, branch inspection, worktree manageme
├── gitconstants/          # Centralized Git command, subcommand, flag, and option consta
├── gitevidence/          # Git commit evidence verification, trunk tip freshness, and b
├── gitplumbing/          # Gitplumbing component and domain abstractions for ZQK Core.
├── goroutinelabels/          # The GoroutineBuilder provides a fluent API for creating goro
├── gotestparse/          # Streaming parser and event normalizer for go test terminal o
├── graph/          # This package implements the pluggable graph backend interfac
│   └── databook/
│   └── memgraph/
│   └── provider/
│   └── rpcpool/
│   └── schema/
│   └── sync/
├── grooming/          # Automated backlog grooming, criteria validation, and orphane
├── guard/          # Protected-path write grants, change attestation, disparity r
├── handslapper/          # Path containment enforcement, directory traversal prevention
├── healthcheck/          # Subsystem health monitors, liveness/readiness probes, and di
│   └── monitors/
├── hive/          # Multi-agent hive primitives, shared memory structures, and c
│   └── capability/
│   └── inbox/
│   └── media/
├── hivemind/          # Distributed agent knowledge graph, activity logging, and sha
│   └── bridge/
│   └── indexer/
│   └── providers/
│   └── sync/
├── hostload/          # Host machine CPU, memory, and I/O load monitoring for dynami
├── httpheaders/          # HTTP header constants, canonical header names, and utility p
├── idebridge/          # IDE communication protocol bridge, editor command integratio
├── idehooks/          # IDE lifecycle event hooks, workspace notification triggers, 
├── infrastructure/          # Core infrastructure components, hardware abstraction, and cr
│   └── crypto/
│   └── hts/
├── ingestion/          # Data ingestion pipeline, file format adapters, and document 
│   └── adapters/
├── integrity/          # Kernel state integrity verification, hash validation, and ta
├── interactionpolicy/          # User-agent interaction constraints, confirmation prompts, an
├── interactive/          # Interactive terminal UI components, prompts, select menus, a
├── interfacepack/          # Interface contract and API boundary specifications pack.
├── io/          # Io component and domain abstractions for ZQK Core.
├── kernel/          # Knowledge Kernel bootstrap sequence, runtime lifecycle, and 
│   └── intake/
│   └── mutation/
│   └── steward/
│   └── verification/
├── kernelcas/          # Kernel Content-Addressable Storage (CAS) integration and obj
│   └── compose/
├── kindnames/          # Canonical naming constants and normalization rules for kerne
├── kindsynonyms/          # Synonym mapping, alias resolution, and plural-to-singular ki
├── librarypack/          # Reusable component library pack registering shared traits an
├── license/          # Open-source license compliance, copyright header verificatio
├── lifecycle/          # Kernel object lifecycle state machine, phase transitions, an
├── liveness/          # Liveness component and domain abstractions for ZQK Core.
├── llm/          # LLM client abstractions, prompt completion handlers, and mod
│   └── semanticcache/
├── loader/          # Abstract **component loader** pattern: shared state as atomi
├── localci/          # Local CI runner simulation, fast-fail checks, and pre-push v
├── lockhealth/          # Verified stale-lock cleanup primitives with fail-closed sema
├── logging/          # This package provides structured logging with context-aware 
├── maintenance/          # Scheduled maintenance tasks, garbage collection, and databas
├── mcp/          # This package provides a complete MCP server implementation t
│   └── ideadapter/
│   └── mcp_helpers/
│   └── testing/
├── mcpkeepalive/          # The MCP daemon keep-alive heartbeat and the LaunchAgent supe
├── mesh/          # Peer-to-peer agent mesh networking, ambient signal exchange,
│   └── multimodal/
├── metricpack/          # System and agent metric definitions pack for performance tra
├── metrics/          # Lock operation names for RunInLockWithLogger / RunInRLockWit
│   └── tsdb/
├── metricsrecording/          # Centralizes whether test runs should record metrics (storage
├── migration/          # This package implements the file-based to graph backend migr
│   └── detector/
│   └── exporter/
│   └── parser/
│   └── reporter/
│   └── resolver/
│   └── scanner/
│   └── validator/
│   └── writer/
├── mutation/          # Atomic kernel object mutation, version incrementing, and cha
├── nildecode/          # Generic helpers for type assertions with non-zero checks. Ke
├── nodesovereignty/          # Detects cross-root LaunchAgent/MCP hijacks and records inten
├── objectcreate/          # Knowledge Kernel object creation helpers and schema validati
├── objectget/          # Object retrieval, lazy loading, dereferencing, and relations
├── objectidcache/          # The ObjectIDCache implementation extracted from cmd/zqk/syst
├── objectrecord/          # Objectrecord component and domain abstractions for ZQK Core.
├── objects/          # Kernel object graph repository, schema registration, and per
│   └── koi/
├── observability/          # Telemetry, distributed tracing spans, and operational visibi
├── observer/          # Event observation, AST entity extraction, and state tracking
├── ontology/          # Ontological relationship validation, semantic modeling, and 
├── opencore/          # Open core boundary enforcement, feature segregation, and ope
├── operational/          # Operational congruence reporting: disk vs index vs internal 
├── orchestration/          # Orchestration component and domain abstractions for ZQK Core
│   └── adversarial/
│   └── intent/
│   └── monitor/
│   └── reporting/
│   └── service/
│   └── ticker/
├── orgpack/          # Organizational hierarchy and team structure pack.
├── osmosis/          # Bi-directional state osmosis between local workspace and Kno
│   └── github/
├── ossharness/          # Discovers, health-checks and profiles already-installed open
│   └── ossharnesstest/
├── osslaunch/          # Open-source launch automation, release readiness gates, and 
├── outboundguard/          # Outboundguard component and domain abstractions for ZQK Core
├── outputtypes/          # Standardized CLI output format types, table formatters, and 
├── packagereadme/          # Generates and verifies pkg/README.md and internal/README.md 
├── packaging/          # Software packaging, artifact creation, and distribution arch
├── packrecord/          # Verifies an uploaded spec pack and records its specs so thos
├── paths/          # Canonical project directory paths, file location resolvers, 
├── pipeline/          # This package provides a robust builder and runtime for the s
│   └── plugins/
├── pipelinepack/          # Pipeline and task workflow step pack.
├── pki/          # Human-controlled Project CA initialization and session-bound
├── pm/          # Program and project management models, milestones, and deliv
├── policy/          # Kernel policy definitions, enforcement hooks, and rule evalu
├── policyinterrupt/          # Emergency policy interrupts, execution halting, and safety i
├── precommit/          # Types and logic for the pre-commit hook that reads backgroun
├── predicate/          # Use of this source code is governed by an Apache-2.0 license
├── primaryorch/          # Primary agent orchestration engine, session coordination, an
├── prime/          # Use of this source code is governed by an Apache-2.0 license
├── process/          # Operating system process management, PID tracking, and grace
├── processhygiene/          # Workspace hygiene auditing, dead-code detection, and reposit
├── processing/          # Use of this source code is governed by an Apache-2.0 license
├── projecttemp/          # Hosts isolated temp-project teardown helpers that must not i
├── qapack/          # Quality assurance, test coverage, and verification pack.
├── quality/          # Quality component and domain abstractions for ZQK Core.
├── quick/          # Parsing and helpers for one-click creation of system objects
├── refactor/          # Refactor component and domain abstractions for ZQK Core.
├── relay/          # Message relay, inter-process communication, and agent event 
├── releasegate/          # Verification gates and multi-platform compilation tests for 
├── releasepack/          # Release gates, artifact generation, and deployment pack.
├── reports/          # Use of this source code is governed by an Apache-2.0 license
├── reqharness/          # The test-requirements verification harness. It closes the lo
├── resourcehygiene/          # Use of this source code is governed by an Apache-2.0 license
├── rollback/          # Lock operation names for RunInLockWithLogger / RunInRLockWit
├── rollup/          # Use of this source code is governed by an Apache-2.0 license
├── router/          # Use of this source code is governed by an Apache-2.0 license
├── runtime/          # Runtime environment detection, OS capabilities, and hardware
├── safepath/          # Builds filesystem paths confined under a root directory to m
├── scaffold/          # Scaffold component and domain abstractions for ZQK Core.
├── scenario/          # Convergence lifecycle end-to-end tests (storage-backed CVS u
├── scheduler/          # Distributed job scheduler, cron execution, maintenance tasks
│   └── clusterstatus/
│   └── hostservice/
│   └── transceiver/
├── screencap/          # pkg/screencap provides headless and interactive terminal aut
├── search/          # pkg/search provides an in-process, pure-Go code search engin
│   └── interceptor/
├── seatworker/          # pkg/seatworker provides OS supervisor installation and lifec
├── secretstore/          # A unified, zero-CGO credential storage abstraction backed by
├── security/          # Security policies, credential isolation, and capability veri
│   └── secretpatterns/
├── semantic/          # Use of this source code is governed by an Apache-2.0 license
│   └── graph/
│   └── translator/
├── service/          # Core service lifecycle, daemon startup, and background worke
├── sessionpaging/          # Plane: core Cold episodic pages — durable store for facts ev
├── shellcmd/          # pkg/shellcmd converts configured command strings into safe, 
├── shockwave/          # Event shockwave propagation, reactive state invalidation, an
├── shovelready/          # Shovel-ready work discovery, execution scoring, and backlog 
├── skill/          # Agent skill model definitions, capability declarations, and 
├── skills/          # This package tree (pkg/skills) implements autonomous agent s
│   └── breeding/
│   └── mutation/
├── specbuilder/          # This package provides the core infrastructure for the Spec-D
│   └── adapters/
│   └── api_builders/
│   └── bldr_config_v1/
│   └── bldr_enum_v1/
│   └── bldr_instance_v1/
│   └── bldr_lifecycle_v1/
│   └── bldr_profile_v1/
│   └── bldr_routing_v1/
│   └── bldr_trait_v1/
│   └── bldr_v2/
│   └── bootstrap/
│   └── builders/
│   └── cli_builders/
│   └── config_builders/
│   └── core/
│   └── generators/
│   └── instance_builders/
│   └── lifecycle_builders/
│   └── profile_builders/
│   └── registry/
│   └── routing_builders/
│   └── trait_builders/
│   └── yaml/
├── specialization/          # pkg/specialization governs horizontal node segregation, comp
├── specorigination/          # Stable stage names for spec origination pipelines. Wire thes
├── stampmemo/          # A stamp-invalidated memo: the key is a stable identity, the 
├── steer/          # Use of this source code is governed by an Apache-2.0 license
├── stewardbase/          # Base interfaces and common abstractions for stream storage s
├── storage/          # This package provides a unified storage abstraction layer fo
│   └── audit/
│   └── binary/
│   └── cas/
│   └── crud/
│   └── file/
│   └── filecas/
│   └── graph/
│   └── id_generation/
│   └── locknames/
│   └── migration/
│   └── signedurl/
│   └── systemcheck/
│   └── wal/
├── storagetesting/          # Holds the minimal interfaces and option structs shared by [g
├── strategicalign/          # Classifies goal-work alignment over the active strategic set
├── stringutil/          # Stringutil component and domain abstractions for ZQK Core.
├── strutil/          # String manipulation, token extraction, and text formatting u
├── studio/          # Visual Studio Web UI backend, asset serving, and interactive
│   └── components/
├── supervision/          # Process supervision trees, worker restarts, and crash resili
├── supply/          # Dependency supply chain validation, vendor verification, and
├── swarm/          # Multi-agent swarm coordination, task allocation, and consens
│   └── metabolism/
│   └── pack/
│   └── remote/
├── swarminit/          # Runs configurable mesh bring-up recipes stored as kernel pip
├── system/          # System-level diagnostics, host environment inspection, and O
├── systemcheck/          # Holds shared types and helpers for zqk system check / valida
│   └── asynccheck/
│   └── autofix/
│   └── congruence/
│   └── integrity/
│   └── policy/
│   └── snapshot/
├── systemcheckwake/          # Evaluates system-check summaries and optionally wakes a mesh
├── systempeel/          # Layered system abstraction peeling and kernel introspection 
├── systemservice/          # Systemservice component and domain abstractions for ZQK Core
│   └── cleanup/
│   └── doctor/
│   └── snapshot/
├── tde/          # Use of this source code is governed by an Apache-2.0 license
├── tdval/          # Test-driven validation engines, acceptance criteria gates, a
├── telemetry/          # This package provides telemetry tracking, diagnostics hooks,
│   └── llmtranscript/
├── teleology/          # Use of this source code is governed by an Apache-2.0 license
├── testdiscovery/          # Automated discovery of unit, integration, and criteria-linke
├── testdrive/          # Use of this source code is governed by an Apache-2.0 license
├── testenvroot/          # A minimal test project layout (.zqk/process + test-settings)
├── testing/          # This package provides test configuration support to isolate 
├── testkit/          # Reusable test helpers intended for extraction into a shared 
│   └── dummy_policy/
│   └── managedcmd/
├── testpackageconcurrency/          # Concurrency test fixtures, race detection harnesses, and syn
├── testrunner/          # Automated test runner execution, timeout management, and rep
├── testservices/          # Manages optional test-side services (e.g. MemGraph via Docke
├── testutil/          # Testutil component and domain abstractions for ZQK Core.
├── tpm/          # Technical Program Management scheduling, Gantt tracking, and
├── tracing/          # OpenTelemetry and distributed trace context propagation.
├── translation/          # Translates imported ontology/schema formats (RDF/OWL, JSON S
├── transport/          # Use of this source code is governed by an Apache-2.0 license
├── traversal/          # Knowledge graph traversal algorithms, depth-bounded search, 
├── tray/          # Loads named shortcuts ("Tray") that expand to zqk argv lists
├── tui/          # Tui component and domain abstractions for ZQK Core.
│   └── tds/
├── utils/          # Generic cross-cutting utility functions and data structures.
│   └── chunking/
│   └── fileutil/
│   └── mcp_harness/
│   └── sortutil/
│   └── syscallutil/
├── validation/          # This package provides object validation for zqk: instance va
│   └── qa/
│   └── scenario/
├── vds/          # Verifiable Decomposition Spine (VDS) verification, traceabil
├── vector/          # Vector component and domain abstractions for ZQK Core.
├── vendorregistry/          # The unified, thread-safe leaf registry of canonical agent an
├── verification/          # Formal verification of kernel constraints, schemas, and inva
│   └── matrix/
├── vet/          # Code quality vetting, static analysis rules, and repository 
├── vocabularypack/          # Canonical domain terminology and glossary definitions pack.
├── walutil/          # Walutil component and domain abstractions for ZQK Core.
├── when/          # Use of this source code is governed by an Apache-2.0 license
├── workflow/          # Workflow execution engine, what's next recommendation, and s
│   └── batchdag/
│   └── whatsnext/
├── workflowpack/          # Standard workflow step execution and sequence pack.
├── workpack/          # The included planning and verification pack. The composition
├── wsobs/          # Wsobs component and domain abstractions for ZQK Core.
├── zqkcli/          # Cobra command integration, flag binding, and CLI command dis
├── zqkdev/          # Developer tooling, local test fixtures, and environment setu
├── zqkenv/          # Environment variable configuration, test mode detection, and
│   └── agentguard/
├── zqksession/          # Manages persisted ZQK session lifecycle state.
├── zqktime/          # Deterministic UTC time helpers and RFC3339 compliance enforc
```

## Usage

Import packages using their canonical import path:

```go
import "github.com/zqk-os/zqk/pkg/agentfeed"
```

## Related Documentation

- [Project README](../README.md) - Project overview
- [Architecture Docs](../docs/architecture/) - System architecture
- [Verifiable Decomposition Spine](../docs/architecture/VERIFIABLE_DECOMPOSITION_SPINE.md) - Done-gates and contracts

---

*This README was auto-generated. Packages are discovered dynamically from the file system.*
