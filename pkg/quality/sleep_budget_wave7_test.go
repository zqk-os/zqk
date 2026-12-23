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
	wave7MaxCombinedSleepBudget = 0
	wave7ADRRelPath             = "docs/architecture/ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE7.md"
	wave7ArchIndexPath          = "docs/architecture/INDEX.md"
	wave7ArchReadmePath         = "docs/architecture/README.md"
	wave7CEFInventoryRel        = "docs/quality/cef-follow-up-v0.15.md"
)

type wave7SleepPackageBudget struct {
	RelDir      string
	Max         int
	ExcludeDirs []string
}

type wave7SleepHit struct {
	File string
	Line int
	Expr string
}

type wave7SleepAuditReport struct {
	PerPackage map[string][]wave7SleepHit
	TotalCount int
	Violations []string
}

func wave7DefaultBudgets() []wave7SleepPackageBudget {
	return []wave7SleepPackageBudget{
		{RelDir: "pkg/cli", Max: 0, ExcludeDirs: []string{"bldr_cli_cmd_v1"}},
		{RelDir: "cmd/zqk/automation", Max: 0},
		{RelDir: "cmd/zqk/agent", Max: 0},
		{RelDir: "pkg/observer", Max: 0},
		{RelDir: "pkg/daemon", Max: 0},
		{RelDir: "pkg/workflow", Max: 0},
		{RelDir: "pkg/tpm", Max: 0},
		{RelDir: "pkg/lifecycle", Max: 0},
		{RelDir: "pkg/interactive", Max: 0},
		{RelDir: "pkg/cleanup", Max: 0},
		{RelDir: "pkg/ambience", Max: 0},
		{RelDir: "pkg/adapters", Max: 0},
	}
}

func scanWave7TreeForTimeSleeps(rootDir string, excludeDirs []string) ([]wave7SleepHit, error) {
	excluded := make(map[string]bool, len(excludeDirs)+1)
	excluded["testdata"] = true
	for _, d := range excludeDirs {
		excluded[d] = true
	}

	var hits []wave7SleepHit
	fset := token.NewFileSet()
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != rootDir && excluded[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		fileHits, parseErr := scanWave7GoFileForTimeSleeps(fset, path)
		if parseErr != nil {
			return parseErr
		}
		hits = append(hits, fileHits...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", rootDir, err)
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].File != hits[j].File {
			return hits[i].File < hits[j].File
		}
		return hits[i].Line < hits[j].Line
	})
	return hits, nil
}

