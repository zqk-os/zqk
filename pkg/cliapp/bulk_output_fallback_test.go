package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

type failingBulkWriter struct {
	err error
}

func (w failingBulkWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestOutputBulkResult_LegacyFormatterFailurePaths(t *testing.T) {
	origLegacy := legacyBulkOutputFn
	t.Cleanup(func() {
		legacyBulkOutputFn = origLegacy
	})

	legacyBulkOutputFn = func(int, int, int, []map[string]any, []clipkg.BulkErrorInfo, string, string) ([]byte, error) {
		return nil, errors.New("legacy formatter unavailable")
	}

	unmarshalable := &storage.BulkResult{
		TotalCount:   1,
		SuccessCount: 0,
		FailureCount: 1,
		Results:      []map[string]any{{"bad": make(chan int)}},
	}

	newJSONCmd := func(t *testing.T) *cobra.Command {
		t.Helper()
		cmd := &cobra.Command{}
		cmd.Flags().String(FlagFormat, "", "")
		if err := cmd.Flags().Set(FlagFormat, string(FormatJSON)); err != nil {
			t.Fatalf("set format flag: %v", err)
		}
		return cmd
	}

	t.Run("last_resort_message_written", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := newJSONCmd(t)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))

		OutputBulkResult(cmd, unmarshalable, "json", "update")
		if !strings.Contains(buf.String(), "failed to format output: legacy formatter unavailable") {
			t.Fatalf("expected last-resort message, got: %q", buf.String())
		}
	})

	t.Run("last_resort_write_error_handled", func(t *testing.T) {
		cmd := newJSONCmd(t)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingBulkWriter{err: errors.New("disk full")}))

		OutputBulkResult(cmd, unmarshalable, "json", "delete")
	})

	t.Run("legacy_output_write_error_handled", func(t *testing.T) {
		legacyBulkOutputFn = func(int, int, int, []map[string]any, []clipkg.BulkErrorInfo, string, string) ([]byte, error) {
			return []byte("legacy-fallback-output\n"), nil
		}
		cmd := newJSONCmd(t)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingBulkWriter{err: errors.New("broken pipe")}))

		OutputBulkResult(cmd, unmarshalable, "json", "create")
	})
}
