package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/audit"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func TestStreamAuditRecords_ReceivesAndCloses(t *testing.T) {
	t.Parallel()

	ch := make(chan audit.AuditRecord, 1)
	ch <- audit.AuditRecord{
		ID:        "AUD-1",
		Action:    "create",
		Target:    "BLI-1",
		Timestamp: "2026-12-30T00:00:00Z",
		Status:    "ok",
	}
	close(ch)

	var out bytes.Buffer
	err := streamAuditRecords(context.Background(), ch, &out)
	require.NoError(t, err)

	var got audit.AuditRecord
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &got))
	assert.Equal(t, "AUD-1", got.ID)
	assert.Equal(t, "create", got.Action)
	assert.Equal(t, "BLI-1", got.Target)
}

func TestStreamAuditRecords_ContextCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ch := make(chan audit.AuditRecord)
	var out bytes.Buffer
	err := streamAuditRecords(ctx, ch, &out)
	require.NoError(t, err)
	assert.Empty(t, out.String())
}

func TestAuditBufferStats_WithBufferedGroupsAndUnsupportedFormat(t *testing.T) {
	buffer := storage.GetGlobalAuditEventBuffer()
	wasEnabled := buffer.IsEnabled()
	t.Cleanup(func() {
		if err := buffer.Flush(); err != nil {
			t.Logf("cleanup flush: %v", err)
		}
		buffer.SetEnabled(wasEnabled)
	})

	buffer.SetEnabled(true)
	nowStr := zqktime.NowLayoutUTC(zqktime.LayoutObjectDateTimeZ)
	err := buffer.AddEvent(map[string]any{
		objects.FieldKeyKind:          "audit_event",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedAt:     nowStr,
		objects.FieldKeyCreatedBy:     "test-user",
		objects.FieldKeyUpdatedAt:     nowStr,
		objects.FieldKeyUpdatedBy:     "test-user",
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
		objects.FieldKeyStatus:        objects.ObjectStatusCompleted,
		objects.FieldKeyEventType:     "cache_update",
		objects.FieldKeyOperation:     "Cache entry updated",
		objects.FieldKeyTargetKind:    "backlog_item",
		objects.FieldKeySeverity:      "low",
	})
	require.NoError(t, err)

	cmd := NewAuditBufferStatsCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	require.NoError(t, cmd.Flags().Set("format", "table"))
	require.NoError(t, runAuditBufferStats(cmd, nil))

	tableOut := out.String()
	assert.Contains(t, tableOut, "Buffered Groups:")
	assert.Contains(t, tableOut, "Event Type:")
	assert.Contains(t, tableOut, "Target Kind:")

	require.NoError(t, cmd.Flags().Set("format", "xml"))
	err = runAuditBufferStats(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

func TestRunAuditReport_ErrorAndJSONOutputPaths(t *testing.T) {
	t.Run("missing project root returns error", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		t.Setenv(zqkenv.TestRoot().Name(), "")

		cmd := NewAuditReportCmd()
		err := runAuditReport(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	t.Run("json output to file suppresses stdout notice", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Chdir(proj.Root)
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

		cmd := NewAuditReportCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))

		outPath := filepath.Join(proj.Root, "reports", "audit.json")
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, cmd.Flags().Set("output", outPath))
		require.NoError(t, runAuditReport(cmd, nil))

		assert.Empty(t, out.String())
		raw, err := fileutil.ReadFile(outPath)
		require.NoError(t, err)
		assert.NotEmpty(t, raw)
	})

	t.Run("unknown format falls back to markdown report", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Chdir(proj.Root)
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

		cmd := NewAuditReportCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, cmd.Flags().Set("format", "unsupported-fmt"))
		require.NoError(t, runAuditReport(cmd, nil))
		assert.Contains(t, out.String(), "Command Metrics Analysis Report")
	})

	t.Run("output mkdir error returns error", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Chdir(proj.Root)
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

		blockingFile := filepath.Join(proj.Root, "not-a-dir")
		require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))

		cmd := NewAuditReportCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, cmd.Flags().Set("output", filepath.Join(blockingFile, "report.txt")))
		err := runAuditReport(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create output directory")
	})
}

func TestInvalidateValidationCacheForObject_Branches(t *testing.T) {
	orig := getAsyncValidatorForCacheInvalidation
	t.Cleanup(func() {
		getAsyncValidatorForCacheInvalidation = orig
	})

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	t.Run("cmd context present and validator not running invalidates cache", func(t *testing.T) {
		cmd := &cobra.Command{}
		cmd.SetContext(context.Background())
		fixCtx := &AutoFixContext{
			Cmd:    cmd,
			Ctx:    cli.ContextForProjectRoot(proj.Root),
			Logger: logger,
		}
		invalidateValidationCacheForObject(fixCtx, "BLI-123")
	})

	t.Run("nil async validator takes sync fallback branch", func(t *testing.T) {
		getAsyncValidatorForCacheInvalidation = func(_ context.Context, _ string, _ int) *validation.AsyncValidator {
			return nil
		}
		fixCtx := &AutoFixContext{
			Ctx:    cli.ContextForProjectRoot(proj.Root),
			Logger: logger,
		}
		invalidateValidationCacheForObject(fixCtx, "BLI-456")
	})
}

func TestPrepareAndRunCheckAsyncNonBlocking(t *testing.T) {
	t.Run("prepareAsyncCheckCoordination propagates resolver error", func(t *testing.T) {
		wantErr := errors.New("ctx failed")
		_, err := prepareAsyncCheckCoordination(&cobra.Command{}, func(*cobra.Command) (*cli.Context, error) {
			return nil, wantErr
		})
		require.ErrorIs(t, err, wantErr)
	})

	for _, format := range []string{"json", "yaml", "table"} {
		t.Run("format_"+format, func(t *testing.T) {
			proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
			t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

			cmd := NewCheckCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
			cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			require.NoError(t, cmd.Flags().Set("format", format))

			err := runCheckAsyncNonBlocking(cmd, nil)
			require.NoError(t, err)

			output := out.String()
			assert.Contains(t, output, "check_")
			if format == "table" {
				assert.Contains(t, output, "System check started in background")
			}
		})
	}
}

func TestAggregateAuditPipeline_UnsupportedFormatAndNilContext(t *testing.T) {
	t.Run("initAggregationPipelineBuilder handles nil cmd context", func(t *testing.T) {
		cmd := &cobra.Command{}
		ctx, bldr := initAggregationPipelineBuilder(cmd, pipelineKindAggregateAudit)
		require.NotNil(t, ctx)
		require.NotNil(t, bldr)
	})

	t.Run("full pipeline executes all stages with default fallback format", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

		cmd := NewAggregateAuditCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, cmd.Flags().Set("format", "unsupported-fmt"))

		require.NoError(t, RunAggregateAuditViaPipeline(cmd, nil))
	})
}
