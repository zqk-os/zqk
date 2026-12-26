package instance_builders

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const enumModuleBasePath = "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1"
const kernelModulePath = "github.com/zqk-os/zqk"

const (
	enumCodegenFieldTypeEnum      = "enum"
	enumCodegenFieldNameStatus    = "status"
	enumCodegenTypeNameStatus     = "Status"
	enumCodegenFieldKeyValidation = "validation"
	enumCodegenFieldKeyEnum       = "enum"
	enumCodegenFileExtYAML        = ".yaml"
	enumCodegenFileExtYML         = ".yml"
	specAncestorSearchMaxDepth    = 6
)

type enumSpec struct {
	TypeName         string
	FieldName        string
	Values           []string
	IsLifecycle      bool
	AliasPackage     string
	AliasTypeName    string
	AliasConstPrefix string
	AliasImportAs    string
	AliasImportPkg   string
	AliasValues      map[string]struct{}
}

type sharedStatusPackage struct {
	Alias       string
	ImportPkg   string
	TypeName    string
	ConstPrefix string
	Values      map[string]struct{}
}

type domainEnumOwner struct {
	ImportAlias string
	ImportPkg   string
	TypeName    string
	ConstPrefix string
}

func consolidatedSharedStatusOwner(outputDir, pkgSegment string) (domainEnumOwner, bool) {
	if EnumImportBase(outputDir) != enumModuleBasePath {
		return domainEnumOwner{}, false
	}
	if owner, ok := consolidatedInfraSharedStatusOwner(pkgSegment); ok {
		return owner, true
	}
	kernelPkg := enumModuleBasePath + "/domain_kernel"
	platformPkg := enumModuleBasePath + "/domain_platform"
	agentPkg := enumModuleBasePath + "/domain_agent"
	governancePkg := enumModuleBasePath + "/domain_governance"
	orgPkg := enumModuleBasePath + "/domain_org"
	deliveryPkg := enumModuleBasePath + "/domain_delivery"
	owners := map[string]domainEnumOwner{
		"shared_accounts":                      {ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "AccountStatus", ConstPrefix: "AccountStatus"},
		"shared_qa_success":                    {ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "QASuccessStatus", ConstPrefix: "QASuccessStatus"},
		"shared_zqk_sessions":                  {ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "ZqkSessionStatus", ConstPrefix: "SessionStatus"},
		"shared_audit":                         {ImportAlias: "domain_platformenum", ImportPkg: platformPkg, TypeName: "AuditStatus", ConstPrefix: "AuditStatus"},
		"shared_policies":                      {ImportAlias: "domain_platformenum", ImportPkg: platformPkg, TypeName: "PolicyStatus", ConstPrefix: "PolicyStatus"},
		"shared_rules":                         {ImportAlias: "domain_platformenum", ImportPkg: platformPkg, TypeName: "RuleStatus", ConstPrefix: "RuleStatus"},
		"shared_scheduler_jobs":                {ImportAlias: "domain_platformenum", ImportPkg: platformPkg, TypeName: "SchedulerJobStatus", ConstPrefix: "SchedulerJobStatus"},
		"shared_agent_architectures":           {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "AgentArchitectureStatus", ConstPrefix: "AgentArchitectureStatus"},
		"shared_agent_feeds":                   {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "AgentFeedStatus", ConstPrefix: "AgentFeedStatus"},
		"shared_agent_onboarding_preparations": {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "AgentOnboardingPreparationStatus", ConstPrefix: "AgentOnboardingPreparationStatus"},
		"shared_agent_skills":                  {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "AgentSkillStatus", ConstPrefix: "AgentSkillStatus"},
		"shared_agent_tasks":                   {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "AgentTaskStatus", ConstPrefix: "AgentTaskStatus"},
		"shared_personas":                      {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "PersonaStatus", ConstPrefix: "PersonaStatus"},
		"shared_prompt_templates":              {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "PromptTemplateStatus", ConstPrefix: "PromptTemplateStatus"},
		"shared_roles":                         {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "RoleStatus", ConstPrefix: "RoleStatus"},
		"shared_team_configurations":           {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "TeamConfigurationStatus", ConstPrefix: "TeamConfigurationStatus"},
		"shared_teams":                         {ImportAlias: "domain_agentenum", ImportPkg: agentPkg, TypeName: "TeamStatus", ConstPrefix: "TeamStatus"},
		"shared_auto_fix_rules":                {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "AutoFixRuleStatus", ConstPrefix: "AutoFixRuleStatus"},
		"shared_decisions":                     {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "DecisionStatus", ConstPrefix: "DecisionStatus"},
		"shared_doc_entries":                   {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "DocEntryStatus", ConstPrefix: "DocEntryStatus"},
		"shared_evolution_managements":         {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "EvolutionManagementStatus", ConstPrefix: "EvolutionManagementStatus"},
		"shared_glossary_term_relations":       {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "GlossaryTermRelationStatus", ConstPrefix: "GlossaryTermRelationStatus"},
		"shared_glossary_terms":                {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "GlossaryTermStatus", ConstPrefix: "GlossaryTermStatus"},
		"shared_impact_analyses":               {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "ImpactAnalysisStatus", ConstPrefix: "ImpactAnalysisStatus"},
		"shared_lifecycles":                    {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "LifecycleStatus", ConstPrefix: "LifecycleStatus"},
		"shared_maturation_reports":            {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "MaturationReportStatus", ConstPrefix: "MaturationReportStatus"},
		"shared_questions":                     {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "QuestionStatus", ConstPrefix: "QuestionStatus"},
		"shared_test_command_rules":            {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "TestCommandRuleStatus", ConstPrefix: "TestCommandRuleStatus"},
		"shared_vocabulary_schemes":            {ImportAlias: "domain_governanceenum", ImportPkg: governancePkg, TypeName: "VocabularySchemeStatus", ConstPrefix: "VocabularySchemeStatus"},
		"shared_corporate_initiatives":         {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "CorporateInitiativeStatus", ConstPrefix: "CorporateInitiativeStatus"},
		"shared_departments":                   {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "DepartmentStatus", ConstPrefix: "DepartmentStatus"},
		"shared_divisions":                     {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "DivisionStatus", ConstPrefix: "DivisionStatus"},
		"shared_domain_registries":             {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "DomainRegistryStatus", ConstPrefix: "DomainRegistryStatus"},
		"shared_important_dates":               {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "ImportantDateStatus", ConstPrefix: "ImportantDateStatus"},
		"shared_organizational_changes":        {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "OrganizationalChangeStatus", ConstPrefix: "OrganizationalChangeStatus"},
		"shared_organizations":                 {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "OrganizationStatus", ConstPrefix: "OrganizationStatus"},
		"shared_partnerships":                  {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "PartnershipStatus", ConstPrefix: "PartnershipStatus"},
		"shared_stakeholder_profiles":          {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "StakeholderProfileStatus", ConstPrefix: "StakeholderProfileStatus"},
		"shared_workstream_transitions":        {ImportAlias: "domain_orgenum", ImportPkg: orgPkg, TypeName: "WorkstreamTransitionStatus", ConstPrefix: "WorkstreamTransitionStatus"},
		"shared_code_references":               {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "CodeReferenceStatus", ConstPrefix: "CodeReferenceStatus"},
		"shared_components":                    {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "ComponentStatus", ConstPrefix: "ComponentStatus"},
		"shared_import_trackings":              {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "ImportTrackingStatus", ConstPrefix: "ImportTrackingStatus"},
		"shared_pipeline_definitions":          {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "PipelineDefinitionStatus", ConstPrefix: "PipelineDefinitionStatus"},
		"shared_pipeline_executions":           {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "PipelineExecutionStatus", ConstPrefix: "PipelineExecutionStatus"},
		"shared_pipelines":                     {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "PipelineStatus", ConstPrefix: "PipelineStatus"},
		"shared_releases":                      {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "ReleaseStatus", ConstPrefix: "ReleaseStatus"},
		"shared_rollback_reports":              {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "RollbackReportStatus", ConstPrefix: "RollbackReportStatus"},
		"shared_scenarios":                     {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "ScenarioStatus", ConstPrefix: "ScenarioStatus"},
		"shared_technical_debts":               {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "TechnicalDebtStatus", ConstPrefix: "TechnicalDebtStatus"},
		"shared_technical_specs":               {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "TechnicalSpecStatus", ConstPrefix: "TechnicalSpecStatus"},
		"shared_workflows":                     {ImportAlias: "domain_deliveryenum", ImportPkg: deliveryPkg, TypeName: "WorkflowStatus", ConstPrefix: "WorkflowStatus"},
	}
	owner, ok := owners[pkgSegment]
	return owner, ok
}

