package bldr_enum_v1_test

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/agent_architecture"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/agent_feed"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/agent_onboarding_preparation"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/agent_skill"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/agent_task"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/context_refresh_schedule"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/mcp_built_in_tool"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/mcp_spec"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/persona"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/prompt_template"
	"github.com/zqk-os/zqk/packs/decision/bldr_enum_v1/decision"
	"github.com/zqk-os/zqk/packs/decision/bldr_enum_v1/impact_analysis"
	"github.com/zqk-os/zqk/packs/decision/bldr_enum_v1/question"
	"github.com/zqk-os/zqk/packs/display/bldr_enum_v1/component"
	"github.com/zqk-os/zqk/packs/display/bldr_enum_v1/display"
	"github.com/zqk-os/zqk/packs/evolution/bldr_enum_v1/evolution_management"
	"github.com/zqk-os/zqk/packs/library/bldr_enum_v1/doc_entry"
	"github.com/zqk-os/zqk/packs/library/bldr_enum_v1/technical_spec"
	"github.com/zqk-os/zqk/packs/metric/bldr_enum_v1/metadata_package"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/corporate_initiative"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/department"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/division"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/organization"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/organizational_change"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/partnership"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/stakeholder_profile"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/team"
	"github.com/zqk-os/zqk/packs/org/bldr_enum_v1/team_configuration"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline_definition"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline_execution"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/code_reference"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/maturation_report"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/qa_success"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/scenario"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/test_command_rule"
	"github.com/zqk-os/zqk/packs/release/bldr_enum_v1/release"
	"github.com/zqk-os/zqk/packs/vocabulary/bldr_enum_v1/glossary_term"
	"github.com/zqk-os/zqk/packs/vocabulary/bldr_enum_v1/glossary_term_relation"
	"github.com/zqk-os/zqk/packs/vocabulary/bldr_enum_v1/import_tracking"
	"github.com/zqk-os/zqk/packs/vocabulary/bldr_enum_v1/vocabulary_scheme"
	"github.com/zqk-os/zqk/packs/work/bldr_enum_v1/important_date"
	"github.com/zqk-os/zqk/packs/work/bldr_enum_v1/technical_debt"
	"github.com/zqk-os/zqk/packs/work/bldr_enum_v1/workstream_transition"
	"github.com/zqk-os/zqk/packs/workflow/bldr_enum_v1/workflow"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/account"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/accounts"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event_aggregation"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/auth_strategy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/auto_fix_rule"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_metric"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/bucketing_strategy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/certificate"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/change_journal_entry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_agent"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_governance"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_org"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_platform"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_registry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/extensible_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/glossary_terms"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/integrity_manifest"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/keystore_entry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/kind_synonym"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/lifecycle"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/metrics"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/namespace"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/namespace_registry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/object_spec"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/pipeline_definitions"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/policy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/remote_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/resolver"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/risk_blockers"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/role"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/rollback_report"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/rule"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/scheduler_handler_binding"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/scheduler_job"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/tde_envelope"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/template"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/watchdog_registration"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/zqk_session"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	legacyEnumImportPrefix            = "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/"
	maxEnumMicroPackageDirCount       = 59
	maxSharedEnumMicroPackageDirCount = 0
	forbiddenSharedImportSegment      = "pkg/specbuilder/bldr_enum_v1/shared_"
	forbiddenBaseImportSegment        = "pkg/specbuilder/bldr_enum_v1/base_object"
)

var wave2DRetiredOrgMicroPackages = []string{
	"shared_corporate_initiatives",
	"shared_departments",
	"shared_divisions",
	"shared_domain_registries",
	"shared_important_dates",
	"shared_organizational_changes",
	"shared_organizations",
	"shared_partnerships",
	"shared_stakeholder_profiles",
	"shared_workstream_transitions",
}

var wave2ERetiredDeliveryMicroPackages = []string{
	"shared_code_references",
	"shared_components",
	"shared_import_trackings",
	"shared_pipeline_definitions",
	"shared_pipeline_executions",
	"shared_pipelines",
	"shared_releases",
	"shared_rollback_reports",
	"shared_scenarios",
	"shared_technical_debts",
	"shared_technical_specs",
	"shared_workflows",
}

var prunedZeroCallerMicroPackages = []string{
	"shared__internal_tde_envelopes",
	"shared_accounts",
	"shared_agent_architectures",
	"shared_agent_feeds",
	"shared_agent_onboarding_preparations",
	"shared_agent_skills",
	"shared_agent_tasks",
	"shared_api_specs",
	"shared_audit",
	"shared_audit_event_aggregations",
	"shared_auth_strategies",
	"shared_auto_fix_rules",
	"shared_brands",
	"shared_bucketing_strategies",
	"shared_certificates",
	"shared_change_journal",
	"shared_change_journal_entries",
	"shared_code_references",
	"shared_components",
	"shared_context_refresh_schedules",
	"shared_convergence_sessions",
	"shared_corporate_initiatives",
	"shared_decisions",
	"shared_departments",
	"shared_displays",
	"shared_divisions",
	"shared_doc_entries",
	"shared_domain_registries",
	"shared_evolution_managements",
	"shared_extensible_objects",
	"shared_glossary_term_relations",
	"shared_glossary_terms",
	"shared_impact_analyses",
	"shared_import_trackings",
	"shared_important_dates",
	"shared_integrity_manifests",
	"shared_keystore",
	"shared_keystore_entries",
	"shared_kind_synonyms",
	"shared_libraries",
	"shared_lifecycles",
	"shared_maturation_reports",
	"shared_mcp_built_in_tools",
	"shared_mcp_specs",
	"shared_metadata_packages",
	"shared_metrics",
	"shared_namespace_registries",
	"shared_namespaces",
	"shared_object_specs",
	"shared_organizational_changes",
	"shared_organizations",
	"shared_partnerships",
	"shared_personas",
	"shared_pipeline_definitions",
	"shared_pipeline_executions",
	"shared_pipelines",
	"shared_policies",
	"shared_prompt_templates",
	"shared_qa_success",
	"shared_questions",
	"shared_releases",
	"shared_remote_kernels",
	"shared_resolvers",
	"shared_risk_blockers",
	"shared_roles",
	"shared_rollback_reports",
	"shared_rules",
	"shared_scenarios",
	"shared_scheduler_handler_bindings",
	"shared_scheduler_jobs",
	"shared_shockwave_routers",
	"shared_stakeholder_profiles",
	"shared_team_configurations",
	"shared_teams",
	"shared_technical_debts",
	"shared_technical_specs",
	"shared_templates",
	"shared_test_command_rules",
	"shared_tests",
	"shared_validation_rules",
	"shared_vocabulary_schemes",
	"shared_watchdog_registrations",
	"shared_workflows",
	"shared_workstream_transitions",
	"shared_zqk_sessions",
}

