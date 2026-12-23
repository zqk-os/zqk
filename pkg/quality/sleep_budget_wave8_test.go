package quality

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
	wave8MaxCombinedSleepBudget = 0
	wave8ADRRelPath             = "docs/architecture/ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE8.md"
	wave8ArchIndexPath          = "docs/architecture/INDEX.md"
	wave8ArchReadmePath         = "docs/architecture/README.md"
	wave8CEFInventoryRel        = "docs/quality/cef-follow-up-v0.15.md"
)

type wave8SleepPackageBudget struct {
	RelDir string
	Max    int
}

type wave8SleepHit struct {
	File string
	Line int
	Expr string
}

type wave8SleepAuditReport struct {
	PerPackage map[string][]wave8SleepHit
	TotalCount int
	Violations []string
}

func wave8DefaultBudgets() []wave8SleepPackageBudget {
	pkgs := []string{
		"cmd/zqk/ambient",
		"cmd/zqk/app",
		"cmd/zqk/broker",
		"cmd/zqk/daemon",
		"cmd/zqk/feed",
		"cmd/zqk/mcp",
		"cmd/zqk/object",
		"cmd/zqk/query",
		"cmd/zqk/state",
		"cmd/zqk/test",
		"cmd/zqk/ui",
		"pkg/accumulator",
		"pkg/agentclaim",
		"pkg/agentfeed",
		"pkg/audit",
		"pkg/circuitbreaker",
		"pkg/eval",
		"pkg/events",
		"pkg/federation",
		"pkg/federation/meshbroker",
		"pkg/hivemind/indexer",
		"pkg/hivemind/sync",
		"pkg/infrastructure",
		"pkg/kernel/verification",
		"pkg/llm",
		"pkg/llm/semanticcache",
		"pkg/loader",
		"pkg/localci",
		"pkg/logging",
		"pkg/mcp/ideadapter",
		"pkg/mesh",
		"pkg/migration",
		"pkg/pipeline",
		"pkg/primaryorch",
		"pkg/relay",
		"pkg/scheduler/clusterstatus",
		"pkg/semantic",
		"pkg/service",
		"pkg/sessionpaging",
		"pkg/skills/breeding",
		"pkg/specbuilder/cli_builders",
		"pkg/specialization",
		"pkg/stampmemo",
		"pkg/supervision",
		"pkg/swarm",
		"pkg/systemcheck/snapshot",
		"pkg/tde",
		"pkg/telemetry",
		"pkg/testenvroot",
		"pkg/testpackageconcurrency",
		"pkg/testutil",
		"pkg/traversal",
		"pkg/verification",
		"pkg/zqkcli",
		"pkg/zqkdev",
		"pkg/zqksession",
	}
	budgets := make([]wave8SleepPackageBudget, 0, len(pkgs))
	for _, p := range pkgs {
		budgets = append(budgets, wave8SleepPackageBudget{RelDir: p, Max: 0})
	}
	return budgets
}

func scanWave8TestDirForTimeSleeps(dir string) ([]wave8SleepHit, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}

	var hits []wave8SleepHit
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		fileHits, parseErr := scanWave8GoFileForTimeSleeps(fset, fullPath)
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

func scanWave8GoFileForTimeSleeps(fset *token.FileSet, filePath string) ([]wave8SleepHit, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filePath, err)
	}
	parsed, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}

	timeAliases, dotImported := collectWave8TimeImports(parsed)
	if len(timeAliases) == 0 && !dotImported {
		return nil, nil
	}

	var hits []wave8SleepHit
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if expr, matched := matchWave8TimeSleepExpr(call.Fun, timeAliases, dotImported); matched {
			pos := fset.Position(call.Pos())
			hits = append(hits, wave8SleepHit{
				File: filePath,
				Line: pos.Line,
				Expr: expr,
			})
		}
		return true
	})
	return hits, nil
}

