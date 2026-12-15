package vector

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	vectorpkg "github.com/zqk-os/zqk/pkg/vector"
)

func TestAuditVectorFiles(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, filename := range []string{"vector.go", "telemetry.go"} {
		violations, err := auditor.AuditFile(filename)
		require.NoError(t, err, "auditing %s", filename)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("%s prohibited violation [%s] %s at line %d: %s",
					filename, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
	}
}

func TestVectorEvaluate_NVectorTelemetryAcrossFormats(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", root)

	// Seed active steering offset via pkg/steer Metabolizer.
	reg := vectorpkg.NewRegistry(root, nil)
	met := steerpkg.NewMetabolizer(root, reg, nil)
	outcome, err := met.Metabolize(context.Background(), "prioritize security strictly")
	require.NoError(t, err)
	require.NotEmpty(t, outcome.Adjustments)
	expectedSecOffset := round2(outcome.Adjustments[0].WeightDelta)

	type evalPayload struct {
		Results               []vectorpkg.EvaluationResult `json:"results" yaml:"results"`
		OverallHealthScore    float64                      `json:"overall_health_score" yaml:"overall_health_score"`
		TotalEvaluated        int                          `json:"total_evaluated" yaml:"total_evaluated"`
		BreachedCount         int                          `json:"breached_count" yaml:"breached_count"`
		BreachedVectorIDs     []string                     `json:"breached_vector_ids" yaml:"breached_vector_ids"`
		Telemetry             []VectorTelemetryEntry       `json:"telemetry" yaml:"telemetry"`
		ActiveSteeringOffsets map[string]float64           `json:"active_steering_offsets" yaml:"active_steering_offsets"`
	}

	assertTelemetry := func(t *testing.T, got evalPayload) {
		t.Helper()
		require.NotEmpty(t, got.Results)
		assert.Equal(t, len(got.Results), got.TotalEvaluated)
		assert.Equal(t, len(got.Results), len(got.Telemetry))
		assert.Equal(t, len(got.BreachedVectorIDs), got.BreachedCount)
		assert.True(t, sort.StringsAreSorted(got.BreachedVectorIDs), "breached_vector_ids must be sorted")
		require.NotNil(t, got.ActiveSteeringOffsets)
		assert.InDelta(t, expectedSecOffset, got.ActiveSteeringOffsets["VEC-SECURITY"], 0.001)

		foundSec := false
		for _, entry := range got.Telemetry {
			assert.InDelta(t, round2(entry.Score-entry.Threshold), entry.BreachDelta, 0.001)
			assert.Greater(t, entry.Weight, 0.0)
			if entry.VectorID == "VEC-SECURITY" {
				foundSec = true
				assert.InDelta(t, expectedSecOffset, entry.SteeringOffset, 0.001)
			}
		}
		assert.True(t, foundSec, "expected VEC-SECURITY in telemetry entries")
	}

	t.Run("json format", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "--all", "-f", "json"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))
		assert.Empty(t, stderr.String())

		var got evalPayload
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
		assertTelemetry(t, got)
	})

	t.Run("yaml format", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "--all", "-f", "yaml"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))
		assert.Empty(t, stderr.String())

		var got evalPayload
		require.NoError(t, yaml.Unmarshal(stdout.Bytes(), &got))
		assertTelemetry(t, got)
	})

	t.Run("table format exposes delta and steering offset", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "--all", "-f", "table"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))
		assert.Empty(t, stderr.String())

		out := stdout.String()
		assert.Contains(t, out, "delta=")
		assert.Contains(t, out, "offset=")
		assert.Contains(t, out, "Breached Vectors:")
	})

	t.Run("list table exposes OFFSET column while json/yaml remain vector slices", func(t *testing.T) {
		listCmd := NewVectorCmd()
		var tableOut bytes.Buffer
		listCmd.SetOut(&tableOut)
		listCmd.SetArgs([]string{"list"})
		require.NoError(t, listCmd.ExecuteContext(context.Background()))
		assert.Contains(t, tableOut.String(), "OFFSET")
		assert.Contains(t, tableOut.String(), "VEC-SECURITY")

		jsonCmd := NewVectorCmd()
		var jsonOut bytes.Buffer
		jsonCmd.SetOut(&jsonOut)
		jsonCmd.SetArgs([]string{"list", "-f", "json"})
		require.NoError(t, jsonCmd.ExecuteContext(context.Background()))
		var vecs []vectorpkg.Vector
		require.NoError(t, json.Unmarshal(jsonOut.Bytes(), &vecs))
		assert.NotEmpty(t, vecs)

		yamlCmd := NewVectorCmd()
		var yamlOut bytes.Buffer
		yamlCmd.SetOut(&yamlOut)
		yamlCmd.SetArgs([]string{"list", "-f", "yaml"})
		require.NoError(t, yamlCmd.ExecuteContext(context.Background()))
		var yVecs []vectorpkg.Vector
		require.NoError(t, yaml.Unmarshal(yamlOut.Bytes(), &yVecs))
		assert.NotEmpty(t, yVecs)
	})
}