func consolidatedInfraSharedStatusOwner(pkgSegment string) (domainEnumOwner, bool) {
	infraPkg := enumModuleBasePath + "/domain_infra"
	owners := map[string]domainEnumOwner{
		"shared__internal_tde_envelopes":    {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "TDEEnvelopeStatus", ConstPrefix: "TDEEnvelopeStatus"},
		"shared_audit_event_aggregations":   {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "AuditEventAggregationStatus", ConstPrefix: "AuditEventAggregationStatus"},
		"shared_auth_strategies":            {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "AuthStrategyStatus", ConstPrefix: "AuthStrategyStatus"},
		"shared_bucketing_strategies":       {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "BucketingStrategyStatus", ConstPrefix: "BucketingStrategyStatus"},
		"shared_certificates":               {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "CertificateStatus", ConstPrefix: "CertificateStatus"},
		"shared_change_journal_entries":     {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "ChangeJournalEntryStatus", ConstPrefix: "ChangeJournalEntryStatus"},
		"shared_context_refresh_schedules":  {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "ContextRefreshScheduleStatus", ConstPrefix: "ContextRefreshScheduleStatus"},
		"shared_displays":                   {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "DisplayStatus", ConstPrefix: "DisplayStatus"},
		"shared_extensible_objects":         {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "ExtensibleObjectStatus", ConstPrefix: "ExtensibleObjectStatus"},
		"shared_integrity_manifests":        {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "IntegrityManifestStatus", ConstPrefix: "IntegrityManifestStatus"},
		"shared_keystore_entries":           {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "KeystoreEntryStatus", ConstPrefix: "KeystoreEntryStatus"},
		"shared_kind_synonyms":              {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "KindSynonymStatus", ConstPrefix: "KindSynonymStatus"},
		"shared_mcp_built_in_tools":         {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "MCPBuiltInToolStatus", ConstPrefix: "MCPBuiltInToolStatus"},
		"shared_mcp_specs":                  {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "MCPSpecStatus", ConstPrefix: "MCPSpecStatus"},
		"shared_metadata_packages":          {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "MetadataPackageStatus", ConstPrefix: "MetadataPackageStatus"},
		"shared_metrics":                    {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "MetricStatus", ConstPrefix: "MetricStatus"},
		"shared_namespace_registries":       {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "NamespaceRegistryStatus", ConstPrefix: "NamespaceRegistryStatus"},
		"shared_namespaces":                 {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "NamespaceStatus", ConstPrefix: "NamespaceStatus"},
		"shared_object_specs":               {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "ObjectSpecStatus", ConstPrefix: "ObjectSpecStatus"},
		"shared_remote_kernels":             {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "RemoteKernelStatus", ConstPrefix: "RemoteKernelStatus"},
		"shared_resolvers":                  {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "ResolverStatus", ConstPrefix: "ResolverStatus"},
		"shared_risk_blockers":              {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "RiskBlockerStatus", ConstPrefix: "RiskBlockerStatus"},
		"shared_scheduler_handler_bindings": {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "SchedulerHandlerBindingStatus", ConstPrefix: "SchedulerHandlerBindingStatus"},
		"shared_templates":                  {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "TemplateStatus", ConstPrefix: "TemplateStatus"},
		"shared_watchdog_registrations":     {ImportAlias: "domain_infraenum", ImportPkg: infraPkg, TypeName: "WatchdogRegistrationStatus", ConstPrefix: "WatchdogRegistrationStatus"},
	}
	owner, ok := owners[pkgSegment]
	return owner, ok
}

