package validation

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	wave3MaxCombinedSleepBudget = 8
	wave3RequirementCeiling     = 25
)

type wave3SleepPackageBudget struct {
	RelDir string
	Max    int
}

type wave3SleepHit struct {
	File string
	Line int
	Expr string
}

type wave3SleepAuditReport struct {
	PerPackage map[string][]wave3SleepHit
	TotalCount int
	Violations []string
}

func wave3DefaultBudgets() []wave3SleepPackageBudget {
	return []wave3SleepPackageBudget{
		{RelDir: "pkg/scheduler", Max: 4},
		{RelDir: "pkg/scheduler/transceiver", Max: 1},
		{RelDir: "pkg/validation", Max: 2},
		{RelDir: "cmd/zqk/utility", Max: 1},
	}
}

func scanTestDirForTimeSleeps(dir string) ([]wave3SleepHit, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}

	var hits []wave3SleepHit
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		fileHits, err := scanGoFileForTimeSleeps(fset, fullPath)
		if err != nil {
			return nil, err
		}
		hits = append(hits, fileHits...)
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].File != hits[j].File {
			return hits[i].File < hits[j].File
		}
		return hits[i].Line < hits[j].Line
	})
	return hits, nil
}

func scanGoFileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave3SleepHit, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filePath, err)
	}
	parsed, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}

	timeAliases := make(map[string]bool)
	dotImportedTime := false
	for _, imp := range parsed.Imports {
		importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			timeAliases["time"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			dotImportedTime = true
		case "_":
			// blank import cannot invoke time.Sleep
		default:
			timeAliases[imp.Name.Name] = true
		}
	}

	if len(timeAliases) == 0 && !dotImportedTime {
		return nil, nil
	}

	var hits []wave3SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchTimeSleepExpr(call.Fun, timeAliases, dotImportedTime); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave3SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func matchTimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
	switch fn := fun.(type) {
	case *ast.SelectorExpr:
		ident, ok := fn.X.(*ast.Ident)
		if ok && timeAliases[ident.Name] && fn.Sel.Name == "Sleep" {
			return ident.Name + ".Sleep", true
		}
	case *ast.Ident:
		if dotImported && fn.Name == "Sleep" {
			return "Sleep", true
		}
	}
	return "", false
}

func auditWave3SleepBudget(root string, budgets []wave3SleepPackageBudget, combinedMax int) (wave3SleepAuditReport, error) {
	report := wave3SleepAuditReport{
		PerPackage: make(map[string][]wave3SleepHit, len(budgets)),
	}
	for _, b := range budgets {
		dir := filepath.Join(root, filepath.FromSlash(b.RelDir))
		hits, err := scanTestDirForTimeSleeps(dir)
		if err != nil {
			return report, err
		}
		report.PerPackage[b.RelDir] = hits
		report.TotalCount += len(hits)
		if len(hits) > b.Max {
			report.Violations = append(report.Violations, formatSleepBudgetViolation(root, b.RelDir, hits, b.Max))
		}
	}
	if report.TotalCount > combinedMax {
		report.Violations = append(report.Violations,
			fmt.Sprintf("combined Wave 3 time.Sleep count %d exceeds budget %d", report.TotalCount, combinedMax))
	}
	return report, nil
}

func formatSleepBudgetViolation(root, relDir string, hits []wave3SleepHit, capLimit int) string {
	locs := make([]string, 0, len(hits))
	for _, h := range hits {
		rel, err := filepath.Rel(root, h.File)
		if err != nil {
			rel = h.File
		}
		locs = append(locs, fmt.Sprintf("%s:%d (%s)", filepath.ToSlash(rel), h.Line, h.Expr))
	}
	return fmt.Sprintf("%s has %d time.Sleep call(s), exceeding cap %d: [%s]",
		relDir, len(hits), capLimit, strings.Join(locs, ", "))
}

const (
	wave3ADRRelPath      = "docs/architecture/ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md"
	wave3ArchIndexPath   = "docs/architecture/INDEX.md"
	wave3ArchReadmePath  = "docs/architecture/README.md"
	wave3CEFInventoryRel = "docs/quality/cef-follow-up-v0.15.md"
)

