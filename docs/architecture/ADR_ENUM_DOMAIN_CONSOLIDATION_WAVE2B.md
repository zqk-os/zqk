# ADR: Enum Domain Consolidation Wave 2B — Consolidate 10 Agent & Team `shared_*` Micro-Packages into `domain_agent` (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_agent/`, `pkg/specbuilder/bldr_enum_v1/role/`, `packs/agent/bldr_enum_v1/`, `packs/org/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessor:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)

---

## Context

Wave 1 (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) established concrete enum ownership in `domain_kernel` and `domain_platform` and pruned 9 zero-caller micro-packages (`139 -> 130`). Wave 2A (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`) retired all 7 compatibility shims (`130 -> 123`), routed `enum_codegen.go` directly to `domain_kernel` and `domain_platform`, and locked a repo-wide AST retired-import guard.

However, 69 `shared_*` status micro-packages still remained under `pkg/specbuilder/bldr_enum_v1/`, including a cohesive cluster of 10 single-caller agent and team status packages (`shared_agent_architectures`, `shared_agent_feeds`, `shared_agent_onboarding_preparations`, `shared_agent_skills`, `shared_agent_tasks`, `shared_personas`, `shared_prompt_templates`, `shared_roles`, `shared_team_configurations`, `shared_teams`). Each of those 10 directories held a two-file micro-package (`status_enums_generated.go` + `enums_generated_test.go`) imported by exactly one per-kind enum package.

---

## Decision

Wave 2B introduces `pkg/specbuilder/bldr_enum_v1/domain_agent` as a zero-dependency concrete domain enum owner for all 10 agent and team status lifecycles, updates `enum_codegen.go` and all 10 per-kind callers to alias directly into `domain_agent`, and deletes all 10 retired `shared_*` directories. This reduces `pkg/specbuilder/bldr_enum_v1/` from **123** to **114** directories (`+1 - 10 = -9` net directories; cumulative `-25` net directories and **26** retired `shared_*` micro-packages from the 139 baseline).

### 1. Direct Domain Routing Topology

```mermaid
flowchart TD
    AgentPack["packs/agent/bldr_enum_v1\n(agent_architecture, agent_feed, agent_onboarding_preparation,\nagent_skill, agent_task, persona, prompt_template)"] -->|"Go Type Aliases (=)"| DomainAgent["domain_agent\n(10 Concrete Types, 0 Legacy Imports)"]
    KernelRole["pkg/specbuilder/bldr_enum_v1/role"] -->|"Go Type Aliases (=)"| DomainAgent
    OrgPack["packs/org/bldr_enum_v1\n(team, team_configuration)"] -->|"Go Type Aliases (=)"| DomainAgent
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 10 Retired shared_* Dirs"| DomainAgent
    ExtPacks["External Modular Packs\n(Non-Kernel Output Dirs)"] -.->|"Pack-Local Generation Unchanged"| PackLocal["Pack-Local shared_* Status Enums"]
```

### 2. Consolidated `domain_agent` Ownership & 10-Package Migration Table

| Retired `shared_*` Package | Canonical Domain Owner | Concrete Type | Constant Prefix | Migrated Direct Caller |
| :--- | :--- | :--- | :--- | :--- |
| `shared_agent_architectures` | `domain_agent` | `AgentArchitectureStatus` | `AgentArchitectureStatus` | `packs/agent/bldr_enum_v1/agent_architecture` |
| `shared_agent_feeds` | `domain_agent` | `AgentFeedStatus` | `AgentFeedStatus` | `packs/agent/bldr_enum_v1/agent_feed` |
| `shared_agent_onboarding_preparations` | `domain_agent` | `AgentOnboardingPreparationStatus` | `AgentOnboardingPreparationStatus` | `packs/agent/bldr_enum_v1/agent_onboarding_preparation` |
| `shared_agent_skills` | `domain_agent` | `AgentSkillStatus` | `AgentSkillStatus` | `packs/agent/bldr_enum_v1/agent_skill` |
| `shared_agent_tasks` | `domain_agent` | `AgentTaskStatus` | `AgentTaskStatus` | `packs/agent/bldr_enum_v1/agent_task` |
| `shared_personas` | `domain_agent` | `PersonaStatus` | `PersonaStatus` | `packs/agent/bldr_enum_v1/persona` |
| `shared_prompt_templates` | `domain_agent` | `PromptTemplateStatus` | `PromptTemplateStatus` | `packs/agent/bldr_enum_v1/prompt_template` |
| `shared_roles` | `domain_agent` | `RoleStatus` | `RoleStatus` | `pkg/specbuilder/bldr_enum_v1/role` |
| `shared_team_configurations` | `domain_agent` | `TeamConfigurationStatus` | `TeamConfigurationStatus` | `packs/org/bldr_enum_v1/team_configuration` |
| `shared_teams` | `domain_agent` | `TeamStatus` | `TeamStatus` | `packs/org/bldr_enum_v1/team` |

Every concrete type in `domain_agent` provides:
- `String() string` returning the canonical string value
- `IsValid() bool` enforcing fail-closed membership against the canonical lifecycle status set
- `Values() []<Type>` and `All<Type>s() []<Type>` returning freshly allocated defensive-copy slices in deterministic sorted order

Because each per-kind caller declares `type Status = domain_agent.<Type>`, Go type alias identity guarantees 100% source and binary compatibility for all downstream consumers.

### 3. Codegen Routing & External Pack Preservation

`consolidatedSharedStatusOwner` in `pkg/specbuilder/instance_builders/enum_codegen.go` now registers all 10 `domain_agent` status mappings with explicit type-scoped `ConstPrefix` values:

- **Kernel target (`EnumImportBase(outputDir) == enumModuleBasePath`):** Skips emitting all 17 consolidated `shared_*` directories (3 `domain_kernel` + 4 `domain_platform` + 10 `domain_agent`) and generates direct `domain_agentenum` aliases in per-kind `enums_generated.go` files.
- **External modular packs (`EnumImportBase(outputDir) != enumModuleBasePath`):** Preserved unchanged so out-of-tree or pack-scoped codegen runs continue emitting pack-local `shared_*` packages without rewriting imports into kernel domain packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_kernel`, `domain_platform`, and `domain_agent` contain only concrete definitions (`0` type aliases, `0` legacy `bldr_enum_v1/*` imports); `bldr_enum_v1` directory ceiling tightened to `<= 114`; all 26 retired `shared_*` directories absent; repo-wide AST scan across `pkg/`, `cmd/`, and `packs/` confirms zero retired imports. |
| **Operational Proof** | `TestDomainAgentEnums_AllValuesAndDefensiveCopy`, `TestDomainEnumConsolidation_OperationalProof`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims` | Canonical lifecycle value parity, defensive-copy `Values()`/`All*()` slices, exact Go type identity across all 10 migrated per-kind callers, and direct `domain_agent` codegen routing without resurrecting `shared_roles`, `shared_agent_tasks`, or `shared_personas`. |
| **Negative Adversarial Boundary** | `TestDomainAgentEnums_RejectInvalidValues`, `TestDomainEnumConsolidation_NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages` | Fail-closed `IsValid() == false` across all 10 concrete `domain_agent` types on crafted/case-mismatched/empty strings; AST guards reject synthetic upward `shared_*` imports inside `domain_agent` and synthetic caller imports of retired `shared_agent_tasks`, `shared_personas`, `shared_roles`, and `shared_teams`; pack output directories rejected from kernel domain rewriting. |

---

## Wave 2C Roadmap

With Wave 2B complete, **59** `shared_*` micro-packages remain under `pkg/specbuilder/bldr_enum_v1/` (`114` total directories). `F-ARCH-005` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` pending Wave 2C+ consolidation:

1. **`domain_org` / `domain_governance`:** Consolidate organizational and governance shims (`shared_organizations`, `shared_divisions`, `shared_departments`, `shared_partnerships`, `shared_corporate_initiatives`, `shared_organizational_changes`, `shared_stakeholder_profiles`, `shared_decisions`, `shared_impact_analyses`, `shared_questions`).
2. **`domain_pipeline` & `domain_qa` / `domain_vocabulary`:** Consolidate pipeline (`shared_pipelines`, `shared_pipeline_definitions`, `shared_pipeline_executions`, `shared_workflows`), QA/verification (`shared_scenarios`, `shared_code_references`, `shared_maturation_reports`, `shared_test_command_rules`), and vocabulary/library shims (`shared_glossary_terms`, `shared_glossary_term_relations`, `shared_vocabulary_schemes`, `shared_doc_entries`, `shared_technical_specs`).
3. **Final Closure (`F-ARCH-005` -> `Applied`):** Consolidate remaining kernel/work/metric/display `shared_*` micro-packages, ratchet `maxEnumMicroPackageDirCount` after each wave, and close `F-ARCH-005` once single-caller `shared_*` shims are retired.

---

## Consequences

- **Reduced package graph (`139 -> 130 -> 123 -> 114`):** Eliminates 10 redundant agent/team `shared_*` micro-packages (20 generated files) and consolidates concrete validation logic into a single leaf package `domain_agent`.
- **Zero-regression AST and codegen ratchet:** `domain_consolidation_test.go` and `enum_codegen_release_coverage_test.go` fail closed on directory growth above 114, any legacy import inside `domain_agent`, or any reintroduced import of the 26 retired `shared_*` packages.
- **100% caller compatibility:** Go type aliases preserve exact compile-time and runtime type identity across `packs/agent`, `packs/org`, and `pkg/specbuilder/bldr_enum_v1/role`.

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
