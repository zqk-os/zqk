package system

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"gopkg.in/yaml.v3"
)

const (
	verdictTestIssuedID       = "BLI-ISSUED"
	verdictTestWithheldID     = "BLI-WITHHELD"
	verdictTestSkippedID      = "BLI-SKIPPED"
	verdictTestReason         = "AST audit found 2 structural violations"
	verdictTestGateErr        = "QA Auditor has not issued a verified QASuccess for BLI-SKIPPED"
	verdictTestReplacedErr    = "gate error should be replaced by auditor reason"
	verdictTestBlankReason    = "   "
	verdictTestEnvProjectRoot = "ZQK_PROJECT_ROOT"
	verdictTestRootUse        = "zqk"
	verdictTestFormatShort    = "f"
	verdictTestFormatUsage    = "Output format"
	verdictTestFormatJSON     = "json"
	verdictTestFormatJSONL    = "jsonl"
	verdictTestFormatYAML     = "yaml"
	verdictTestFormatYML      = "yml"
	verdictKeyAudited         = "audited"
	verdictKeyIssued          = "issued"
	verdictKeyWithheld        = "withheld"
	verdictKeyVerdicts        = "verdicts"
	verdictKeyID              = "id"
	verdictKeyStatus          = "status"
	verdictKeyReason          = "reason"
	verdictTagReasonOmitEmpty = "reason,omitempty"
	verdictJSONNullArray      = `"verdicts": null`
	verdictTagJSON            = "json"
	verdictTagYAML            = "yaml"
)

func TestFormatOnceVerdicts_ReportsIssuedWithheldAndFallbackReason(t *testing.T) {
	verify, lastReason := sampleVerdictFixtures()

	got := formatOnceVerdicts([]string{verdictTestIssuedID, verdictTestWithheldID, verdictTestSkippedID}, verify, lastReason)

	assert.Equal(t,
		"truth-sentinel: BLI-ISSUED: QASuccess issued\n"+
			"truth-sentinel: BLI-WITHHELD: QASuccess withheld: "+verdictTestReason+"\n"+
			"truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n",
		got)
}

func TestFormatOnceVerdicts_BlankAuditorReasonFallsBackToGateError(t *testing.T) {
	verify := func(string) error { return errors.New(verdictTestGateErr) }
	lastReason := func(string) (string, bool) { return verdictTestBlankReason, true }

	got := formatOnceVerdicts([]string{verdictTestSkippedID}, verify, lastReason)

	assert.Equal(t, "truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n", got)
}

func TestFormatOnceVerdicts_NoIDsRendersNothing(t *testing.T) {
	assert.Empty(t, formatOnceVerdicts(nil, func(string) error { return nil }, func(string) (string, bool) { return "", false }))
}

func sampleVerdictFixtures() (func(string) error, func(string) (string, bool)) {
	verify := func(id string) error {
		switch id {
		case verdictTestIssuedID:
			return nil
		case verdictTestSkippedID:
			return errors.New(verdictTestGateErr)
		default:
			return errors.New(verdictTestReplacedErr)
		}
	}
	reasons := map[string]string{verdictTestWithheldID: verdictTestReason}
	lastReason := func(id string) (string, bool) {
		r, ok := reasons[id]
		return r, ok
	}
	return verify, lastReason
}

func sampleOnceVerdictReport() truthSentinelOnceReport {
	verify, lastReason := sampleVerdictFixtures()
	return buildOnceVerdictReport(
		[]string{verdictTestIssuedID, verdictTestWithheldID, verdictTestSkippedID},
		verify,
		lastReason,
	)
}