func consolidatedBaseObjectFieldOwner(outputDir, ontology, fieldName string) (domainEnumOwner, bool) {
	if ontology != "base_object" || EnumImportBase(outputDir) != enumModuleBasePath {
		return domainEnumOwner{}, false
	}
	kernelPkg := enumModuleBasePath + "/domain_kernel"
	switch fieldName {
	case "plane":
		return domainEnumOwner{ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "Plane", ConstPrefix: "Plane"}, true
	case "priority_tier":
		return domainEnumOwner{ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "PriorityTier", ConstPrefix: "PriorityTier"}, true
	case "source_type":
		return domainEnumOwner{ImportAlias: "domain_kernelenum", ImportPkg: kernelPkg, TypeName: "SourceType", ConstPrefix: "SourceType"}, true
	default:
		return domainEnumOwner{}, false
	}
}

func generateEnumsForSpec(specPath, outputDir string) error {
	if err := strutil.ErrorOnBlank(outputDir, "output directory"); err != nil {
		return err
	}
	data, err := fileutil.ReadFile(specPath)
	if err != nil {
		return errfmt.Newf("failed to read spec file").Wrap(err)
	}

	var spec objects.Spec
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return errfmt.Newf("failed to parse spec").Wrap(err)
	}

	ontology := spec.Ontology
	if ontology == emptyValue {
		ontology = ontologyFromSpecPath(specPath)
	}
	if ontology == emptyValue {
		return errfmt.Errorf("ontology is empty for spec %s", specPath)
	}

	specForGeneration := &spec
	if resolvedSpec, err := loadSpecWithInheritanceByOntology(ontology); err == nil && resolvedSpec != nil {
		specForGeneration = resolvedSpec
		if specForGeneration.Ontology == emptyValue {
			specForGeneration.Ontology = ontology
		}
	}

	enumOwners, err := buildEnumOwnerMap(specPath, ontology)
	if err != nil {
		return errfmt.Newf("failed to build enum owner map").Wrap(err)
	}

	sharedStatus, err := ensureDomainSharedStatusPackage(specPath, outputDir, ontology)
	if err != nil {
		return errfmt.Newf("failed to generate domain shared status package").Wrap(err)
	}

	defs := collectEnumDefinitions(specForGeneration, ontology, enumOwners, sharedStatus, outputDir)
	if len(defs) == 0 {
		return nil
	}

	code := generateEnumPackageCode(ontology, defs)

	formatted, err := format.Source([]byte(code))
	if err != nil {
		formatted = []byte(code)
	}

	enumRoot := EnumOutput(outputDir)
	enumDir, err := safepath.JoinUnderRoot(enumRoot, sanitizePackageName(ontology))
	if err != nil {
		return errfmt.Newf("invalid enum package dir for %q", ontology).Wrap(err)
	}
	if err := fileutil.MkdirAll(enumDir, defaultDirectoryPerm); err != nil {
		return errfmt.Newf("failed to create enum package dir").Wrap(err)
	}

	outPath := filepath.Join(enumDir, "enums_generated.go")
	if err := fileutil.WriteFileAtomic(outPath, formatted, defaultFilePerm); err != nil {
		return errfmt.Newf("failed to write enum package").Wrap(err)
	}
	return nil
}

