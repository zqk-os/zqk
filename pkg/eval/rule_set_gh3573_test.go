package eval_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type recordingMinter struct {
	id    string
	err   error
	calls int
}

func (m *recordingMinter) MintRemediation(_ context.Context, _ *eval.EvalTemplate, _ *eval.EvalResult) (string, error) {
	m.calls++
	return m.id, m.err
}

func gh3573Template(rules ...string) *eval.EvalTemplate {
	return &eval.EvalTemplate{
		TemplateID:  "EVAL-GH3573",
		Title:       "GH3573",
		FastPath:    eval.FastPathSpec{Rules: rules},
		Dimensions:  map[string]eval.DimensionSpec{"HCODE": {Weight: 1.0, Threshold: 4.5}},
		Remediation: eval.RemediationSpec{AutoMint: true},
	}
}

func TestValidateTemplate_TypedRuleSetErrors_GH3573(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		rules []string
		want  error
	}{
		{"unknown_bare", []string{"no_such_rule"}, eval.ErrUnknownFastPathRule},
		{"unknown_check_type", []string{"bogus_check: x"}, eval.ErrUnknownFastPathRule},
		{"argument_on_bare_rule", []string{"no_raw_os_calls: x"}, eval.ErrUnknownFastPathRule},
		{"blank_entry", []string{"   "}, eval.ErrInvalidFastPathRule},
		{"empty_text_present", []string{"text_present:"}, eval.ErrInvalidFastPathRule},
		{"empty_new_file_matching", []string{"new_file_matching:  "}, eval.ErrInvalidFastPathRule},
		{"file_unchanged_without_target", []string{"file_unchanged: :abc"}, eval.ErrInvalidFastPathRule},
		{"non_numeric_line_limit", []string{"line_limit: many"}, eval.ErrInvalidFastPathRule},
		{"zero_word_limit", []string{"word_limit:0"}, eval.ErrInvalidFastPathRule},
		{"no_rules", nil, eval.ErrEmptyRuleSet},
		{"empty_rules", []string{}, eval.ErrEmptyRuleSet},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := eval.ValidateTemplate(gh3573Template(tc.rules...))
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestValidateTemplate_AcceptsEveryKnownRuleFormAndRubricOnly_GH3573(t *testing.T) {
	t.Parallel()
	require.NoError(t, eval.ValidateTemplate(gh3573Template(
		"no_raw_os_calls", "text_present: tier", "text_absent:x", "line_limit: 10",
		"word_limit:5", "new_file_matching: *.md", "file_unchanged: a.md", "file_unchanged:a.md:deadbeef",
	)))
	rubricOnly := gh3573Template()
	rubricOnly.RubricItems = []eval.RubricItem{{ID: "r1", CheckType: eval.CheckTypeTextPresent, Target: "a.md", Pattern: "x"}}
	require.NoError(t, eval.ValidateTemplate(rubricOnly))
	assert.Len(t, eval.SupportedFastPathRules(), 7)
}

func TestLoadTemplate_UnknownRuleIsTypedError_GH3573(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "unknown.yaml")
	doc := "template_id: EVAL-X\ntitle: X\nfast_path:\n  rules:\n    - no_such_rule\n"
	require.NoError(t, fileutil.WriteFile(path, []byte(doc), paths.FilePerm644))
	tmpl, err := eval.LoadTemplate(path)
	require.ErrorIs(t, err, eval.ErrUnknownFastPathRule)
	assert.Nil(t, tmpl)
	assert.Contains(t, err.Error(), "fast_path.rules[0]")
}

func writeGH3573DirtyGo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	src := "package dirty\n\nimport \"os\"\n\nfunc Run() { os." + "Exit(1) }\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "dirty.go"), []byte(src), paths.FilePerm644))
	return root
}

func TestEngineExecute_EmptyRuleSetFailsClosed_GH3573(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "notes.md"), []byte("hello\n"), paths.FilePerm644))
	for _, rules := range [][]string{nil, {""}, {"  ", "\t"}} {
		res, err := eval.NewEngine(root).Execute(context.Background(), gh3573Template(rules...), "notes.md")
		require.ErrorIs(t, err, eval.ErrEmptyRuleSet)
		assert.Nil(t, res, "an empty rule set must never produce a scored result")
	}
}