func newTruthSentinelTestCmd(t *testing.T, format string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	t.Setenv(verdictTestEnvProjectRoot, t.TempDir())

	root := &cobra.Command{Use: verdictTestRootUse}
	root.PersistentFlags().StringP(cli.FlagFormat, verdictTestFormatShort, "", verdictTestFormatUsage)
	cmd := NewTruthSentinelCmd()
	root.AddCommand(cmd)

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	if format != "" {
		require.NoError(t, root.PersistentFlags().Set(cli.FlagFormat, format))
	}
	return cmd, &buf
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertMatchingStructTags(t *testing.T, typ reflect.Type, expected map[string]string) {
	t.Helper()
	for fieldName, wantTag := range expected {
		field, ok := typ.FieldByName(fieldName)
		require.True(t, ok, "missing field %s on %s", fieldName, typ.Name())
		assert.Equal(t, wantTag, field.Tag.Get(verdictTagJSON), "%s.%s json tag", typ.Name(), fieldName)
		assert.Equal(t, wantTag, field.Tag.Get(verdictTagYAML), "%s.%s yaml tag", typ.Name(), fieldName)
	}
}

func TestTruthSentinelVerdict_StaticFloor_SchemaTags(t *testing.T) {
	assertMatchingStructTags(t, reflect.TypeOf(truthSentinelOnceReport{}), map[string]string{
		"Audited":  verdictKeyAudited,
		"Issued":   verdictKeyIssued,
		"Withheld": verdictKeyWithheld,
		"Verdicts": verdictKeyVerdicts,
	})
	assertMatchingStructTags(t, reflect.TypeOf(truthSentinelVerdict{}), map[string]string{
		"ID":     verdictKeyID,
		"Status": verdictKeyStatus,
		"Reason": verdictTagReasonOmitEmpty,
	})

	report := sampleOnceVerdictReport()
	jsonBytes, err := json.Marshal(report)
	require.NoError(t, err)
	yamlBytes, err := yaml.Marshal(report)
	require.NoError(t, err)

	var jsonMap, yamlMap map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &jsonMap))
	require.NoError(t, yaml.Unmarshal(yamlBytes, &yamlMap))

	wantTopKeys := []string{verdictKeyAudited, verdictKeyIssued, verdictKeyVerdicts, verdictKeyWithheld}
	assert.Equal(t, wantTopKeys, sortedMapKeys(jsonMap))
	assert.Equal(t, wantTopKeys, sortedMapKeys(yamlMap))
}

func TestTruthSentinelVerdict_OperationalDynamic_JSONYAMLAndTextParity(t *testing.T) {
	report := sampleOnceVerdictReport()
	wantVerdicts := []truthSentinelVerdict{
		{ID: verdictTestIssuedID, Status: truthSentinelStatusIssued},
		{ID: verdictTestWithheldID, Status: truthSentinelStatusWithheld, Reason: verdictTestReason},
		{ID: verdictTestSkippedID, Status: truthSentinelStatusWithheld, Reason: verdictTestGateErr},
	}

	structuredCases := []struct {
		name      string
		formats   []string
		unmarshal func([]byte, any) error
	}{
		{name: verdictTestFormatJSON, formats: []string{verdictTestFormatJSON, verdictTestFormatJSONL}, unmarshal: json.Unmarshal},
		{name: verdictTestFormatYAML, formats: []string{verdictTestFormatYAML, verdictTestFormatYML}, unmarshal: yaml.Unmarshal},
	}
	for _, tc := range structuredCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fmtVal := range tc.formats {
				cmd, buf := newTruthSentinelTestCmd(t, fmtVal)
				require.NoError(t, writeOnceVerdictOutput(cmd, report))

				var decoded truthSentinelOnceReport
				require.NoError(t, tc.unmarshal(buf.Bytes(), &decoded))
				assert.Equal(t, 3, decoded.Audited)
				assert.Equal(t, 1, decoded.Issued)
				assert.Equal(t, 2, decoded.Withheld)
				assert.Equal(t, wantVerdicts, decoded.Verdicts)
			}
		})
	}

	t.Run("default plain text", func(t *testing.T) {
		textCmd, textBuf := newTruthSentinelTestCmd(t, "")
		require.NoError(t, writeOnceVerdictOutput(textCmd, report))
		assert.Equal(t,
			"truth-sentinel: BLI-ISSUED: QASuccess issued\n"+
				"truth-sentinel: BLI-WITHHELD: QASuccess withheld: "+verdictTestReason+"\n"+
				"truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n"+
				"truth-sentinel: audited 3 id(s)\n",
			textBuf.String(),
		)
	})
}