func collectLifecycleStatusEnumSpec(spec *objects.Spec, ontology string, sharedStatus *sharedStatusPackage, outputDir string) (enumSpec, bool) {
	lifecycle, err := objects.GetGlobalLifecycleLoader().LoadLifecycle(ontology)
	if err != nil || lifecycle == nil || len(lifecycle.Statuses) == 0 {
		return enumSpec{}, false
	}
	values := make([]string, 0, len(lifecycle.Statuses))
	for _, st := range lifecycle.Statuses {
		if st.Value != emptyValue {
			values = append(values, st.Value)
		}
	}
	if len(values) == 0 {
		return enumSpec{}, false
	}
	statusDef := enumSpec{
		TypeName:    enumCodegenTypeNameStatus,
		FieldName:   enumCodegenFieldNameStatus,
		Values:      uniqueSorted(values),
		IsLifecycle: true,
	}
	if sharedStatus != nil {
		aliasTypeName := sharedStatus.TypeName
		if aliasTypeName == emptyValue {
			aliasTypeName = enumCodegenTypeNameStatus
		}
		aliasConstPrefix := sharedStatus.ConstPrefix
		if aliasConstPrefix == emptyValue {
			aliasConstPrefix = aliasTypeName
		}
		statusDef.AliasTypeName = aliasTypeName
		statusDef.AliasConstPrefix = aliasConstPrefix
		statusDef.AliasImportAs = sharedStatus.Alias
		statusDef.AliasImportPkg = sharedStatus.ImportPkg
		statusDef.AliasValues = sharedStatus.Values
	} else if owner, ownerValues := findStatusAliasOwner(spec, ontology); owner != emptyValue && owner != ontology {
		statusDef.AliasPackage = owner
		statusDef.AliasTypeName = enumCodegenTypeNameStatus
		statusDef.AliasImportAs = sanitizePackageName(owner) + "enum"
		statusDef.AliasImportPkg = enumAliasImport(outputDir, owner)
		statusDef.AliasValues = ownerValues
	}
	return statusDef, true
}

