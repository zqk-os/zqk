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

const (
	envProjectRoot = "ZQK_PROJECT_ROOT"
	envTestRoot    = "ZQK_TEST_ROOT"
	vecSecurityID  = "VEC-SECURITY"
	steerDelta     = "VEC-SECURITY=+0.1"
	steerWeight    = "VEC-SECURITY:0.85"
	flagFormat     = "-f"
)

// evalPayload mirrors the structured output of `zqk vector evaluate`.
type evalPayload struct {
	Results               []vectorpkg.EvaluationResult `json:"results" yaml:"results"`
	OverallHealthScore    float64                      `json:"overall_health_score" yaml:"overall_health_score"`
	TotalEvaluated        int                          `json:"total_evaluated" yaml:"total_evaluated"`
	BreachedCount         int                          `json:"breached_count" yaml:"breached_count"`
	BreachedVectorIDs     []string                     `json:"breached_vector_ids" yaml:"breached_vector_ids"`
	Telemetry             []VectorTelemetryEntry       `json:"telemetry" yaml:"telemetry"`
	ActiveSteeringOffsets map[string]float64           `json:"active_steering_offsets" yaml:"active_steering_offsets"`
}

// isolateRoot points the vector command at a fresh temp workspace.
func isolateRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv(envProjectRoot, "")
	t.Setenv(envTestRoot, root)
	return root
}

// runVector executes the vector command and returns stdout, stderr and the error.
func runVector(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewVectorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return stdout.String(), stderr.String(), err
}

// mustRunVector executes the vector command, requires success and clean stderr.
func mustRunVector(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, err := runVector(t, args...)
	require.NoError(t, err)
	assert.Empty(t, stderr)
	return stdout
}

func assertEvalTelemetry(t *testing.T, got evalPayload, expectedSecOffset float64) {
	t.Helper()
	require.NotEmpty(t, got.Results)
	assert.Equal(t, len(got.Results), got.TotalEvaluated)
	assert.Equal(t, len(got.Results), len(got.Telemetry))
	assert.Equal(t, len(got.BreachedVectorIDs), got.BreachedCount)
	assert.True(t, sort.StringsAreSorted(got.BreachedVectorIDs), "breached_vector_ids must be sorted")
	require.NotNil(t, got.ActiveSteeringOffsets)
	assert.InDelta(t, expectedSecOffset, got.ActiveSteeringOffsets[vecSecurityID], 0.001)

	foundSec := false
	for _, entry := range got.Telemetry {
		assert.InDelta(t, round2(entry.Score-entry.Threshold), entry.BreachDelta, 0.001)
		assert.Greater(t, entry.Weight, 0.0)
		if entry.VectorID == vecSecurityID {
			foundSec = true
			assert.InDelta(t, expectedSecOffset, entry.SteeringOffset, 0.001)
		}
	}
	assert.True(t, foundSec, "expected VEC-SECURITY in telemetry entries")
}

// seedSecurityOffset seeds an active steering offset and returns its rounded weight delta.
func seedSecurityOffset(t *testing.T, root string) float64 {
	t.Helper()
	reg := vectorpkg.NewRegistry(root, nil)
	met := steerpkg.NewMetabolizer(root, reg, nil)
	outcome, err := met.Metabolize(context.Background(), "prioritize security strictly")
	require.NoError(t, err)
	require.NotEmpty(t, outcome.Adjustments)
	return round2(outcome.Adjustments[0].WeightDelta)
}