func retiredSharedImportSet() map[string]struct{} {
	set := make(map[string]struct{}, len(prunedZeroCallerMicroPackages))
	for _, pkg := range prunedZeroCallerMicroPackages {
		set[legacyEnumImportPrefix+pkg] = struct{}{}
	}
	return set
}

func checkRetiredSharedImportsAST(filename string, src []byte) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ImportsOnly)
	if err != nil {
		return fmt.Errorf("parse imports in %s: %w", filename, err)
	}
	retired := retiredSharedImportSet()
	for _, imp := range file.Imports {
		importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil {
			return fmt.Errorf("unquote import %s in %s: %w", imp.Path.Value, filename, unquoteErr)
		}
		if _, forbidden := retired[importPath]; forbidden {
			return fmt.Errorf("forbidden retired shared enum import %q in %s", importPath, filename)
		}
	}
	return nil
}

func findRepoRootForEnumTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if fileutil.Exists(filepath.Join(dir, "go.mod")) {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, parent, dir, "could not locate go.mod from %s", dir)
		dir = parent
	}
}

func checkDomainEnumSourceAST(filename string, src []byte) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", filename, err)
	}
	for _, imp := range file.Imports {
		importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil {
			return fmt.Errorf("unquote import %s in %s: %w", imp.Path.Value, filename, unquoteErr)
		}
		if strings.Contains(importPath, forbiddenSharedImportSegment) ||
			strings.Contains(importPath, forbiddenBaseImportSegment) ||
			strings.HasPrefix(importPath, legacyEnumImportPrefix) {
			return fmt.Errorf("forbidden legacy micro-package import %q in %s", importPath, filename)
		}
	}
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.TYPE {
			continue
		}
		for _, spec := range genDecl.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if ts.Assign.IsValid() {
				return fmt.Errorf("domain enum type %s in %s must be a concrete definition, not a type alias", ts.Name.Name, filename)
			}
		}
	}
	return nil
}

func checkDomainEnumDirectoryAST(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read dir %s: %w", dir, err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		src, readErr := fileutil.ReadFile(fullPath)
		if readErr != nil {
			return checked, fmt.Errorf("read %s: %w", fullPath, readErr)
		}
		if checkErr := checkDomainEnumSourceAST(fullPath, src); checkErr != nil {
			return checked, checkErr
		}
		checked++
	}
	if checked == 0 {
		return 0, fmt.Errorf("no production .go files found in %s", dir)
	}
	return checked, nil
}

func collectConcreteDomainEnumTypesAST(dir string) (map[string]struct{}, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}
	types := map[string]struct{}{}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		src, readErr := fileutil.ReadFile(fullPath)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", fullPath, readErr)
		}
		file, parseErr := parser.ParseFile(fset, fullPath, src, 0)
		if parseErr != nil {
			return nil, fmt.Errorf("parse %s: %w", fullPath, parseErr)
		}
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Assign.IsValid() {
					continue
				}
				types[ts.Name.Name] = struct{}{}
			}
		}
	}
	return types, nil
}

// TestDomainEnumConsolidation_StaticFloor verifies that domain_kernel, domain_platform,
// domain_agent, domain_governance, domain_org, domain_delivery, and domain_infra own concrete
// enum definitions with zero legacy shared_* or base_object imports, and that the bldr_enum_v1
// directory counts satisfy the final Wave 2F closure ceilings (<= 59 total subdirs, 0 shared_*).
func TestDomainEnumConsolidation_StaticFloor(t *testing.T) {
	t.Parallel()

	for _, domainDir := range []string{"domain_kernel", "domain_platform", "domain_agent", "domain_governance", "domain_org", "domain_delivery", "domain_infra"} {
		checked, err := checkDomainEnumDirectoryAST(domainDir)
		require.NoError(t, err, "domain package %s must own concrete enums with zero legacy imports", domainDir)
		assert.GreaterOrEqual(t, checked, 1, "expected at least one Go source file in %s", domainDir)
	}

	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	dirCount := 0
	sharedDirCount := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirCount++
		if strings.HasPrefix(entry.Name(), "shared_") {
			sharedDirCount++
		}
	}
	assert.LessOrEqual(t, dirCount, maxEnumMicroPackageDirCount,
		"bldr_enum_v1 directory count must be <= %d after final Wave 2F consolidation (got %d)",
		maxEnumMicroPackageDirCount, dirCount)
	assert.LessOrEqual(t, sharedDirCount, maxSharedEnumMicroPackageDirCount,
		"bldr_enum_v1 shared_* directory count must be <= %d after final Wave 2F consolidation (got %d)",
		maxSharedEnumMicroPackageDirCount, sharedDirCount)

	require.Len(t, prunedZeroCallerMicroPackages, 85, "expected 85 retired shared_* packages tracked")
	for _, pruned := range prunedZeroCallerMicroPackages {
		assert.False(t, fileutil.Exists(pruned), "retired micro-package %s must not exist", pruned)
	}

	t.Run("Wave2D_DomainOrg", func(t *testing.T) {
		require.Len(t, wave2DRetiredOrgMicroPackages, 10, "expected 10 Wave 2D retired org shared_* packages")
		for _, retired := range wave2DRetiredOrgMicroPackages {
			assert.False(t, fileutil.Exists(retired), "Wave 2D retired org micro-package %s must not exist", retired)
		}
		concreteTypes, err := collectConcreteDomainEnumTypesAST("domain_org")
		require.NoError(t, err)
		expectedOrgTypes := []string{
			"CorporateInitiativeStatus",
			"DepartmentStatus",
			"DivisionStatus",
			"DomainRegistryStatus",
			"ImportantDateStatus",
			"OrganizationalChangeStatus",
			"OrganizationStatus",
			"PartnershipStatus",
			"StakeholderProfileStatus",
			"WorkstreamTransitionStatus",
		}
		assert.Len(t, concreteTypes, len(expectedOrgTypes), "domain_org must own exactly 10 concrete status types")
		for _, typeName := range expectedOrgTypes {
			_, ok := concreteTypes[typeName]
			assert.True(t, ok, "domain_org must own concrete type %s", typeName)
		}
	})

	t.Run("Wave2E_DomainDelivery", func(t *testing.T) {
		require.Len(t, wave2ERetiredDeliveryMicroPackages, 12, "expected 12 Wave 2E retired delivery shared_* packages")
		for _, retired := range wave2ERetiredDeliveryMicroPackages {
			assert.False(t, fileutil.Exists(retired), "Wave 2E retired delivery micro-package %s must not exist", retired)
		}
		concreteTypes, err := collectConcreteDomainEnumTypesAST("domain_delivery")
		require.NoError(t, err)
		expectedDeliveryTypes := []string{
			"CodeReferenceStatus",
			"ComponentStatus",
			"ImportTrackingStatus",
			"PipelineDefinitionStatus",
			"PipelineExecutionStatus",
			"PipelineStatus",
			"ReleaseStatus",
			"RollbackReportStatus",
			"ScenarioStatus",
			"TechnicalDebtStatus",
			"TechnicalSpecStatus",
			"WorkflowStatus",
		}
		assert.Len(t, concreteTypes, len(expectedDeliveryTypes), "domain_delivery must own exactly 12 concrete status types")
		for _, typeName := range expectedDeliveryTypes {
			_, ok := concreteTypes[typeName]
			assert.True(t, ok, "domain_delivery must own concrete type %s", typeName)
		}
	})
}

// TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide scans every Go file under
// pkg/, cmd/, and packs/ to verify zero imports of any of the 60 retired shared_* packages.
func TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide(t *testing.T) {
	t.Parallel()

	repoRoot := findRepoRootForEnumTest(t)
	scanned := 0
	for _, relRoot := range []string{"pkg", "cmd", "packs"} {
		scanRoot := filepath.Join(repoRoot, relRoot)
		if !fileutil.Exists(scanRoot) {
			continue
		}
		err := filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "vendor" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			src, readErr := fileutil.ReadFile(path)
			if readErr != nil {
				return fmt.Errorf("read %s: %w", path, readErr)
			}
			scanned++
			if !bytes.Contains(src, []byte(forbiddenSharedImportSegment)) {
				return nil
			}
			relPath, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				relPath = path
			}
			if checkErr := checkRetiredSharedImportsAST(filepath.ToSlash(relPath), src); checkErr != nil {
				return checkErr
			}
			return nil
		})
		require.NoError(t, err, "repo-wide scan under %s must find zero retired shared_* imports", relRoot)
	}
	assert.Greater(t, scanned, 100, "expected repo-wide scan to inspect >100 Go source files")
}

type validatableEnum interface {
	String() string
	IsValid() bool
}

func assertEnumSetValid[T validatableEnum](t *testing.T, label string, values []T, expected []string) {
	t.Helper()
	require.Len(t, values, len(expected), "%s Values() length mismatch", label)
	got := make([]string, 0, len(values))
	for _, v := range values {
		assert.True(t, v.IsValid(), "%s value %q must be valid", label, v.String())
		got = append(got, v.String())
	}
	assert.Equal(t, expected, got, "%s canonical string values mismatch", label)
}

func assertAliasTypeIdentity[T validatableEnum](t *testing.T, domainVal, aliasVal T) {
	t.Helper()
	assert.Equal(t, domainVal, aliasVal)
	assert.True(t, aliasVal.IsValid(), "compatibility alias value %q must satisfy domain IsValid()", aliasVal.String())
}

// TestDomainEnumConsolidation_OperationalProof verifies that all concrete domain_kernel and
// domain_platform enum types match canonical pkg/objects strings, expose defensive-copy Values(),
// and preserve exact Go type identity with compatibility alias packages.
func TestDomainEnumConsolidation_OperationalProof(t *testing.T) {
	t.Parallel()

	assertEnumSetValid(t, "domain_kernel.Plane", domain_kernel.Plane("").Values(),
		[]string{"apoptotic", "draft", "promoted", "staged"})
	assertEnumSetValid(t, "domain_kernel.PriorityTier", domain_kernel.PriorityTier("").Values(),
		[]string{"P0", "P1", "P2", "P3"})
	assertEnumSetValid(t, "domain_kernel.SourceType", domain_kernel.SourceType("").Values(),
		[]string{"external", "imported", "internal"})
	assertEnumSetValid(t, "domain_kernel.AccountStatus", domain_kernel.AccountStatus("").Values(),
		[]string{objects.ObjectStatusActive, "conceptual", "inactive", objects.ObjectStatusOriginated, "suspended"})
	assertEnumSetValid(t, "domain_kernel.QASuccessStatus", domain_kernel.QASuccessStatus("").Values(),
		[]string{objects.ObjectStatusArchived, "conceptual", "failure", objects.ObjectStatusOriginated, objects.ObjectStatusSuccess})
	assertEnumSetValid(t, "domain_kernel.ZqkSessionStatus", domain_kernel.ZqkSessionStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, objects.ObjectStatusCompleted, "conceptual", "error", objects.ObjectStatusOriginated})

	assertEnumSetValid(t, "domain_platform.AuditStatus", domain_platform.AuditStatus("").Values(),
		[]string{objects.ObjectStatusArchived, objects.ObjectStatusCompleted, "conceptual", "error", "failed", objects.ObjectStatusOriginated, "pending", "reverted"})
	assertEnumSetValid(t, "domain_platform.PolicyStatus", domain_platform.PolicyStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "deprecated", objects.ObjectStatusDraft, objects.ObjectStatusOriginated, "superseded", "under_review"})
	assertEnumSetValid(t, "domain_platform.RuleStatus", domain_platform.RuleStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_platform.SchedulerJobStatus", domain_platform.SchedulerJobStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "disabled", "error", objects.ObjectStatusOriginated, "pending"})

	// Verify defensive copy behavior on Values().
	planes := domain_kernel.Plane("").Values()
	planes[0] = domain_kernel.Plane("mutated")
	assert.Equal(t, domain_kernel.PlaneApoptotic, domain_kernel.Plane("").Values()[0])

	// Verify compile-time and runtime type identity between concrete domain owners and direct per-kind aliases.
	assertAliasTypeIdentity(t, domain_kernel.PlaneDraft, base_object.PlaneDraft)
	assertAliasTypeIdentity(t, domain_kernel.PriorityTierP0, base_object.PriorityTierP0)
	assertAliasTypeIdentity(t, domain_kernel.SourceTypeInternal, base_object.SourceTypeInternal)
	assertAliasTypeIdentity(t, domain_kernel.AccountStatusActive, account.StatusActive)
	assertAliasTypeIdentity(t, domain_kernel.AccountStatusActive, accounts.StatusActive)
	assertAliasTypeIdentity(t, domain_kernel.QASuccessStatusSuccess, qa_success.StatusSuccess)
	assertAliasTypeIdentity(t, domain_kernel.SessionStatusActive, zqk_session.StatusActive)
	assertAliasTypeIdentity(t, domain_platform.AuditStatusArchived, audit.StatusArchived)
	assertAliasTypeIdentity(t, domain_platform.AuditStatusArchived, audit_event.StatusArchived)
	assertAliasTypeIdentity(t, domain_platform.PolicyStatusActive, policy.StatusActive)
	assertAliasTypeIdentity(t, domain_platform.RuleStatusImplemented, rule.StatusImplemented)
	assertAliasTypeIdentity(t, domain_platform.SchedulerJobStatusPending, scheduler_job.StatusPending)

	assertDomainAgentOperationalProof(t)
	assertDomainGovernanceOperationalProof(t)
	assertDomainOrgOperationalProof(t)
	assertDomainDeliveryOperationalProof(t)
}

