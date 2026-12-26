package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("forced yaml marshal error")
}

func writeTestDisparityRequest(t *testing.T, projectRoot, dispID, attID string) {
	t.Helper()
	disp := guard.DisparityRequest{
		ID:            dispID,
		AttestationID: attID,
		JournalHead:   "genesis",
		DeclaredFiles: []string{"a.go"},
		ActualFiles:   []string{"a.go", "b.go"},
		AddedFiles:    []string{"b.go"},
		Nonce:         "0123456789abcdef",
		ExpiresAt:     "2099-01-01T00:00:00Z",
		CreatedAt:     "2026-01-01T00:00:00Z",
		Reason:        "boundary test disparity",
	}
	target := guard.DisparityFilePath(projectRoot, dispID)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(target), paths.DirPerm755))
	data, err := json.MarshalIndent(disp, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(target, data, paths.FilePerm600))
}

func TestGate_ApproveDisparityOverrideFormatsAndErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	approverKey := setupTestApproverKey(t, proj.Root, "ACC-DISP-APPROVER", []string{"approver"})

	// Missing disparity ID returns error from guard.ApproveDisparity.
	_, err := executeGate(t, proj.Root, "approve", "DSP-DOES-NOT-EXIST", "--key", approverKey)
	require.Error(t, err)

	// Text output path for DSP-* override approval.
	writeTestDisparityRequest(t, proj.Root, "DSP-TEXT-001", "ATT-TEXT-001")
	textOut, err := executeGate(t, proj.Root, "approve", "DSP-TEXT-001", "--key", approverKey)
	require.NoError(t, err, "approve disparity text failed: %s", textOut)
	assert.Contains(t, textOut, "Disparity override signed and recorded.")
	assert.Contains(t, textOut, "DSP-TEXT-001")
	assert.Contains(t, textOut, "ATT-TEXT-001")
	assert.Contains(t, textOut, "ACC-DISP-APPROVER")

	// JSON output path for DSP-* override approval.
	writeTestDisparityRequest(t, proj.Root, "DSP-JSON-001", "ATT-JSON-001")
	jsonOut, err := executeGate(t, proj.Root, "approve", "DSP-JSON-001", "--key", approverKey, "--json")
	require.NoError(t, err, "approve disparity json failed: %s", jsonOut)
	var jsonTok guard.SignedOverrideToken
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonTok))
	assert.Equal(t, "DSP-JSON-001", jsonTok.DisparityID)
	assert.Equal(t, "ACC-DISP-APPROVER", jsonTok.ApproverAccountID)

	// YAML output path for DSP-* override approval.
	writeTestDisparityRequest(t, proj.Root, "DSP-YAML-001", "ATT-YAML-001")
	yamlOut, err := executeGate(t, proj.Root, "approve", "DSP-YAML-001", "--key", approverKey, "--format", "yaml")
	require.NoError(t, err, "approve disparity yaml failed: %s", yamlOut)
	var yamlTok guard.SignedOverrideToken
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlTok))
	assert.Equal(t, "DSP-YAML-001", yamlTok.DisparityID)
	assert.Equal(t, "ACC-DISP-APPROVER", yamlTok.ApproverAccountID)
}

func TestGate_HelperErrorBranches(t *testing.T) {
	bare := &cobra.Command{Use: "bare"}
	var out bytes.Buffer
	bare.SetOut(&out)

	// openGateContext FlagBag error (missing --json flag on bare command).
	var bag1 clipkg.FlagBag
	_, err := openGateContext(bare, &bag1)
	require.Error(t, err)

	// parseReviewerFlags FlagBag error (missing --reviewer / --json flags on bare command).
	var bag2 clipkg.FlagBag
	_, _, err = parseReviewerFlags(bare, &bag2)
	require.Error(t, err)

	// markRequiredFlags swallows missing-flag error cleanly without panicking.
	markRequiredFlags(bare, "nonexistent-flag")

	// printGateYAML error branch via custom failing yaml.Marshaler.
	err = printGateYAML(bare, failingYAMLMarshaler{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to format yaml")

	// Direct RunE FlagBag error branches on approve and stage commands.
	err = NewApproveCmd().RunE(bare, []string{"APR-1"})
	require.Error(t, err)
	err = NewStageCmd().RunE(bare, nil)
	require.Error(t, err)
}

func TestGate_OpenGateStoreFailureAcrossSubcommands(t *testing.T) {
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv("HOME", emptyDir)
	t.Setenv("XDG_CONFIG_HOME", emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	payloadFile := filepath.Join(emptyDir, "payload.json")
	require.NoError(t, fileutil.WriteStandardFile(payloadFile, []byte(`{"ok":true}`)))

	// Use a file path as ProjectRoot so storage initialization inside cli.NewProcessor fails deterministically cross-OS.
	blockingRoot := filepath.Join(emptyDir, "not-a-directory")
	require.NoError(t, fileutil.WriteStandardFile(blockingRoot, []byte("file-not-dir")))

	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"list"}},
		{name: "review", args: []string{"review", "APR-1"}},
		{name: "reject", args: []string{"reject", "APR-1", "--reviewer", "alice", "--reason", "denied"}},
		{name: "approve", args: []string{"approve", "APR-1", "--key", "/tmp/k"}},
		{name: "stage", args: []string{"stage", "--type", "mut", "--target", "sys", "--payload", payloadFile}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGateCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cliCtx := &cli.Context{
				Context: &clictx.Context{
					ProjectRoot: blockingRoot,
					Profile:     "debug",
				},
			}
			cli.SetContext(cmd, cliCtx)
			for _, sub := range cmd.Commands() {
				cli.SetContext(sub, cliCtx)
			}
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			require.Error(t, err)
		})
	}
}

func TestGate_StageDefaultCreatorFallback(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	payloadFile := filepath.Join(proj.Root, "p.json")
	require.NoError(t, fileutil.WriteStandardFile(payloadFile, []byte(`{"k":"v"}`)))

	out, err := executeGate(t, proj.Root, "stage", "--type", "cfg", "--target", "sys", "--payload", payloadFile, "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"created_by"`)
}
