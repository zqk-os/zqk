package bldr_cli_cmd_v1_test

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// builderPurityMaxNonGeneratedFiles caps the post-Wave-3C non-generated non-test file count
	// in pkg/cli/bldr_cli_cmd_v1 at 1 (rules_generate_wire.go ONLY; 0 legacy command builders!).
	// Full F-ARCH-004 progression: 208 -> 206 (W2) -> 174 (W3A) -> 105 (W3B) -> 1 (W3C Final).
	builderPurityMaxNonGeneratedFiles = 1
	// builderPurityMaxStandardNonGenLines caps lines for any non-generated stub (zero monolith exemptions).
	builderPurityMaxStandardNonGenLines = 80
	// builderPurityMaxWireAdapterLines caps the thin generated-RunE delegation adapter.
	builderPurityMaxWireAdapterLines = 15
)

var allowedNonGeneratedImports = map[string]bool{
	"github.com/spf13/cobra":           true,
	"github.com/zqk-os/zqk/pkg/cli":    true,
	"github.com/zqk-os/zqk/pkg/cliapp": true,
	"github.com/zqk-os/zqk/pkg/paths":  true,
}

var allowedWireAdapterImports = map[string]bool{
	"github.com/spf13/cobra":               true,
	"github.com/zqk-os/zqk/pkg/agentrules": true,
}

var forbiddenBuilderIOSelectors = map[string]map[string]bool{
	"fileutil": {
		"WriteFile":       true,
		"WriteSecureFile": true,
		"EnsureDir":       true,
		"Create":          true,
		"OpenFile":        true,
	},
	"os": {
		"WriteFile": true,
		"Mkdir":     true,
		"MkdirAll":  true,
		"Create":    true,
		"OpenFile":  true,
	},
}

type builderPurityReport struct {
	GeneratedCount             int
	NonGeneratedCount          int
	NonGeneratedSystemCount    int
	UnexpectedMiscNonGenerated []string
	Violations                 []string
}

func isReservedNonGeneratedBuilderFile(name string) bool {
	return name == "rules_generate_wire.go"
}

func isGeneratedGoSource(src []byte) bool {
	lines := strings.Split(string(src), "\n")
	limit := min(len(lines), 3)
	head := strings.ToLower(strings.Join(lines[:limit], "\n"))
	return strings.Contains(head, "code generated") && strings.Contains(head, "do not edit")
}

func auditBuilderPackagePurity(dir string, maxNonGen int) (*builderPurityReport, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read builder dir %s: %w", dir, err)
	}

	report := &builderPurityReport{}
	fset := token.NewFileSet()

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		fullPath := filepath.Join(dir, name)
		src, readErr := fileutil.ReadFile(fullPath)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", fullPath, readErr)
		}

		if isGeneratedGoSource(src) {
			report.GeneratedCount++
			continue
		}

		report.NonGeneratedCount++
		if strings.HasPrefix(name, "system_") {
			report.NonGeneratedSystemCount++
		}
		if !isReservedNonGeneratedBuilderFile(name) {
			report.UnexpectedMiscNonGenerated = append(report.UnexpectedMiscNonGenerated, name)
		}
		fileViolations, parseErr := inspectNonGeneratedBuilderFile(fset, fullPath, name, src)
		if parseErr != nil {
			return nil, parseErr
		}
		report.Violations = append(report.Violations, fileViolations...)
	}

	if report.NonGeneratedCount > maxNonGen {
		report.Violations = append(report.Violations, fmt.Sprintf(
			"non-generated file count %d exceeds static-floor cap %d",
			report.NonGeneratedCount, maxNonGen,
		))
	}

	return report, nil
}

