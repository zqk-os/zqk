// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testkit_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const wave1SleepTotalCeiling = 45

type wave1SleepBudget struct {
	pkgRelPath string
	maxSleeps  int
}

var wave1PackageSleepBudgets = []wave1SleepBudget{
	{pkgRelPath: "pkg/goroutinelabels", maxSleeps: 0},
	{pkgRelPath: "pkg/shockwave", maxSleeps: 0},
	{pkgRelPath: "pkg/ambient", maxSleeps: 2},
	{pkgRelPath: "pkg/coordination", maxSleeps: 0},
	{pkgRelPath: "pkg/concurrency", maxSleeps: 9},
	{pkgRelPath: "cmd/zqk/callback", maxSleeps: 1},
}

type sleepCallSite struct {
	file string
	line int
}

func countTimeSleepCallsInFile(filePath string) ([]sleepCallSite, error) {
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filePath, err)
	}

	fset := token.NewFileSet()
	fileNode, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}

	timeAliases := collectTimeImportAliases(fileNode)
	if len(timeAliases) == 0 {
		return nil, nil
	}

	var sites []sleepCallSite
	ast.Inspect(fileNode, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "Sleep" {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if timeAliases[ident.Name] {
			pos := fset.Position(call.Pos())
			sites = append(sites, sleepCallSite{file: filePath, line: pos.Line})
		}
		return true
	})

	return sites, nil
}

func collectTimeImportAliases(fileNode *ast.File) map[string]bool {
	aliases := make(map[string]bool)
	for _, imp := range fileNode.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			aliases["time"] = true
			continue
		}
		if imp.Name.Name != "_" && imp.Name.Name != "." {
			aliases[imp.Name.Name] = true
		}
	}
	return aliases
}

func countTimeSleepCallsInDir(dir string) ([]sleepCallSite, error) {
	var allSites []sleepCallSite
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		sites, parseErr := countTimeSleepCallsInFile(path)
		if parseErr != nil {
			return parseErr
		}
		allSites = append(allSites, sites...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return allSites, nil
}

func evaluateWave1SleepBudget(rootDir string, budgets []wave1SleepBudget) (int, []string, error) {
	total := 0
	var violations []string
	for _, b := range budgets {
		pkgDir := filepath.Join(rootDir, filepath.FromSlash(b.pkgRelPath))
		sites, err := countTimeSleepCallsInDir(pkgDir)
		if err != nil {
			return 0, nil, fmt.Errorf("audit %s: %w", b.pkgRelPath, err)
		}
		total += len(sites)
		if len(sites) > b.maxSleeps {
			violations = append(violations, fmt.Sprintf(
				"%s has %d time.Sleep calls in *_test.go (budget <= %d)",
				b.pkgRelPath, len(sites), b.maxSleeps,
			))
		}
	}
	if total > wave1SleepTotalCeiling {
		violations = append(violations, fmt.Sprintf(
			"wave 1 total time.Sleep calls %d exceeds ceiling %d",
			total, wave1SleepTotalCeiling,
		))
	}
	return total, violations, nil
}

// TestWave1DeterministicSyncSleepBudget enforces the F-TST-011 Wave 1 static floor
// across the 6 concurrency and event packages using Go AST inspection.
func TestWave1DeterministicSyncSleepBudget(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	total, violations, err := evaluateWave1SleepBudget(repoRoot, wave1PackageSleepBudgets)
	require.NoError(t, err)
	assert.Empty(t, violations, "unbudgeted time.Sleep synchronization calls detected in Wave 1 packages")
	assert.LessOrEqual(t, total, wave1SleepTotalCeiling, "total Wave 1 time.Sleep calls must remain <= %d", wave1SleepTotalCeiling)
}

// TestWave1DeterministicSyncSleepBudget_RejectsUnbudgetedSleep verifies the negative adversarial
// boundary: introducing an unbudgeted time.Sleep (direct or aliased import) fails closed.
func TestWave1DeterministicSyncSleepBudget_RejectsUnbudgetedSleep(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	pkgDir := filepath.Join(tmpRoot, "pkg", "synthetic")
	require.NoError(t, fileutil.EnsureDir(pkgDir))

	syntheticTest := `package synthetic

import (
	"testing"
	"time"
	clock "time"
)

func TestSyntheticSleepSync(t *testing.T) {
	time.Sleep(10 * time.Millisecond)
	clock.Sleep(5 * time.Millisecond)
}
`
	testFile := filepath.Join(pkgDir, "synthetic_test.go")
	require.NoError(t, fileutil.WriteStandardFile(testFile, []byte(syntheticTest)))

	budgets := []wave1SleepBudget{
		{pkgRelPath: "pkg/synthetic", maxSleeps: 1},
	}

	total, violations, err := evaluateWave1SleepBudget(tmpRoot, budgets)
	require.NoError(t, err)
	assert.Equal(t, 2, total, "AST counter must detect both direct and aliased time.Sleep calls")
	require.Len(t, violations, 1, "budget guard must reject unbudgeted time.Sleep addition")
	assert.Contains(t, violations[0], "pkg/synthetic has 2 time.Sleep calls")
}
