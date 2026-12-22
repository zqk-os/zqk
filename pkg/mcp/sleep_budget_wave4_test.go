package mcp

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
	wave4MaxMCPSleepBudget  = 6
	wave4RequirementCeiling = 12
)

type wave4SleepHit struct {
	File string
	Line int
	Expr string
}

type wave4SleepAuditReport struct {
	Hits       []wave4SleepHit
	TotalCount int
	Violations []string
}

func scanWave4TestDirForTimeSleeps(dir string) ([]wave4SleepHit, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}

	var hits []wave4SleepHit
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		fileHits, parseErr := scanWave4GoFileForTimeSleeps(fset, fullPath)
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

func scanWave4GoFileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave4SleepHit, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filePath, err)
	}
	parsed, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}

	timeAliases, dotImported := collectWave4TimeImports(parsed)
	if len(timeAliases) == 0 && !dotImported {
		return nil, nil
	}

	var hits []wave4SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchWave4TimeSleepExpr(call.Fun, timeAliases, dotImported); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave4SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func collectWave4TimeImports(parsed *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImported := false
	for _, imp := range parsed.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			aliases["time"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			dotImported = true
		case "_":
			// Blank import cannot invoke time.Sleep.
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImported
}

func matchWave4TimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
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

func auditWave4MCPSleepBudget(root, relDir string, maxBudget int) (wave4SleepAuditReport, error) {
	dir := filepath.Join(root, filepath.FromSlash(relDir))
	hits, err := scanWave4TestDirForTimeSleeps(dir)
	if err != nil {
		return wave4SleepAuditReport{}, err
	}
	report := wave4SleepAuditReport{
		Hits:       hits,
		TotalCount: len(hits),
	}
	if report.TotalCount > maxBudget {
		report.Violations = append(report.Violations, formatWave4SleepViolation(root, relDir, hits, maxBudget))
	}
	return report, nil
}

func formatWave4SleepViolation(root, relDir string, hits []wave4SleepHit, maxBudget int) string {
	locs := make([]string, 0, len(hits))
	for _, h := range hits {
		rel, err := filepath.Rel(root, h.File)
		if err != nil {
			rel = h.File
		}
		locs = append(locs, fmt.Sprintf("%s:%d (%s)", filepath.ToSlash(rel), h.Line, h.Expr))
	}
	return fmt.Sprintf("%s has %d time.Sleep call(s), exceeding Wave 4 budget %d: [%s]",
		relDir, len(hits), maxBudget, strings.Join(locs, ", "))
}

func assertWave4SyntheticSleepRegression(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "synthetic_mcp")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package syntheticmcp

import (
	"testing"
	"time"
	clk "time"
	. "time"
)

func TestSyntheticSleepRegression(t *testing.T) {
	time.Sleep(time.Millisecond)
	clk.Sleep(clk.Millisecond)
	Sleep(Millisecond)
}
`
	fixturePath := filepath.Join(pkgDir, "regression_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	report, err := auditWave4MCPSleepBudget(tmpRoot, "pkg/synthetic_mcp", 2)
	require.NoError(t, err)
	require.Equal(t, 3, report.TotalCount)
	require.Len(t, report.Violations, 1)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "pkg/synthetic_mcp/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic_mcp/regression_test.go:12 (clk.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic_mcp/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "exceeding Wave 4 budget 2")
}

func assertWave4IgnoresNonTimeSleep(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "clean_mcp")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package cleanmcp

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

	report, err := auditWave4MCPSleepBudget(tmpRoot, "pkg/clean_mcp", 0)
	require.NoError(t, err)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

// TestMCPSleepBudget_Wave4 enforces the F-TST-011 Wave 4 static floor across pkg/mcp/*_test.go
// and verifies negative adversarial boundaries fail closed on synthetic time.Sleep regressions.
func TestMCPSleepBudget_Wave4(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	t.Run("static_floor_pkg_mcp_sleep_budget", func(t *testing.T) {
		t.Parallel()
		require.LessOrEqual(t, wave4MaxMCPSleepBudget, wave4RequirementCeiling)

		report, auditErr := auditWave4MCPSleepBudget(repoRoot, "pkg/mcp", wave4MaxMCPSleepBudget)
		require.NoError(t, auditErr)
		t.Logf("Wave 4 pkg/mcp sleep audit = %d (tight cap %d, requirement ceiling %d)",
			report.TotalCount, wave4MaxMCPSleepBudget, wave4RequirementCeiling)
		require.Empty(t, report.Violations, "Wave 4 pkg/mcp time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.LessOrEqual(t, report.TotalCount, wave4MaxMCPSleepBudget)
	})

	t.Run("negative_boundary_rejects_synthetic_sleep_regression", func(t *testing.T) {
		t.Parallel()
		assertWave4SyntheticSleepRegression(t)
	})

	t.Run("negative_boundary_ignores_string_literals_and_non_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave4IgnoresNonTimeSleep(t)
	})
}