func collectEnumDefinitions(spec *objects.Spec, ontology string, enumOwners map[string]string, sharedStatus *sharedStatusPackage, outputDir string) []enumSpec {
	defMap := map[string]enumSpec{}

	if statusDef, ok := collectLifecycleStatusEnumSpec(spec, ontology, sharedStatus, outputDir); ok {
		defMap[enumCodegenTypeNameStatus] = statusDef
	}

	for fieldName, raw := range specFieldMap(spec) {
		fieldMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		fieldType, _ := fieldMap[objects.FieldKeyType].(string)
		if fieldType != enumCodegenFieldTypeEnum {
			continue
		}
		validation, _ := fieldMap[enumCodegenFieldKeyValidation].(map[string]any)
		enumRaw, ok := validation[enumCodegenFieldKeyEnum].([]any)
		if !ok || len(enumRaw) == 0 {
			continue
		}
		values := make([]string, 0, len(enumRaw))
		for _, v := range enumRaw {
			if s, ok := v.(string); ok && s != emptyValue {
				values = append(values, s)
			}
		}
		if len(values) == 0 {
			continue
		}
		typeName := toCamelCase(fieldName)
		owner := enumOwners[fieldName]
		def := enumSpec{
			TypeName:  typeName,
			FieldName: fieldName,
			Values:    uniqueSorted(values),
		}
		if baseOwner, ok := consolidatedBaseObjectFieldOwner(outputDir, ontology, fieldName); ok {
			valSet := make(map[string]struct{}, len(def.Values))
			for _, v := range def.Values {
				valSet[v] = struct{}{}
			}
			def.AliasPackage = "domain_kernel"
			def.AliasTypeName = baseOwner.TypeName
			def.AliasConstPrefix = baseOwner.ConstPrefix
			def.AliasImportAs = baseOwner.ImportAlias
			def.AliasImportPkg = baseOwner.ImportPkg
			def.AliasValues = valSet
		} else if owner != emptyValue && owner != ontology {
			alias := sanitizePackageName(owner) + "enum"
			def.AliasPackage = owner
			def.AliasTypeName = typeName
			def.AliasImportAs = alias
			def.AliasImportPkg = enumAliasImport(outputDir, owner)
			def.AliasValues = enumValuesForField(owner, fieldName)
		}
		defMap[typeName] = def
	}

	if len(defMap) == 0 {
		return nil
	}
	keys := make([]string, 0, len(defMap))
	for k := range defMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]enumSpec, 0, len(keys))
	for _, k := range keys {
		out = append(out, defMap[k])
	}
	return out
}

func generateEnumPackageCode(ontology string, defs []enumSpec) string {
	var b strings.Builder
	pkgName := sanitizePackageName(ontology)
	for _, line := range generatedHeaderLines("object spec/lifecycle YAML") {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "package %s\n\n", pkgName)

	imports := collectAliasImports(defs)
	if len(imports) > 0 {
		b.WriteString("import (\n")
		keys := make([]string, 0, len(imports))
		for alias := range imports {
			keys = append(keys, alias)
		}
		sort.Strings(keys)
		for _, alias := range keys {
			fmt.Fprintf(&b, "\t%s %q\n", alias, imports[alias])
		}
		b.WriteString(")\n\n")
	}

	for _, def := range defs {
		if def.AliasImportAs != emptyValue {
			fmt.Fprintf(&b, "type %s = %s.%s\n\n", def.TypeName, def.AliasImportAs, def.AliasTypeName)
		} else {
			fmt.Fprintf(&b, "type %s string\n\n", def.TypeName)
		}
		b.WriteString("const (\n")
		for _, v := range def.Values {
			if def.AliasImportAs != emptyValue && aliasHasValue(def.AliasValues, v) {
				aliasConstPrefix := def.AliasConstPrefix
				if aliasConstPrefix == emptyValue {
					aliasConstPrefix = def.TypeName
				}
				fmt.Fprintf(&b, "\t%s%s %s = %s.%s%s\n", def.TypeName, toConstToken(v), def.TypeName, def.AliasImportAs, aliasConstPrefix, toConstToken(v))
			} else {
				fmt.Fprintf(&b, "\t%s%s %s = %q\n", def.TypeName, toConstToken(v), def.TypeName, v)
			}
		}
		b.WriteString(")\n\n")
	}
	return b.String()
}

func collectAliasImports(defs []enumSpec) map[string]string {
	out := map[string]string{}
	for _, def := range defs {
		if def.AliasImportAs != emptyValue && def.AliasImportPkg != emptyValue {
			out[def.AliasImportAs] = def.AliasImportPkg
		}
	}
	return out
}