func assertDomainDeliveryOperationalProof(t *testing.T) {
	t.Helper()

	assertEnumSetValid(t, "domain_delivery.CodeReferenceStatus", domain_delivery.CodeReferenceStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, objects.ObjectStatusComplete, objects.ObjectStatusConceptual, objects.ObjectStatusOriginated, "verified"})
	assertEnumSetValid(t, "domain_delivery.ComponentStatus", domain_delivery.ComponentStatus("").Values(),
		[]string{objects.ObjectStatusArchived, objects.ObjectStatusConceptual, "created", objects.ObjectStatusError, objects.ObjectStatusOriginated, "placed", "rendered", "validated"})
	assertEnumSetValid(t, "domain_delivery.ImportTrackingStatus", domain_delivery.ImportTrackingStatus("").Values(),
		[]string{objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, objects.ObjectStatusFailed, objects.ObjectStatusOriginated, "ready", "translated"})
	assertEnumSetValid(t, "domain_delivery.PipelineDefinitionStatus", domain_delivery.PipelineDefinitionStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.PipelineExecutionStatus", domain_delivery.PipelineExecutionStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.PipelineStatus", domain_delivery.PipelineStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.ReleaseStatus", domain_delivery.ReleaseStatus("").Values(),
		[]string{objects.ObjectStatusArchived, "cancelled", objects.ObjectStatusConceptual, objects.ObjectStatusError, objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, objects.ObjectStatusPlanned, "released"})
	assertEnumSetValid(t, "domain_delivery.RollbackReportStatus", domain_delivery.RollbackReportStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.ScenarioStatus", domain_delivery.ScenarioStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.TechnicalDebtStatus", domain_delivery.TechnicalDebtStatus("").Values(),
		[]string{objects.ObjectStatusArchived, objects.ObjectStatusConceptual, "deferred", objects.ObjectStatusError, "identified", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, objects.ObjectStatusPlanned, objects.ObjectStatusResolved, "verifying"})
	assertEnumSetValid(t, "domain_delivery.TechnicalSpecStatus", domain_delivery.TechnicalSpecStatus("").Values(),
		[]string{objects.ObjectStatusApproved, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusError, "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_delivery.WorkflowStatus", domain_delivery.WorkflowStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, objects.ObjectStatusConceptual, objects.ObjectStatusDeprecated, objects.ObjectStatusDraft, objects.ObjectStatusError, objects.ObjectStatusOriginated})

	releases := domain_delivery.AllReleaseStatuses()
	releases[0] = domain_delivery.ReleaseStatus("mutated")
	assert.Equal(t, domain_delivery.ReleaseStatusArchived, domain_delivery.AllReleaseStatuses()[0])

	assertAliasTypeIdentity(t, domain_delivery.CodeReferenceStatusVerified, code_reference.StatusVerified)
	assertAliasTypeIdentity(t, domain_delivery.ComponentStatusRendered, component.StatusRendered)
	assertAliasTypeIdentity(t, domain_delivery.ImportTrackingStatusTranslated, import_tracking.StatusTranslated)
	assertAliasTypeIdentity(t, domain_delivery.PipelineDefinitionStatusApproved, pipeline_definition.StatusApproved)
	assertAliasTypeIdentity(t, domain_delivery.PipelineDefinitionStatusImplemented, pipeline_definitions.StatusImplemented)
	assertAliasTypeIdentity(t, domain_delivery.PipelineExecutionStatusInProgress, pipeline_execution.StatusInProgress)
	assertAliasTypeIdentity(t, domain_delivery.PipelineStatusProposed, pipeline.StatusProposed)
	assertAliasTypeIdentity(t, domain_delivery.ReleaseStatusReleased, release.StatusReleased)
	assertAliasTypeIdentity(t, domain_delivery.RollbackReportStatusApproved, rollback_report.StatusApproved)
	assertAliasTypeIdentity(t, domain_delivery.ScenarioStatusImplemented, scenario.StatusImplemented)
	assertAliasTypeIdentity(t, domain_delivery.TechnicalDebtStatusResolved, technical_debt.StatusResolved)
	assertAliasTypeIdentity(t, domain_delivery.TechnicalSpecStatusApproved, technical_spec.StatusApproved)
	assertAliasTypeIdentity(t, domain_delivery.WorkflowStatusActive, workflow.StatusActive)
}