func inspectNonGeneratedBuilderFile(fset *token.FileSet, fullPath, name string, src []byte) ([]string, error) {
	var violations []string

	if strings.HasSuffix(name, "_logic.go") {
		violations = append(violations, fmt.Sprintf("%s: hand-written *_logic.go files are forbidden in bldr_cli_cmd_v1", name))
	}
	if strings.HasPrefix(name, "object_") {
		violations = append(violations, fmt.Sprintf("%s: non-generated object_* command builder is forbidden (must be generated from .zqk/cli/specs/object/)", name))
	}
	if strings.HasPrefix(name, "system_") {
		violations = append(violations, fmt.Sprintf("%s: hand-written system_* files are forbidden in bldr_cli_cmd_v1 (must be spec-generated from .zqk/cli/specs/system/)", name))
	}

	lineCount := bytes.Count(src, []byte{'\n'})
	if len(src) > 0 && src[len(src)-1] != '\n' {
		lineCount++
	}
	maxLines := maxAllowedNonGeneratedLines(name)
	if lineCount > maxLines {
		violations = append(violations, fmt.Sprintf("%s: line count %d exceeds budget %d", name, lineCount, maxLines))
	}

	fileAST, err := parser.ParseFile(fset, fullPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", fullPath, err)
	}

	violations = append(violations, checkBuilderImports(name, fileAST)...)
	violations = append(violations, checkBuilderASTBody(name, fileAST)...)
	return violations, nil
}

func maxAllowedNonGeneratedLines(name string) int {
	switch name {
	case "rules_generate_wire.go":
		return builderPurityMaxWireAdapterLines
	default:
		return builderPurityMaxStandardNonGenLines
	}
}

func checkBuilderImports(name string, fileAST *ast.File) []string {
	var violations []string
	allowed := allowedNonGeneratedImports
	if name == "rules_generate_wire.go" {
		allowed = allowedWireAdapterImports
	}
	for _, imp := range fileAST.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: invalid import literal %s", name, imp.Path.Value))
			continue
		}
		if !allowed[importPath] {
			violations = append(violations, fmt.Sprintf("%s: disallowed non-builder import %q", name, importPath))
		}
	}
	return violations
}

func checkBuilderASTBody(name string, fileAST *ast.File) []string {
	var violations []string
	for _, decl := range fileAST.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}
		if strings.HasPrefix(fn.Name.Name, "Run") {
			if name != "rules_generate_wire.go" || fn.Name.Name != "RunRulesGenerate" {
				violations = append(violations, fmt.Sprintf("%s: Run* execution function %s is forbidden in bldr_cli_cmd_v1", name, fn.Name.Name))
			} else if !isSingleReturnDelegation(fn) {
				violations = append(violations, fmt.Sprintf("%s: RunRulesGenerate must be a single-statement delegation adapter", name))
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range node.Lhs {
					if sel, isSel := lhs.(*ast.SelectorExpr); isSel && sel.Sel.Name == "RunE" {
						violations = append(violations, fmt.Sprintf("%s: hand-written RunE assignment in %s is forbidden", name, fn.Name.Name))
					}
				}
			case *ast.SelectorExpr:
				if ident, isIdent := node.X.(*ast.Ident); isIdent {
					if forbiddenMethods, exists := forbiddenBuilderIOSelectors[ident.Name]; exists && forbiddenMethods[node.Sel.Name] {
						violations = append(violations, fmt.Sprintf("%s: forbidden filesystem I/O call %s.%s in %s", name, ident.Name, node.Sel.Name, fn.Name.Name))
					}
				}
			}
			return true
		})
	}
	return violations
}

func isSingleReturnDelegation(fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return false
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	_, isCall := ret.Results[0].(*ast.CallExpr)
	return isCall
}

func builderPackageDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "resolve current test file path")
	return filepath.Dir(thisFile)
}