func TestEngineExecute_ReportsOnlyPersistedRemediations_GH3573(t *testing.T) {
	t.Parallel()
	root := writeGH3573DirtyGo(t)
	ctx := context.Background()

	noSink, err := eval.NewEngine(root).Execute(ctx, gh3573Template(eval.RuleNoRawOSCalls), "dirty.go")
	require.NoError(t, err)
	assert.False(t, noSink.Passed)
	assert.Empty(t, noSink.Remediations, "without a sink nothing was persisted, so nothing may be claimed")
	assert.Contains(t, noSink.RemediationError, eval.ErrRemediationNotRecorded.Error())

	failing := &recordingMinter{err: errors.New("disk full")}
	failed, err := eval.NewEngine(root).WithRemediationSink(failing).Execute(ctx, gh3573Template(eval.RuleNoRawOSCalls), "dirty.go")
	require.NoError(t, err)
	assert.Empty(t, failed.Remediations)
	assert.Equal(t, "disk full", failed.RemediationError)

	blank := &recordingMinter{id: "  "}
	blankRes, err := eval.NewEngine(root).WithRemediationSink(blank).Execute(ctx, gh3573Template(eval.RuleNoRawOSCalls), "dirty.go")
	require.NoError(t, err)
	assert.Empty(t, blankRes.Remediations)
	assert.Contains(t, blankRes.RemediationError, "empty identifier")

	optOut := gh3573Template(eval.RuleNoRawOSCalls)
	optOut.Remediation.AutoMint = false
	skipped := &recordingMinter{id: "TDE-1"}
	optRes, err := eval.NewEngine(root).WithRemediationSink(skipped).Execute(ctx, optOut, "dirty.go")
	require.NoError(t, err)
	assert.Zero(t, skipped.calls)
	assert.Empty(t, optRes.Remediations)
	assert.Empty(t, optRes.RemediationError)
	assert.NotContains(t, eval.FormatEvalResultMarkdown(noSink), "TD-EVAL-")
	assert.Contains(t, eval.FormatEvalResultMarkdown(noSink), "Remediation Not Recorded")
}

func TestBuildRemediationTechnicalDebt_SchemaRequiredFields_GH3573(t *testing.T) {
	t.Parallel()
	tmpl := gh3573Template(eval.RuleNoRawOSCalls)
	tmpl.Remediation.Priority = "Critical"
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	res := &eval.EvalResult{Target: "pkg/x", CompositeScore: 4.5, Violations: []eval.Violation{{Rule: "POL-CODE-006", Severity: "blocker", Message: "raw os"}}}

	obj := eval.BuildRemediationTechnicalDebt(tmpl, res, now)
	assert.Equal(t, objects.KindTechnicalDebt, obj[objects.FieldKeyKind])
	assert.Equal(t, objects.ObjectStatusOriginated, obj[objects.FieldKeyStatus])
	assert.Equal(t, "maintainability", obj[objects.FieldKeyDebtType])
	assert.Equal(t, "critical", obj[objects.FieldKeyImpactAssessment])
	assert.Equal(t, "2026-12-15", obj[objects.FieldKeyTargetResolutionDate])
	assert.Equal(t, "pkg/x", obj[objects.FieldKeyFilePath])
	assert.Contains(t, obj[objects.FieldKeyDescription], "POL-CODE-006")
	_, hasID := obj[objects.FieldKeyID]
	assert.False(t, hasID, "the kernel assigns the id; the engine must not invent one")

	tmpl.Remediation.Priority = "urgent"
	fallback := eval.BuildRemediationTechnicalDebt(tmpl, &eval.EvalResult{}, now)
	assert.Equal(t, "high", fallback[objects.FieldKeyImpactAssessment])
	_, hasPath := fallback[objects.FieldKeyFilePath]
	assert.False(t, hasPath)
}

func TestAuditEvalRuleSetAndRemediation_ASTAuditorZeroHighMedium_GH3573(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	files := []string{
		"rule_set.go", "remediation_sink.go", "engine.go", "template.go", "types.go", "markdown_report.go",
		"rule_set_gh3573_test.go", "eval_test.go",
		"../../cmd/zqk/eval/eval.go", "../../cmd/zqk/eval/remediation_minter.go",
		"../../cmd/zqk/eval/eval_rule_set_gh3573_test.go",
	}
	for _, file := range files {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, file)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