func ensureDomainSharedStatusPackage(specPath, outputDir, ontology string) (*sharedStatusPackage, error) {
	domain := objects.GetDirectoryFromKind(ontology)
	if domain == emptyValue {
		return nil, nil
	}
	statuses, err := collectDomainStatuses(specPath, domain)
	if err != nil {
		return nil, err
	}
	if len(statuses) == 0 {
		return nil, nil
	}

	pkgSegment := "shared_" + sanitizePackageName(domain)
	if domainOwner, ok := consolidatedSharedStatusOwner(outputDir, pkgSegment); ok {
		return &sharedStatusPackage{
			Alias:       domainOwner.ImportAlias,
			ImportPkg:   domainOwner.ImportPkg,
			TypeName:    domainOwner.TypeName,
			ConstPrefix: domainOwner.ConstPrefix,
			Values:      statuses,
		}, nil
	}

	file := NewGoFile("")
	defs := file.WithDefinitions()
	file.WithHeader(generatedHeaderLines("lifecycle YAML")...).WithPackage(pkgSegment)

	values := make([]string, 0, len(statuses))
	for v := range statuses {
		values = append(values, v)
	}
	sort.Strings(values)
	defs.WithRaw(fmt.Sprintf("type %s string\n\nconst (\n", enumCodegenTypeNameStatus))
	for _, v := range values {
		defs.WithRaw(fmt.Sprintf("\t%s%s %s = %q\n", enumCodegenTypeNameStatus, toConstToken(v), enumCodegenTypeNameStatus, v))
	}
	defs.WithRaw(")\n")

	formatted, err := format.Source([]byte(file.String()))
	if err != nil {
		formatted = []byte(file.String())
	}
	enumRoot := EnumOutput(outputDir)
	outDir, err := safepath.JoinUnderRoot(enumRoot, pkgSegment)
	if err != nil {
		return nil, errfmt.Newf("invalid shared status dir for %q", domain).Wrap(err)
	}
	if err := fileutil.MkdirAll(outDir, defaultDirectoryPerm); err != nil {
		return nil, errfmt.Newf("create shared status dir").Wrap(err)
	}
	outPath := filepath.Join(outDir, "status_enums_generated.go")
	if err := fileutil.WriteFileAtomic(outPath, formatted, defaultFilePerm); err != nil {
		return nil, errfmt.Newf("write shared status file").Wrap(err)
	}

	return &sharedStatusPackage{
		Alias:       pkgSegment + "enum",
		ImportPkg:   fmt.Sprintf("%s/%s", EnumImportBase(outputDir), pkgSegment),
		TypeName:    enumCodegenTypeNameStatus,
		ConstPrefix: enumCodegenTypeNameStatus,
		Values:      statuses,
	}, nil
}

func collectDomainStatuses(specPath, domain string) (map[string]struct{}, error) {
	specsDir := paths.ProcessInternalObjectSpecsDir
	if _, err := fileutil.Stat(specsDir); err != nil {
		specsDir = filepath.Dir(specPath)
	}
	candidateDirs := []string{specsDir}
	candidateDirs = append(candidateDirs, objects.ExtraSpecRoots()...)
	if root, ok := kernelModuleRoot(); ok {
		if matches, err := filepath.Glob(filepath.Join(root, "packs", "*", "specs")); err == nil {
			candidateDirs = append(candidateDirs, matches...)
		}
		if lcMatches, err := filepath.Glob(filepath.Join(root, "packs", "*", "lifecycles")); err == nil {
			for _, m := range lcMatches {
				objects.AddLifecycleRoot(m)
			}
		}
	}

	seenDirs := make(map[string]bool)
	out := map[string]struct{}{}
	for _, dir := range candidateDirs {
		clean := filepath.Clean(dir)
		if seenDirs[clean] {
			continue
		}
		seenDirs[clean] = true
		if _, err := fileutil.Stat(clean); err != nil {
			continue
		}
		err := filepath.WalkDir(clean, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil {
				logging.LogSwallowedError(walkErr)
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), enumCodegenFileExtYAML) || appledouble.SkipNameInReadDir(d.Name()) {
				return nil
			}
			data, err := fileutil.ReadFile(path)
			if err != nil {
				logging.LogSwallowedError(err)
				return nil
			}
			var spec objects.Spec
			if err := yaml.Unmarshal(data, &spec); err != nil {
				logging.LogSwallowedError(err)
				return nil
			}
			if spec.Ontology == emptyValue {
				spec.Ontology = strings.TrimSuffix(d.Name(), enumCodegenFileExtYAML)
			}
			if objects.GetDirectoryFromKind(spec.Ontology) != domain {
				return nil
			}
			lifecycle, err := objects.GetGlobalLifecycleLoader().LoadLifecycle(spec.Ontology)
			if err != nil || lifecycle == nil {
				logging.LogSwallowedError(err)
				return nil
			}
			for _, st := range lifecycle.Statuses {
				if st.Value != emptyValue {
					out[st.Value] = struct{}{}
				}
			}
			return nil
		})
		if err != nil {
			return nil, errfmt.Newf("walk specs dir %s", clean).Wrap(err)
		}
	}
	return out, nil
}