func TestVectorEvaluate_NVectorTelemetryAcrossFormats(t *testing.T) {
	root := isolateRoot(t)
	expectedSecOffset := seedSecurityOffset(t, root)

	t.Run("json format", func(t *testing.T) {
		out := mustRunVector(t, "evaluate", "--all", flagFormat, "json")
		var got evalPayload
		require.NoError(t, json.Unmarshal([]byte(out), &got))
		assertEvalTelemetry(t, got, expectedSecOffset)
	})

	t.Run("yaml format", func(t *testing.T) {
		out := mustRunVector(t, "evaluate", "--all", flagFormat, "yaml")
		var got evalPayload
		require.NoError(t, yaml.Unmarshal([]byte(out), &got))
		assertEvalTelemetry(t, got, expectedSecOffset)
	})

	t.Run("table format exposes delta and steering offset", func(t *testing.T) {
		out := mustRunVector(t, "evaluate", "--all", flagFormat, "table")
		assert.Contains(t, out, "delta=")
		assert.Contains(t, out, "offset=")
		assert.Contains(t, out, "Breached Vectors:")
	})

	t.Run("list table exposes OFFSET column while json/yaml remain vector slices", func(t *testing.T) {
		tableOut := mustRunVector(t, "list")
		assert.Contains(t, tableOut, "OFFSET")
		assert.Contains(t, tableOut, vecSecurityID)

		var vecs []vectorpkg.Vector
		require.NoError(t, json.Unmarshal([]byte(mustRunVector(t, "list", flagFormat, "json")), &vecs))
		assert.NotEmpty(t, vecs)

		var yVecs []vectorpkg.Vector
		require.NoError(t, yaml.Unmarshal([]byte(mustRunVector(t, "list", flagFormat, "yaml")), &yVecs))
		assert.NotEmpty(t, yVecs)
	})
}

func TestVectorEvaluate_EmptyWorkspaceActiveOffsetsNonNil(t *testing.T) {
	isolateRoot(t)
	out := mustRunVector(t, "evaluate", flagFormat, "json")
	assert.Contains(t, out, `"active_steering_offsets": {}`)
}

type failClosedCase struct {
	name      string
	args      []string
	wantError string
	wantHint  string
}

func failClosedCases() []failClosedCase {
	return []failClosedCase{
		{"list invalid format", []string{"list", flagFormat, "xml"}, `unsupported format "xml"`,
			paths.CLIUsage("vector", "list", "--format", "json")},
		{"evaluate invalid format", []string{"evaluate", "--all", flagFormat, "toml"}, `unsupported format "toml"`,
			paths.CLIUsage("vector", "evaluate", "--format", "json")},
		{"steer invalid format", []string{"steer", steerDelta, flagFormat, "csv"}, `unsupported format "csv"`,
			paths.CLIUsage("vector", "steer", "--format", "json")},
		{"evaluate empty vector ID", []string{"evaluate", "   "}, "vector ID must not be empty",
			paths.CLIUsage("vector", "evaluate", "<vector-id>")},
		{"evaluate too many args", []string{"evaluate", vecSecurityID, "VEC-RELIABILITY"},
			"expected at most 1 vector ID argument",
			paths.CLIUsage("vector", "evaluate", "[vector-id|--all]")},
		{"evaluate vector ID with --all", []string{"evaluate", vecSecurityID, "--all"},
			"cannot specify both a vector ID",
			paths.CLIUsage("vector", "evaluate", "--all")},
		{"evaluate unknown vector ID", []string{"evaluate", "VEC-UNKNOWN-999"},
			`evaluating vector "VEC-UNKNOWN-999"`,
			paths.CLIUsage("vector", "list")},
		{"steer malformed delta", []string{"steer", "VEC-SECURITY=+bad"}, `invalid delta value "+bad"`,
			paths.CLIUsage("vector", "steer", steerDelta)},
		{"steer malformed weight", []string{"steer", "VEC-SECURITY:bad"}, `invalid weight value "bad"`,
			paths.CLIUsage("vector", "steer", steerWeight)},
		{"steer missing target", []string{"steer", "=0.5"}, "missing target vector",
			paths.CLIUsage("vector", "steer", steerDelta)},
		{"steer unparseable natural language", []string{"steer", "completely unrelated phrase"},
			"could not identify target vector",
			paths.CLIUsage("vector", "steer", steerDelta)},
		{"steer unknown vector ID", []string{"steer", "VEC-NOPE=+0.1"}, `steering vector "VEC-NOPE"`,
			paths.CLIUsage("vector", "list")},
	}
}

func TestVectorCmd_FailClosedDiagnosticsAndZeroMutation(t *testing.T) {
	for _, tc := range failClosedCases() {
		t.Run(tc.name, func(t *testing.T) {
			root := isolateRoot(t)
			_, _, err := runVector(t, tc.args...)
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
