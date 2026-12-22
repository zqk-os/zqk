package vet

import (
	"go/ast"
	"path/filepath"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckRawGoroutines scans Go source files for naked/unmanaged 'go' statements.
// Per repository concurrency policy (POL-CONCURRENCY), all asynchronous execution
// in production code must be managed via pkg/goroutinelabels (or goroutinelabels.Pool)
// to ensure traceability, panic handling, cancellation, and metrics.
func CheckRawGoroutines(projectRoot string, files []string, cfg *GatesConfig) ([]Finding, error) {
	return checkRawGoroutinesWithCache(projectRoot, files, cfg, nil)
}

func checkRawGoroutinesWithCache(projectRoot string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	var findings []Finding

	if len(files) == 0 {
		var err error
		files, err = cachedCollectGoFiles(projectRoot, cfg.Hygiene.GoScanDirs, cache)
		if err != nil {
			return nil, err
		}
	}

	exemptions := cfg.Hygiene.GoroutineExemptions
	if len(exemptions) == 0 {
		exemptions = []string{"*_test.go", "vendor/*", "pkg/goroutinelabels/*", "*/testdata/*"}
	}

	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, "_test.go") ||
			strings.HasPrefix(rel, "pkg/goroutinelabels/") ||
			strings.HasPrefix(rel, "vendor/") ||
			strings.Contains(rel, "/testdata/") ||
			strings.HasPrefix(rel, "testdata/") ||
			isPathExempt(rel, exemptions) {
			continue
		}

		src, err := cachedReadFile(projectRoot, rel, cache)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return nil, err
		}

		if isGeneratedCode(src) {
			continue
		}

		fset, node, _, err := cachedParseGoFile(projectRoot, rel, 0, cache)
		if err != nil {
			// Skip files that fail parsing (e.g. invalid syntax during draft editing)
			continue
		}

		ast.Inspect(node, func(n ast.Node) bool {
			goStmt, ok := n.(*ast.GoStmt)
			if !ok {
				return true
			}

			pos := fset.Position(goStmt.Pos())
			findings = append(findings, Finding{
				CheckID:  "hygiene/raw_goroutine",
				Suite:    "hygiene",
				Severity: SeverityError,
				File:     rel,
				Line:     pos.Line,
				Message:  "naked goroutine statement 'go ...' prohibited; use goroutinelabels.NewGoroutine(\"<name>\", \"<purpose>\").StartSimple(...) or goroutinelabels.Pool for managed concurrency (POL-CONCURRENCY)",
			})
			return true
		})
	}

	return findings, nil
}
