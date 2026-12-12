package scheduler

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func TestOutputTable_PrintsFullJobIDs(t *testing.T) {
	t.Parallel()

	longID := "SCH-JOB-VERY-LONG-IDENTIFIER-2026-0001"
	result := &storagepkg.QueryResult{
		Objects: []map[string]any{
			{
				"id":                  longID,
				"job_type":            "retention_sweep",
				"trigger_type":        "cron",
				"status":              "active",
				"enabled":             true,
				"schedule_expression": "0 * * * *",
			},
		},
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "list"}
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))

	require.NoError(t, outputTable(result, nil, cmd))
	assert.Contains(t, buf.String(), longID, "scheduler list must print full job IDs without 12-char truncation")
}