func TestTruthSentinelVerdict_NegativeBoundary_EmptyIDsAndBlankReasonFallback(t *testing.T) {
	t.Run("empty ids produce audited=0 and non-null empty verdicts array", func(t *testing.T) {
		for _, ids := range [][]string{nil, {}} {
			report := buildOnceVerdictReport(ids, func(string) error { return nil }, nil)
			cmd, buf := newTruthSentinelTestCmd(t, verdictTestFormatJSON)
			require.NoError(t, writeOnceVerdictOutput(cmd, report))

			assert.NotContains(t, buf.String(), verdictJSONNullArray)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &raw))
			verdicts, ok := raw[verdictKeyVerdicts].([]any)
			require.True(t, ok, "verdicts must serialize as a JSON array, not null")
			assert.Empty(t, verdicts)

			var decoded truthSentinelOnceReport
			require.NoError(t, json.Unmarshal(buf.Bytes(), &decoded))
			assert.Equal(t, 0, decoded.Audited)
			assert.Equal(t, 0, decoded.Issued)
			assert.Equal(t, 0, decoded.Withheld)
			assert.NotNil(t, decoded.Verdicts)
			assert.Empty(t, decoded.Verdicts)
		}
	})

	t.Run("blank disparity reason falls back and issued verdicts omit reason", func(t *testing.T) {
		verify := func(id string) error {
			if id == verdictTestIssuedID {
				return nil
			}
			return errors.New(verdictTestGateErr)
		}
		lastReason := func(string) (string, bool) { return verdictTestBlankReason, true }
		report := buildOnceVerdictReport([]string{verdictTestIssuedID, verdictTestSkippedID}, verify, lastReason)

		textCmd, textBuf := newTruthSentinelTestCmd(t, "")
		require.NoError(t, writeOnceVerdictOutput(textCmd, report))
		assert.Equal(t,
			"truth-sentinel: BLI-ISSUED: QASuccess issued\n"+
				"truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n"+
				"truth-sentinel: audited 2 id(s)\n",
			textBuf.String(),
		)

		for _, format := range []string{verdictTestFormatJSON, verdictTestFormatYAML} {
			cmd, buf := newTruthSentinelTestCmd(t, format)
			require.NoError(t, writeOnceVerdictOutput(cmd, report))

			var raw map[string]any
			var decoded truthSentinelOnceReport
			unmarshal := yaml.Unmarshal
			if format == verdictTestFormatJSON {
				unmarshal = json.Unmarshal
			}
			require.NoError(t, unmarshal(buf.Bytes(), &raw))
			require.NoError(t, unmarshal(buf.Bytes(), &decoded))

			require.Len(t, decoded.Verdicts, 2)
			assert.Equal(t, truthSentinelStatusIssued, decoded.Verdicts[0].Status)
			assert.Empty(t, decoded.Verdicts[0].Reason)
			assert.Equal(t, truthSentinelStatusWithheld, decoded.Verdicts[1].Status)
			assert.Equal(t, verdictTestGateErr, decoded.Verdicts[1].Reason)

			verdicts, ok := raw[verdictKeyVerdicts].([]any)
			require.True(t, ok)
			require.Len(t, verdicts, 2)
			issuedMap, ok := verdicts[0].(map[string]any)
			require.True(t, ok)
			_, hasReason := issuedMap[verdictKeyReason]
			assert.False(t, hasReason, "issued verdict must omit reason key in %s output", format)
		}
	})
}
