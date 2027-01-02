package vet

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type qaASTViolationCase struct {
	name          string
	relPath       string
	src           string
	wantCheckID   string
	wantLine      int
	wantSubstring string
}

func writeTempGoFile(t *testing.T, dir, relPath, content string) string {
	t.Helper()
	fullPath := filepath.Join(dir, filepath.FromSlash(relPath))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(fullPath), fileutil.StandardDirPerm))
	require.NoError(t, fileutil.WriteFile(fullPath, []byte(content), fileutil.StandardFilePerm))
	return fullPath
}

func buildLongFunctionFixture(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package sample\n\nfunc tooLong() int {\n\tx := 0\n")
	for i := 0; i < bodyLines; i++ {
		b.WriteString("\tx++\n")
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

func assertQAASTPasses(t *testing.T, root string, files []string) {
	t.Helper()
	runner := NewRunner(root, nil)
	report, err := runner.Run(RunOptions{
		Suites: []string{suiteQAAST},
		Files:  files,
	})
	require.NoError(t, err)
	assert.True(t, report.Passed)
	assert.Equal(t, 0, report.TotalErrors)
	res, ok := report.SuiteResults[suiteQAAST]
	require.True(t, ok)
	assert.True(t, res.Passed)
	assert.Empty(t, res.Findings)
}

func assertQAASTError(t *testing.T, runner *Runner, files []string, wantSubstr string) {
	t.Helper()
	report, err := runner.Run(RunOptions{
		Suites: []string{suiteQAAST},
		Files:  files,
	})
	require.Error(t, err)
	assert.Nil(t, report)
	assert.Contains(t, err.Error(), wantSubstr)
}

func qaASTViolationCases() []qaASTViolationCase {
	return []qaASTViolationCase{
		{
			name:          "function_exceeding_100_lines",
			relPath:       "long_func.go",
			src:           buildLongFunctionFixture(102),
			wantCheckID:   "qa_ast/abstraction_violation",
			wantLine:      3,
			wantSubstring: "too long",
		},
		{
			name:          "contextless_goroutine",
			relPath:       "goroutine.go",
			src:           "package sample\n\nfunc startWorker() {\n\tgo " + "func() {\n\t}()\n}\n",
			wantCheckID:   "qa_ast/concurrency_violation",
			wantLine:      4,
			wantSubstring: "Unmanaged goroutine",
		},
		{
			name:    "conditional_chain_three_branches",
			relPath: "chain.go",
			src: `package sample

func classify(n int) string {
	if n < 0 {
		return "neg"
	} else if n == 0 {
		return "zero"
	} else {
		return "pos"
	}
}
`,
			wantCheckID:   "qa_ast/abstraction_violation",
			wantLine:      4,
			wantSubstring: "Long conditional chain",
		},
		{
			name:    "swallowed_error_blank_assignment",
			relPath: "swallow.go",
			src: `package sample

import "os"

func swallow() {
	_ = os.Setenv("K", "V")
}
`,
			wantCheckID:   "qa_ast/error_handling_debt",
			wantLine:      6,
			wantSubstring: "Potential swallowed error",
		},
		{
			name:    "synthetic_const_magic_error_severity",
			relPath: "const_magic.go",
			src: `package sample

const ConstMagicLimit = 42
`,
			wantCheckID:   "qa_ast/code_quality_debt",
			wantLine:      3,
			wantSubstring: "Synthetic pseudo-constant",
		},
	}
}

func TestQAAST_StaticFloorAndSelfAuditParity(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	targets := []string{
		"pkg/vet/qa_ast.go",
		"pkg/vet/qa_ast_test.go",
		"pkg/vet/runner.go",
		"cmd/zqk-vet/main.go",
		"cmd/zqk-vet/qa_ast_test.go",
	}

	auditor := qa.NewASTAuditor()
	for _, rel := range targets {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		violations, auditErr := auditor.AuditFile(absPath)
		require.NoError(t, auditErr, "direct ASTAuditor failed on %s", rel)
		for _, v := range violations {
			assert.False(t, isBlockingQAASTSeverity(v.Severity),
				"blocking ASTAuditor violation on %s:%d [%s/%s]: %s",
				rel, v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}

	assertQAASTPasses(t, repoRoot, targets)

	runner := NewRunner(repoRoot, nil)
	assert.NotContains(t, runner.normalizeSuites(nil), suiteQAAST)
	assert.NotContains(t, runner.normalizeSuites([]string{"default"}), suiteQAAST)
	assert.Equal(t, []string{"hygiene", "tree_police", "payload", "docs", "config_sync", "qa_ast"}, runner.normalizeSuites([]string{"all"}))
	assert.Contains(t, runner.normalizeSuites([]string{"all"}), suiteDocs)
	assert.Contains(t, runner.normalizeSuites([]string{"all"}), suiteQAAST)

	defaultTargets, err := expandQAASTTargets(repoRoot, DefaultConfig().QAAST.DefaultTargets, true)
	require.NoError(t, err)
	assert.NotEmpty(t, defaultTargets, "expected gate-aligned default qa_ast targets to resolve non-zero Go files")
	assertQAASTPasses(t, repoRoot, nil)
	assert.Equal(t, suiteQAAST, qaASTCheckID(""))
	assert.True(t, isBlockingQAASTSeverity("HIGH"))
	assert.True(t, isBlockingQAASTSeverity("medium"))
	assert.True(t, isBlockingQAASTSeverity("error"))
	assert.False(t, isBlockingQAASTSeverity("low"))
	assert.False(t, isBlockingQAASTSeverity(""))
}

func TestQAAST_OperationalDynamicProof(t *testing.T) {
	t.Run("clean_go_file_passes", func(t *testing.T) {
		root := t.TempDir()
		cleanSrc := "package sample\n\nfunc add(a, b int) int {\n\treturn a + b\n}\n"
		writeTempGoFile(t, root, "pkg/clean/clean.go", cleanSrc)
		assertQAASTPasses(t, root, []string{"pkg/clean/clean.go"})
	})

	t.Run("directory_and_recursive_targets_audit_nested_and_skip_ignored_dirs", func(t *testing.T) {
		root := t.TempDir()
		cleanSrc := "package clean\n\nfunc ok() int {\n\treturn 1\n}\n"
		badSrc := "package bad\n\nfunc spawn() {\n\tgo " + "func() {}()\n}\n"

		writeTempGoFile(t, root, "subpkg/clean.go", cleanSrc)
		writeTempGoFile(t, root, "subpkg/vendor/ignored.go", badSrc)
		writeTempGoFile(t, root, "subpkg/testdata/ignored.go", badSrc)
		writeTempGoFile(t, root, "subpkg/.zqk/ignored.go", badSrc)
		writeTempGoFile(t, root, "subpkg/.git/ignored.go", badSrc)

		assertQAASTPasses(t, root, []string{"subpkg"})
		assertQAASTPasses(t, root, []string{"./subpkg/..."})

		writeTempGoFile(t, root, "subpkg/nested/bad.go", badSrc)
		for _, target := range []string{"subpkg", "./subpkg/...", "..."} {
			findings, err := CheckQAAST(root, []string{target, "subpkg/nested/bad.go"})
			require.NoError(t, err, "target=%s", target)
			require.Len(t, findings, 1, "target=%s should catch exactly one nested violation", target)
			assert.Equal(t, "subpkg/nested/bad.go", findings[0].File)
			assert.Equal(t, 4, findings[0].Line)
			assert.Equal(t, "qa_ast/concurrency_violation", findings[0].CheckID)
		}
	})

	for _, tc := range qaASTViolationCases() {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTempGoFile(t, root, tc.relPath, tc.src)

			runner := NewRunner(root, nil)
			report, err := runner.Run(RunOptions{
				Suites: []string{suiteQAAST},
				Files:  []string{tc.relPath, "./" + tc.relPath},
			})
			require.NoError(t, err)
			assert.False(t, report.Passed)
			assert.Equal(t, 1, report.TotalErrors)

			findings := report.SuiteResults[suiteQAAST].Findings
			require.Len(t, findings, 1)
			f := findings[0]
			assert.Equal(t, suiteQAAST, f.Suite)
			assert.Equal(t, SeverityError, f.Severity)
			assert.Equal(t, tc.wantCheckID, f.CheckID)
			assert.Equal(t, tc.relPath, f.File)
			assert.Equal(t, tc.wantLine, f.Line)
			assert.Contains(t, f.Message, tc.wantSubstring)
		})
	}
}

func TestQAAST_LowSeverityNonBlockingAndPathResolution(t *testing.T) {
	root := t.TempDir()
	lowSeveritySrc := `package sample

func label() string {
	return "this_is_a_long_non_path_string_literal_value"
}
`
	absPath := writeTempGoFile(t, root, "nested/low.go", lowSeveritySrc)

	rawViolations, err := qa.NewASTAuditor().AuditFile(absPath)
	require.NoError(t, err)
	require.NotEmpty(t, rawViolations)
	assert.Equal(t, "low", rawViolations[0].Severity)

	assertQAASTPasses(t, root, []string{absPath})

	externalDir := t.TempDir()
	extPath := writeTempGoFile(t, externalDir, "ext_bad.go", "package ext\n\nfunc spawn() {\n\tgo "+"func() {}()\n}\n")
	findings, err := CheckQAAST(root, []string{extPath})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, filepath.ToSlash(extPath), findings[0].File)
	assert.Equal(t, 4, findings[0].Line)
}

func TestQAAST_NegativeAdversarialBoundaries(t *testing.T) {
	t.Run("nil_runner_fails_closed", func(t *testing.T) {
		var nilRunner *Runner
		assertQAASTError(t, nilRunner, []string{"any.go"}, "vet runner is nil")
	})

	t.Run("unparseable_go_file_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		writeTempGoFile(t, root, "broken.go", "package broken\nfunc (\n")
		assertQAASTError(t, NewRunner(root, nil), []string{"broken.go"}, "qa_ast audit broken.go")
	})

	t.Run("missing_go_file_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		assertQAASTError(t, NewRunner(root, nil), []string{"does_not_exist.go"}, "qa_ast audit does_not_exist.go")
	})

	t.Run("missing_or_file_recursive_target_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, "README.md"), []byte("# doc\n"), fileutil.StandardFilePerm))
		runner := NewRunner(root, nil)
		assertQAASTError(t, runner, []string{"missing_dir/..."}, "qa_ast target missing_dir/...")
		assertQAASTError(t, runner, []string{"README.md/..."}, "is not a directory")
	})

	t.Run("empty_default_targets_fail_closed_when_zero_files_scanned", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, "README.md"), []byte("# doc\n"), fileutil.StandardFilePerm))
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, "config.yaml"), []byte("k: v\n"), fileutil.StandardFilePerm))
		assertQAASTError(t, NewRunner(root, nil), nil, "scanned 0 Go files")
		assertQAASTPasses(t, root, []string{"", "   ", "README.md", "config.yaml", "missing.yaml"})
	})

	t.Run("default_targets_audit_production_files_and_exclude_tests", func(t *testing.T) {
		root := t.TempDir()
		badSrc := "package vet\n\nfunc spawn() {\n\tgo " + "func() {}()\n}\n"
		writeTempGoFile(t, root, "pkg/vet/bad_test.go", badSrc)
		assertQAASTError(t, NewRunner(root, nil), nil, "scanned 0 Go files")

		writeTempGoFile(t, root, "pkg/vet/bad.go", badSrc)
		findings, err := CheckQAAST(root, nil)
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Equal(t, "pkg/vet/bad.go", findings[0].File)
		assert.Equal(t, "qa_ast/concurrency_violation", findings[0].CheckID)
	})
}
