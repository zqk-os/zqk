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

	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/context_refresh_schedule"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/mcp_built_in_tool"
	"github.com/zqk-os/zqk/packs/agent/bldr_enum_v1/mcp_spec"
	"github.com/zqk-os/zqk/packs/display/bldr_enum_v1/display"
	"github.com/zqk-os/zqk/packs/metric/bldr_enum_v1/metadata_package"
	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/qa_success"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/account"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/accounts"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event_aggregation"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/auth_strategy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_metric"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/bucketing_strategy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/certificate"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/change_journal_entry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_platform"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/extensible_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/integrity_manifest"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/keystore_entry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/kind_synonym"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/metrics"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/namespace"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/namespace_registry"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/object_spec"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/policy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/remote_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/resolver"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/risk_blockers"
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
	legacyEnumImportPrefix        = "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/"
	maxEnumMicroPackageDirCount   = 99
	maxSharedMicroPackageDirCount = 44
	forbiddenSharedImportSegment  = "pkg/specbuilder/bldr_enum_v1/shared_"
	forbiddenBaseImportSegment    = "pkg/specbuilder/bldr_enum_v1/base_object"
)

var prunedZeroCallerMicroPackages = []string{
	"shared__internal_tde_envelopes",
	"shared_accounts",
	"shared_api_specs",
	"shared_audit",
	"shared_audit_event_aggregations",
	"shared_auth_strategies",
	"shared_brands",
	"shared_bucketing_strategies",
	"shared_certificates",
	"shared_change_journal",
	"shared_change_journal_entries",
	"shared_context_refresh_schedules",
	"shared_convergence_sessions",
	"shared_displays",
	"shared_extensible_objects",
	"shared_integrity_manifests",
	"shared_keystore",
	"shared_keystore_entries",
	"shared_kind_synonyms",
	"shared_libraries",
	"shared_mcp_built_in_tools",
	"shared_mcp_specs",
	"shared_metadata_packages",
	"shared_metrics",
	"shared_namespace_registries",
	"shared_namespaces",
	"shared_object_specs",
	"shared_policies",
	"shared_qa_success",
	"shared_remote_kernels",
	"shared_resolvers",
	"shared_risk_blockers",
	"shared_rules",
	"shared_scheduler_handler_bindings",
	"shared_scheduler_jobs",
	"shared_shockwave_routers",
	"shared_templates",
	"shared_tests",
	"shared_validation_rules",
	"shared_watchdog_registrations",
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

// TestDomainEnumConsolidation_StaticFloor verifies that domain_kernel, domain_platform,
// and domain_infra own concrete enum definitions with zero legacy shared_* or base_object imports,
// and that bldr_enum_v1 directory counts satisfy the Wave 2F pruning ceilings (<= 99 total, <= 44 shared_*).
func TestDomainEnumConsolidation_StaticFloor(t *testing.T) {
	t.Parallel()

	for _, domainDir := range []string{"domain_kernel", "domain_platform", "domain_infra"} {
		checked, err := checkDomainEnumDirectoryAST(domainDir)
		require.NoError(t, err, "domain package %s must own concrete enums with zero legacy imports", domainDir)
		assert.GreaterOrEqual(t, checked, 1, "expected at least one Go source file in %s", domainDir)
	}

	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	dirCount := 0
	sharedDirCount := 0
	for _, entry := range entries {
		if entry.IsDir() {
			dirCount++
			if strings.HasPrefix(entry.Name(), "shared_") {
				sharedDirCount++
			}
		}
	}
	assert.LessOrEqual(t, dirCount, maxEnumMicroPackageDirCount,
		"bldr_enum_v1 directory count must be <= %d after Wave 2F shim retirement (got %d)",
		maxEnumMicroPackageDirCount, dirCount)
	assert.LessOrEqual(t, sharedDirCount, maxSharedMicroPackageDirCount,
		"bldr_enum_v1 shared_* directory count must be <= %d after Wave 2F shim retirement (got %d)",
		maxSharedMicroPackageDirCount, sharedDirCount)

	require.Len(t, prunedZeroCallerMicroPackages, 41, "expected 41 retired shared_* packages tracked")
	for _, pruned := range prunedZeroCallerMicroPackages {
		assert.False(t, fileutil.Exists(pruned), "retired micro-package %s must not exist", pruned)
	}
}

// TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide scans every Go file under
// pkg/, cmd/, and packs/ to verify zero imports of any of the 16 retired shared_* packages.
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

	for _, retiredPkg := range []string{"shared_accounts", "shared_qa_success", "shared_policies", "shared_zqk_sessions"} {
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