func scanWave7GoFileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave7SleepHit, error) {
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

	var hits []wave7SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchWave7TimeSleepExpr(call.Fun, timeAliases, dotImportedTime); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave7SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func matchWave7TimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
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

func auditWave7SleepBudget(root string, budgets []wave7SleepPackageBudget, combinedMax int) (wave7SleepAuditReport, error) {
	report := wave7SleepAuditReport{
		PerPackage: make(map[string][]wave7SleepHit, len(budgets)),
	}
	for _, b := range budgets {
		dir := filepath.Join(root, filepath.FromSlash(b.RelDir))
		hits, err := scanWave7TreeForTimeSleeps(dir, b.ExcludeDirs)
		if err != nil {
			return report, err
		}
		report.PerPackage[b.RelDir] = hits
		report.TotalCount += len(hits)
		if len(hits) > b.Max {
			report.Violations = append(report.Violations, formatWave7SleepBudgetViolation(root, b.RelDir, hits, b.Max))
		}
	}
	if report.TotalCount > combinedMax {
		report.Violations = append(report.Violations,
			fmt.Sprintf("combined Wave 7 time.Sleep count %d exceeds budget %d", report.TotalCount, combinedMax))
	}
	return report, nil
}

func formatWave7SleepBudgetViolation(root, relDir string, hits []wave7SleepHit, capLimit int) string {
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

func validateWave7ADRDocs(root string) error {
	adrFile := filepath.Join(root, filepath.FromSlash(wave7ADRRelPath))
	adrBytes, err := fileutil.ReadFile(adrFile)
	if err != nil {
		return fmt.Errorf("missing required Wave 7 ADR %s: %w", wave7ADRRelPath, err)
	}
	if strings.TrimSpace(string(adrBytes)) == "" {
		return fmt.Errorf("Wave 7 ADR %s must not be empty", wave7ADRRelPath)
	}

	checks := []struct {
		relPath string
		needle  string
	}{
		{relPath: wave7ArchIndexPath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE7.md"},
		{relPath: wave7ArchReadmePath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE7.md"},
		{relPath: wave7CEFInventoryRel, needle: "ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE7.md"},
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

func assertWave7SyntheticRegressions(t *testing.T) {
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

	budgets := []wave7SleepPackageBudget{{RelDir: "pkg/synthetic", Max: 0}}
	report, auditErr := auditWave7SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	require.Equal(t, 3, report.TotalCount)
	require.NotEmpty(t, report.Violations)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:12 (tm.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "combined Wave 7 time.Sleep count 3 exceeds budget 0")
}

func assertWave7IgnoresNonTimeSleepAndExclusions(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "cli")
	excludedDir := filepath.Join(pkgDir, "bldr_cli_cmd_v1")
	require.NoError(t, fileutil.MkdirAll(excludedDir, paths.DirPerm755))

	cleanFixture := `package cli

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
	excludedFixture := `package bldr

import (
	"testing"
	"time"
)

func TestExcludedGeneratedBuilder(t *testing.T) {
	time.Sleep(time.Millisecond)
}
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(pkgDir, "clean_test.go"), []byte(cleanFixture), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(excludedDir, "excluded_test.go"), []byte(excludedFixture), paths.FilePerm644))

	budgets := []wave7SleepPackageBudget{{RelDir: "pkg/cli", Max: 0, ExcludeDirs: []string{"bldr_cli_cmd_v1"}}}
	report, auditErr := auditWave7SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, auditErr)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

func assertWave7ADRDocumentationContract(t *testing.T, repoRoot string) {
	t.Helper()
	require.NoError(t, validateWave7ADRDocs(repoRoot))

	// Negative adversarial boundary: missing ADR in synthetic repo root fails closed.
	emptyRoot := t.TempDir()
	err := validateWave7ADRDocs(emptyRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), wave7ADRRelPath)
}

func TestRuntimeAndCLISleepBudget_Wave7(t *testing.T) {
	t.Parallel()

	repoRoot := qualityRepoRoot(t)

	t.Run("static_floor_wave7_packages", func(t *testing.T) {
		t.Parallel()
		budgets := wave7DefaultBudgets()
		report, auditErr := auditWave7SleepBudget(repoRoot, budgets, wave7MaxCombinedSleepBudget)
		require.NoError(t, auditErr)
		for _, b := range budgets {
			t.Logf("Wave 7 sleep audit: %s = %d (cap %d)", b.RelDir, len(report.PerPackage[b.RelDir]), b.Max)
		}
		t.Logf("Wave 7 sleep audit combined = %d (cap %d)", report.TotalCount, wave7MaxCombinedSleepBudget)
		require.Empty(t, report.Violations, "Wave 7 time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.LessOrEqual(t, report.TotalCount, wave7MaxCombinedSleepBudget)
	})

	t.Run("negative_boundary_rejects_direct_aliased_and_dot_imported_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave7SyntheticRegressions(t)
	})

	t.Run("negative_boundary_ignores_non_time_sleep_and_excluded_subtrees", func(t *testing.T) {
		t.Parallel()
		assertWave7IgnoresNonTimeSleepAndExclusions(t)
	})

	t.Run("adr_documentation_contract", func(t *testing.T) {
		t.Parallel()
		assertWave7ADRDocumentationContract(t, repoRoot)
	})
}
