package system

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestTruthSentinel_AnnouncesAuditorKeyCreationAndRejectsSelfAttestation_F025(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TraySigningKey().Name(), "")

	projectRoot := isolatedOnboardProjectWithSchema(t, true)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	fs, cleanup, err := openStorageProvider(context.Background(), projectRoot)
	require.NoError(t, err)
	t.Cleanup(cleanup)

	// Create a CAS-visible BLI authored by ACC-AGENT-ZEN-MASTER.
	authorCtx := pkgctx.NewSecurityContext("ACC-AGENT-ZEN-MASTER", []string{"ROL-AGENT-SEAT"}, []string{"read:*", "write:backlog_item"})
	bliID := "BLI-F025-SELF"
	createCtx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	require.NoError(t, fs.Create(createCtx, authorCtx, map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Self-attestation target",
		objects.FieldKeyDescription:     "Test description for F-025 self-attestation check",
		objects.FieldKeyEstimatedEffort: "1h",
		objects.FieldKeyStatus:          "originated",
	}))
	require.NoError(t, storage.EnsureCLIObjectMutationVisibleForProvider(context.Background(), fs, projectRoot, []string{objects.KindBacklogItem}))

	privPath := qa.DefaultAuditorPrivKeyPath(projectRoot)
	require.False(t, fileutil.IsRegularFile(privPath), "auditor.priv must not exist before test")

	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	require.NoError(t, err)

	var stdout, stderr bytes.Buffer
	cmd := bldr_cli_cmd_v1.NewSystemTruthSentinelCommandBuilder()
	cmd.Flags().String("format", "json", "")
	require.NoError(t, cmd.Flags().Set("format", "json"))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(cli.WithStorageProvider(pkgctx.WithSecurityContext(context.Background(), authorCtx), fs))

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	privKeyPath := qa.ResolveAuditorPrivKeyPath(projectRoot)
	existedBefore := fileutil.IsRegularFile(privKeyPath)
	signer, err := qa.NewAuditorSigner(privKeyPath)
	require.NoError(t, err)
	createdKeyPath := ""
	if !existedBefore && fileutil.IsRegularFile(privKeyPath) {
		createdKeyPath = privKeyPath
	}

	rt := &truthSentinelRuntime{
		proc:           proc,
		projectRoot:    projectRoot,
		svc:            qa.NewAuditorService(wal, fs, signer, qa.NewInterruptEmitter(projectRoot), qa.NewGuidanceEngine(), qa.NewAuditorGateForProject(fs, projectRoot)),
		gate:           qa.NewAuditorGateForProject(fs, projectRoot),
		emitter:        qa.NewInterruptEmitter(projectRoot),
		createdKeyPath: createdKeyPath,
	}

	oldStdout := os.Stdout
	rOut, wOut, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = wOut
	runErr := runTruthSentinelOnce(cmd, rt, []string{bliID})
	require.NoError(t, wOut.Close())
	os.Stdout = oldStdout
	require.NoError(t, runErr)
	stdoutBytes, readErr := io.ReadAll(rOut)
	require.NoError(t, readErr)
	require.NoError(t, rOut.Close())

	// 1. Key creation must be explicitly announced in stderr and JSON output.
	assert.True(t, fileutil.IsRegularFile(privPath))
	assert.Contains(t, stderr.String(), "created auditor signing key")
	assert.Contains(t, stderr.String(), privPath)

	var report truthSentinelOnceReport
	require.NoError(t, json.Unmarshal(stdoutBytes, &report))
	assert.Equal(t, privPath, report.AuditorKeyCreated)

	// 2. Self-attestation must be rejected (withheld) and QASuccess must NOT be issued.
	require.Len(t, report.Verdicts, 1)
	assert.Equal(t, truthSentinelStatusWithheld, report.Verdicts[0].Status)
	assert.Contains(t, report.Verdicts[0].Reason, "self-attestation rejected")
	assert.Equal(t, 0, report.Issued)
	assert.Equal(t, 1, report.Withheld)
	assert.Error(t, rt.gate.VerifyQASuccess(context.Background(), bliID))
}
