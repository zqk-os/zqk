package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

type systemWave2ExistsStorage struct {
	systemWave2FuncStorage
	existsFn func(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error)
}

func (s *systemWave2ExistsStorage) Exists(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error) {
	if s.existsFn != nil {
		return s.existsFn(ctx, secCtx, id)
	}
	return false, nil
}

func TestWave2SystemFileLockMetrics_ViewAndFlushValidation(t *testing.T) {
	if cmd := NewFileLockMetricsCmd(); cmd == nil {
		t.Fatal("expected NewFileLockMetricsCmd")
	}
	viewCmd := NewFileLockMetricsViewCmd()
	root := t.TempDir()
	var buf bytes.Buffer
	viewCmd.SetOut(&buf)
	viewCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	if err := runFileLockMetricsView(viewCmd, nil); err != nil || !strings.Contains(buf.String(), "File Lock Metrics") {
		t.Fatalf("runFileLockMetricsView default ctx: err=%v out=%q", err, buf.String())
	}
	buf.Reset()
	cli.SetContext(viewCmd, cli.ContextForProjectRoot(root))
	if err := runFileLockMetricsView(viewCmd, nil); err != nil || !strings.Contains(buf.String(), "File Lock Metrics") {
		t.Fatalf("runFileLockMetricsView table: err=%v out=%q", err, buf.String())
	}
	if err := viewCmd.Flags().Set("format", "json"); err != nil {
		t.Fatalf("set json format: %v", err)
	}
	buf.Reset()
	if err := runFileLockMetricsView(viewCmd, nil); err != nil || !strings.Contains(buf.String(), objects.FieldKeyTotalAcquisitions) {
		t.Fatalf("runFileLockMetricsView json: err=%v out=%q", err, buf.String())
	}

	flushCmd := NewFileLockMetricsFlushCmd()
	flushCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(flushCmd, cli.ContextForProjectRoot(root))
	if err := flushCmd.Flags().Set("window", "not-a-duration"); err != nil {
		t.Fatalf("set invalid window: %v", err)
	}
	if err := runFileLockMetricsFlush(flushCmd, nil); err == nil {
		t.Fatal("expected invalid window duration error")
	}
}