// enumAliasImport is the import path for an owner enum package.
// A package written beside outputDir stays with that tree. An owner that exists
// only in the kernel enum tree keeps that import, so a pack spec can alias a
// kernel enum without a copy of the owner package.
func enumAliasImport(outputDir, owner string) string {
	segment := sanitizePackageName(owner)
	localDir := filepath.Join(EnumOutput(outputDir), segment)
	if directoryExists(localDir) {
		return EnumImportBase(outputDir) + "/" + segment
	}
	if root, ok := kernelModuleRoot(); ok {
		kernelDir := filepath.Join(root, filepath.Dir(DefaultInstanceBuilderToolDir), generatedEnumPackage, segment)
		if directoryExists(kernelDir) {
			return enumModuleBasePath + "/" + segment
		}
	}
	return EnumImportBase(outputDir) + "/" + segment
}

func directoryExists(dir string) bool {
	info, err := fileutil.Stat(dir)
	return err == nil && info != nil && info.IsDir()
}

func kernelModuleRoot() (string, bool) {
	start, err := fileutil.Getwd()
	if err != nil {
		return "", false
	}
	current := start
	for {
		data, err := fileutil.ReadFile(filepath.Join(current, "go.mod"))
		if err == nil && isKernelModule(data) {
			return current, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

func buildEnumOwnerMap(specPath, ontology string) (map[string]string, error) {
	owners := map[string]string{}
	chain, err := loadSpecInheritanceChain(specPath)
	if err != nil {
		return nil, err
	}
	for _, s := range chain {
		for fieldName, raw := range s.Fields {
			fieldMap, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			fieldType, _ := fieldMap[objects.FieldKeyType].(string)
			if fieldType != enumCodegenFieldTypeEnum {
				continue
			}
			if _, exists := owners[fieldName]; !exists {
				owners[fieldName] = s.Ontology
			}
		}
	}
	if _, ok := owners[enumCodegenFieldNameStatus]; !ok {
		owners[enumCodegenFieldNameStatus] = ontology
	}
	return owners, nil
}

func loadSpecInheritanceChain(startPath string) ([]*objects.Spec, error) {
	visited := map[string]bool{}
	chain := make([]*objects.Spec, 0, 4)
	currentPath := startPath
	for {
		data, err := fileutil.ReadFile(currentPath)
		if err != nil {
			return nil, errfmt.Errorf("read spec %s: %w", currentPath, err)
		}
		var spec objects.Spec
		if err := yaml.Unmarshal(data, &spec); err != nil {
			return nil, errfmt.Errorf("parse spec %s: %w", currentPath, err)
		}
		if spec.Ontology == emptyValue {
			spec.Ontology = ontologyFromSpecPath(currentPath)
		}
		if visited[spec.Ontology] {
			return nil, errfmt.Errorf("circular inheritance while loading %s", spec.Ontology)
		}
		visited[spec.Ontology] = true
		chain = append(chain, &spec)

		if spec.Extends == emptyValue || spec.Extends == "null" {
			break
		}
		currentPath = findSpecPath(filepath.Dir(currentPath), spec.Extends)
	}
	return chain, nil
}

func findSpecPath(currentDir, ontology string) string {
	filename := specFilenameFromOntology(ontology)
	if hit := specInDir(currentDir, filename); hit != "" {
		return hit
	}
	parentDir := filepath.Dir(currentDir)
	if parentDir != currentDir {
		if hit := specInDir(parentDir, filename); hit != "" {
			return hit
		}
	}
	if hit, bounded := findSpecInAncestors(currentDir, filename); hit != "" {
		return hit
	} else if bounded {
		return filepath.Join(currentDir, filename)
	}
	if specsDir := objects.FindSpecsDir(); specsDir != "" && specsDir != currentDir && specsDir != parentDir {
		if hit := specInDir(specsDir, filename); hit != "" {
			return hit
		}
	}
	return filepath.Join(currentDir, filename)
}

func findSpecInAncestors(startDir, filename string) (string, bool) {
	dir := startDir
	if absDir, err := filepath.Abs(startDir); err == nil {
		dir = absDir
	}
	for i := 0; i < specAncestorSearchMaxDepth; i++ {
		if hit := findPackSpecInDir(dir, filename); hit != "" {
			return hit, true
		}
		specsDir := filepath.Join(dir, paths.ProcessInternalObjectSpecsDir)
		if hit := specInDir(specsDir, filename); hit != "" {
			return hit, true
		}
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return "", true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func findPackSpecInDir(dir, filename string) string {
	candidate := filepath.Join(dir, "packs")
	info, err := fileutil.Stat(candidate)
	if err != nil || !info.IsDir() {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(candidate, "*", "specs", filename))
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

func specInDir(dir, filename string) string {
	direct := filepath.Join(dir, filename)
	if _, err := fileutil.Stat(direct); err == nil {
		return direct
	}
	for _, domain := range []string{"dna", "kernel", "pm", "qa", "agent", "platform"} {
		cand := filepath.Join(dir, domain, filename)
		if _, err := fileutil.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

func findStatusAliasOwner(spec *objects.Spec, ontology string) (string, map[string]struct{}) {
	if spec == nil {
		return "", nil
	}
	parent := spec.Extends
	visited := map[string]bool{}
	for parent != emptyValue && parent != "null" {
		if visited[parent] {
			break
		}
		visited[parent] = true
		lifecycle, err := objects.GetGlobalLifecycleLoader().LoadLifecycle(parent)
		if err == nil && lifecycle != nil && len(lifecycle.Statuses) > 0 {
			return parent, lifecycleStatusValueSet(lifecycle.Statuses)
		}
		parentSpec, err := loadSpecWithInheritanceByOntology(parent)
		if err != nil || parentSpec == nil {
			break
		}
		parent = parentSpec.Extends
	}
	_ = ontology
	return "", nil
}

func lifecycleStatusValueSet(statuses []objects.Status) map[string]struct{} {
	out := map[string]struct{}{}
	for _, st := range statuses {
		if st.Value != emptyValue {
			out[st.Value] = struct{}{}
		}
	}
	return out
}

func enumValuesForField(ontology, fieldName string) map[string]struct{} {
	spec, err := loadSpecWithInheritanceByOntology(ontology)
	if err != nil || spec == nil {
		return nil
	}
	raw, ok := specFieldMap(spec)[fieldName]
	if !ok {
		return nil
	}
	fieldMap, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	validation, _ := fieldMap[enumCodegenFieldKeyValidation].(map[string]any)
	enumRaw, ok := validation[enumCodegenFieldKeyEnum].([]any)
	if !ok {
		return nil
	}
	out := map[string]struct{}{}
	for _, v := range enumRaw {
		if s, ok := v.(string); ok && s != emptyValue {
			out[s] = struct{}{}
		}
	}
	return out
}

func aliasHasValue(values map[string]struct{}, v string) bool {
	if len(values) == 0 {
		return false
	}
	_, ok := values[v]
	return ok
}

func sanitizePackageName(s string) string {
	if s == emptyValue {
		return "unknown"
	}
	var b strings.Builder
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			if i == 0 && r >= '0' && r <= '9' {
				b.WriteByte('_')
			}
			b.WriteRune(r)
			continue
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteByte('_')
	}
	out := b.String()
	if out == emptyValue {
		return "unknown"
	}
	return out
}

func toConstToken(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	if len(parts) == 0 {
		return "Value"
	}
	var b strings.Builder
	for _, p := range parts {
		if p == emptyValue {
			continue
		}
		if p[0] >= '0' && p[0] <= '9' {
			b.WriteString("N")
		}
		b.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			b.WriteString(strings.ToLower(p[1:]))
		}
	}
	if b.Len() == 0 {
		return "Value"
	}
	return b.String()
}

func uniqueSorted(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		set[v] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func enumTypeForField(fieldName string) string {
	if fieldName == enumCodegenFieldNameStatus {
		return enumCodegenTypeNameStatus
	}
	return toCamelCase(fieldName)
}

func specFilenameFromOntology(ontology string) string {
	return ontology + enumCodegenFileExtYAML
}

func ontologyFromSpecPath(specPath string) string {
	baseName := filepath.Base(specPath)
	return strings.TrimSuffix(strings.TrimSuffix(baseName, enumCodegenFileExtYAML), enumCodegenFileExtYML)
}

func loadSpecWithInheritanceByOntology(ontology string) (*objects.Spec, error) {
	return objects.GetGlobalSpecLoader().LoadSpecWithInheritance(specFilenameFromOntology(ontology))
}
