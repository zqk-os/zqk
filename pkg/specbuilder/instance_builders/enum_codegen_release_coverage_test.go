package instance_builders

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEnumCodegenHelpers_NormalizeNamesAndTokens(t *testing.T) {
	for in, want := range map[string]string{
		"":              "unknown",
		"Backlog_Item":  "backlog_item",
		"1kind":         "_1kind",
		"agent-feed.v1": "agent_feed_v1",
		"!!!":           "___",
	} {
		if got := sanitizePackageName(in); got != want {
			t.Errorf("sanitizePackageName(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"":            "Value",
		"---":         "Value",
		"in_progress": "InProgress",
		"3d view":     "N3dView",
		"ACTIVE":      "Active",
	} {
		if got := toConstToken(in); got != want {
			t.Errorf("toConstToken(%q) = %q, want %q", in, got, want)
		}
	}
	if got := uniqueSorted([]string{"b", "a", "b", "c"}); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("uniqueSorted = %v", got)
	}
	if enumTypeForField("status") != "Status" || enumTypeForField("priority_level") != toCamelCase("priority_level") {
		t.Error("enumTypeForField returned unexpected type names")
	}
	if specFilenameFromOntology("goal") != "goal.yaml" {
		t.Errorf("spec filename = %q", specFilenameFromOntology("goal"))
	}
	if ontologyFromSpecPath("/specs/goal.yaml") != "goal" || ontologyFromSpecPath("/specs/goal.yml") != "goal" {
		t.Error("ontologyFromSpecPath did not strip YAML extensions")
	}
	if aliasHasValue(nil, "a") || aliasHasValue(map[string]struct{}{"a": {}}, "b") || !aliasHasValue(map[string]struct{}{"a": {}}, "a") {
		t.Error("aliasHasValue membership is incorrect")
	}
	statuses := lifecycleStatusValueSet([]objects.Status{{Value: "planned"}, {Value: ""}, {Value: "complete"}})
	if len(statuses) != 2 {
		t.Errorf("lifecycle status set = %v", statuses)
	}
	if owner, values := findStatusAliasOwner(nil, "goal"); owner != "" || values != nil {
		t.Errorf("nil spec alias owner = %q %v", owner, values)
	}
	imports := collectAliasImports([]enumSpec{
		{AliasImportAs: "goalenum", AliasImportPkg: "example.com/goal"},
		{TypeName: "Priority"},
	})
	if !reflect.DeepEqual(imports, map[string]string{"goalenum": "example.com/goal"}) {
		t.Errorf("alias imports = %v", imports)
	}
}

func TestGenerateEnumPackageCode_EmitsTypesConstantsAndAliases(t *testing.T) {
	code := generateEnumPackageCode("zqk_session", []enumSpec{
		{TypeName: "Priority", Values: []string{"high", "low"}},
		{
			TypeName:         "Status",
			Values:           []string{"active", "custom"},
			AliasImportAs:    "domain_kernelenum",
			AliasImportPkg:   "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel",
			AliasTypeName:    "ZqkSessionStatus",
			AliasConstPrefix: "SessionStatus",
			AliasValues:      map[string]struct{}{"active": {}},
		},
	})
	for _, want := range []string{
		"package zqk_session",
		`domain_kernelenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"`,
		"type Priority string",
		`PriorityHigh Priority = "high"`,
		"type Status = domain_kernelenum.ZqkSessionStatus",
		"StatusActive Status = domain_kernelenum.SessionStatusActive",
		`StatusCustom Status = "custom"`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated code missing %q:\n%s", want, code)
		}
	}
}

