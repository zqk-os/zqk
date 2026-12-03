package scheduler

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
)

func TestOutputSchedulerStatusTable_DisplaysLastExitDiagnostic(t *testing.T) {
	tmpDir := t.TempDir()
	rec := schedulerpkg.ExitDiagnosticRecord{
		TS:            "2026-04-12T10:00:00Z",
		PID:           4242,
		Reason:        "signal",
		Signal:        "terminated",
		UptimeSeconds: 180.5,
	}
	if err := schedulerpkg.AppendExitDiagnostic(tmpDir, rec); err != nil {
		t.Fatalf("AppendExitDiagnostic: %v", err)
	}

	lastExit, err := schedulerpkg.ReadLastExitDiagnostic(tmpDir)
	if err != nil {
		t.Fatalf("ReadLastExitDiagnostic: %v", err)
	}
	if lastExit == nil {
		t.Fatalf("expected non-nil last exit record")
	}

	var out bytes.Buffer
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))

	statusData := map[string]any{
		schedulerStatusRunning:    false,
		schedulerFieldProjectRoot: tmpDir,
		schedulerFieldLastExit:    lastExit,
	}
	if err := outputSchedulerStatusTable(cmd, statusData); err != nil {
		t.Fatalf("outputSchedulerStatusTable: %v", err)
	}

	got := out.String()
	wantSubstr := "Last exit: signal at 2026-04-12T10:00:00Z"
	if !strings.Contains(got, wantSubstr) {
		t.Errorf("status output missing %q:\n%s", wantSubstr, got)
	}
	if !strings.Contains(got, "terminated") {
		t.Errorf("status output missing signal name:\n%s", got)
	}
}
