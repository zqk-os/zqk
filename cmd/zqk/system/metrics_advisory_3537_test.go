package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestSystemCheckError_IsAdvisoryExit_GH3537(t *testing.T) {
	t.Parallel()

	warnErr := &SystemCheckError{ExitCodeVal: 3, Message: "warnings"}
	var adv clipkg.AdvisoryExitError = warnErr
	if !adv.IsAdvisoryExit() || !clipkg.IsAdvisoryExit(warnErr, warnErr.ExitCode(), false) {
		t.Fatalf("expected exit 3 SystemCheckError to be classified as advisory exit")
	}

	for _, code := range []int{1, 2, 4} {
		err := &SystemCheckError{ExitCodeVal: code, Message: "failure"}
		if err.IsAdvisoryExit() || clipkg.IsAdvisoryExit(err, err.ExitCode(), false) {
			t.Fatalf("exit %d SystemCheckError must NOT be classified as advisory exit", code)
		}
	}
}

func TestMetricsCmd_DisplaysAdvisoryAndExitBreakdown_GH3537(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	metricsPath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	store, err := clipkg.NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := store.RecordCommandExecution(&clipkg.CommandMetric{
			Command:       "zqk",
			NormalizedCmd: "zqk system check",
			Duration:      50 * time.Millisecond,
			Timestamp:     time.Now().UTC(),
			Success:       false,
			Advisory:      true,
			ExitCode:      3,
			ErrorClass:    clipkg.ErrorClassAdvisoryWarning,
		}); err != nil {
			t.Fatalf("record advisory metric: %v", err)
		}
	}
	if err := store.RecordCommandExecution(&clipkg.CommandMetric{
		Command:       "zqk",
		NormalizedCmd: "zqk object get",
		Duration:      20 * time.Millisecond,
		Timestamp:     time.Now().UTC(),
		Success:       false,
		ExitCode:      1,
		ErrorClass:    clipkg.ErrorClassNotFound,
		Error:         "object \"BLI-MISSING\" not found",
	}); err != nil {
		t.Fatalf("record failure metric: %v", err)
	}
	if err := store.Save(); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	cmdCtx := cli.ContextForProjectAndProfile(tmpDir, "test")

	// Table view shows Advisory column and Non-Zero Exits breakdown.
	var tableBuf bytes.Buffer
	tableCmd := NewMetricsCmd()
	tableCmd.SetArgs([]string{})
	cli.SetContext(tableCmd, cmdCtx)
	tableCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &tableBuf))
	if err := tableCmd.Execute(); err != nil {
		t.Fatalf("metrics table execute: %v", err)
	}
	tableOut := tableBuf.String()
	for _, want := range []string{"Advisory: 3", "Failures: 1", "exit=3:3", "advisory_warning:3", "exit=1:1", "not_found:1"} {
		if !strings.Contains(tableOut, want) {
			t.Fatalf("metrics table output missing %q:\n%s", want, tableOut)
		}
	}

	// --filter failures excludes advisory-only commands and keeps real failures.
	var failBuf bytes.Buffer
	failCmd := NewMetricsCmd()
	failCmd.SetArgs([]string{"--filter", "failures", "--format", "json"})
	cli.SetContext(failCmd, cmdCtx)
	failCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &failBuf))
	if err := failCmd.Execute(); err != nil {
		t.Fatalf("metrics --filter failures: %v", err)
	}
	var failRows []*clipkg.CommandMetrics
	if err := json.Unmarshal(failBuf.Bytes(), &failRows); err != nil {
		t.Fatalf("unmarshal failures json: %v\nraw:\n%s", err, failBuf.String())
	}
	if len(failRows) != 1 || failRows[0].NormalizedCmd != "zqk object get" {
		t.Fatalf("expected only real-failure command under --filter failures, got %+v", failRows)
	}

	// --filter advisory includes advisory commands and exposes exit_codes/error_classes in JSON.
	var advBuf bytes.Buffer
	advCmd := NewMetricsCmd()
	advCmd.SetArgs([]string{"--filter", "advisory", "--format", "json"})
	cli.SetContext(advCmd, cmdCtx)
	advCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &advBuf))
	if err := advCmd.Execute(); err != nil {
		t.Fatalf("metrics --filter advisory: %v", err)
	}
	var advRows []*clipkg.CommandMetrics
	if err := json.Unmarshal(advBuf.Bytes(), &advRows); err != nil {
		t.Fatalf("unmarshal advisory json: %v\nraw:\n%s", err, advBuf.String())
	}
	if len(advRows) != 1 || advRows[0].NormalizedCmd != "zqk system check" {
		t.Fatalf("expected only advisory command under --filter advisory, got %+v", advRows)
	}
	if advRows[0].AdvisoryCount != 3 || advRows[0].FailureCount != 0 || advRows[0].ExitCodes["3"] != 3 || advRows[0].ErrorClasses[clipkg.ErrorClassAdvisoryWarning] != 3 {
		t.Fatalf("unexpected advisory JSON payload: %+v", advRows[0])
	}
}
