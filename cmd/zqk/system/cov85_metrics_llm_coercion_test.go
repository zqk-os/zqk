package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/telemetry/llmtranscript"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cov85PlannerTranscript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-06T18:00:00Z","content":"Build parser"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-06T18:00:01Z","input_tokens":500,"output_tokens":40,"tool_calls":[{"name":"run_command","args":{"CommandLine":"echo hello"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-06T18:00:02Z","content":"Command exited with code 0.\nhello\n"}
`

const cov85UserOnlyTranscript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-06T18:00:00Z","content":"Hello"}
`

func cov85RunLLMMetrics(t *testing.T, body string, args ...string) string {
	t.Helper()
	logFile := filepath.Join(t.TempDir(), "transcript.jsonl")
	require.NoError(t, fileutil.WriteFile(logFile, []byte(body), 0o600))

	var out bytes.Buffer
	cmd := NewLLMMetricsCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--file", logFile}, args...))
	require.NoError(t, cmd.Execute())
	return out.String()
}

func TestCov85LLMMetrics_YAMLFormatAppliesModelOverride(t *testing.T) {
	out := cov85RunLLMMetrics(t, cov85PlannerTranscript, "--format", "yaml", "--model", "  override-model  ")

	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(out), &doc))
	assert.NotEmpty(t, doc)
	assert.False(t, strings.HasPrefix(strings.TrimSpace(out), "{"), "yaml output must not be JSON: %s", out)
	assert.Contains(t, out, "override-model")
	assert.NotContains(t, out, "  override-model  ")
}

func TestCov85LLMMetrics_TableReportsNoTurnsForUserOnlyTranscript(t *testing.T) {
	out := cov85RunLLMMetrics(t, cov85UserOnlyTranscript, "--format", "table")

	assert.Contains(t, out, "Conversations Analyzed: 1 | Total Steps: 1 | Total Evaluated Turns: 0")
	assert.Contains(t, out, "No model interaction turns detected.")
	assert.NotContains(t, out, "RANK")
}

func TestCov85FormatTableReport_RendersFailureArchetypesAndHoningTips(t *testing.T) {
	longSample := "exit status 1:\n" + strings.Repeat("permission denied ", 10)
	report := &llmtranscript.EvaluationReport{
		ConversationsAnalyzed: 2,
		TotalSteps:            9,
		TotalTurns:            4,
		ModelRankings: []llmtranscript.ModelMetrics{
			{
				Model: "model-a", Rank: 1, CompositeScore: 72.5, ToolAccuracy: 0.75, SelfCorrectionRate: 0.5,
				SuccessfulToolCalls: 3, TotalToolCalls: 4, TokensPerSuccess: 180.4,
				TopFailurePatterns: []llmtranscript.FailurePattern{
					{Tool: "run_command", Pattern: "non_zero_exit", Count: 2, Sample: longSample},
					{Tool: "view_file", Pattern: "not_found", Count: 1},
				},
				PromptHoningTips: []string{"Verify paths before reading files."},
			},
			{Model: "model-b", Rank: 2, CompositeScore: 40, ToolAccuracy: 1, TotalToolCalls: 1, SuccessfulToolCalls: 1},
		},
	}

	out := formatTableReport(report)

	assert.Contains(t, out, "Conversations Analyzed: 2 | Total Steps: 9 | Total Evaluated Turns: 4")
	assert.Contains(t, out, "TOKENS/SUCCESS")
	assert.Contains(t, out, "72.5/100")
	assert.Contains(t, out, "75.0%")
	assert.Contains(t, out, "3/4")
	assert.Contains(t, out, "--- Empirical Failure Archetypes: model-a ---")
	assert.Contains(t, out, "[run_command] non_zero_exit (count: 2)")
	assert.Contains(t, out, "[view_file] not_found (count: 1)")
	assert.Contains(t, out, "--- Actionable Prompt Honing Guidance: model-a ---")
	assert.Contains(t, out, "→ Verify paths before reading files.")
	assert.NotContains(t, out, "Archetypes: model-b")
	assert.NotContains(t, out, "Guidance: model-b")
	assert.Equal(t, 1, strings.Count(out, "Sample: "), "only patterns with a sample render a Sample line")

	sampleLine := cov85LineWithPrefix(t, out, "    Sample: ")
	assert.Len(t, sampleLine, 80)
	assert.True(t, strings.HasSuffix(sampleLine, "..."), "long sample must be truncated: %q", sampleLine)
	assert.Contains(t, sampleLine, "exit status 1: permission denied")
}