func assertDomainGovernanceOperationalProof(t *testing.T) {
	t.Helper()

	standardGovernance := []string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"}
	vocabularyLifecycle := []string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "error", objects.ObjectStatusOriginated}

	assertEnumSetValid(t, "domain_governance.AutoFixRuleStatus", domain_governance.AutoFixRuleStatus("").Values(), standardGovernance)
	assertEnumSetValid(t, "domain_governance.DecisionStatus", domain_governance.DecisionStatus("").Values(),
		[]string{objects.ObjectStatusActive, "approved", objects.ObjectStatusArchived, "conceptual", objects.ObjectStatusDraft, objects.ObjectStatusOriginated, "rejected", "under_review"})
	assertEnumSetValid(t, "domain_governance.DocEntryStatus", domain_governance.DocEntryStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "deprecated", objects.ObjectStatusDraft, "error", objects.ObjectStatusOriginated, "published", "review"})
	assertEnumSetValid(t, "domain_governance.EvolutionManagementStatus", domain_governance.EvolutionManagementStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "complete", "conceptual", "error", objects.ObjectStatusOriginated, "planning"})
	assertEnumSetValid(t, "domain_governance.GlossaryTermRelationStatus", domain_governance.GlossaryTermRelationStatus("").Values(), vocabularyLifecycle)
	assertEnumSetValid(t, "domain_governance.GlossaryTermStatus", domain_governance.GlossaryTermStatus("").Values(), vocabularyLifecycle)
	assertEnumSetValid(t, "domain_governance.ImpactAnalysisStatus", domain_governance.ImpactAnalysisStatus("").Values(), standardGovernance)
	assertEnumSetValid(t, "domain_governance.LifecycleStatus", domain_governance.LifecycleStatus("").Values(), standardGovernance)
	assertEnumSetValid(t, "domain_governance.MaturationReportStatus", domain_governance.MaturationReportStatus("").Values(), standardGovernance)
	assertEnumSetValid(t, "domain_governance.QuestionStatus", domain_governance.QuestionStatus("").Values(),
		[]string{"answered", "conceptual", "deferred", "error", "open", objects.ObjectStatusOriginated, "resolved"})
	assertEnumSetValid(t, "domain_governance.TestCommandRuleStatus", domain_governance.TestCommandRuleStatus("").Values(), standardGovernance)
	assertEnumSetValid(t, "domain_governance.VocabularySchemeStatus", domain_governance.VocabularySchemeStatus("").Values(), vocabularyLifecycle)

	decisions := domain_governance.AllDecisionStatuses()
	decisions[0] = domain_governance.DecisionStatus("mutated")
	assert.Equal(t, domain_governance.DecisionStatusActive, domain_governance.AllDecisionStatuses()[0])

	assertAliasTypeIdentity(t, domain_governance.AutoFixRuleStatusApproved, auto_fix_rule.StatusApproved)
	assertAliasTypeIdentity(t, domain_governance.DecisionStatusApproved, decision.StatusApproved)
	assertAliasTypeIdentity(t, domain_governance.DocEntryStatusPublished, doc_entry.StatusPublished)
	assertAliasTypeIdentity(t, domain_governance.EvolutionManagementStatusPlanning, evolution_management.StatusPlanning)
	assertAliasTypeIdentity(t, domain_governance.GlossaryTermRelationStatusActive, glossary_term_relation.StatusActive)
	assertAliasTypeIdentity(t, domain_governance.GlossaryTermStatusActive, glossary_term.StatusActive)
	assertAliasTypeIdentity(t, domain_governance.GlossaryTermStatusActive, glossary_terms.StatusActive)
	assertAliasTypeIdentity(t, domain_governance.ImpactAnalysisStatusImplemented, impact_analysis.StatusImplemented)
	assertAliasTypeIdentity(t, domain_governance.LifecycleStatusApproved, lifecycle.StatusApproved)
	assertAliasTypeIdentity(t, domain_governance.MaturationReportStatusInProgress, maturation_report.StatusInProgress)
	assertAliasTypeIdentity(t, domain_governance.QuestionStatusResolved, question.StatusResolved)
	assertAliasTypeIdentity(t, domain_governance.TestCommandRuleStatusImplemented, test_command_rule.StatusImplemented)
	assertAliasTypeIdentity(t, domain_governance.VocabularySchemeStatusActive, vocabulary_scheme.StatusActive)
}

func assertDomainAgentOperationalProof(t *testing.T) {
	t.Helper()

	assertEnumSetValid(t, "domain_agent.AgentArchitectureStatus", domain_agent.AgentArchitectureStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "design", "error", "implementation", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_agent.AgentFeedStatus", domain_agent.AgentFeedStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "error", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_agent.AgentOnboardingPreparationStatus", domain_agent.AgentOnboardingPreparationStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "complete", "conceptual", "error", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "pending"})
	assertEnumSetValid(t, "domain_agent.AgentSkillStatus", domain_agent.AgentSkillStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_agent.AgentTaskStatus", domain_agent.AgentTaskStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "pending_verification", "proposed"})
	assertEnumSetValid(t, "domain_agent.PersonaStatus", domain_agent.PersonaStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_agent.PromptTemplateStatus", domain_agent.PromptTemplateStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "deprecated", objects.ObjectStatusDraft, "error", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_agent.RoleStatus", domain_agent.RoleStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", objects.ObjectStatusDraft, "error", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_agent.TeamConfigurationStatus", domain_agent.TeamConfigurationStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_agent.TeamStatus", domain_agent.TeamStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})

	tasks := domain_agent.AllAgentTaskStatuses()
	tasks[0] = domain_agent.AgentTaskStatus("mutated")
	assert.Equal(t, domain_agent.AgentTaskStatusApproved, domain_agent.AllAgentTaskStatuses()[0])

	assertAliasTypeIdentity(t, domain_agent.AgentArchitectureStatusActive, agent_architecture.StatusActive)
	assertAliasTypeIdentity(t, domain_agent.AgentFeedStatusActive, agent_feed.StatusActive)
	assertAliasTypeIdentity(t, domain_agent.AgentOnboardingPreparationStatusInProgress, agent_onboarding_preparation.StatusInProgress)
	assertAliasTypeIdentity(t, domain_agent.AgentSkillStatusImplemented, agent_skill.StatusImplemented)
	assertAliasTypeIdentity(t, domain_agent.AgentTaskStatusPendingVerification, agent_task.StatusPendingVerification)
	assertAliasTypeIdentity(t, domain_agent.PersonaStatusApproved, persona.StatusApproved)
	assertAliasTypeIdentity(t, domain_agent.PromptTemplateStatusDraft, prompt_template.StatusDraft)
	assertAliasTypeIdentity(t, domain_agent.RoleStatusActive, role.StatusActive)
	assertAliasTypeIdentity(t, domain_agent.TeamConfigurationStatusInProgress, team_configuration.StatusInProgress)
	assertAliasTypeIdentity(t, domain_agent.TeamStatusImplemented, team.StatusImplemented)
}

func assertDomainOrgOperationalProof(t *testing.T) {
	t.Helper()

	assertEnumSetValid(t, "domain_org.CorporateInitiativeStatus", domain_org.CorporateInitiativeStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_org.DepartmentStatus", domain_org.DepartmentStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_org.DivisionStatus", domain_org.DivisionStatus("").Values(),
		[]string{objects.ObjectStatusActive, "conceptual", "inactive", objects.ObjectStatusOriginated, "suspended"})
	assertEnumSetValid(t, "domain_org.DomainRegistryStatus", domain_org.DomainRegistryStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "deprecated", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_org.ImportantDateStatus", domain_org.ImportantDateStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", objects.ObjectStatusDraft, "error", objects.ObjectStatusOriginated, "passed"})
	assertEnumSetValid(t, "domain_org.OrganizationalChangeStatus", domain_org.OrganizationalChangeStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_org.OrganizationStatus", domain_org.OrganizationStatus("").Values(),
		[]string{objects.ObjectStatusActive, "conceptual", "inactive", objects.ObjectStatusOriginated, "suspended"})
	assertEnumSetValid(t, "domain_org.PartnershipStatus", domain_org.PartnershipStatus("").Values(),
		[]string{"approved", objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, objects.ObjectStatusOriginated, "proposed"})
	assertEnumSetValid(t, "domain_org.StakeholderProfileStatus", domain_org.StakeholderProfileStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", objects.ObjectStatusDraft, "error", objects.ObjectStatusOriginated})
	assertEnumSetValid(t, "domain_org.WorkstreamTransitionStatus", domain_org.WorkstreamTransitionStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "complete", "conceptual", "error", objects.ObjectStatusOriginated, "planned"})

	orgs := domain_org.AllOrganizationStatuses()
	orgs[0] = domain_org.OrganizationStatus("mutated")
	assert.Equal(t, domain_org.OrganizationStatusActive, domain_org.AllOrganizationStatuses()[0])

	assertAliasTypeIdentity(t, domain_org.CorporateInitiativeStatusApproved, corporate_initiative.StatusApproved)
	assertAliasTypeIdentity(t, domain_org.DepartmentStatusImplemented, department.StatusImplemented)
	assertAliasTypeIdentity(t, domain_org.DivisionStatusActive, division.StatusActive)
	assertAliasTypeIdentity(t, domain_org.DomainRegistryStatusDeprecated, domain_registry.StatusDeprecated)
	assertAliasTypeIdentity(t, domain_org.ImportantDateStatusPassed, important_date.StatusPassed)
	assertAliasTypeIdentity(t, domain_org.OrganizationalChangeStatusInProgress, organizational_change.StatusInProgress)
	assertAliasTypeIdentity(t, domain_org.OrganizationStatusActive, organization.StatusActive)
	assertAliasTypeIdentity(t, domain_org.PartnershipStatusProposed, partnership.StatusProposed)
	assertAliasTypeIdentity(t, domain_org.StakeholderProfileStatusDraft, stakeholder_profile.StatusDraft)
	assertAliasTypeIdentity(t, domain_org.WorkstreamTransitionStatusPlanned, workstream_transition.StatusPlanned)
}

