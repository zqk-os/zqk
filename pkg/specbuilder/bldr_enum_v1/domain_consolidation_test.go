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

	"github.com/zqk-os/zqk/packs/display/bldr_enum_v1/component"
	"github.com/zqk-os/zqk/packs/library/bldr_enum_v1/technical_spec"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline_definition"
	"github.com/zqk-os/zqk/packs/pipeline/bldr_enum_v1/pipeline_execution"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/code_reference"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/qa_success"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/scenario"
	"github.com/zqk-os/zqk/packs/release/bldr_enum_v1/release"
	"github.com/zqk-os/zqk/packs/vocabulary/bldr_enum_v1/import_tracking"
	"github.com/zqk-os/zqk/packs/work/bldr_enum_v1/technical_debt"
	"github.com/zqk-os/zqk/packs/workflow/bldr_enum_v1/workflow"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/account"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/accounts"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_platform"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/pipeline_definitions"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/policy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/rollback_report"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/rule"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/scheduler_job"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/zqk_session"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	legacyEnumImportPrefix            = "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/"
	maxEnumMicroPackageDirCount       = 112
	maxSharedEnumMicroPackageDirCount = 57
	forbiddenSharedImportSegment      = "pkg/specbuilder/bldr_enum_v1/shared_"
	forbiddenBaseImportSegment        = "pkg/specbuilder/bldr_enum_v1/base_object"
)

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
	"shared_accounts",
	"shared_api_specs",
	"shared_audit",
	"shared_brands",
	"shared_change_journal",
	"shared_code_references",
	"shared_components",
	"shared_convergence_sessions",
	"shared_import_trackings",
	"shared_keystore",
	"shared_libraries",
	"shared_pipeline_definitions",
	"shared_pipeline_executions",
	"shared_pipelines",
	"shared_policies",
	"shared_qa_success",
	"shared_releases",
	"shared_rollback_reports",
	"shared_rules",
	"shared_scenarios",
	"shared_scheduler_jobs",
	"shared_shockwave_routers",
	"shared_technical_debts",
	"shared_technical_specs",
	"shared_tests",
	"shared_validation_rules",
	"shared_workflows",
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
// and domain_delivery own concrete enum definitions with zero legacy shared_* or base_object imports,
// and that the bldr_enum_v1 directory count satisfies the Wave 2E pruning ceilings (<= 112 total, <= 57 shared_*).
func TestDomainEnumConsolidation_StaticFloor(t *testing.T) {
	t.Parallel()

	for _, domainDir := range []string{"domain_kernel", "domain_platform", "domain_delivery"} {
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
		"bldr_enum_v1 directory count must be <= %d after Wave 2E delivery/pipeline consolidation (got %d)",
		maxEnumMicroPackageDirCount, dirCount)
	assert.LessOrEqual(t, sharedDirCount, maxSharedEnumMicroPackageDirCount,
		"bldr_enum_v1 shared_* directory count must be <= %d after Wave 2E delivery/pipeline consolidation (got %d)",
		maxSharedEnumMicroPackageDirCount, sharedDirCount)

	require.Len(t, prunedZeroCallerMicroPackages, 28, "expected 28 retired shared_* packages tracked")
	for _, pruned := range prunedZeroCallerMicroPackages {
		assert.False(t, fileutil.Exists(pruned), "retired micro-package %s must not exist", pruned)
	}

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
// pkg/, cmd/, and packs/ to verify zero imports of any of the 28 retired shared_* packages.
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
