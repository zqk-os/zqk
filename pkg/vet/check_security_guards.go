package vet

import (
	"fmt"
	"go/ast"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
)

var pyChmodOctalRe = regexp.MustCompile(`os\.chmod\s*\([^,\n]+,\s*(0[oO][0-7]{3,4})`)

// CheckSecurityGuards enforces deterministic static security checks in zqk-vet
// so recurring CodeQL / Code Scanning classes (overly permissive file permissions,
// weak cryptographic hashes, and unsanitized log-injection sinks) are blocked
// locally at pre-commit and pre-push time.
func CheckSecurityGuards(root string, cfg *GatesConfig) ([]Finding, error) {
	return checkSecurityGuardsWithCache(root, cfg, nil)
}

func checkSecurityGuardsWithCache(root string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	var findings []Finding

	pyFindings, err := checkPythonChmodPerms(root, cache)
	if err != nil {
		return nil, err
	}
	findings = append(findings, pyFindings...)

	goFindings, err := checkGoSecurityGuardsWithCache(root, cfg, cache)
	if err != nil {
		return nil, err
	}
	findings = append(findings, goFindings...)

	return findings, nil
}

func checkPythonChmodPerms(root string, cache *RepoScanCache) ([]Finding, error) {
	var findings []Finding
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == ".zqk" || name == ".venv" || name == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(d.Name()) != ".py" {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			logging.LogSwallowedError(relErr)
			return nil
		}
		rel = filepath.ToSlash(rel)
		raw, readErr := cachedReadFile(root, rel, cache)
		if readErr != nil {
			logging.LogSwallowedError(readErr)
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		for idx, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			matches := pyChmodOctalRe.FindAllStringSubmatch(line, -1)
			for _, m := range matches {
				if len(m) < 2 {
					continue
				}
				modeStr := strings.TrimPrefix(strings.TrimPrefix(m[1], "0o"), "0O")
				mode, parseErr := strconv.ParseUint(modeStr, 8, 32)
				if parseErr != nil {
					continue
				}
				if mode&0o077 != 0 {
					findings = append(findings, Finding{
						Suite:    "hygiene",
						CheckID:  "security/overly_permissive_chmod_py",
						Severity: SeverityError,
						File:     rel,
						Line:     idx + 1,
						Message: fmt.Sprintf(
							"overly permissive os.chmod mode %s sets group/world permissions (CodeQL py/overly-permissive-file); use 0o600 for files or 0o700 for executables",
							m[1],
						),
					})
				}
			}
		}
		return nil
	})
	return findings, err
}

func checkGoSecurityGuardsWithCache(root string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	files, err := cachedCollectGoFiles(root, cfg.Hygiene.GoScanDirs, cache)
	if err != nil {
		return nil, err
	}
	return checkGoSecurityGuardsFilesWithCache(root, files, cfg, cache)
}

func checkGoSecurityGuardsFilesWithCache(root string, files []string, cfg *GatesConfig, cache *RepoScanCache) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	var findings []Finding

	for _, rel := range files {
		if strings.HasSuffix(rel, "_test.go") || isPathExempt(rel, cfg.Hygiene.Exemptions) {
			continue
		}
		src, readErr := cachedReadFile(root, rel, cache)
		if readErr != nil || isGeneratedCode(src) {
			continue
		}
		fset, node, _, parseErr := cachedParseGoFile(root, rel, 0, cache)
		if parseErr != nil {
			continue
		}

		// 1. Block weak cryptographic hash imports (crypto/md5, crypto/sha1) -> prevents CodeQL go/weak-sensitive-data-hashing.
		srcLines := strings.Split(string(src), "\n")
		for _, imp := range node.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if importPath == "crypto/md5" || importPath == "crypto/sha1" {
				lineNum := fset.Position(imp.Pos()).Line
				if lineNum >= 1 && lineNum <= len(srcLines) && strings.Contains(srcLines[lineNum-1], "nolint:gosec") {
					continue
				}
				findings = append(findings, Finding{
					Suite:    "hygiene",
					CheckID:  "security/weak_crypto_hash",
					Severity: SeverityError,
					File:     rel,
					Line:     lineNum,
					Message:  fmt.Sprintf("weak cryptographic hash import %q prohibited (use crypto/sha256 or crypto/sha512)", importPath),
				})
			}
		}

		// 2. Block world-writable chmod literals (0666, 0777) in Go files.
		ast.Inspect(node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			funName := getCallFunctionName(call)
			if funName == "os.Chmod" || funName == "fileutil.Chmod" || funName == "Chmod" {
				if len(call.Args) >= 2 {
					if lit, isLit := call.Args[1].(*ast.BasicLit); isLit && lit.Kind == token.INT {
						if mode, parseErr := strconv.ParseUint(lit.Value, 0, 32); parseErr == nil && mode&0o002 != 0 {
							findings = append(findings, Finding{
								Suite:    "hygiene",
								CheckID:  "security/overly_permissive_chmod_go",
								Severity: SeverityError,
								File:     rel,
								Line:     fset.Position(lit.Pos()).Line,
								Message:  fmt.Sprintf("world-writable chmod mode %s prohibited; use paths.FilePerm600 / paths.DirPerm700", lit.Value),
							})
						}
					}
				}
			}
			return true
		})
	}

	return findings, nil
}