// TestDomainEnumConsolidation_NegativeAdversarialBoundary verifies fail-closed rejection of
// invalid or crafted enum strings and proves the AST guard rejects upward shared_* or base_object imports.
func TestDomainEnumConsolidation_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	invalidInputs := []string{
		"",
		" ",
		"ACTIVE",
		"Draft",
		"p0",
		"unknown",
		"corrupted_status",
		"active; DROP TABLE objects;",
		"../shared_accounts",
	}

	for _, bad := range invalidInputs {
		assert.False(t, domain_kernel.Plane(bad).IsValid(), "Plane(%q) must fail closed", bad)
		assert.False(t, domain_kernel.PriorityTier(bad).IsValid(), "PriorityTier(%q) must fail closed", bad)
		assert.False(t, domain_kernel.SourceType(bad).IsValid(), "SourceType(%q) must fail closed", bad)
		assert.False(t, domain_kernel.AccountStatus(bad).IsValid(), "AccountStatus(%q) must fail closed", bad)
		assert.False(t, domain_kernel.QASuccessStatus(bad).IsValid(), "QASuccessStatus(%q) must fail closed", bad)
		assert.False(t, domain_kernel.ZqkSessionStatus(bad).IsValid(), "ZqkSessionStatus(%q) must fail closed", bad)
		assert.False(t, domain_platform.AuditStatus(bad).IsValid(), "AuditStatus(%q) must fail closed", bad)
		assert.False(t, domain_platform.PolicyStatus(bad).IsValid(), "PolicyStatus(%q) must fail closed", bad)
		assert.False(t, domain_platform.RuleStatus(bad).IsValid(), "RuleStatus(%q) must fail closed", bad)
		assert.False(t, domain_platform.SchedulerJobStatus(bad).IsValid(), "SchedulerJobStatus(%q) must fail closed", bad)
	}
	assertDomainAgentNegativeBoundary(t, invalidInputs)
	assertDomainGovernanceNegativeBoundary(t, invalidInputs)
	assertDomainOrgNegativeBoundary(t, invalidInputs)
	assertDomainDeliveryNegativeBoundary(t, invalidInputs)

	syntheticSharedImport := []byte(`package domain_kernel

import (
	shared_foo "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_foo"
)

type FooStatus = shared_foo.Status
`)
	err := checkDomainEnumSourceAST("domain_kernel/synthetic_shared.go", syntheticSharedImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_kernel")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")

	syntheticBaseImport := []byte(`package domain_platform

import (
	base "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_object"
)

var _ = base.PlaneDraft
`)
	err = checkDomainEnumSourceAST("domain_platform/synthetic_base.go", syntheticBaseImport)
	require.Error(t, err, "AST guard must reject upward base_object import from domain_platform")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")

	syntheticAliasDecl := []byte(`package domain_kernel

type AliasPlane = string
`)
	err = checkDomainEnumSourceAST("domain_kernel/synthetic_alias.go", syntheticAliasDecl)
	require.Error(t, err, "AST guard must reject non-concrete type alias definitions in domain packages")
	assert.Contains(t, err.Error(), "must be a concrete definition")

	for _, retiredPkg := range []string{
		"shared_accounts",
		"shared_qa_success",
		"shared_policies",
		"shared_zqk_sessions",
		"shared_agent_tasks",
		"shared_personas",
		"shared_roles",
		"shared_teams",
		"shared_decisions",
		"shared_doc_entries",
		"shared_glossary_terms",
		"shared_lifecycles",
		"shared_questions",
		"shared_vocabulary_schemes",
		"shared_organizations",
		"shared_departments",
		"shared_domain_registries",
		"shared_workstream_transitions",
		"shared_releases",
		"shared_pipelines",
		"shared_technical_debts",
		"shared_workflows",
	} {
		syntheticRetiredCaller := []byte(fmt.Sprintf(`package caller

import (
	_ %q
)
`, legacyEnumImportPrefix+retiredPkg))
		retiredErr := checkRetiredSharedImportsAST("pkg/caller/synthetic_retired.go", syntheticRetiredCaller)
		require.Error(t, retiredErr, "retired import guard must reject %s", retiredPkg)
		assert.Contains(t, retiredErr.Error(), "forbidden retired shared enum import")
	}
}