func TestBuilderPurity_StaticFloor(t *testing.T) {
	t.Parallel()

	dir := builderPackageDir(t)
	report, err := auditBuilderPackagePurity(dir, builderPurityMaxNonGeneratedFiles)
	require.NoError(t, err)

	assert.GreaterOrEqual(t, report.GeneratedCount, 800, "expected spec-generated builders to dominate bldr_cli_cmd_v1")
	assert.LessOrEqual(t, report.NonGeneratedCount, builderPurityMaxNonGeneratedFiles)
	assert.Zero(t, report.NonGeneratedSystemCount, "expected 0 non-generated system_* files in pkg/cli/bldr_cli_cmd_v1")
	assert.Empty(t, report.Violations, "pkg/cli/bldr_cli_cmd_v1 purity violations:\n%s", strings.Join(report.Violations, "\n"))

	t.Run("zero legacy hand-written builders remain (rules_generate_wire.go only)", func(t *testing.T) {
		assert.Empty(
			t,
			report.UnexpectedMiscNonGenerated,
			"non-generated builder files are forbidden after F-ARCH-004 Wave 3C Final (found: %v)",
			report.UnexpectedMiscNonGenerated,
		)
	})

	t.Run("zero non-generated object_* command builders remain", func(t *testing.T) {
		t.Parallel()
		entries, readErr := fileutil.ReadDir(dir)
		require.NoError(t, readErr)

		var nonGenObject []string
		genObjectCount := 0
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasPrefix(name, "object_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, readFileErr := fileutil.ReadFile(filepath.Join(dir, name))
			require.NoError(t, readFileErr)
			if isGeneratedGoSource(src) {
				genObjectCount++
			} else {
				nonGenObject = append(nonGenObject, name)
			}
		}

		assert.GreaterOrEqual(t, genObjectCount, 61, "expected all object_* builders and constants to be spec-generated")
		assert.Empty(t, nonGenObject, "non-generated object_* builders must not exist in bldr_cli_cmd_v1: %v", nonGenObject)
	})
}

func TestBuilderPurity_OperationalProof(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// 1. Dry-run via generated builder flags & delegated RunE writes no files and emits preview output.
	dryCmd := bldr.NewRulesGenerateCommandBuilder()
	require.NotNil(t, dryCmd)
	require.NotNil(t, dryCmd.RunE, "generated rules generate builder must bind delegated RunE")
	assert.NotEmpty(t, dryCmd.Short)
	assert.NotNil(t, dryCmd.Flags().Lookup("host"))
	assert.NotNil(t, dryCmd.Flags().Lookup("dry-run"))
	assert.NotNil(t, dryCmd.Flags().Lookup("force"))

	dryBuf := &bytes.Buffer{}
	dryCmd.SetOut(dryBuf)
	dryCmd.SetErr(dryBuf)
	cli.SetContext(dryCmd, cli.ContextForProjectRoot(tmpDir))
	dryCmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), dryBuf))
	dryCmd.SetArgs([]string{"--host", "cursor,claude", "--dry-run"})

	require.NoError(t, dryCmd.Execute())
	assert.Contains(t, dryBuf.String(), "DRY-RUN")
	assert.NoFileExists(t, filepath.Join(tmpDir, ".cursorrules"))
	assert.NoFileExists(t, filepath.Join(tmpDir, "CLAUDE.md"))

	// 2. Real write via generated builder writes expected directive files end-to-end.
	writeCmd := bldr.NewRulesGenerateCommandBuilder()
	writeBuf := &bytes.Buffer{}
	writeCmd.SetOut(writeBuf)
	writeCmd.SetErr(writeBuf)
	cli.SetContext(writeCmd, cli.ContextForProjectRoot(tmpDir))
	writeCmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), writeBuf))
	writeCmd.SetArgs([]string{"--host", "cursor,agents"})

	require.NoError(t, writeCmd.Execute())
	assert.FileExists(t, filepath.Join(tmpDir, ".cursorrules"))
	assert.FileExists(t, filepath.Join(tmpDir, ".agents", "AGENTS.md"))
	assert.NoFileExists(t, filepath.Join(tmpDir, "CLAUDE.md"))
}