func cov85Field(fieldType, pattern string) map[string]any {
	field := map[string]any{objects.FieldKeyType: fieldType}
	if pattern != "" {
		field["validation"] = map[string]any{"pattern": pattern}
	}
	return field
}

func TestCov85CoerceType_SpecFieldDispatchAndPatternRepair(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	createdAt := time.Date(2026, 7, 29, 10, 15, 0, 0, time.UTC)
	idPattern := `^[A-Z]+-\d{3,}$`
	dateTimePattern := `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`

	cases := []struct {
		name  string
		value any
		field map[string]any
		want  any
	}{
		{"string field repairs lowercase id", "req-999", cov85Field("string", idPattern), "REQ-999"},
		{"string field keeps value when pattern cannot repair", "hello", cov85Field("xsd:string", idPattern), "hello"},
		{"text field stringifies int", 42, cov85Field("text", ""), "42"},
		{"datetime time.Time repaired through pattern", createdAt, cov85Field("datetime", dateTimePattern), "2026-07-29T10:15:00Z"},
		{"datetime time.Time without pattern is left alone", createdAt, cov85Field("xsd:dateTime", ""), nil},
		{"integer field rejects words", "many", cov85Field("integer", ""), nil},
		{"float field rejects bool", true, cov85Field("float", ""), nil},
		{"boolean field rejects float", 1.5, cov85Field("bool", ""), nil},
		{"date field rejects non-string", 20260729, cov85Field("xsd:date", ""), nil},
		{"object field rejects unparseable text", "{broken", cov85Field("map", ""), nil},
		{"non-map validation is ignored", "abc", map[string]any{objects.FieldKeyType: "integer", "validation": "pattern"}, nil},
		{"nil value for map field becomes empty object", nil, cov85Field("map", ""), map[string]any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, coerceType("f", tc.value, tc.field, logger))
		})
	}
}

func TestCov85CoerceScalars_UnsupportedAndAlternateTypes(t *testing.T) {
	assert.Equal(t, "7", *coerceToString(7))
	assert.Equal(t, "[a b]", *coerceToString([]string{"a", "b"}))
	assert.Nil(t, coerceToInt(true))
	assert.Nil(t, coerceToFloat([]int{1}))
	assert.True(t, *coerceToBool(int64(9)))
	assert.False(t, *coerceToBool(int64(0)))
	assert.True(t, *coerceToBool("TRUE"))
	assert.Nil(t, coerceToBool(2.0))
}

func TestCov85CoerceDates_FallbacksAndRejections(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)

	assert.Nil(t, coerceToDateTime("   ", logger))
	assert.Nil(t, coerceToDateTime("yesterday", logger))
	assert.Nil(t, coerceToDateTime(time.Now(), logger))
	assert.Equal(t, "2026-07-29T10:00:00Z", *coerceToDateTime("2026/07/29 10:00:00", logger))

	assert.Equal(t, "2026-07-29", *coerceToDate("2026-07-29T10:00:00Z", logger))
	assert.Equal(t, "2026-07-29", *coerceToDate("07/29/2026", logger))
	assert.Equal(t, "2026-13-45", *coerceToDate("2026-13-45", logger))
	assert.Nil(t, coerceToDate("26-7-29Tnoon", logger))
	assert.Nil(t, coerceToDate("someday", logger))
	assert.Nil(t, coerceToDate(nil, logger))
}

func TestCov85CoerceToObject_QuotedSentinelAndNestedStrings(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)

	cases := []struct {
		name  string
		value string
		want  map[string]any
	}{
		{"yaml single-quoted json", `'{"create": 3}'`, map[string]any{"create": float64(3)}},
		{"yaml single-quoted inline map", `'a: 1'`, map[string]any{"a": 1}},
		{"quoted sentinel", `"null"`, map[string]any{}},
		{"sentinel n/a", " N/A ", map[string]any{}},
		{"quoted empty json string", `"\"\""`, map[string]any{}},
		{"quoted empty object string", `"\"{}\""`, map[string]any{}},
		{"double-encoded object", `"\"{\\\"k\\\":\\\"v\\\"}\""`, map[string]any{"k": "v"}},
		{"quoted plain word", `"\"plain\""`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, coerceToObject(tc.value, logger))
		})
	}
}

func cov85LineWithPrefix(t *testing.T, text, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("no line with prefix %q in:\n%s", prefix, text)
	return ""
}