func TestVectorEvaluate_EmptyWorkspaceActiveOffsetsNonNil(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", root)

	cmd := NewVectorCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"evaluate", "-f", "json"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))

	assert.Contains(t, stdout.String(), `"active_steering_offsets": {}`)
}

func TestVectorCmd_FailClosedDiagnosticsAndZeroMutation(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantError string
		wantHint  string
	}{
		{
			name:      "list invalid format",
			args:      []string{"list", "-f", "xml"},
			wantError: `unsupported format "xml"`,
			wantHint:  paths.CLIUsage("vector", "list", "--format", "json"),
		},
		{
			name:      "evaluate invalid format",
			args:      []string{"evaluate", "--all", "-f", "toml"},
			wantError: `unsupported format "toml"`,
			wantHint:  paths.CLIUsage("vector", "evaluate", "--format", "json"),
		},
		{
			name:      "steer invalid format",
			args:      []string{"steer", "VEC-SECURITY=+0.1", "-f", "csv"},
			wantError: `unsupported format "csv"`,
			wantHint:  paths.CLIUsage("vector", "steer", "--format", "json"),
		},
		{
			name:      "evaluate empty vector ID",
			args:      []string{"evaluate", "   "},
			wantError: "vector ID must not be empty",
			wantHint:  paths.CLIUsage("vector", "evaluate", "<vector-id>"),
		},
		{
			name:      "evaluate too many args",
			args:      []string{"evaluate", "VEC-SECURITY", "VEC-RELIABILITY"},
			wantError: "expected at most 1 vector ID argument",
			wantHint:  paths.CLIUsage("vector", "evaluate", "[vector-id|--all]"),
		},
		{
			name:      "evaluate vector ID with --all",
			args:      []string{"evaluate", "VEC-SECURITY", "--all"},
			wantError: "cannot specify both a vector ID",
			wantHint:  paths.CLIUsage("vector", "evaluate", "--all"),
		},
		{
			name:      "evaluate unknown vector ID",
			args:      []string{"evaluate", "VEC-UNKNOWN-999"},
			wantError: `evaluating vector "VEC-UNKNOWN-999"`,
			wantHint:  paths.CLIUsage("vector", "list"),
		},
		{
			name:      "steer malformed delta",
			args:      []string{"steer", "VEC-SECURITY=+bad"},
			wantError: `invalid delta value "+bad"`,
			wantHint:  paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"),
		},
		{
			name:      "steer malformed weight",
			args:      []string{"steer", "VEC-SECURITY:bad"},
			wantError: `invalid weight value "bad"`,
			wantHint:  paths.CLIUsage("vector", "steer", "VEC-SECURITY:0.85"),
		},
		{
			name:      "steer missing target",
			args:      []string{"steer", "=0.5"},
			wantError: "missing target vector",
			wantHint:  paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"),
		},
		{
			name:      "steer unparseable natural language",
			args:      []string{"steer", "completely unrelated phrase"},
			wantError: "could not identify target vector",
			wantHint:  paths.CLIUsage("vector", "steer", "VEC-SECURITY=+0.1"),
		},
		{
			name:      "steer unknown vector ID",
			args:      []string{"steer", "VEC-NOPE=+0.1"},
			wantError: `steering vector "VEC-NOPE"`,
			wantHint:  paths.CLIUsage("vector", "list"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("ZQK_PROJECT_ROOT", "")
			t.Setenv("ZQK_TEST_ROOT", root)

			cmd := NewVectorCmd()
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(tc.args)

			err := cmd.ExecuteContext(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
			assert.Contains(t, err.Error(), tc.wantHint)

			// Verify zero state mutation in workspace.
			dataDir := filepath.Join(root, paths.ProjectDataDir)
			assert.False(t, fileutil.Exists(dataDir),
				"expected zero state mutation on fail-closed error, but %s exists", dataDir)
		})
	}
}

func TestWriteVectorStructured_UnsupportedFormatIncludesUsageHint(t *testing.T) {
	cmd := NewListCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	handled, err := writeVectorStructured(cmd, "invalid-fmt", map[string]string{"k": "v"})
	assert.True(t, handled)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), paths.CLIUsage("vector", "list", "--format", "json")))
}