func TestGenerateEnumsForSpec_WritesEnumPackageForBacklogItem(t *testing.T) {
	specPath := filepath.Join("..", "..", "..", "packs", "work", "specs", "backlog_item.yaml")
	if _, err := fileutil.Stat(specPath); err != nil {
		t.Fatalf("backlog item spec not found: %v", err)
	}
	out := t.TempDir()
	if err := generateEnumsForSpec(specPath, out); err != nil {
		t.Fatalf("generateEnumsForSpec: %v", err)
	}
	generated := filepath.Join(EnumOutput(out), "backlog_item", "enums_generated.go")
	data, err := fileutil.ReadFile(generated)
	if err != nil {
		t.Fatalf("generated enum file missing: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "package backlog_item") || !strings.Contains(text, "Status") {
		t.Errorf("generated enum file:\n%s", text)
	}

	if err := generateEnumsForSpec(specPath, ""); err == nil {
		t.Error("blank output directory should fail")
	}
	if err := generateEnumsForSpec(filepath.Join(out, "missing.yaml"), out); err == nil {
		t.Error("missing spec should fail")
	}
	invalid := filepath.Join(out, "invalid", "broken.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(invalid), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(invalid, []byte("ontology: [unterminated\n")); err != nil {
		t.Fatal(err)
	}
	if err := generateEnumsForSpec(invalid, out); err == nil {
		t.Error("invalid spec should fail")
	}

	chain, err := loadSpecInheritanceChain(specPath)
	if err != nil || len(chain) == 0 || chain[0].Ontology != "backlog_item" {
		t.Errorf("inheritance chain = %v, %v", chain, err)
	}
	owners, err := buildEnumOwnerMap(specPath, "backlog_item")
	if err != nil {
		t.Fatalf("buildEnumOwnerMap: %v", err)
	}
	if owners["status"] == "" {
		t.Errorf("status owner missing: %v", owners)
	}

	if got := findSpecPath(filepath.Dir(specPath), "backlog_item"); filepath.Base(got) != "backlog_item.yaml" {
		t.Errorf("findSpecPath = %q", got)
	}
	if specInDir(filepath.Dir(specPath), "does_not_exist.yaml") != "" {
		t.Error("missing spec should not be found")
	}
	if _, ok := kernelModuleRoot(); !ok {
		t.Error("kernel module root should be found from the repository")
	}
	if directoryExists(filepath.Join(out, "missing-dir")) || !directoryExists(out) {
		t.Error("directoryExists classification is incorrect")
	}
	if got := enumAliasImport(out, "owner_without_package"); !strings.HasSuffix(got, "/owner_without_package") {
		t.Errorf("enumAliasImport = %q", got)
	}
}

func TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages(t *testing.T) {
	expectedOwners := map[string]struct {
		pkgSuffix   string
		typeName    string
		constPrefix string
	}{
		"shared_accounts":                      {pkgSuffix: "/domain_kernel", typeName: "AccountStatus", constPrefix: "AccountStatus"},
		"shared_qa_success":                    {pkgSuffix: "/domain_kernel", typeName: "QASuccessStatus", constPrefix: "QASuccessStatus"},
		"shared_zqk_sessions":                  {pkgSuffix: "/domain_kernel", typeName: "ZqkSessionStatus", constPrefix: "SessionStatus"},
		"shared_audit":                         {pkgSuffix: "/domain_platform", typeName: "AuditStatus", constPrefix: "AuditStatus"},
		"shared_policies":                      {pkgSuffix: "/domain_platform", typeName: "PolicyStatus", constPrefix: "PolicyStatus"},
		"shared_rules":                         {pkgSuffix: "/domain_platform", typeName: "RuleStatus", constPrefix: "RuleStatus"},
		"shared_scheduler_jobs":                {pkgSuffix: "/domain_platform", typeName: "SchedulerJobStatus", constPrefix: "SchedulerJobStatus"},
		"shared_agent_architectures":           {pkgSuffix: "/domain_agent", typeName: "AgentArchitectureStatus", constPrefix: "AgentArchitectureStatus"},
		"shared_agent_feeds":                   {pkgSuffix: "/domain_agent", typeName: "AgentFeedStatus", constPrefix: "AgentFeedStatus"},
		"shared_agent_onboarding_preparations": {pkgSuffix: "/domain_agent", typeName: "AgentOnboardingPreparationStatus", constPrefix: "AgentOnboardingPreparationStatus"},
		"shared_agent_skills":                  {pkgSuffix: "/domain_agent", typeName: "AgentSkillStatus", constPrefix: "AgentSkillStatus"},
		"shared_agent_tasks":                   {pkgSuffix: "/domain_agent", typeName: "AgentTaskStatus", constPrefix: "AgentTaskStatus"},
		"shared_personas":                      {pkgSuffix: "/domain_agent", typeName: "PersonaStatus", constPrefix: "PersonaStatus"},
		"shared_prompt_templates":              {pkgSuffix: "/domain_agent", typeName: "PromptTemplateStatus", constPrefix: "PromptTemplateStatus"},
		"shared_roles":                         {pkgSuffix: "/domain_agent", typeName: "RoleStatus", constPrefix: "RoleStatus"},
		"shared_team_configurations":           {pkgSuffix: "/domain_agent", typeName: "TeamConfigurationStatus", constPrefix: "TeamConfigurationStatus"},
		"shared_teams":                         {pkgSuffix: "/domain_agent", typeName: "TeamStatus", constPrefix: "TeamStatus"},
		"shared_auto_fix_rules":                {pkgSuffix: "/domain_governance", typeName: "AutoFixRuleStatus", constPrefix: "AutoFixRuleStatus"},
		"shared_decisions":                     {pkgSuffix: "/domain_governance", typeName: "DecisionStatus", constPrefix: "DecisionStatus"},
		"shared_doc_entries":                   {pkgSuffix: "/domain_governance", typeName: "DocEntryStatus", constPrefix: "DocEntryStatus"},
		"shared_evolution_managements":         {pkgSuffix: "/domain_governance", typeName: "EvolutionManagementStatus", constPrefix: "EvolutionManagementStatus"},
		"shared_glossary_term_relations":       {pkgSuffix: "/domain_governance", typeName: "GlossaryTermRelationStatus", constPrefix: "GlossaryTermRelationStatus"},
		"shared_glossary_terms":                {pkgSuffix: "/domain_governance", typeName: "GlossaryTermStatus", constPrefix: "GlossaryTermStatus"},
		"shared_impact_analyses":               {pkgSuffix: "/domain_governance", typeName: "ImpactAnalysisStatus", constPrefix: "ImpactAnalysisStatus"},
		"shared_lifecycles":                    {pkgSuffix: "/domain_governance", typeName: "LifecycleStatus", constPrefix: "LifecycleStatus"},
		"shared_maturation_reports":            {pkgSuffix: "/domain_governance", typeName: "MaturationReportStatus", constPrefix: "MaturationReportStatus"},
		"shared_questions":                     {pkgSuffix: "/domain_governance", typeName: "QuestionStatus", constPrefix: "QuestionStatus"},
		"shared_test_command_rules":            {pkgSuffix: "/domain_governance", typeName: "TestCommandRuleStatus", constPrefix: "TestCommandRuleStatus"},
		"shared_vocabulary_schemes":            {pkgSuffix: "/domain_governance", typeName: "VocabularySchemeStatus", constPrefix: "VocabularySchemeStatus"},
		"shared_corporate_initiatives":         {pkgSuffix: "/domain_org", typeName: "CorporateInitiativeStatus", constPrefix: "CorporateInitiativeStatus"},
		"shared_departments":                   {pkgSuffix: "/domain_org", typeName: "DepartmentStatus", constPrefix: "DepartmentStatus"},
		"shared_divisions":                     {pkgSuffix: "/domain_org", typeName: "DivisionStatus", constPrefix: "DivisionStatus"},
		"shared_domain_registries":             {pkgSuffix: "/domain_org", typeName: "DomainRegistryStatus", constPrefix: "DomainRegistryStatus"},
		"shared_important_dates":               {pkgSuffix: "/domain_org", typeName: "ImportantDateStatus", constPrefix: "ImportantDateStatus"},
		"shared_organizational_changes":        {pkgSuffix: "/domain_org", typeName: "OrganizationalChangeStatus", constPrefix: "OrganizationalChangeStatus"},
		"shared_organizations":                 {pkgSuffix: "/domain_org", typeName: "OrganizationStatus", constPrefix: "OrganizationStatus"},
		"shared_partnerships":                  {pkgSuffix: "/domain_org", typeName: "PartnershipStatus", constPrefix: "PartnershipStatus"},
		"shared_stakeholder_profiles":          {pkgSuffix: "/domain_org", typeName: "StakeholderProfileStatus", constPrefix: "StakeholderProfileStatus"},
		"shared_workstream_transitions":        {pkgSuffix: "/domain_org", typeName: "WorkstreamTransitionStatus", constPrefix: "WorkstreamTransitionStatus"},
		"shared_code_references":               {pkgSuffix: "/domain_delivery", typeName: "CodeReferenceStatus", constPrefix: "CodeReferenceStatus"},
		"shared_components":                    {pkgSuffix: "/domain_delivery", typeName: "ComponentStatus", constPrefix: "ComponentStatus"},
		"shared_import_trackings":              {pkgSuffix: "/domain_delivery", typeName: "ImportTrackingStatus", constPrefix: "ImportTrackingStatus"},
		"shared_pipeline_definitions":          {pkgSuffix: "/domain_delivery", typeName: "PipelineDefinitionStatus", constPrefix: "PipelineDefinitionStatus"},
		"shared_pipeline_executions":           {pkgSuffix: "/domain_delivery", typeName: "PipelineExecutionStatus", constPrefix: "PipelineExecutionStatus"},
		"shared_pipelines":                     {pkgSuffix: "/domain_delivery", typeName: "PipelineStatus", constPrefix: "PipelineStatus"},
		"shared_releases":                      {pkgSuffix: "/domain_delivery", typeName: "ReleaseStatus", constPrefix: "ReleaseStatus"},
		"shared_rollback_reports":              {pkgSuffix: "/domain_delivery", typeName: "RollbackReportStatus", constPrefix: "RollbackReportStatus"},
		"shared_scenarios":                     {pkgSuffix: "/domain_delivery", typeName: "ScenarioStatus", constPrefix: "ScenarioStatus"},
		"shared_technical_debts":               {pkgSuffix: "/domain_delivery", typeName: "TechnicalDebtStatus", constPrefix: "TechnicalDebtStatus"},
		"shared_technical_specs":               {pkgSuffix: "/domain_delivery", typeName: "TechnicalSpecStatus", constPrefix: "TechnicalSpecStatus"},
		"shared_workflows":                     {pkgSuffix: "/domain_delivery", typeName: "WorkflowStatus", constPrefix: "WorkflowStatus"},
	}
	for shim, want := range expectedOwners {
		owner, ok := consolidatedSharedStatusOwner(DefaultInstanceBuilderToolDir, shim)
		if !ok || owner.TypeName != want.typeName || owner.ConstPrefix != want.constPrefix || !strings.HasSuffix(owner.ImportPkg, want.pkgSuffix) {
			t.Fatalf("unexpected %s owner: %+v (ok=%v)", shim, owner, ok)
		}
		for _, packDir := range []string{
			filepath.Join("packs", "work", "instance_builders"),
			filepath.Join("packs", "qa", "instance_builders"),
			filepath.Join("packs", "agent", "instance_builders"),
			filepath.Join("packs", "org", "instance_builders"),
			filepath.Join("packs", "decision", "instance_builders"),
			filepath.Join("packs", "library", "instance_builders"),
			filepath.Join("packs", "vocabulary", "instance_builders"),
			filepath.Join("packs", "evolution", "instance_builders"),
			filepath.Join("packs", "pipeline", "instance_builders"),
			filepath.Join("packs", "release", "instance_builders"),
			filepath.Join("packs", "workflow", "instance_builders"),
		} {
			if _, ok := consolidatedSharedStatusOwner(packDir, shim); ok {
				t.Fatalf("pack output dir %s must not rewrite %s to kernel domain packages", packDir, shim)
			}
		}
	}
	if _, ok := consolidatedSharedStatusOwner(DefaultInstanceBuilderToolDir, "shared_unconsolidated"); ok {
		t.Fatal("unconsolidated shared package should not resolve to a domain owner")
	}
	baseOwner, ok := consolidatedBaseObjectFieldOwner(DefaultInstanceBuilderToolDir, "base_object", "plane")
	if !ok || baseOwner.TypeName != "Plane" || !strings.HasSuffix(baseOwner.ImportPkg, "/domain_kernel") {
		t.Fatalf("unexpected base_object plane owner: %+v (ok=%v)", baseOwner, ok)
	}
	if _, ok := consolidatedBaseObjectFieldOwner(DefaultInstanceBuilderToolDir, "base_object", "status"); ok {
		t.Fatal("base_object status should remain owned by auditable, not domain_kernel")
	}
}

func TestConsolidatedDomainOwners_Wave2FDomainInfra(t *testing.T) {
	expectedInfraOwners := map[string]string{
		"shared__internal_tde_envelopes":    "TDEEnvelopeStatus",
		"shared_audit_event_aggregations":   "AuditEventAggregationStatus",
		"shared_auth_strategies":            "AuthStrategyStatus",
		"shared_bucketing_strategies":       "BucketingStrategyStatus",
		"shared_certificates":               "CertificateStatus",
		"shared_change_journal_entries":     "ChangeJournalEntryStatus",
		"shared_context_refresh_schedules":  "ContextRefreshScheduleStatus",
		"shared_displays":                   "DisplayStatus",
		"shared_extensible_objects":         "ExtensibleObjectStatus",
		"shared_integrity_manifests":        "IntegrityManifestStatus",
		"shared_keystore_entries":           "KeystoreEntryStatus",
		"shared_kind_synonyms":              "KindSynonymStatus",
		"shared_mcp_built_in_tools":         "MCPBuiltInToolStatus",
		"shared_mcp_specs":                  "MCPSpecStatus",
		"shared_metadata_packages":          "MetadataPackageStatus",
		"shared_metrics":                    "MetricStatus",
		"shared_namespace_registries":       "NamespaceRegistryStatus",
		"shared_namespaces":                 "NamespaceStatus",
		"shared_object_specs":               "ObjectSpecStatus",
		"shared_remote_kernels":             "RemoteKernelStatus",
		"shared_resolvers":                  "ResolverStatus",
		"shared_risk_blockers":              "RiskBlockerStatus",
		"shared_scheduler_handler_bindings": "SchedulerHandlerBindingStatus",
		"shared_templates":                  "TemplateStatus",
		"shared_watchdog_registrations":     "WatchdogRegistrationStatus",
	}
	if len(expectedInfraOwners) != 25 {
		t.Fatalf("expected 25 domain_infra mappings, got %d", len(expectedInfraOwners))
	}
	for shim, wantType := range expectedInfraOwners {
		owner, ok := consolidatedSharedStatusOwner(DefaultInstanceBuilderToolDir, shim)
		if !ok || owner.ImportAlias != "domain_infraenum" || owner.TypeName != wantType || owner.ConstPrefix != wantType || !strings.HasSuffix(owner.ImportPkg, "/domain_infra") {
			t.Fatalf("unexpected Wave 2F owner for %s: %+v (ok=%v)", shim, owner, ok)
		}
		for _, packDir := range []string{
			filepath.Join("packs", "agent", "instance_builders"),
			filepath.Join("packs", "metric", "instance_builders"),
		} {
			if _, ok := consolidatedSharedStatusOwner(packDir, shim); ok {
				t.Fatalf("pack output dir %s must not rewrite %s to kernel domain_infra", packDir, shim)
			}
		}
	}
}

type consolidatedDomainCodegenCase struct {
	name           string
	specRelPath    string
	ontology       string
	retiredShimDir string
	wantImport     string
	wantTypeAlias  string
	wantConstAlias string
}

func runConsolidatedDomainCodegenCases(t *testing.T, cases []consolidatedDomainCodegenCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "instance_builders")
			if err := generateEnumsForSpec(tc.specRelPath, out); err != nil {
				t.Fatalf("generateEnumsForSpec(%s): %v", tc.ontology, err)
			}
			enumRoot := EnumOutput(out)
			if fileutil.Exists(filepath.Join(enumRoot, tc.retiredShimDir)) {
				t.Fatalf("retired shim dir %s must not be emitted when targeting kernel enum module", tc.retiredShimDir)
			}
			generated := filepath.Join(enumRoot, tc.ontology, "enums_generated.go")
			data, err := fileutil.ReadFile(generated)
			if err != nil {
				t.Fatalf("read generated enum file: %v", err)
			}
			text := string(data)
			for _, want := range []string{tc.wantImport, tc.wantTypeAlias, tc.wantConstAlias} {
				if !strings.Contains(text, want) {
					t.Errorf("generated %s enums missing %q:\n%s", tc.ontology, want, text)
				}
			}
			if strings.Contains(text, tc.retiredShimDir) {
				t.Errorf("generated %s enums must not reference retired shim %s:\n%s", tc.ontology, tc.retiredShimDir, text)
			}
		})
	}
}

func TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims(t *testing.T) {
	runConsolidatedDomainCodegenCases(t, []consolidatedDomainCodegenCase{
		{
			name:           "account aliases domain_kernel.AccountStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "account.yaml"),
			ontology:       "account",
			retiredShimDir: "shared_accounts",
			wantImport:     `domain_kernelenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"`,
			wantTypeAlias:  "type Status = domain_kernelenum.AccountStatus",
			wantConstAlias: "StatusActive     Status = domain_kernelenum.AccountStatusActive",
		},
		{
			name:           "zqk_session aliases domain_kernel.ZqkSessionStatus with SessionStatus prefix",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "zqk_session.yaml"),
			ontology:       "zqk_session",
			retiredShimDir: "shared_zqk_sessions",
			wantImport:     `domain_kernelenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"`,
			wantTypeAlias:  "type Status = domain_kernelenum.ZqkSessionStatus",
			wantConstAlias: "StatusActive     Status = domain_kernelenum.SessionStatusActive",
		},
		{
			name:           "policy aliases domain_platform.PolicyStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "policy.yaml"),
			ontology:       "policy",
			retiredShimDir: "shared_policies",
			wantImport:     `domain_platformenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_platform"`,
			wantTypeAlias:  "type Status = domain_platformenum.PolicyStatus",
			wantConstAlias: "StatusActive      Status = domain_platformenum.PolicyStatusActive",
		},
		{
			name:           "role aliases domain_agent.RoleStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "role.yaml"),
			ontology:       "role",
			retiredShimDir: "shared_roles",
			wantImport:     `domain_agentenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_agent"`,
			wantTypeAlias:  "type Status = domain_agentenum.RoleStatus",
			wantConstAlias: "StatusActive     Status = domain_agentenum.RoleStatusActive",
		},
		{
			name:           "agent_task aliases domain_agent.AgentTaskStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "agent", "specs", "agent_task.yaml"),
			ontology:       "agent_task",
			retiredShimDir: "shared_agent_tasks",
			wantImport:     `domain_agentenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_agent"`,
			wantTypeAlias:  "type Status = domain_agentenum.AgentTaskStatus",
			wantConstAlias: "StatusApproved            Status = domain_agentenum.AgentTaskStatusApproved",
		},
		{
			name:           "persona aliases domain_agent.PersonaStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "agent", "specs", "persona.yaml"),
			ontology:       "persona",
			retiredShimDir: "shared_personas",
			wantImport:     `domain_agentenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_agent"`,
			wantTypeAlias:  "type Status = domain_agentenum.PersonaStatus",
			wantConstAlias: "StatusApproved    Status = domain_agentenum.PersonaStatusApproved",
		},
		{
			name:           "decision aliases domain_governance.DecisionStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "decision", "specs", "decision.yaml"),
			ontology:       "decision",
			retiredShimDir: "shared_decisions",
			wantImport:     `domain_governanceenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_governance"`,
			wantTypeAlias:  "type Status = domain_governanceenum.DecisionStatus",
			wantConstAlias: "StatusActive      Status = domain_governanceenum.DecisionStatusActive",
		},
		{
			name:           "doc_entry aliases domain_governance.DocEntryStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "library", "specs", "doc_entry.yaml"),
			ontology:       "doc_entry",
			retiredShimDir: "shared_doc_entries",
			wantImport:     `domain_governanceenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_governance"`,
			wantTypeAlias:  "type Status = domain_governanceenum.DocEntryStatus",
			wantConstAlias: "StatusPublished  Status = domain_governanceenum.DocEntryStatusPublished",
		},
		{
			name:           "lifecycle aliases domain_governance.LifecycleStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "platform", "lifecycle.yaml"),
			ontology:       "lifecycle",
			retiredShimDir: "shared_lifecycles",
			wantImport:     `domain_governanceenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_governance"`,
			wantTypeAlias:  "type Status = domain_governanceenum.LifecycleStatus",
			wantConstAlias: "StatusApproved    Status = domain_governanceenum.LifecycleStatusApproved",
		},
		{
			name:           "domain_registry aliases domain_org.DomainRegistryStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "domain_registry.yaml"),
			ontology:       "domain_registry",
			retiredShimDir: "shared_domain_registries",
			wantImport:     `domain_orgenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_org"`,
			wantTypeAlias:  "type Status = domain_orgenum.DomainRegistryStatus",
			wantConstAlias: "StatusActive     Status = domain_orgenum.DomainRegistryStatusActive",
		},
		{
			name:           "organization aliases domain_org.OrganizationStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "org", "specs", "organization.yaml"),
			ontology:       "organization",
			retiredShimDir: "shared_organizations",
			wantImport:     `domain_orgenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_org"`,
			wantTypeAlias:  "type Status = domain_orgenum.OrganizationStatus",
			wantConstAlias: "StatusActive     Status = domain_orgenum.OrganizationStatusActive",
		},
		{
			name:           "workstream_transition aliases domain_org.WorkstreamTransitionStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "work", "specs", "workstream_transition.yaml"),
			ontology:       "workstream_transition",
			retiredShimDir: "shared_workstream_transitions",
			wantImport:     `domain_orgenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_org"`,
			wantTypeAlias:  "type Status = domain_orgenum.WorkstreamTransitionStatus",
			wantConstAlias: "StatusActive     Status = domain_orgenum.WorkstreamTransitionStatusActive",
		},
		{
			name:           "rollback_report aliases domain_delivery.RollbackReportStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "rollback_report.yaml"),
			ontology:       "rollback_report",
			retiredShimDir: "shared_rollback_reports",
			wantImport:     `domain_deliveryenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"`,
			wantTypeAlias:  "type Status = domain_deliveryenum.RollbackReportStatus",
			wantConstAlias: "StatusApproved    Status = domain_deliveryenum.RollbackReportStatusApproved",
		},
		{
			name:           "release aliases domain_delivery.ReleaseStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "release", "specs", "release.yaml"),
			ontology:       "release",
			retiredShimDir: "shared_releases",
			wantImport:     `domain_deliveryenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"`,
			wantTypeAlias:  "type Status = domain_deliveryenum.ReleaseStatus",
			wantConstAlias: "StatusReleased   Status = domain_deliveryenum.ReleaseStatusReleased",
		},
		{
			name:           "pipeline aliases domain_delivery.PipelineStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "pipeline", "specs", "pipeline.yaml"),
			ontology:       "pipeline",
			retiredShimDir: "shared_pipelines",
			wantImport:     `domain_deliveryenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"`,
			wantTypeAlias:  "type Status = domain_deliveryenum.PipelineStatus",
			wantConstAlias: "StatusApproved    Status = domain_deliveryenum.PipelineStatusApproved",
		},
		{
			name:           "workflow aliases domain_delivery.WorkflowStatus",
			specRelPath:    filepath.Join("..", "..", "..", "packs", "workflow", "specs", "workflow.yaml"),
			ontology:       "workflow",
			retiredShimDir: "shared_workflows",
			wantImport:     `domain_deliveryenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"`,
			wantTypeAlias:  "type Status = domain_deliveryenum.WorkflowStatus",
			wantConstAlias: "StatusActive     Status = domain_deliveryenum.WorkflowStatusActive",
		},
	})
}

