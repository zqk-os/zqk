# ADR: Enum Domain Consolidation Wave 2C — Consolidate 12 Governance & Knowledge `shared_*` Micro-Packages into `domain_governance` (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_governance/`, `pkg/specbuilder/bldr_enum_v1/{auto_fix_rule,glossary_terms,lifecycle}/`, `packs/{decision,evolution,library,qa,vocabulary}/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessor:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)

---

## Context

Wave 1 (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) established concrete enum ownership in `domain_kernel` and `domain_platform` and pruned 9 zero-caller micro-packages (`139 -> 130`). Wave 2A (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`) retired all 7 compatibility shims (`130 -> 123`), routed `enum_codegen.go` directly to `domain_kernel` and `domain_platform`, and locked a repo-wide AST retired-import guard.

Even after Wave 2A, 69 `shared_*` status micro-packages remained under `pkg/specbuilder/bldr_enum_v1/`, including a cohesive cluster of 12 governance and knowledge status packages (`shared_auto_fix_rules`, `shared_decisions`, `shared_doc_entries`, `shared_evolution_managements`, `shared_glossary_term_relations`, `shared_glossary_terms`, `shared_impact_analyses`, `shared_lifecycles`, `shared_maturation_reports`, `shared_questions`, `shared_test_command_rules`, `shared_vocabulary_schemes`). Each directory contained only a generated two-file micro-package (`status_enums_generated.go` + `enums_generated_test.go`) imported by one or two per-kind enum packages.

---

## Decision

Wave 2C introduces `pkg/specbuilder/bldr_enum_v1/domain_governance` as a zero-dependency concrete domain enum owner for all 12 governance and knowledge status lifecycles, updates `enum_codegen.go` and all 13 per-kind caller packages to alias directly into `domain_governance`, and deletes all 12 retired `shared_*` directories.

Relative to the Wave 2A baseline on `main` (`123` directories, `69` `shared_*` directories), Wave 2C lowers `pkg/specbuilder/bldr_enum_v1/` to **112** directories (`+1 - 12 = -11` net directories) and lowers `shared_*` directories from **69** to **57** (`-12`, bringing cumulative retired `shared_*` micro-packages tracked on this branch to **28**). Combined with Wave 2B (`domain_agent`, `-9` net directories), total `bldr_enum_v1` directories drop to **103**.

### 1. Direct Domain Routing Topology

```mermaid
flowchart TD
    KernelGov["pkg/specbuilder/bldr_enum_v1\n(auto_fix_rule, glossary_terms, lifecycle)"] -->|"Go Type Aliases (=)"| DomainGov["domain_governance\n(12 Concrete Types, 0 Legacy Imports)"]
    DecisionPack["packs/decision/bldr_enum_v1\n(decision, impact_analysis, question)"] -->|"Go Type Aliases (=)"| DomainGov
    VocabLibPack["packs/{vocabulary,library,evolution}/bldr_enum_v1\n(glossary_term, glossary_term_relation,\nvocabulary_scheme, doc_entry, evolution_management)"] -->|"Go Type Aliases (=)"| DomainGov
    QAPack["packs/qa/bldr_enum_v1\n(maturation_report, test_command_rule)"] -->|"Go Type Aliases (=)"| DomainGov
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 12 Retired shared_* Dirs"| DomainGov
    ExtPacks["External Modular Packs\n(Non-Kernel Output Dirs)"] -.->|"Pack-Local Generation Unchanged"| PackLocal["Pack-Local shared_* Status Enums"]
```

### 2. Consolidated `domain_governance` Ownership & 12-Package Migration Table

| Retired `shared_*` Package | Canonical Domain Owner | Concrete Type | Constant Prefix | Migrated Direct Caller(s) |
| :--- | :--- | :--- | :--- | :--- |
| `shared_auto_fix_rules` | `domain_governance` | `AutoFixRuleStatus` | `AutoFixRuleStatus` | `pkg/specbuilder/bldr_enum_v1/auto_fix_rule` |
| `shared_decisions` | `domain_governance` | `DecisionStatus` | `DecisionStatus` | `packs/decision/bldr_enum_v1/decision` |
| `shared_doc_entries` | `domain_governance` | `DocEntryStatus` | `DocEntryStatus` | `packs/library/bldr_enum_v1/doc_entry` |
| `shared_evolution_managements` | `domain_governance` | `EvolutionManagementStatus` | `EvolutionManagementStatus` | `packs/evolution/bldr_enum_v1/evolution_management` |
| `shared_glossary_term_relations` | `domain_governance` | `GlossaryTermRelationStatus` | `GlossaryTermRelationStatus` | `packs/vocabulary/bldr_enum_v1/glossary_term_relation` |
| `shared_glossary_terms` | `domain_governance` | `GlossaryTermStatus` | `GlossaryTermStatus` | `packs/vocabulary/bldr_enum_v1/glossary_term`, `pkg/specbuilder/bldr_enum_v1/glossary_terms` |
| `shared_impact_analyses` | `domain_governance` | `ImpactAnalysisStatus` | `ImpactAnalysisStatus` | `packs/decision/bldr_enum_v1/impact_analysis` |
| `shared_lifecycles` | `domain_governance` | `LifecycleStatus` | `LifecycleStatus` | `pkg/specbuilder/bldr_enum_v1/lifecycle` |
| `shared_maturation_reports` | `domain_governance` | `MaturationReportStatus` | `MaturationReportStatus` | `packs/qa/bldr_enum_v1/maturation_report` |
| `shared_questions` | `domain_governance` | `QuestionStatus` | `QuestionStatus` | `packs/decision/bldr_enum_v1/question` |
| `shared_test_command_rules` | `domain_governance` | `TestCommandRuleStatus` | `TestCommandRuleStatus` | `packs/qa/bldr_enum_v1/test_command_rule` |
| `shared_vocabulary_schemes` | `domain_governance` | `VocabularySchemeStatus` | `VocabularySchemeStatus` | `packs/vocabulary/bldr_enum_v1/vocabulary_scheme` |

Because Go type aliases (`type Status = domain_governanceenum.DecisionStatus`) preserve exact compile-time type identity, all downstream consumers across `pkg/`, `cmd/`, and `packs/` remain 100% source- and binary-compatible.

### 3. Codegen Routing & External Pack Preservation

`consolidatedSharedStatusOwner` in `pkg/specbuilder/instance_builders/enum_codegen.go` now maps all 12 governance and knowledge `shared_*` segments to `domain_governance` when `EnumImportBase(outputDir) == enumModuleBasePath`:

- **Kernel target:** `ensureDomainSharedStatusPackage` returns `domain_governance` metadata directly and skips creating any of the 12 retired `shared_*` directories.
- **External modular packs:** Non-kernel output directories (`packs/*/instance_builders`) remain untouched and continue generating pack-local `shared_*` status packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_kernel`, `domain_platform`, and `domain_governance` contain only concrete types with zero legacy imports; `bldr_enum_v1` directory ceilings tightened to `<= 112` total subdirs and `<= 57` `shared_*` subdirs; all 28 retired `shared_*` directories absent; repo-wide AST scan confirms zero retired imports across `pkg/`, `cmd/`, and `packs/`. |
| **Operational Proof** | `TestDomainGovernanceEnums_AllValuesAndDefensiveCopy`, `TestDomainEnumConsolidation_OperationalProof`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims` | 100% statement coverage in `domain_governance`, defensive-copy `Values()` / `All*()` verification, exact Go type alias identity across all 13 direct callers, and codegen proof for `decision`, `doc_entry`, and `lifecycle` emitting direct `domain_governance` aliases without recreating retired shims. |
| **Negative Adversarial Boundary** | `TestDomainGovernanceEnums_RejectInvalidValues`, `TestDomainEnumConsolidation_NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages` | Fail-closed `IsValid() == false` on invalid/crafted inputs across all 12 governance enum types; AST guard rejects synthetic upward `shared_*` imports inside `domain_governance` and synthetic caller imports of retired governance shims; pack output directories rejected from kernel domain rewriting. |

---

## Consequences

- **Further package graph compression (`123 -> 112` standalone, `114 -> 103` combined with Wave 2B):** Twelve redundant `shared_*` micro-packages (24 generated files) are replaced by one cohesive zero-dependency `domain_governance` package with zero caller breakage.
- **Zero-regression codegen & AST ratchets:** Future `zqk system generate-instance-builders` runs target `domain_governance` directly and never resurrect retired governance `shared_*` directories.
- **Zero overlap with parallel consolidation waves:** All 12 consolidated packages are strictly disjoint from Wave 2B (`domain_agent`) and remaining org/work/runtime micro-packages.

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
