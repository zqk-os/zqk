package bldr_enum_v1_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/packs/qa/bldr_enum_v1/qa_success"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/account"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/accounts"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit_event"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/base_object"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_platform"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/policy"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/rule"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/scheduler_job"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/zqk_session"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	legacyEnumImportPrefix       = "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/"
	maxEnumMicroPackageDirCount  = 130
	forbiddenSharedImportSegment = "pkg/specbuilder/bldr_enum_v1/shared_"
	forbiddenBaseImportSegment   = "pkg/specbuilder/bldr_enum_v1/base_object"
)

var prunedZeroCallerMicroPackages = []string{
	"shared_api_specs",
	"shared_brands",
	"shared_change_journal",
	"shared_convergence_sessions",
	"shared_keystore",
	"shared_libraries",
	"shared_shockwave_routers",
	"shared_tests",
	"shared_validation_rules",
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

// TestDomainEnumConsolidation_StaticFloor verifies that domain_kernel and domain_platform
// own concrete enum definitions with zero legacy shared_* or base_object imports, and that
// the bldr_enum_v1 directory count satisfies the Wave 1 pruning ceiling (<= 130).
func TestDomainEnumConsolidation_StaticFloor(t *testing.T) {
	t.Parallel()

	for _, domainDir := range []string{"domain_kernel", "domain_platform"} {
		checked, err := checkDomainEnumDirectoryAST(domainDir)
		require.NoError(t, err, "domain package %s must own concrete enums with zero legacy imports", domainDir)
		assert.GreaterOrEqual(t, checked, 1, "expected at least one Go source file in %s", domainDir)
	}

	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	dirCount := 0
	for _, entry := range entries {
		if entry.IsDir() {
			dirCount++
		}
	}
	assert.LessOrEqual(t, dirCount, maxEnumMicroPackageDirCount,
		"bldr_enum_v1 directory count must be <= %d after pruning zero-caller micro-packages (got %d)",
		maxEnumMicroPackageDirCount, dirCount)

	for _, pruned := range prunedZeroCallerMicroPackages {
		assert.False(t, fileutil.Exists(pruned), "pruned zero-caller micro-package %s must not exist", pruned)
	}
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
}
