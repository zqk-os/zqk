package rootruntime

import (
	"bytes"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	maxRootGoLines       = 500
	forbiddenCmdImport   = "github.com/zqk-os/zqk/cmd/zqk"
	serviceImportPrefix  = "github.com/zqk-os/zqk/pkg/systemservice/"
	rootRuntimeImportPkg = "github.com/zqk-os/zqk/pkg/cli/rootruntime"
)

// TestRootRuntimeAndSystemServiceLayering_StaticFloor enforces the F-ARCH-003
// static architectural invariants:
//  1. cmd/zqk/app/root.go stays within 500 lines.
//  2. pkg/cli/rootruntime and pkg/systemservice/{doctor,cleanup,snapshot} never import cmd/zqk/*.
//  3. Thin adapters in cmd/zqk/app and cmd/zqk/system delegate via AST imports to the extracted packages.
func TestRootRuntimeAndSystemServiceLayering_StaticFloor(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))

	// (a) cmd/zqk/app/root.go line-budget floor.
	rootGoPath := filepath.Join(repoRoot, "cmd", "zqk", "app", "root.go")
	rootLines, err := countFileLines(rootGoPath)
	require.NoError(t, err)
	assert.LessOrEqual(t, rootLines, maxRootGoLines, "cmd/zqk/app/root.go has %d lines (max %d)", rootLines, maxRootGoLines)

	// (b) Extracted packages must have zero imports of cmd/zqk/... (production and test files).
	serviceDirs := []string{
		filepath.Join(repoRoot, "pkg", "cli", "rootruntime"),
		filepath.Join(repoRoot, "pkg", "systemservice", "doctor"),
		filepath.Join(repoRoot, "pkg", "systemservice", "cleanup"),
		filepath.Join(repoRoot, "pkg", "systemservice", "snapshot"),
	}
	for _, dir := range serviceDirs {
		violations, scanErr := findForbiddenImportsInDir(dir, forbiddenCmdImport)
		require.NoError(t, scanErr, "scan %s", dir)
		assert.Empty(t, violations, "package %s must not import %s/*: %v", dir, forbiddenCmdImport, violations)
	}

	// (c) Thin CLI adapters must import their corresponding extracted service packages.
	requiredImports := map[string]string{
		filepath.Join(repoRoot, "cmd", "zqk", "app", "root.go"):                          rootRuntimeImportPkg,
		filepath.Join(repoRoot, "cmd", "zqk", "system", "doctor.go"):                     serviceImportPrefix + "doctor",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "doctor_docs.go"):                serviceImportPrefix + "doctor",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "doctor_extended.go"):            serviceImportPrefix + "doctor",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "cleanup_duplicates.go"):         serviceImportPrefix + "cleanup",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "cleanup_duplicates_helpers.go"): serviceImportPrefix + "cleanup",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "cleanup_quarantine_helpers.go"): serviceImportPrefix + "cleanup",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "stale_cas_cleanup.go"):          serviceImportPrefix + "cleanup",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "snapshot.go"):                   serviceImportPrefix + "snapshot",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "snapshot_expand.go"):            serviceImportPrefix + "snapshot",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "snapshot_verify.go"):            serviceImportPrefix + "snapshot",
		filepath.Join(repoRoot, "cmd", "zqk", "system", "snapshot_verify_helpers.go"):    serviceImportPrefix + "snapshot",
	}
	for filePath, wantImport := range requiredImports {
		imports, parseErr := parseFileImports(filePath)
		require.NoError(t, parseErr, "parse imports for %s", filePath)
		assert.True(t, imports[wantImport], "adapter %s must import %s (got %v)", filePath, wantImport, imports)
	}
}

func TestLayeringGuardHelpers_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	overBudget := filepath.Join(tmp, "root.go")
	var b strings.Builder
	b.WriteString("package app\n")
	for range maxRootGoLines {
		b.WriteString("// line\n")
	}
	require.NoError(t, fileutil.WriteStandardFile(overBudget, []byte(b.String())))
	lines, err := countFileLines(overBudget)
	require.NoError(t, err)
	assert.Greater(t, lines, maxRootGoLines)

	badPkgDir := filepath.Join(tmp, "badsvc")
	require.NoError(t, fileutil.EnsureDir(badPkgDir))
	badFile := filepath.Join(badPkgDir, "bad.go")
	require.NoError(t, fileutil.WriteStandardFile(badFile, []byte("package badsvc\nimport _ \"github.com/zqk-os/zqk/cmd/zqk/broker\"\n")))
	violations, scanErr := findForbiddenImportsInDir(badPkgDir, forbiddenCmdImport)
	require.NoError(t, scanErr)
	require.Len(t, violations, 1)
	assert.Contains(t, violations[0], "cmd/zqk/broker")

	_, missingErr := parseFileImports(filepath.Join(tmp, "missing.go"))
	require.Error(t, missingErr)
}

func countFileLines(path string) (int, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, nil
	}
	lines := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		lines++
	}
	return lines, nil
}

func parseFileImports(filePath string) (map[string]bool, error) {
	fset := token.NewFileSet()
	src, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	parsed, err := parser.ParseFile(fset, filePath, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	imports := make(map[string]bool, len(parsed.Imports))
	for _, spec := range parsed.Imports {
		val, unqErr := strconv.Unquote(spec.Path.Value)
		if unqErr != nil {
			return nil, unqErr
		}
		imports[val] = true
	}
	return imports, nil
}

func findForbiddenImportsInDir(dir, prefix string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var violations []string
	for _, filePath := range matches {
		imports, parseErr := parseFileImports(filePath)
		if parseErr != nil {
			return nil, parseErr
		}
		for imp := range imports {
			if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
				violations = append(violations, filepath.Base(filePath)+": "+imp)
			}
		}
	}
	return violations, nil
}
