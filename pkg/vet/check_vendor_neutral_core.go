package vet

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	checkIDVendorNeutralCore = "hygiene/vendor_neutral_core"
	vendorNeutralCoreMsgFmt  = "vendor-specific literal %q in core package violates vendor-neutral core boundary; isolate vendor specializations in thin adapter packages (e.g. pkg/primaryorch, pkg/agentonboard)"
)

var (
	vendorNeutralCorePrefixes = []string{
		"pkg/scheduler/",
		"pkg/community/",
		"pkg/workflow/",
		"pkg/storage/",
		"pkg/objects/",
	}

	forbiddenVendorExactLiterals = map[string]struct{}{
		"claude_code": {},
		"claude-code": {},
		"antigravity": {},
	}

	forbiddenVendorSubstrings = []string{
		"dangerously-skip-permissions",
		"bypasspermissions",
	}
)

// CheckVendorNeutralCore scans non-test Go source files in vendor-neutral core
// packages for vendor-specific host identifiers or unsafe vendor CLI permission
// flags, enforcing the vendor-neutral core / thin adapter architectural boundary.
func CheckVendorNeutralCore(projectRoot string, files []string, cfg *GatesConfig) ([]Finding, error) {
	return checkVendorNeutralCoreWithCache(projectRoot, files, cfg, nil)
}

func checkVendorNeutralCoreWithCache(projectRoot string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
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

	for _, rawPath := range files {
		rel, _ := resolveVetFilePath(projectRoot, rawPath)
		if !isVendorNeutralCoreFile(rel) ||
			strings.HasSuffix(rel, "_test.go") ||
			strings.HasPrefix(rel, "vendor/") ||
			strings.Contains(rel, "/testdata/") ||
			strings.HasPrefix(rel, "testdata/") ||
			isPathExempt(rel, exemptions) {
			continue
		}

		src, err := cachedReadFile(projectRoot, rawPath, cache)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return nil, err
		}

		if isGeneratedCode(src) {
			continue
		}

		fset, node, _, err := cachedParseGoFile(projectRoot, rawPath, 0, cache)
		if err != nil {
			continue
		}

		ast.Inspect(node, func(n ast.Node) bool {
			if _, isImport := n.(*ast.ImportSpec); isImport {
				return false
			}
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}

			unquoted, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}

			if isForbiddenVendorLiteral(unquoted) {
				pos := fset.Position(lit.Pos())
				findings = append(findings, Finding{
					CheckID:  checkIDVendorNeutralCore,
					Suite:    "hygiene",
					Severity: SeverityError,
					File:     rel,
					Line:     pos.Line,
					Message:  fmt.Sprintf(vendorNeutralCoreMsgFmt, unquoted),
				})
			}

			return true
		})
	}

	return findings, nil
}

func resolveVetFilePath(projectRoot, rawPath string) (rel, abs string) {
	if filepath.IsAbs(rawPath) {
		abs = rawPath
		if projectRoot != "" {
			if r, err := filepath.Rel(projectRoot, rawPath); err == nil && !strings.HasPrefix(r, "..") {
				return filepath.ToSlash(r), abs
			}
		}
		return filepath.ToSlash(rawPath), abs
	}
	rel = filepath.ToSlash(rawPath)
	return rel, filepath.Join(projectRoot, rawPath)
}

func isVendorNeutralCoreFile(rel string) bool {
	for _, prefix := range vendorNeutralCorePrefixes {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

func isForbiddenVendorLiteral(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	if lower == "" {
		return false
	}
	if _, exact := forbiddenVendorExactLiterals[lower]; exact {
		return true
	}
	for _, sub := range forbiddenVendorSubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}