func validateWave3ADRDocs(root string) error {
	adrFile := filepath.Join(root, filepath.FromSlash(wave3ADRRelPath))
	adrBytes, err := fileutil.ReadFile(adrFile)
	if err != nil {
		return fmt.Errorf("missing required Wave 3 ADR %s: %w", wave3ADRRelPath, err)
	}
	if strings.TrimSpace(string(adrBytes)) == "" {
		return fmt.Errorf("Wave 3 ADR %s must not be empty", wave3ADRRelPath)
	}

	checks := []struct {
		relPath string
		needle  string
	}{
		{relPath: wave3ArchIndexPath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md"},
		{relPath: wave3ArchReadmePath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md"},
		{relPath: wave3CEFInventoryRel, needle: "ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE3.md"},
	}
	for _, chk := range checks {
		data, readErr := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(chk.relPath)))
		if readErr != nil {
			return fmt.Errorf("read %s: %w", chk.relPath, readErr)
		}
		if !strings.Contains(string(data), chk.needle) {
			return fmt.Errorf("%s must register %s", chk.relPath, chk.needle)
		}
	}
	return nil
}

func assertWave3ADRDocumentationContract(t *testing.T, repoRoot string) {
	t.Helper()
	require.NoError(t, validateWave3ADRDocs(repoRoot))

	// Negative adversarial boundary: missing ADR in synthetic repo root fails closed.
	emptyRoot := t.TempDir()
	err := validateWave3ADRDocs(emptyRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), wave3ADRRelPath)
}

func assertWave3SyntheticRegressions(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "synthetic")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package synthetic

import (
	"testing"
	"time"
	tm "time"
	. "time"
)

func TestSyntheticRegressions(t *testing.T) {
	time.Sleep(time.Millisecond)
	tm.Sleep(tm.Millisecond)
	Sleep(Millisecond)
}
`
	fixturePath := filepath.Join(pkgDir, "regression_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave3SleepPackageBudget{{RelDir: "pkg/synthetic", Max: 0}}
	report, auditErr := auditWave3SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	require.Equal(t, 3, report.TotalCount)
	require.NotEmpty(t, report.Violations)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:12 (tm.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "combined Wave 3 time.Sleep count 3 exceeds budget 0")
}

func assertWave3IgnoresNonTimeSleep(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "clean")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package clean

import "testing"

type fakeClock struct{}

func (fakeClock) Sleep() {}

func Sleep() {}

func TestCleanFixture(t *testing.T) {
	_ = "time.Sleep(10 * time.Millisecond)"
	Sleep()
	var fc fakeClock
	fc.Sleep()
}
`
	fixturePath := filepath.Join(pkgDir, "clean_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave3SleepPackageBudget{{RelDir: "pkg/clean", Max: 0}}
	report, auditErr := auditWave3SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

func TestWave3DeterministicSyncSleepBudget(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	t.Run("static_floor_wave3_packages", func(t *testing.T) {
		t.Parallel()
		budgets := wave3DefaultBudgets()
		require.LessOrEqual(t, wave3MaxCombinedSleepBudget, wave3RequirementCeiling)

		report, auditErr := auditWave3SleepBudget(repoRoot, budgets, wave3MaxCombinedSleepBudget)
		require.NoError(t, auditErr)
		for _, b := range budgets {
			t.Logf("Wave 3 sleep audit: %s = %d (cap %d)", b.RelDir, len(report.PerPackage[b.RelDir]), b.Max)
		}
		t.Logf("Wave 3 sleep audit combined = %d (cap %d, ceiling %d)",
			report.TotalCount, wave3MaxCombinedSleepBudget, wave3RequirementCeiling)
		require.Empty(t, report.Violations, "Wave 3 time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.LessOrEqual(t, report.TotalCount, wave3MaxCombinedSleepBudget)
	})

	t.Run("negative_boundary_rejects_direct_aliased_and_dot_imported_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave3SyntheticRegressions(t)
	})

	t.Run("negative_boundary_ignores_string_literals_and_non_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave3IgnoresNonTimeSleep(t)
	})

	t.Run("adr_documentation_contract", func(t *testing.T) {
		t.Parallel()
		assertWave3ADRDocumentationContract(t, repoRoot)
	})
}