// TestDomainEnumConsolidation_Wave2F_DomainInfra enforces the Three-Fold Proof for
// Wave 2F: concrete domain_infra ownership, direct per-kind alias identity across all 25
// consolidated infrastructure/platform groups, and fail-closed adversarial boundaries.
func TestDomainEnumConsolidation_Wave2F_DomainInfra(t *testing.T) {
	t.Parallel()

	t.Run("StaticFloor", func(t *testing.T) {
		t.Parallel()
		checked, err := checkDomainEnumDirectoryAST("domain_infra")
		require.NoError(t, err, "domain_infra must own concrete enums with zero legacy imports")
		assert.GreaterOrEqual(t, checked, 2, "expected domain_infra split across core and runtime enum files")
	})

	t.Run("OperationalProof", func(t *testing.T) {
		t.Parallel()
		assertWave2FDomainInfraAliasIdentity(t)
		assertWave2FDomainInfraDefensiveCopies(t)
	})

	t.Run("NegativeAdversarialBoundary", func(t *testing.T) {
		t.Parallel()
		assertWave2FDomainInfraNegativeBoundary(t)
	})
}

func assertWave2FDomainInfraAliasIdentity(t *testing.T) {
	t.Helper()
	assertAliasTypeIdentity(t, domain_infra.TDEEnvelopeStatusApproved, tde_envelope.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.AuditEventAggregationStatusAggregated, audit_event_aggregation.StatusAggregated)
	assertAliasTypeIdentity(t, domain_infra.AuthStrategyStatusActive, auth_strategy.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.BucketingStrategyStatusActive, bucketing_strategy.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.CertificateStatusApproved, certificate.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.ChangeJournalEntryStatusAggregated, change_journal_entry.StatusAggregated)
	assertAliasTypeIdentity(t, domain_infra.ContextRefreshScheduleStatusApproved, context_refresh_schedule.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.DisplayStatusRendered, display.StatusRendered)
	assertAliasTypeIdentity(t, domain_infra.ExtensibleObjectStatusApproved, extensible_object.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.IntegrityManifestStatusApproved, integrity_manifest.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.KeystoreEntryStatusActive, keystore_entry.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.KindSynonymStatusActive, kind_synonym.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.MCPBuiltInToolStatusActive, mcp_built_in_tool.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.MCPSpecStatusActive, mcp_spec.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.MetadataPackageStatusApproved, metadata_package.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.MetricStatusApproved, base_metric.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.MetricStatusApproved, metrics.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.NamespaceRegistryStatusActive, namespace_registry.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.NamespaceStatusActive, namespace.StatusActive)
	assertAliasTypeIdentity(t, domain_infra.ObjectSpecStatusApproved, object_spec.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.RemoteKernelStatusApproved, remote_kernel.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.ResolverStatusApproved, resolver.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.RiskBlockerStatusOpen, risk_blockers.StatusOpen)
	assertAliasTypeIdentity(t, domain_infra.SchedulerHandlerBindingStatusApproved, scheduler_handler_binding.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.TemplateStatusApproved, template.StatusApproved)
	assertAliasTypeIdentity(t, domain_infra.WatchdogRegistrationStatusApproved, watchdog_registration.StatusApproved)
}

func assertWave2FDomainInfraDefensiveCopies(t *testing.T) {
	t.Helper()
	assertEnumSetValid(t, "domain_infra.KeystoreEntryStatus", domain_infra.KeystoreEntryStatus("").Values(),
		[]string{objects.ObjectStatusActive, objects.ObjectStatusArchived, "conceptual", "error", objects.ObjectStatusOriginated, "revoked"})
	assertEnumSetValid(t, "domain_infra.RiskBlockerStatus", domain_infra.RiskBlockerStatus("").Values(),
		[]string{objects.ObjectStatusArchived, "conceptual", "error", "implemented", objects.ObjectStatusInProgress, "open", objects.ObjectStatusOriginated, "proposed"})

	copied := domain_infra.MetricStatus("").Values()
	require.NotEmpty(t, copied)
	copied[0] = domain_infra.MetricStatus("mutated")
	assert.Equal(t, domain_infra.MetricStatusActive, domain_infra.MetricStatus("").Values()[0])
}

func assertWave2FDomainInfraNegativeBoundary(t *testing.T) {
	t.Helper()
	for _, bad := range []string{"", " ", "ACTIVE", "unknown_infra_status", "open; DROP TABLE objects;"} {
		assert.False(t, domain_infra.TDEEnvelopeStatus(bad).IsValid())
		assert.False(t, domain_infra.AuditEventAggregationStatus(bad).IsValid())
		assert.False(t, domain_infra.AuthStrategyStatus(bad).IsValid())
		assert.False(t, domain_infra.BucketingStrategyStatus(bad).IsValid())
		assert.False(t, domain_infra.CertificateStatus(bad).IsValid())
		assert.False(t, domain_infra.ChangeJournalEntryStatus(bad).IsValid())
		assert.False(t, domain_infra.ContextRefreshScheduleStatus(bad).IsValid())
		assert.False(t, domain_infra.DisplayStatus(bad).IsValid())
		assert.False(t, domain_infra.ExtensibleObjectStatus(bad).IsValid())
		assert.False(t, domain_infra.IntegrityManifestStatus(bad).IsValid())
		assert.False(t, domain_infra.KeystoreEntryStatus(bad).IsValid())
		assert.False(t, domain_infra.KindSynonymStatus(bad).IsValid())
		assert.False(t, domain_infra.MCPBuiltInToolStatus(bad).IsValid())
		assert.False(t, domain_infra.MCPSpecStatus(bad).IsValid())
		assert.False(t, domain_infra.MetadataPackageStatus(bad).IsValid())
		assert.False(t, domain_infra.MetricStatus(bad).IsValid())
		assert.False(t, domain_infra.NamespaceRegistryStatus(bad).IsValid())
		assert.False(t, domain_infra.NamespaceStatus(bad).IsValid())
		assert.False(t, domain_infra.ObjectSpecStatus(bad).IsValid())
		assert.False(t, domain_infra.RemoteKernelStatus(bad).IsValid())
		assert.False(t, domain_infra.ResolverStatus(bad).IsValid())
		assert.False(t, domain_infra.RiskBlockerStatus(bad).IsValid())
		assert.False(t, domain_infra.SchedulerHandlerBindingStatus(bad).IsValid())
		assert.False(t, domain_infra.TemplateStatus(bad).IsValid())
		assert.False(t, domain_infra.WatchdogRegistrationStatus(bad).IsValid())
	}

	syntheticInfraImport := []byte(`package domain_infra

import (
	shared_metrics "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_metrics"
)

type MetricStatus = shared_metrics.Status
`)
	err := checkDomainEnumSourceAST("domain_infra/synthetic_shared.go", syntheticInfraImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_infra")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")

	for _, retiredPkg := range []string{
		"shared__internal_tde_envelopes",
		"shared_keystore_entries",
		"shared_metrics",
		"shared_risk_blockers",
		"shared_watchdog_registrations",
	} {
		syntheticRetiredCaller := []byte(fmt.Sprintf(`package caller

import (
	_ %q
)
`, legacyEnumImportPrefix+retiredPkg))
		retiredErr := checkRetiredSharedImportsAST("pkg/caller/synthetic_wave2f_retired.go", syntheticRetiredCaller)
		require.Error(t, retiredErr, "retired import guard must reject %s", retiredPkg)
		assert.Contains(t, retiredErr.Error(), "forbidden retired shared enum import")
	}
}

