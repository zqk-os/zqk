package quality

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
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
	wave6MaxCombinedSleepBudget = 2
	wave6ADRRelPath             = "docs/architecture/ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE6.md"
	wave6ArchIndexPath          = "docs/architecture/INDEX.md"
	wave6ArchReadmePath         = "docs/architecture/README.md"
	wave6CEFInventoryRel        = "docs/quality/cef-follow-up-v0.15.md"
)

type wave6SleepPackageBudget struct {
	RelDir string
	Max    int
}

type wave6SleepHit struct {
	File string
	Line int
	Expr string
}

type wave6SleepAuditReport struct {
	PerPackage map[string][]wave6SleepHit
	TotalCount int
	Violations []string
}

func wave6DefaultBudgets() []wave6SleepPackageBudget {
	return []wave6SleepPackageBudget{
		{RelDir: "pkg/storage", Max: 2},
		{RelDir: "pkg/objects", Max: 0},
		{RelDir: "pkg/concurrency", Max: 0},
		{RelDir: "pkg/testkit", Max: 0},
		{RelDir: "pkg/testing", Max: 0},
		{RelDir: "pkg/metrics", Max: 0},
		{RelDir: "pkg/dispatch", Max: 0},
		{RelDir: "pkg/batchaf", Max: 0},
		{RelDir: "pkg/diagnostics", Max: 0},
	}
}

func scanWave6TreeForTimeSleeps(dir string) ([]wave6SleepHit, error) {
	var hits []wave6SleepHit
	fset := token.NewFileSet()
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		fileHits, parseErr := scanWave6FileForTimeSleeps(fset, path)
		if parseErr != nil {
			return parseErr
		}
		hits = append(hits, fileHits...)
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, walkErr)
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].File != hits[j].File {
			return hits[i].File < hits[j].File
		}
		return hits[i].Line < hits[j].Line
	})
	return hits, nil
}

func scanWave6FileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave6SleepHit, error) {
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

	var hits []wave6SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchWave6TimeSleepExpr(call.Fun, timeAliases, dotImportedTime); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave6SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func matchWave6TimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
	switch fn := fun.(type) {
	case *ast.SelectorExpr:
		ident, ok := fn.X.(*ast.Ident)
		if ok && timeAliases[ident.Name] && fn.Sel != nil && fn.Sel.Name == "Sleep" {
			return ident.Name + ".Sleep", true
		}
	case *ast.Ident:
		if dotImported && fn.Name == "Sleep" {
			return "Sleep", true
		}
	}
	return "", false
}

func auditWave6SleepBudget(root string, budgets []wave6SleepPackageBudget, combinedMax int) (wave6SleepAuditReport, error) {
	report := wave6SleepAuditReport{
		PerPackage: make(map[string][]wave6SleepHit, len(budgets)),
	}
	for _, b := range budgets {
		dir := filepath.Join(root, filepath.FromSlash(b.RelDir))
		hits, err := scanWave6TreeForTimeSleeps(dir)
		if err != nil {
			return report, err
		}
		report.PerPackage[b.RelDir] = hits
		report.TotalCount += len(hits)
		if len(hits) > b.Max {
			report.Violations = append(report.Violations, formatWave6SleepViolation(root, b.RelDir, hits, b.Max))
		}
	}
	if report.TotalCount > combinedMax {
		report.Violations = append(report.Violations,
			fmt.Sprintf("combined Wave 6 time.Sleep count %d exceeds budget %d", report.TotalCount, combinedMax))
	}
	return report, nil
}

func formatWave6SleepViolation(root, relDir string, hits []wave6SleepHit, capLimit int) string {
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

func validateWave6ADRDocs(root string) error {
	adrFile := filepath.Join(root, filepath.FromSlash(wave6ADRRelPath))
	adrBytes, err := fileutil.ReadFile(adrFile)
	if err != nil {
		return fmt.Errorf("missing required Wave 6 ADR %s: %w", wave6ADRRelPath, err)
	}
	if strings.TrimSpace(string(adrBytes)) == "" {
		return fmt.Errorf("Wave 6 ADR %s must not be empty", wave6ADRRelPath)
	}

	checks := []struct {
		relPath string
		needle  string
	}{
		{relPath: wave6ArchIndexPath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE6.md"},
		{relPath: wave6ArchReadmePath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE6.md"},
		{relPath: wave6CEFInventoryRel, needle: "ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE6.md"},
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

func assertWave6SyntheticRegressions(t *testing.T) {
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

func TestSyntheticWave6Regressions(t *testing.T) {
	time.Sleep(time.Millisecond)
	tm.Sleep(tm.Millisecond)
	Sleep(Millisecond)
}
`
	fixturePath := filepath.Join(pkgDir, "regression_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave6SleepPackageBudget{{RelDir: "pkg/synthetic", Max: 0}}
	report, auditErr := auditWave6SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	require.Equal(t, 3, report.TotalCount)
	require.NotEmpty(t, report.Violations)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:12 (tm.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "combined Wave 6 time.Sleep count 3 exceeds budget 0")
}

func assertWave6IgnoresNonTimeSleep(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "clean")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package clean

import "testing"

type fakeClock struct{}

func (fakeClock) Sleep() {}

func Sleep() {}

func TestCleanWave6Fixture(t *testing.T) {
	_ = "time.Sleep(10 * time.Millisecond)"
	Sleep()
	var fc fakeClock
	fc.Sleep()
}
`
	fixturePath := filepath.Join(pkgDir, "clean_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave6SleepPackageBudget{{RelDir: "pkg/clean", Max: 0}}
	report, auditErr := auditWave6SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

func TestCoreRuntimeSleepBudget_Wave6(t *testing.T) {
	t.Parallel()

	repoRoot := qualityRepoRoot(t)

	t.Run("static_floor_wave6_packages", func(t *testing.T) {
		t.Parallel()
		budgets := wave6DefaultBudgets()

		report, auditErr := auditWave6SleepBudget(repoRoot, budgets, wave6MaxCombinedSleepBudget)
		require.NoError(t, auditErr)
		for _, b := range budgets {
			t.Logf("Wave 6 sleep audit: %s = %d (cap %d)", b.RelDir, len(report.PerPackage[b.RelDir]), b.Max)
		}
		t.Logf("Wave 6 sleep audit combined = %d (cap %d)", report.TotalCount, wave6MaxCombinedSleepBudget)
		require.Empty(t, report.Violations, "Wave 6 time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.LessOrEqual(t, report.TotalCount, wave6MaxCombinedSleepBudget)
	})

	t.Run("negative_boundary_rejects_direct_aliased_and_dot_imported_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave6SyntheticRegressions(t)
	})

	t.Run("negative_boundary_ignores_string_literals_and_non_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave6IgnoresNonTimeSleep(t)
	})

	t.Run("adr_documentation_contract", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, validateWave6ADRDocs(repoRoot))

		emptyRoot := t.TempDir()
		err := validateWave6ADRDocs(emptyRoot)
		require.Error(t, err)
		assert.Contains(t, err.Error(), wave6ADRRelPath)
	})
}
