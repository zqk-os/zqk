package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeDecomProjectFile(t *testing.T, path, body string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func runDecomMetricsFeed(t *testing.T, root string) (string, error) {
	t.Helper()
	cmd := NewMetricsFeedCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	err := runMetricsFeed(cmd, nil)
	return out.String(), err
}

func enableDecomAgentChatChannel(t *testing.T, root string) {
	t.Helper()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		FeedID:        "AGF-DECOM",
	}); err != nil {
		t.Fatalf("write agent_chat_channel config: %v", err)
	}
}

func TestMetricsFeed_RollupDropsLegacyTestBundleEvidence(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	checkJSON := `{"summary":{"total_objects":5,"blocking_issues":1,"warnings":2,"total_issues":3,"ghost_ref_count":1},` +
		`"results_by_kind":{"goal":[{"id":"G-1","issues":[{"tier":1,"message":"bad ref"},{"tier":2,"message":"bad ref"}]}]}}`
	writeDecomProjectFile(t, filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json"), checkJSON)
	rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient", "metrics-rollup.json")
	writeDecomProjectFile(t, rollupPath, `{"command_errors":2,"test_bundle_evidence":"non-metric"}`)
	enableDecomAgentChatChannel(t, root)

	out, err := runDecomMetricsFeed(t, root)
	if err != nil {
		t.Fatalf("runMetricsFeed: %v", err)
	}
	if !strings.Contains(out, "SYSTEM_HEALTH: Blocks: 1, Warns: 2, GhostRefs: 1. Top issues: 2x bad ref.") {
		t.Fatalf("feed message missing system health digest:\n%s", out)
	}

	b, err := fileutil.ReadFile(rollupPath)
	if err != nil {
		t.Fatalf("read persisted rollup: %v", err)
	}
	var rollup map[string]any
	if err := json.Unmarshal(b, &rollup); err != nil {
		t.Fatalf("persisted rollup invalid: %v\n%s", err, b)
	}
	if _, ok := rollup["test_bundle_evidence"]; ok {
		t.Fatalf("persisted rollup still carries test_bundle_evidence: %s", b)
	}
	if rollup["command_errors"] != float64(2) {
		t.Fatalf("persisted rollup lost prior command_errors: %s", b)
	}
}

func TestMetricsFeed_DisabledAgentChatChannelFailsAppend(t *testing.T) {
	root := newSystemWave2TempRoot(t)

	_, err := runDecomMetricsFeed(t, root)
	if err == nil || !strings.Contains(err.Error(), "failed to append metrics feed event") {
		t.Fatalf("runMetricsFeed error = %v, want append failure", err)
	}
}

func TestMetricsFeed_UnwritableRollupStillAppendsFeedEvent(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	writeDecomProjectFile(t, filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json"),
		`{"summary":{"total_objects":4}}`)
	ambientPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient")
	writeDecomProjectFile(t, ambientPath, "not a directory")
	enableDecomAgentChatChannel(t, root)

	out, err := runDecomMetricsFeed(t, root)
	if err != nil {
		t.Fatalf("runMetricsFeed: %v", err)
	}
	if !strings.Contains(out, "SYSTEM_HEALTH: Blocks: 0, Warns: 0, GhostRefs: 0.") || strings.Contains(out, "Top issues:") {
		t.Fatalf("feed message = %s", out)
	}
	if b, readErr := fileutil.ReadFile(ambientPath); readErr != nil || string(b) != "not a directory" {
		t.Fatalf("ambient path changed: err=%v body=%q", readErr, b)
	}
}

func TestEmitDataCellsStageMetrics_AppendsStageRowWhenRecording(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	t.Cleanup(metricsrecording.LeaveAllowAsyncAuditMetricsEvents)

	emitDataCellsStageMetrics(root, 2*time.Millisecond, 3*time.Millisecond, 4*time.Millisecond, "backlog_item")
	metricsrecording.WaitForAsyncAuditMetricsEvents()

	b, err := fileutil.ReadFile(filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, dataCellsStagesJSONL))
	if err != nil {
		t.Fatalf("read stage metrics: %v", err)
	}
	var row map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(b), &row); err != nil {
		t.Fatalf("stage metrics row invalid: %v\n%s", err, b)
	}
	if row["kind_filter"] != "backlog_item" || row["stream_summary_ns"] != float64(4*time.Millisecond) ||
		row["spec_load_ns"] != float64(2*time.Millisecond) || row["build_output_ns"] != float64(3*time.Millisecond) {
		t.Fatalf("stage metrics row = %v", row)
	}
}

func TestEmitDataCellsStageMetrics_UnwritableRootIsSwallowed(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	t.Cleanup(metricsrecording.LeaveAllowAsyncAuditMetricsEvents)
	fileRoot := filepath.Join(root, "not-a-dir")
	writeDecomProjectFile(t, fileRoot, "plain file")

	emitDataCellsStageMetrics(fileRoot, time.Millisecond, time.Millisecond, 0, "")
	metricsrecording.WaitForAsyncAuditMetricsEvents()

	if fileutil.Exists(filepath.Join(fileRoot, paths.ProjectDataDir)) {
		t.Fatal("stage metrics must not create a project tree under a regular file")
	}
	b, err := fileutil.ReadFile(fileRoot)
	if err != nil || string(b) != "plain file" {
		t.Fatalf("regular file changed: err=%v body=%q", err, b)
	}
}