func assertDomainDeliveryNegativeBoundary(t *testing.T, invalidInputs []string) {
	t.Helper()

	for _, bad := range invalidInputs {
		assert.False(t, domain_delivery.CodeReferenceStatus(bad).IsValid(), "CodeReferenceStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.ComponentStatus(bad).IsValid(), "ComponentStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.ImportTrackingStatus(bad).IsValid(), "ImportTrackingStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.PipelineDefinitionStatus(bad).IsValid(), "PipelineDefinitionStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.PipelineExecutionStatus(bad).IsValid(), "PipelineExecutionStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.PipelineStatus(bad).IsValid(), "PipelineStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.ReleaseStatus(bad).IsValid(), "ReleaseStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.RollbackReportStatus(bad).IsValid(), "RollbackReportStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.ScenarioStatus(bad).IsValid(), "ScenarioStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.TechnicalDebtStatus(bad).IsValid(), "TechnicalDebtStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.TechnicalSpecStatus(bad).IsValid(), "TechnicalSpecStatus(%q) must fail closed", bad)
		assert.False(t, domain_delivery.WorkflowStatus(bad).IsValid(), "WorkflowStatus(%q) must fail closed", bad)
	}

	syntheticDeliverySharedImport := []byte(`package domain_delivery

import (
	shared_rels "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_releases"
)

type ReleaseStatus = shared_rels.Status
`)
	err := checkDomainEnumSourceAST("domain_delivery/synthetic_shared.go", syntheticDeliverySharedImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_delivery")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")
}

func assertDomainGovernanceNegativeBoundary(t *testing.T, invalidInputs []string) {
	t.Helper()

	for _, bad := range invalidInputs {
		assert.False(t, domain_governance.AutoFixRuleStatus(bad).IsValid(), "AutoFixRuleStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.DecisionStatus(bad).IsValid(), "DecisionStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.DocEntryStatus(bad).IsValid(), "DocEntryStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.EvolutionManagementStatus(bad).IsValid(), "EvolutionManagementStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.GlossaryTermRelationStatus(bad).IsValid(), "GlossaryTermRelationStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.GlossaryTermStatus(bad).IsValid(), "GlossaryTermStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.ImpactAnalysisStatus(bad).IsValid(), "ImpactAnalysisStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.LifecycleStatus(bad).IsValid(), "LifecycleStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.MaturationReportStatus(bad).IsValid(), "MaturationReportStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.QuestionStatus(bad).IsValid(), "QuestionStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.TestCommandRuleStatus(bad).IsValid(), "TestCommandRuleStatus(%q) must fail closed", bad)
		assert.False(t, domain_governance.VocabularySchemeStatus(bad).IsValid(), "VocabularySchemeStatus(%q) must fail closed", bad)
	}

	syntheticGovernanceSharedImport := []byte(`package domain_governance

import (
	shared_dec "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_decisions"
)

type DecisionStatus = shared_dec.Status
`)
	err := checkDomainEnumSourceAST("domain_governance/synthetic_shared.go", syntheticGovernanceSharedImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_governance")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")
}

func assertDomainAgentNegativeBoundary(t *testing.T, invalidInputs []string) {
	t.Helper()

	for _, bad := range invalidInputs {
		assert.False(t, domain_agent.AgentArchitectureStatus(bad).IsValid(), "AgentArchitectureStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.AgentFeedStatus(bad).IsValid(), "AgentFeedStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.AgentOnboardingPreparationStatus(bad).IsValid(), "AgentOnboardingPreparationStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.AgentSkillStatus(bad).IsValid(), "AgentSkillStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.AgentTaskStatus(bad).IsValid(), "AgentTaskStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.PersonaStatus(bad).IsValid(), "PersonaStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.PromptTemplateStatus(bad).IsValid(), "PromptTemplateStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.RoleStatus(bad).IsValid(), "RoleStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.TeamConfigurationStatus(bad).IsValid(), "TeamConfigurationStatus(%q) must fail closed", bad)
		assert.False(t, domain_agent.TeamStatus(bad).IsValid(), "TeamStatus(%q) must fail closed", bad)
	}

	syntheticAgentSharedImport := []byte(`package domain_agent

import (
	shared_tasks "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_agent_tasks"
)

type AgentTaskStatus = shared_tasks.Status
`)
	err := checkDomainEnumSourceAST("domain_agent/synthetic_shared.go", syntheticAgentSharedImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_agent")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")
}

func assertDomainOrgNegativeBoundary(t *testing.T, invalidInputs []string) {
	t.Helper()

	for _, bad := range invalidInputs {
		assert.False(t, domain_org.CorporateInitiativeStatus(bad).IsValid(), "CorporateInitiativeStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.DepartmentStatus(bad).IsValid(), "DepartmentStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.DivisionStatus(bad).IsValid(), "DivisionStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.DomainRegistryStatus(bad).IsValid(), "DomainRegistryStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.ImportantDateStatus(bad).IsValid(), "ImportantDateStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.OrganizationalChangeStatus(bad).IsValid(), "OrganizationalChangeStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.OrganizationStatus(bad).IsValid(), "OrganizationStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.PartnershipStatus(bad).IsValid(), "PartnershipStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.StakeholderProfileStatus(bad).IsValid(), "StakeholderProfileStatus(%q) must fail closed", bad)
		assert.False(t, domain_org.WorkstreamTransitionStatus(bad).IsValid(), "WorkstreamTransitionStatus(%q) must fail closed", bad)
	}

	syntheticOrgSharedImport := []byte(`package domain_org

import (
	shared_orgs "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/shared_organizations"
)

type OrganizationStatus = shared_orgs.Status
`)
	err := checkDomainEnumSourceAST("domain_org/synthetic_shared.go", syntheticOrgSharedImport)
	require.Error(t, err, "AST guard must reject upward shared_* import from domain_org")
	assert.Contains(t, err.Error(), "forbidden legacy micro-package import")
}
