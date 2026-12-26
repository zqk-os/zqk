package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vet"
)

func TestRunMain_QAASTSuite(t *testing.T) {
	t.Run("help_lists_qa_ast_suite", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runMain([]string{"--help"}, &stdout, &stderr)
		assert.Equal(t, 0, code)
		assert.Contains(t, stderr.String(), "qa_ast")
	})

	t.Run("clean_file_passes_json_report", func(t *testing.T) {
		tempDir := t.TempDir()
		cleanPath := filepath.Join(tempDir, "clean.go")
		cleanSrc := "package clean\n\nfunc ok() int {\n\treturn 1\n}\n"
		require.NoError(t, fileutil.WriteFile(cleanPath, []byte(cleanSrc), fileutil.StandardFilePerm))

		var stdout, stderr bytes.Buffer
		code := runMain([]string{"--root", tempDir, "--suite", "qa_ast", "--json", "clean.go"}, &stdout, &stderr)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr.String())

		var report vet.Report
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.True(t, report.Passed)
		assert.Contains(t, report.SuiteResults, "qa_ast")
		assert.Empty(t, report.SuiteResults["qa_ast"].Findings)
	})

	t.Run("violation_fails_with_exact_file_and_line", func(t *testing.T) {
		tempDir := t.TempDir()
		badPath := filepath.Join(tempDir, "bad.go")
		badSrc := "package bad\n\nfunc spawn() {\n\tgo func() {}()\n}\n"
		require.NoError(t, fileutil.WriteFile(badPath, []byte(badSrc), fileutil.StandardFilePerm))

		var stdout, stderr bytes.Buffer
		code := runMain([]string{"--root", tempDir, "--suite", "qa_ast", "bad.go"}, &stdout, &stderr)
		assert.Equal(t, 1, code)
		assert.Contains(t, stdout.String(), "bad.go:4:")
		assert.Contains(t, stdout.String(), "qa_ast/concurrency_violation")
	})

	t.Run("missing_go_file_exits_2_fail_closed", func(t *testing.T) {
		tempDir := t.TempDir()
		var stdout, stderr bytes.Buffer
		code := runMain([]string{"--root", tempDir, "--suite", "qa_ast", "missing.go"}, &stdout, &stderr)
		assert.Equal(t, 2, code)
		assert.Contains(t, stderr.String(), "qa_ast audit missing.go")
	})

	t.Run("recursive_directory_pattern_audits_nested_and_fails_closed_when_missing", func(t *testing.T) {
		tempDir := t.TempDir()
		nestedPath := filepath.Join(tempDir, "subpkg", "nested", "bad.go")
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(nestedPath), fileutil.StandardDirPerm))
		badSrc := "package nested\n\nfunc spawn() {\n\tgo func() {}()\n}\n"
		require.NoError(t, fileutil.WriteFile(nestedPath, []byte(badSrc), fileutil.StandardFilePerm))

		var stdout, stderr bytes.Buffer
		code := runMain([]string{"--root", tempDir, "--suite", "qa_ast", "./subpkg/..."}, &stdout, &stderr)
		assert.Equal(t, 1, code)
		assert.Contains(t, stdout.String(), "subpkg/nested/bad.go:4:")
		assert.Contains(t, stdout.String(), "qa_ast/concurrency_violation")

		stdout.Reset()
		stderr.Reset()
		missingCode := runMain([]string{"--root", tempDir, "--suite", "qa_ast", "./missing_dir/..."}, &stdout, &stderr)
		assert.Equal(t, 2, missingCode)
		assert.Contains(t, stderr.String(), "qa_ast target ./missing_dir/...")
	})
}