func collectWave8TimeImports(parsed *ast.File) (map[string]bool, bool) {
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

func matchWave8TimeSleepExpr(fun ast.Expr, timeAliases map[string]bool, dotImported bool) (string, bool) {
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

func auditWave8SleepBudget(root string, budgets []wave8SleepPackageBudget, combinedMax int) (wave8SleepAuditReport, error) {
	report := wave8SleepAuditReport{
		PerPackage: make(map[string][]wave8SleepHit, len(budgets)),
	}
	for _, b := range budgets {
		dir := filepath.Join(root, filepath.FromSlash(b.RelDir))
		hits, err := scanWave8TestDirForTimeSleeps(dir)
		if err != nil {
			return report, err
		}
		report.PerPackage[b.RelDir] = hits
		report.TotalCount += len(hits)
		if len(hits) > b.Max {
			report.Violations = append(report.Violations, formatWave8SleepViolation(root, b.RelDir, hits, b.Max))
		}
	}
	if report.TotalCount > combinedMax {
		report.Violations = append(report.Violations,
			fmt.Sprintf("combined Wave 8 time.Sleep count %d exceeds budget %d", report.TotalCount, combinedMax))
	}
	return report, nil
}

func formatWave8SleepViolation(root, relDir string, hits []wave8SleepHit, capLimit int) string {
	locs := make([]string, 0, len(hits))
	for _, h := range hits {
		rel, err := filepath.Rel(root, h.File)
		if err != nil {
			rel = h.File
		}
		locs = append(locs, fmt.Sprintf("%s:%d (%s)", filepath.ToSlash(rel), h.Line, h.Expr))
	}
	return fmt.Sprintf("%s has %d time.Sleep call(s), exceeding Wave 8 cap %d: [%s]",
		relDir, len(hits), capLimit, strings.Join(locs, ", "))
}

func validateWave8ADRDocs(root string) error {
	adrFile := filepath.Join(root, filepath.FromSlash(wave8ADRRelPath))
	adrBytes, err := fileutil.ReadFile(adrFile)
	if err != nil {
		return fmt.Errorf("missing required Wave 8 ADR %s: %w", wave8ADRRelPath, err)
	}
	if strings.TrimSpace(string(adrBytes)) == "" {
		return fmt.Errorf("Wave 8 ADR %s must not be empty", wave8ADRRelPath)
	}

	checks := []struct {
		relPath string
		needle  string
	}{
		{relPath: wave8ArchIndexPath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE8.md"},
		{relPath: wave8ArchReadmePath, needle: "./ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE8.md"},
		{relPath: wave8CEFInventoryRel, needle: "ADR_DETERMINISTIC_TEST_SYNCHRONIZATION_WAVE8.md"},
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

func assertWave8SyntheticRegressions(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "synthetic_wave8")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package syntheticwave8

import (
	"testing"
	"time"
	clk "time"
	. "time"
)

func TestSyntheticWave8Regression(t *testing.T) {
	time.Sleep(time.Millisecond)
	clk.Sleep(clk.Millisecond)
	Sleep(Millisecond)
}
`
	fixturePath := filepath.Join(pkgDir, "regression_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave8SleepPackageBudget{{RelDir: "pkg/synthetic_wave8", Max: 0}}
	report, err := auditWave8SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, err)
	require.Equal(t, 3, report.TotalCount)
	require.NotEmpty(t, report.Violations)

	joined := strings.Join(report.Violations, "\n")
	assert.Contains(t, joined, "pkg/synthetic_wave8/regression_test.go:11 (time.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic_wave8/regression_test.go:12 (clk.Sleep)")
	assert.Contains(t, joined, "pkg/synthetic_wave8/regression_test.go:13 (Sleep)")
	assert.Contains(t, joined, "combined Wave 8 time.Sleep count 3 exceeds budget 0")
}

func assertWave8IgnoresNonTimeSleep(t *testing.T) {
	t.Helper()
	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "clean_wave8")
	require.NoError(t, fileutil.MkdirAll(pkgDir, paths.DirPerm755))

	fixture := `package cleanwave8

import "testing"

type fakeClock struct{}

func (fakeClock) Sleep() {}

func Sleep() {}

func TestCleanWave8Fixture(t *testing.T) {
	_ = "time.Sleep(10 * time.Millisecond)"
	Sleep()
	var fc fakeClock
	fc.Sleep()
}
`
	fixturePath := filepath.Join(pkgDir, "clean_test.go")
	require.NoError(t, fileutil.WriteFile(fixturePath, []byte(fixture), paths.FilePerm644))

	budgets := []wave8SleepPackageBudget{{RelDir: "pkg/clean_wave8", Max: 0}}
	report, err := auditWave8SleepBudget(tmpRoot, budgets, 0)
	require.NoError(t, err)
	assert.Equal(t, 0, report.TotalCount)
	assert.Empty(t, report.Violations)
}

func assertWave8ADRDocumentationContract(t *testing.T, repoRoot string) {
	t.Helper()
	require.NoError(t, validateWave8ADRDocs(repoRoot))

	emptyRoot := t.TempDir()
	err := validateWave8ADRDocs(emptyRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), wave8ADRRelPath)
}

// TestWave8DeterministicSyncSleepBudget enforces the F-TST-011 Wave 8 Final static floor
// across all 56 long-tail Wave 8 packages and verifies fail-closed negative adversarial boundaries.
func TestWave8DeterministicSyncSleepBudget(t *testing.T) {
	t.Parallel()

	repoRoot := qualityRepoRoot(t)

	t.Run("static_floor_wave8_packages", func(t *testing.T) {
		t.Parallel()
		budgets := wave8DefaultBudgets()
		require.Len(t, budgets, 56)

		report, err := auditWave8SleepBudget(repoRoot, budgets, wave8MaxCombinedSleepBudget)
		require.NoError(t, err)
		t.Logf("Wave 8 sleep audit across %d packages = %d (cap %d)",
			len(budgets), report.TotalCount, wave8MaxCombinedSleepBudget)
		require.Empty(t, report.Violations, "Wave 8 time.Sleep budget exceeded:\n%s", strings.Join(report.Violations, "\n"))
		assert.Equal(t, 0, report.TotalCount)
	})

	t.Run("negative_boundary_rejects_direct_aliased_and_dot_imported_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave8SyntheticRegressions(t)
	})

	t.Run("negative_boundary_ignores_string_literals_and_non_time_sleep", func(t *testing.T) {
		t.Parallel()
		assertWave8IgnoresNonTimeSleep(t)
	})

	t.Run("adr_documentation_contract", func(t *testing.T) {
		t.Parallel()
		assertWave8ADRDocumentationContract(t, repoRoot)
	})
}
