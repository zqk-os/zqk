package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/systemcheck/policy"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type checkPolicyJSONPayload struct {
	Passed  bool            `json:"passed"`
	Results []policy.Result `json:"results"`
}

func setupCheckPolicyFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	workerDir := filepath.Join(root, "pkg", "worker")
	require.NoError(t, fileutil.MkdirAll(workerDir, paths.DirPerm755))

	workerFile := filepath.Join(workerDir, "worker.go")
	code := "package worker\n\nfunc Spawn() {\n\t" + "go" + " func() {\n\t\t_ = 1\n\t}()\n}\n"
	require.NoError(t, fileutil.WriteFile(workerFile, []byte(code), paths.FilePerm644))
	return root, workerFile
}

func executeCheckPolicyCmd(projectRoot string, args ...string) (string, error) {
	cmd := NewCheckPolicyCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	cmd.SetContext(ctx)
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	if args == nil {
		args = []string{}
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestNewCheckPolicyCmd_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	cmd := NewCheckPolicyCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "check-policy", cmd.Use)
	assert.NotNil(t, cmd.Flags().Lookup("all"))
	assert.NotNil(t, cmd.Flags().Lookup("files"))
	assert.NotNil(t, cmd.Flags().Lookup("scope"))
	assert.NotNil(t, cmd.Flags().Lookup("verbose"))
	assert.NotNil(t, cmd.Flags().Lookup("format"))
}

func TestCheckPolicy_OperationalProof_StructuredFormats(t *testing.T) {
	t.Parallel()
	root, _ := setupCheckPolicyFixture(t)

	// JSON output surfaces passed, results, and warnings
	jsonOut, err := executeCheckPolicyCmd(root, "goroutines", "--format", "json")
	require.NoError(t, err)

	var payload checkPolicyJSONPayload
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.True(t, payload.Passed)
	require.Len(t, payload.Results, 1)
	assert.Equal(t, "goroutines", payload.Results[0].GateName)
	assert.True(t, payload.Results[0].Passed)
	require.Len(t, payload.Results[0].Warnings, 1)
	assert.Contains(t, payload.Results[0].Warnings[0], "worker.go")

	// YAML output surfaces structured keys and warnings
	yamlOut, err := executeCheckPolicyCmd(root, "goroutines", "--format", "yaml")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "passed: true")
	assert.Contains(t, yamlOut, "gate_name: goroutines")
	assert.Contains(t, yamlOut, "warnings:")
	assert.Contains(t, yamlOut, "worker.go")

	// JSONL output emits a single structured JSON record
	jsonlOut, err := executeCheckPolicyCmd(root, "goroutines", "--format", "jsonl")
	require.NoError(t, err)
	trimmedLine := strings.TrimSpace(jsonlOut)
	require.NotEmpty(t, trimmedLine)
	var linePayload checkPolicyJSONPayload
	require.NoError(t, json.Unmarshal([]byte(trimmedLine), &linePayload))
	assert.True(t, linePayload.Passed)
	require.Len(t, linePayload.Results, 1)
	require.Len(t, linePayload.Results[0].Warnings, 1)
}

func TestCheckPolicy_OperationalProof_VerboseWarnings(t *testing.T) {
	t.Parallel()
	root, _ := setupCheckPolicyFixture(t)

	// Default (non-verbose) table mode omits per-warning lines
	defaultOut, err := executeCheckPolicyCmd(root, "goroutines")
	require.NoError(t, err)
	assert.Contains(t, defaultOut, "✅ PASS: goroutines")
	assert.NotContains(t, defaultOut, "⚠")

	// Verbose table mode prints each warning cleanly under the gate line
	verboseOut, err := executeCheckPolicyCmd(root, "goroutines", "--verbose")
	require.NoError(t, err)
	assert.Contains(t, verboseOut, "✅ PASS: goroutines")
	assert.Contains(t, verboseOut, "   ⚠ ")
	assert.Contains(t, verboseOut, "worker.go")
}

func TestCheckPolicy_NegativeBoundary_FailingGateOutput(t *testing.T) {
	t.Parallel()
	root, workerFile := setupCheckPolicyFixture(t)

	// JSON format still emits full structured payload before returning error
	jsonOut, err := executeCheckPolicyCmd(root, "goroutines", "--files", workerFile, "--format", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "one or more policy gates failed")

	var payload checkPolicyJSONPayload
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.False(t, payload.Passed)
	require.Len(t, payload.Results, 1)
	assert.False(t, payload.Results[0].Passed)
	require.Len(t, payload.Results[0].Violations, 1)
	assert.Contains(t, payload.Results[0].Violations[0], "worker.go")

	// Table format prints FAIL banner and bulleted violations
	tableOut, err := executeCheckPolicyCmd(root, "goroutines", "--files", workerFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "one or more policy gates failed")
	assert.Contains(t, tableOut, "❌ FAIL: goroutines")
	assert.Contains(t, tableOut, "   • ")
	assert.Contains(t, tableOut, "worker.go")
}
