package vet

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const msgUnmanagedTestSubprocess = "unmanaged %s.%s invocation in test file; prefer testkit.ManagedCommand to guarantee process group isolation and cleanup"

// walkTestFileCallExprsWithCache traverses test files in the configured scan dirs and passes each CallExpr to visitor.
func walkTestFileCallExprsWithCache(root string, cfg *GatesConfig, cache *RepoScanCache, visitor func(fset *token.FileSet, rel string, call *ast.CallExpr, ident *ast.Ident, sel *ast.SelectorExpr) []Finding) ([]Finding, error) {
	dirs := testHygieneScanDirs(cfg)
	files, err := cachedCollectGoFiles(root, dirs, cache)
	if err != nil {
		return nil, err
	}
	return walkTestFileCallExprsFilesWithCache(root, files, cfg, cache, visitor)
}

func testHygieneScanDirs(cfg *GatesConfig) []string {
	if cfg != nil && len(cfg.Hygiene.GoScanDirs) > 0 {
		return cfg.Hygiene.GoScanDirs
	}
	return []string{"pkg", "cmd"}
}

func walkTestFileCallExprsFilesWithCache(root string, files []string, cfg *GatesConfig, cache *RepoScanCache, visitor func(fset *token.FileSet, rel string, call *ast.CallExpr, ident *ast.Ident, sel *ast.SelectorExpr) []Finding) ([]Finding, error) {
	var findings []Finding
	dirs := testHygieneScanDirs(cfg)

	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, "_test.go") || !matchesScanDirs(rel, dirs) {
			continue
		}
		absPath := filepath.Join(root, filepath.FromSlash(rel))
		if appledouble.SkipPathInTreeWalk(absPath) {
			continue
		}
		info, statErr := fileutil.Lstat(absPath)
		if statErr != nil || info == nil || !info.Mode().IsRegular() {
			logging.LogSwallowedError(statErr)
			continue
		}

		fset, node, _, parseErr := cachedParseGoFile(root, rel, 0, cache)
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
			continue
		}

		ast.Inspect(node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if items := visitor(fset, rel, call, ident, sel); len(items) > 0 {
				findings = append(findings, items...)
			}
			return true
		})
	}

	return findings, nil
}

// CheckTestSubprocessHygiene scans Go test source files (*_test.go) for unmanaged exec.Command
// invocations that lack context deadlines or process group lifecycle management.
// (TDE-F-TST-ORPHANED-PROCESS-LEAK / CRIT-TST-SUBPROCESS-STATIC-GUARD).
func CheckTestSubprocessHygiene(root string, cfg *GatesConfig) ([]Finding, error) {
	return checkTestSubprocessHygieneWithCache(root, cfg, nil)
}

func checkTestSubprocessHygieneWithCache(root string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	return walkTestFileCallExprsWithCache(root, cfg, cache, visitTestSubprocessCallExpr)
}

func checkTestSubprocessHygieneFilesWithCache(root string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	return walkTestFileCallExprsFilesWithCache(root, files, cfg, cache, visitTestSubprocessCallExpr)
}

func visitTestSubprocessCallExpr(fset *token.FileSet, rel string, call *ast.CallExpr, ident *ast.Ident, sel *ast.SelectorExpr) []Finding {
	if (ident.Name == "exec" || ident.Name == "__exec") && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext") {
		pos := fset.Position(call.Pos())
		return []Finding{{
			CheckID:  "hygiene/unmanaged_test_exec",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     rel,
			Line:     pos.Line,
			Message:  fmt.Sprintf(msgUnmanagedTestSubprocess, ident.Name, sel.Sel.Name),
		}}
	}
	if ident.Name == "os" && sel.Sel.Name == "StartProcess" {
		pos := fset.Position(call.Pos())
		return []Finding{{
			CheckID:  "hygiene/unmanaged_test_exec",
			Suite:    "hygiene",
			Severity: SeverityError,
			File:     rel,
			Line:     pos.Line,
			Message:  fmt.Sprintf(msgUnmanagedTestSubprocess, ident.Name, sel.Sel.Name),
		}}
	}
	return nil
}

// CheckTestFileutilHygiene scans Go test source files (*_test.go) for raw os.*
// file operations that bypass pkg/utils/fileutil consistency.
func CheckTestFileutilHygiene(root string, cfg *GatesConfig) ([]Finding, error) {
	return checkTestFileutilHygieneWithCache(root, cfg, nil)
}

func checkTestFileutilHygieneWithCache(root string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	return walkTestFileCallExprsWithCache(root, cfg, cache, visitTestFileutilCallExpr)
}

func checkTestFileutilHygieneFilesWithCache(root string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	return walkTestFileCallExprsFilesWithCache(root, files, cfg, cache, visitTestFileutilCallExpr)
}

func visitTestFileutilCallExpr(fset *token.FileSet, rel string, call *ast.CallExpr, ident *ast.Ident, sel *ast.SelectorExpr) []Finding {
	if ident.Name == "os" {
		switch sel.Sel.Name {
		case "ReadFile", "WriteFile", "Open", "OpenFile", "RemoveAll":
			pos := fset.Position(call.Pos())
			return []Finding{{
				CheckID:  "hygiene/unmanaged_test_fileutil",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Line:     pos.Line,
				Message: fmt.Sprintf("raw os.%s invocation in test file; prefer pkg/utils/fileutil.%s for filesystem consistency",
					sel.Sel.Name, sel.Sel.Name),
			}}
		}
	}
	return nil
}
