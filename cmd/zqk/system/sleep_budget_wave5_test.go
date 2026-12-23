package system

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
	wave5MaxCombinedSleepBudget = 0
	wave5RequirementCeiling     = 12
)

type wave5SleepPackageBudget struct {
	RelDir string
	Max    int
}

type wave5SleepHit struct {
	File string
	Line int
	Expr string
}

type wave5SleepAuditReport struct {
	PerPackage map[string][]wave5SleepHit
	TotalCount int
	Violations []string
}

func wave5DefaultBudgets() []wave5SleepPackageBudget {
	return []wave5SleepPackageBudget{
		{RelDir: "cmd/zqk/system", Max: 0},
		{RelDir: "cmd/zqk/scheduler", Max: 0},
	}
}

func scanWave5TestDirForTimeSleeps(dir string) ([]wave5SleepHit, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}

	var hits []wave5SleepHit
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		fileHits, parseErr := scanWave5GoFileForTimeSleeps(fset, fullPath)
		if parseErr != nil {
			return nil, parseErr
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

func scanWave5GoFileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave5SleepHit, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filePath, err)
	}
	parsed, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}

	timeAliases, dotImportedTime := extractWave5TimeImports(parsed)
	if len(timeAliases) == 0 && !dotImportedTime {
		return nil, nil
	}

	var hits []wave5SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchWave5TimeSleepExpr(call.Fun, timeAliases, dotImportedTime); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave5SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func extractWave5TimeImports(parsed *ast.File) (map[string]bool, bool) {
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
	return timeAliases, dotImportedTime
}

func matchWave5TimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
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

func auditWave5SleepBudget(root string, budgets []wave5SleepPackageBudget, combinedMax int) (wave5SleepAuditReport, error) {
	report := wave5SleepAuditReport{
		PerPackage: make(map[string][]wave5SleepHit, len(budgets)),
	}
	for _, b := range budgets {
		dir := filepath.Join(root, filepath.FromSlash(b.RelDir))
		hits, err := scanWave5TestDirForTimeSleeps(dir)
		if err != nil {
			return report, err
		}
		report.PerPackage[b.RelDir] = hits
		report.TotalCount += len(hits)
		if len(hits) > b.Max {
			report.Violations = append(report.Violations, formatWave5SleepBudgetViolation(root, b.RelDir, hits, b.Max))
		}
	}
	if report.TotalCount > combinedMax {
		report.Violations = append(report.Violations,
			fmt.Sprintf("combined Wave 5 time.Sleep count %d exceeds budget %d", report.TotalCount, combinedMax))
	}
	return report, nil
}

func formatWave5SleepBudgetViolation(root, relDir string, hits []wave5SleepHit, capLimit int) string {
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

func assertWave5SyntheticRegressions(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "cmd", "synthetic")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package synthetic

import (
	"testing"
	"time"
	tm "time"
	. "time"
)

func TestSyntheticSleepRegressions(t *testing.T) {
	time.Sleep(time.Millisecond)
	tm.Sleep(tm.Millisecond)
	Sleep(Millisecond)
}
`
	fixturePath := filepath.Join(pkgDir, "regression_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave5SleepPackageBudget{{RelDir: "cmd/synthetic", Max: 0}}
	report, auditErr := auditWave5SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	require.Equal(t, 3, report.TotalCount)
	require.NotEmpty(t, report.Violations)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "cmd/synthetic/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "cmd/synthetic/regression_test.go:12 (tm.Sleep)")
	assert.Contains(t, joined, "cmd/synthetic/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "combined Wave 5 time.Sleep count 3 exceeds budget 0")
}

func assertWave5IgnoresNonTimeSleep(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "cmd", "clean")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package clean

import "testing"

type fakeClock struct{}

func (fakeClock) Sleep() {}

func Sleep() {}

func TestCleanFixture(t *testing.T) {
	msg := "time.Sleep(10 * time.Millisecond)"
	if len(msg) == 0 {
		t.Fatal("empty")
	}
	Sleep()
	var fc fakeClock
	fc.Sleep()
}
`
	fixturePath := filepath.Join(pkgDir, "clean_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave5SleepPackageBudget{{RelDir: "cmd/clean", Max: 0}}
	report, auditErr := auditWave5SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

// TestSystemAndSchedulerSleepBudget_Wave5 enforces the F-TST-011 Wave 5 static floor
// across cmd/zqk/system and cmd/zqk/scheduler test suites using Go AST inspection.
func TestSystemAndSchedulerSleepBudget_Wave5(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)

	t.Run("static_floor_system_and_scheduler", func(t *testing.T) {
		t.Parallel()
		budgets := wave5DefaultBudgets()
		require.LessOrEqual(t, wave5MaxCombinedSleepBudget, wave5RequirementCeiling)

		report, auditErr := auditWave5SleepBudget(repoRoot, budgets, wave5MaxCombinedSleepBudget)
		require.NoError(t, auditErr)
		for _, b := range budgets {
			t.Logf("Wave 5 sleep audit: %s = %d (cap %d)", b.RelDir, len(report.PerPackage[b.RelDir]), b.Max)
		}
		t.Logf("Wave 5 sleep audit combined = %d (cap %d, ceiling %d)",
			report.TotalCount, wave5MaxCombinedSleepBudget, wave5RequirementCeiling)
		require.Empty(t, report.Violations, "Wave 5 time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.LessOrEqual(t, report.TotalCount, wave5MaxCombinedSleepBudget)
	})

	t.Run("negative_boundary_rejects_unbudgeted_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave5SyntheticRegressions(t)
	})

	t.Run("negative_boundary_ignores_string_literals_and_non_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave5IgnoresNonTimeSleep(t)
	})
}