func TestWave2SystemQuarantineReport_BuildAndRender(t *testing.T) {
	if cmd := NewQuarantineReportCmd(); cmd == nil {
		t.Fatal("expected NewQuarantineReportCmd")
	}
	root := t.TempDir()
	emptyData, err := BuildQuarantineReportData(root)
	if err != nil || emptyData.TotalFiles != 0 {
		t.Fatalf("empty quarantine data: %+v err=%v", emptyData, err)
	}

	qRoot := filepath.Join(root, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	dupesGoal := filepath.Join(qRoot, hashDupesSubdir, objects.KindGoal)
	corruptDir := filepath.Join(qRoot, "corrupt_kind")
	for _, d := range []string{dupesGoal, corruptDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for _, f := range []string{
		filepath.Join(dupesGoal, "a.yaml"),
		filepath.Join(dupesGoal, "b.yaml"),
		filepath.Join(corruptDir, "c.yaml"),
		filepath.Join(qRoot, "ignore_top_file.yaml"),
	} {
		if err := fileutil.WriteFile(f, []byte("id: X\n"), 0600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	data, err := BuildQuarantineReportData(root)
	if err != nil || data.TotalFiles != 3 || data.HashDuplicates == nil || data.HashDuplicates.ByKind[objects.KindGoal] != 2 {
		t.Fatalf("BuildQuarantineReportData: %+v err=%v", data, err)
	}

	cmdTxt, outTxt := newSystemWave2CmdOut(t, root, "table", nil)
	if err := outputQuarantineReport(cmdTxt, data, true); err != nil || !strings.Contains(outTxt.String(), "Breakdown (hash-duplicates by kind)") {
		t.Fatalf("outputQuarantineReport table: err=%v out=%q", err, outTxt.String())
	}
	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", nil)
	if err := outputQuarantineReport(cmdJSON, data, false); err != nil || !strings.Contains(outJSON.String(), "hash-duplicates") {
		t.Fatalf("outputQuarantineReport json: err=%v out=%q", err, outJSON.String())
	}
}

func TestWave2SystemReminders_DiscoverGoalsAndRetentionStatusTable(t *testing.T) {
	if cmd := NewRemindersCmd(); cmd == nil {
		t.Fatal("expected NewRemindersCmd")
	}
	if strutil.FormatDurationAge(10*time.Second) != "10s" || strutil.FormatDurationAge(5*time.Minute) != "5m" || strutil.FormatDurationAge(2*time.Hour) != "2.0h" {
		t.Fatal("unexpected formatReminderDuration")
	}

	root := t.TempDir()
	cmd := NewRemindersCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cliCtx := cli.ContextForProjectRoot(root)
	if err := showReminders(cliCtx, cmd); err != nil || !strings.Contains(buf.String(), "No active reminders") {
		t.Fatalf("empty reminders: err=%v out=%q", err, buf.String())
	}
	if checkCLIReminder(cmd, "") || checkCLIReminder(cmd, root) {
		t.Fatal("expected false when no reminder flag exists")
	}
	flagFile := filepath.Join(root, paths.ProjectDataDir, "cli_reminder.flag")
	if err := fileutil.MkdirAll(filepath.Dir(flagFile), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir flag dir: %v", err)
	}
	if err := fileutil.WriteFile(flagFile, []byte("Use zqk CLI"), 0600); err != nil {
		t.Fatalf("write flag file: %v", err)
	}
	buf.Reset()
	if err := showReminders(cliCtx, cmd); err != nil || !strings.Contains(buf.String(), "Use zqk CLI") {
		t.Fatalf("active reminder: err=%v out=%q", err, buf.String())
	}
	if !checkCLIReminder(cmd, root) {
		t.Fatal("expected checkCLIReminder true when flag exists")
	}

	// discover_goals outputDiscoverGoalsTable + summarizeContext
	sum := summarizeContext(map[string][]map[string]any{"vision": {{"id": "V-1"}}})
	if sum["vision"] != 1 {
		t.Fatalf("unexpected summarizeContext: %v", sum)
	}
	gCmd, gOut := newSystemWave2CmdOut(t, root, "table", nil)
	if err := outputDiscoverGoalsTable(gCmd, map[string]any{"goals_count": 0, "context_summary": sum}); err != nil || !strings.Contains(gOut.String(), "No goals found") {
		t.Fatalf("discover goals empty: err=%v out=%q", err, gOut.String())
	}
	gOut.Reset()
	if err := outputDiscoverGoalsTable(gCmd, map[string]any{
		"goals_count": 2,
		"goals": []map[string]any{
			{objects.FieldKeyID: "G-1", objects.FieldKeyTitle: "Goal One"},
			{objects.FieldKeyID: "G-2"},
		},
	}); err != nil || !strings.Contains(gOut.String(), "(no title)") {
		t.Fatalf("discover goals populated: err=%v out=%q", err, gOut.String())
	}

	// retention_status table + NewRetentionStatusCmd + GetRetentionDriftReminder empty root
	if rCmd := NewRetentionStatusCmd(); rCmd == nil {
		t.Fatal("expected NewRetentionStatusCmd")
	}
	if vis, msg, detail := GetRetentionDriftReminder(context.Background(), ""); vis || msg != "" || detail != "" {
		t.Fatalf("expected empty reminder for empty root, got (%v, %q, %q)", vis, msg, detail)
	}
	gOut.Reset()
	if err := writeRetentionStatusTable(gCmd, RetentionStatusData{TotalInternal: 50, TargetTotal: 3000, AtOrUnderTarget: true}); err != nil || !strings.Contains(gOut.String(), "at or under target") {
		t.Fatalf("retention under target: err=%v out=%q", err, gOut.String())
	}
	gOut.Reset()
	if err := writeRetentionStatusTable(gCmd, RetentionStatusData{
		TotalInternal:   5000,
		TargetTotal:     3000,
		AtOrUnderTarget: false,
		OverTarget:      []RetentionStatusOverKind{{Kind: "audit_event", Current: 4000, Target: 1000, OverBy: 3000}},
		SuggestedAction: "run retention",
	}); err != nil || !strings.Contains(gOut.String(), "over by 3000") {
		t.Fatalf("retention over target: err=%v out=%q", err, gOut.String())
	}
}

func TestWave2SystemKernelIntegrityHeal_AndContextEventAndCacheSync(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	var updated map[string]any
	stub := &systemWave2ExistsStorage{
		systemWave2FuncStorage: systemWave2FuncStorage{
			readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
				switch id {
				case "G-HEAL":
					return map[string]any{
						objects.FieldKeyID:   id,
						objects.FieldKeyKind: objects.KindGoal,
						"milestone_ref":      "MS-MISSING",
						"criteria_refs":      []any{"C-LIVE", "C-MISSING"},
					}, nil
				case "G-UPD-ERR":
					return map[string]any{objects.FieldKeyID: id, "milestone_ref": "MS-MISSING"}, nil
				case "G-CLEAN":
					return map[string]any{objects.FieldKeyID: id, "milestone_ref": "MS-LIVE"}, nil
				default:
					return nil, storage.ErrObjectNotFound
				}
			},
			updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, u map[string]any) error {
				if id == "G-UPD-ERR" {
					return errors.New("upd boom")
				}
				updated = u
				return nil
			},
		},
		existsFn: func(_ context.Context, _ *storage.SecurityContext, id string) (bool, error) {
			return id == "C-LIVE" || id == "MS-LIVE", nil
		},
	}

	out := &kernelIntegrityHealResult{}
	healSingleObjectDanglingRefs(ctx, ctx, sec, stub, "G-MISSING", out)
	healSingleObjectDanglingRefs(ctx, ctx, sec, stub, "G-CLEAN", out)
	healSingleObjectDanglingRefs(ctx, ctx, sec, stub, "G-HEAL", out)
	healSingleObjectDanglingRefs(ctx, ctx, sec, stub, "G-UPD-ERR", out)
	if out.Applied != 1 || len(out.Errors) != 2 || len(updated) == 0 {
		t.Fatalf("healSingleObjectDanglingRefs: out=%+v updated=%v", out, updated)
	}
}

func TestWave2SystemContextEvent_CacheSyncAndMetricsFeed(t *testing.T) {
	ctx := context.Background()
	// context_event: NewEmitContextEventCmd, splitCommaNonEmpty, runEmitContextEvent
	if len(splitCommaNonEmpty(" a , , b ")) != 2 || splitCommaNonEmpty(" , ") != nil || splitCommaNonEmpty("") != nil {
		t.Fatal("unexpected splitCommaNonEmpty")
	}
	root := t.TempDir()
	evCmd := NewEmitContextEventCmd()
	var evBuf bytes.Buffer
	evCmd.SetOut(&evBuf)
	evCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &evBuf))
	cli.SetContext(evCmd, cli.ContextForProjectRoot(root))
	evCmd.Flags().String(emitContextEventFlagEventType, "", "")
	evCmd.Flags().String(emitContextEventFlagSource, "test", "")
	evCmd.Flags().String(emitContextEventFlagPayloadJSON, "{bad", "")
	if err := runEmitContextEvent(evCmd, nil); err == nil {
		t.Fatal("expected bad payload json error")
	}
	if err := evCmd.Flags().Set(emitContextEventFlagPayloadJSON, `{"k":"v"}`); err != nil {
		t.Fatalf("set payload: %v", err)
	}
	if err := runEmitContextEvent(evCmd, nil); err == nil {
		t.Fatal("expected empty event-type error")
	}
	if err := evCmd.Flags().Set(emitContextEventFlagEventType, "wave2_signal"); err != nil {
		t.Fatalf("set event-type: %v", err)
	}
	if err := runEmitContextEvent(evCmd, nil); err != nil || !strings.Contains(evBuf.String(), "context_events.jsonl") {
		t.Fatalf("runEmitContextEvent ok: err=%v out=%q", err, evBuf.String())
	}

	// validation_cache_sync: InvalidateValidationCacheForCacheContext (all operations with skip wait)
	prevSkip := filecas.GetSkipIndexUpdateWait()
	filecas.SetSkipIndexUpdateWait(true)
	t.Cleanup(func() { filecas.SetSkipIndexUpdateWait(prevSkip) })
	InvalidateValidationCacheForCacheContext("", nil)
	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, NewID: "G-1"})
	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidate, OldID: "G-2"})
	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidateAndUpdate, OldID: "G-2", NewID: "G-3"})
	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{Operation: "unknown"})
	emitIncrementalValidationComplete("", "")
	emitIncrementalValidationComplete(root, "G-1")

	// metrics_feed + audit_report constructors & persistMetricsRollupSnapshot
	if NewMetricsFeedCmd() == nil || NewAuditReportCmd() == nil {
		t.Fatal("expected metrics feed and audit report commands")
	}
	if err := persistMetricsRollupSnapshot(root, whatsnext.MetricsRollupSnapshot{TestBundleEvidence: "non-metric"}); err != nil {
		t.Fatalf("persistMetricsRollupSnapshot: %v", err)
	}
}
