package eval

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const gh3573TemplateHeader = `schema_version: 1
kind: eval_template
template_id: EVAL-GH3573
title: GH3573 Rule Set Template
dimensions:
  HCODE:
    weight: 1.0
    threshold: 4.5
`

// setupGH3573Project bootstraps an isolated kernel project root (same helper chain as
// cmd/zqk/new setupTestProjectRoot) and tears down any storage opened against it.
func setupGH3573Project(t *testing.T) string {
	t.Helper()
	testRoot := t.TempDir()
	repoRoot := zqkenv.ProjectRoot().Get()
	if repoRoot == "" {
		repoRoot = paths.ResolveProjectRoot(".")
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	require.NoError(t, testenvroot.BootstrapRoot(testRoot, repoRoot))
	t.Cleanup(func() {
		var fileStorage *storage.FileObjectStorage
		if st, ok := cliapp.GetObjectStorageForProjectRoot(testRoot); ok {
			if fs, isFile := st.(*storage.FileObjectStorage); isFile {
				fileStorage = fs
			}
		}
		cliapp.UnregisterStorageForProjectRoot(testRoot)
		if teardownErr := storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, fileStorage)); teardownErr != nil {
			t.Logf("teardown error: %v", teardownErr)
		}
	})
	return testRoot
}

func writeGH3573File(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), paths.FilePerm644))
}

func runGH3573EvalCmd(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	cmd := NewEvalCmd()
	cmd.SilenceUsage = true
	cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(root))
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestEvalValidate_RejectsUnknownBlankMalformedAndEmptyRuleSets_GH3573(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, body string
		want       error
	}{
		{"unknown_bare_rule", "fast_path:\n  rules:\n    - no_such_rule\n", eval.ErrUnknownFastPathRule},
		{"unknown_check_type", "fast_path:\n  rules:\n    - \"bogus_check: anything\"\n", eval.ErrUnknownFastPathRule},
		{"blank_rule_entry", "fast_path:\n  rules:\n    - \"  \"\n", eval.ErrInvalidFastPathRule},
		{"malformed_limit", "fast_path:\n  rules:\n    - \"line_limit: many\"\n", eval.ErrInvalidFastPathRule},
		{"missing_argument", "fast_path:\n  rules:\n    - \"text_present:\"\n", eval.ErrInvalidFastPathRule},
		{"empty_rule_set", "fast_path:\n  enabled: true\n  rules: []\n", eval.ErrEmptyRuleSet},
		{"no_fast_path_block", "", eval.ErrEmptyRuleSet},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".yaml")
			writeGH3573File(t, path, gh3573TemplateHeader+tc.body)
			out, err := runGH3573EvalCmd(t, dir, "validate", "--file", path)
			require.ErrorIs(t, err, tc.want, "eval validate must reject %s", tc.name)
			require.NotContains(t, out, "is valid")
		})
	}
}

func TestEvalValidate_AcceptsEveryKnownRuleForm_GH3573(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known.yaml")
	writeGH3573File(t, path, gh3573TemplateHeader+`fast_path:
  rules:
    - no_raw_os_calls
    - "text_present: hello"
    - "text_absent: goodbye"
    - "line_limit: 100"
    - "word_limit: 500"
    - "new_file_matching: *.md"
    - "file_unchanged: README.md"
`)
	out, err := runGH3573EvalCmd(t, dir, "validate", "--file", path)
	require.NoError(t, err)
	require.Contains(t, out, "is valid")
}

func TestEvalRun_EmptyRuleSetNeverScoresFive_GH3573(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.yaml")
	writeGH3573File(t, path, gh3573TemplateHeader)
	writeGH3573File(t, filepath.Join(dir, "notes.md"), "anything at all\n")

	out, err := runGH3573EvalCmd(t, dir, "run", "--template", path, "--target", "notes.md", "--auto-mint=false", "--json")
	require.ErrorIs(t, err, eval.ErrEmptyRuleSet, "a template without rules must not evaluate")
	require.NotContains(t, out, `"composite_score": 5`)
	require.NotContains(t, out, `"passed": true`)
}

func TestEvalRun_DefaultAutoMintReportsOnlyPersistedTechnicalDebt_GH3573(t *testing.T) {
	root := setupGH3573Project(t)
	tmplPath := filepath.Join(root, "templates", "hygiene.yaml")
	writeGH3573File(t, tmplPath, gh3573TemplateHeader+"fast_path:\n  rules:\n    - no_raw_os_calls\n")
	dirtyGo := "package sample\n\nimport \"os\"\n\nfunc bad(p string) ([]byte, error) {\n\treturn os." + "ReadFile(p)\n}\n"
	writeGH3573File(t, filepath.Join(root, "sample", "bad.go"), dirtyGo)

	out, runErr := runGH3573EvalCmd(t, root, "run", "--template", tmplPath, "--target", "sample", "--json")
	require.Error(t, runErr, "failing evaluation must exit non-zero")
	require.Contains(t, runErr.Error(), "evaluation failed against template EVAL-GH3573")

	var result struct {
		Passed       bool     `json:"passed"`
		Remediations []string `json:"remediations"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &result), out)
	require.False(t, result.Passed)

	st, stErr := cliapp.GetObjectStorageForCommand(nil, root)
	require.NoError(t, stErr)
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	debts, listErr := st.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: objects.KindTechnicalDebt})
	require.NoError(t, listErr)
	require.Len(t, debts.Objects, len(result.Remediations), "every reported remediation must be a persisted technical_debt (and no more)")
	require.NotEmpty(t, result.Remediations, "default --auto-mint must persist a technical_debt for a failing run")
	for _, id := range result.Remediations {
		obj, readErr := st.Read(ctx, secCtx, id)
		require.NoError(t, readErr, "reported remediation %s must exist in the kernel", id)
		require.Equal(t, objects.KindTechnicalDebt, objects.GetString(obj, objects.FieldKeyKind))
	}
}