func TestGenerateEnumsForSpec_Wave2FDomainInfraSkipsRetiredSharedShims(t *testing.T) {
	runConsolidatedDomainCodegenCases(t, []consolidatedDomainCodegenCase{
		{
			name:           "keystore_entry aliases domain_infra.KeystoreEntryStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "keystore_entry.yaml"),
			ontology:       "keystore_entry",
			retiredShimDir: "shared_keystore_entries",
			wantImport:     `domain_infraenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"`,
			wantTypeAlias:  "type Status = domain_infraenum.KeystoreEntryStatus",
			wantConstAlias: "StatusActive     Status = domain_infraenum.KeystoreEntryStatusActive",
		},
		{
			name:           "namespace aliases domain_infra.NamespaceStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "namespace.yaml"),
			ontology:       "namespace",
			retiredShimDir: "shared_namespaces",
			wantImport:     `domain_infraenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"`,
			wantTypeAlias:  "type Status = domain_infraenum.NamespaceStatus",
			wantConstAlias: "StatusActive     Status = domain_infraenum.NamespaceStatusActive",
		},
		{
			name:           "certificate aliases domain_infra.CertificateStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "certificate.yaml"),
			ontology:       "certificate",
			retiredShimDir: "shared_certificates",
			wantImport:     `domain_infraenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"`,
			wantTypeAlias:  "type Status = domain_infraenum.CertificateStatus",
			wantConstAlias: "StatusApproved    Status = domain_infraenum.CertificateStatusApproved",
		},
		{
			name:           "watchdog_registration aliases domain_infra.WatchdogRegistrationStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "kernel", "watchdog_registration.yaml"),
			ontology:       "watchdog_registration",
			retiredShimDir: "shared_watchdog_registrations",
			wantImport:     `domain_infraenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"`,
			wantTypeAlias:  "type Status = domain_infraenum.WatchdogRegistrationStatus",
			wantConstAlias: "StatusApproved    Status = domain_infraenum.WatchdogRegistrationStatusApproved",
		},
		{
			name:           "base_metric aliases domain_infra.MetricStatus",
			specRelPath:    filepath.Join("..", "..", "..", ".zqk", "specs", "objects", "platform", "base_metric.yaml"),
			ontology:       "base_metric",
			retiredShimDir: "shared_metrics",
			wantImport:     `domain_infraenum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"`,
			wantTypeAlias:  "type Status = domain_infraenum.MetricStatus",
			wantConstAlias: "StatusApproved    Status = domain_infraenum.MetricStatusApproved",
		},
	})
}