func TestBuilderPurity_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	t.Run("rejects hand-written logic file with fileutil IO and RunE", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		badFile := filepath.Join(tmpDir, "foo_logic.go")
		badSrc := `package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func RunFoo(cmd *cobra.Command, _ []string) error {
	cmd.RunE = RunFoo
	return fileutil.WriteFile("x.txt", []byte("bad"))
}
`
		require.NoError(t, fileutil.WriteSecureFile(badFile, []byte(badSrc)))

		report, err := auditBuilderPackagePurity(tmpDir, 5)
		require.NoError(t, err)
		require.NotEmpty(t, report.Violations)

		joined := strings.Join(report.Violations, "\n")
		assert.Contains(t, joined, "*_logic.go files are forbidden")
		assert.Contains(t, joined, `disallowed non-builder import "github.com/zqk-os/zqk/pkg/utils/fileutil"`)
		assert.Contains(t, joined, "Run* execution function RunFoo is forbidden")
		assert.Contains(t, joined, "hand-written RunE assignment")
		assert.Contains(t, joined, "forbidden filesystem I/O call fileutil.WriteFile")
	})

	t.Run("rejects exceeding non-generated file cap", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		stub := "package bldr_cli_cmd_v1\n\nfunc NewA() {}\n"
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "a_command_builder.go"), []byte(stub)))
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "b_command_builder.go"), []byte(stub)))

		report, err := auditBuilderPackagePurity(tmpDir, 1)
		require.NoError(t, err)
		require.NotEmpty(t, report.Violations)
		assert.Contains(t, strings.Join(report.Violations, "\n"), "non-generated file count 2 exceeds static-floor cap 1")
	})

	t.Run("detects rogue hand-written misc command builder outside rules_generate_wire.go", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		stub := "package bldr_cli_cmd_v1\n\nfunc NewRogue() {}\n"
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "pre_commit_rogue_command_builder.go"), []byte(stub)))

		report, err := auditBuilderPackagePurity(tmpDir, 5)
		require.NoError(t, err)
		assert.Equal(t, []string{"pre_commit_rogue_command_builder.go"}, report.UnexpectedMiscNonGenerated)
	})

	t.Run("rejects hand-written non-generated system_* builder", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		stub := "package bldr_cli_cmd_v1\n\nfunc NewSystemRogueCommandBuilder() {}\n"
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "system_rogue_command_builder.go"), []byte(stub)))

		report, err := auditBuilderPackagePurity(tmpDir, 5)
		require.NoError(t, err)
		assert.Equal(t, 1, report.NonGeneratedSystemCount)
		require.NotEmpty(t, report.Violations)
		assert.Contains(t, strings.Join(report.Violations, "\n"), "hand-written system_* files are forbidden in bldr_cli_cmd_v1")
	})

	t.Run("rejects synthetic non-generated object_* builder", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		stub := "package bldr_cli_cmd_v1\n\nimport \"github.com/spf13/cobra\"\n\nfunc NewObjectSyntheticCommandBuilder() *cobra.Command { return nil }\n"
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "object_synthetic_command_builder.go"), []byte(stub)))

		report, err := auditBuilderPackagePurity(tmpDir, 5)
		require.NoError(t, err)
		require.NotEmpty(t, report.Violations)
		assert.Contains(t, strings.Join(report.Violations, "\n"), "non-generated object_* command builder is forbidden")
	})

	t.Run("rejects synthetic scheduler_builders.go exceeding standard 80-line cap", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		var sb strings.Builder
		sb.WriteString("package bldr_cli_cmd_v1\n\nimport \"github.com/spf13/cobra\"\n\n")
		for i := 0; i < 82; i++ {
			fmt.Fprintf(&sb, "// filler line %d\n", i)
		}
		sb.WriteString("func NewSchedulerSyntheticCommandBuilder() *cobra.Command { return nil }\n")
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(tmpDir, "scheduler_builders.go"), []byte(sb.String())))

		report, err := auditBuilderPackagePurity(tmpDir, 5)
		require.NoError(t, err)
		require.NotEmpty(t, report.Violations)
		assert.Contains(t, strings.Join(report.Violations, "\n"), "scheduler_builders.go: line count 87 exceeds budget 80")
	})
}
