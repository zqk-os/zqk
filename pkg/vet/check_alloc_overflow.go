package vet

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	checkIDAllocSizeOverflow = "hygiene/alloc_size_overflow"
	allocOverflowMessage     = "allocation size/capacity arithmetic in make() risks integer overflow (CodeQL go/allocation-size-overflow); prefer bytes.Buffer, slices.Clone + append, or maps.Clone"
)

// CheckAllocSizeOverflow scans Go source files for binary arithmetic (+, *, <<)
// inside make([]T, ...) or make(map[K]V, ...) size/capacity arguments.
// Computing slice/map allocation lengths or capacities with runtime arithmetic
// can overflow int and trigger CodeQL go/allocation-size-overflow alerts.
func CheckAllocSizeOverflow(projectRoot string, files []string, cfg *GatesConfig) ([]Finding, error) {
	return checkAllocSizeOverflowWithCache(projectRoot, files, cfg, nil)
}

func checkAllocSizeOverflowWithCache(projectRoot string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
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

	exemptions := cfg.Hygiene.Exemptions
	allocExemptions := cfg.Hygiene.AllocSizeOverflowExemptions

	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, "_test.go") ||
			strings.HasPrefix(rel, "vendor/") ||
			strings.Contains(rel, "/testdata/") ||
			strings.HasPrefix(rel, "testdata/") ||
			isPathExempt(rel, exemptions) ||
			isPathExempt(rel, allocExemptions) {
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
			continue
		}

		ast.Inspect(node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}

			ident, ok := call.Fun.(*ast.Ident)
			if !ok || ident.Name != "make" {
				return true
			}

			if !isSliceOrMapType(call.Args[0]) {
				return true
			}

			for _, arg := range call.Args[1:] {
				if hasOverflowArithmetic(arg) {
					pos := fset.Position(arg.Pos())
					findings = append(findings, Finding{
						CheckID:  checkIDAllocSizeOverflow,
						Suite:    "hygiene",
						Severity: SeverityError,
						File:     rel,
						Line:     pos.Line,
						Message:  allocOverflowMessage,
					})
				}
			}

			return true
		})
	}

	return findings, nil
}

func isSliceOrMapType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.ArrayType:
		return t.Len == nil
	case *ast.MapType:
		return true
	}
	return false
}

func hasOverflowArithmetic(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return hasOverflowArithmetic(e.X)
	case *ast.BinaryExpr:
		if (e.Op == token.ADD || e.Op == token.MUL || e.Op == token.SHL) && !isLiteralNumber(e) {
			return true
		}
		return hasOverflowArithmetic(e.X) || hasOverflowArithmetic(e.Y)
	}
	return false
}