func TestGenerateEnumsForSpec_ExternalPackPreservesSharedStatusPackage(t *testing.T) {
	root, ok := kernelModuleRoot()
	if !ok {
		t.Fatal("kernelModuleRoot not found")
	}
	packRoot := filepath.Join(root, "packs", "wave2a_extpack_tmp")
	t.Cleanup(func() { _ = fileutil.RemoveAll(packRoot) })

	toolDir := filepath.Join(packRoot, "instance_builders")
	specPath := filepath.Join(root, ".zqk", "specs", "objects", "kernel", "account.yaml")
	if err := generateEnumsForSpec(specPath, toolDir); err != nil {
		t.Fatalf("generateEnumsForSpec for external pack: %v", err)
	}

	enumRoot := EnumOutput(toolDir)
	sharedFile := filepath.Join(enumRoot, "shared_accounts", "status_enums_generated.go")
	if !fileutil.Exists(sharedFile) {
		t.Fatalf("external modular pack must still emit pack-local %s", sharedFile)
	}
	data, err := fileutil.ReadFile(filepath.Join(enumRoot, "account", "enums_generated.go"))
	if err != nil {
		t.Fatalf("read external pack account enums: %v", err)
	}
	text := string(data)
	wantImport := `shared_accountsenum "github.com/zqk-os/zqk/packs/wave2a_extpack_tmp/bldr_enum_v1/shared_accounts"`
	if !strings.Contains(text, wantImport) {
		t.Errorf("external pack enums missing pack-local shared import %q:\n%s", wantImport, text)
	}
	if strings.Contains(text, "/domain_kernel") {
		t.Errorf("external pack enums must not be rewritten to kernel domain_kernel:\n%s", text)
	}
}
