package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedcore "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemDataCells_RowsFootersFlagsAndRendering(t *testing.T) {
	if cmd := NewDataCellsCmd(); cmd == nil {
		t.Fatal("expected NewDataCellsCmd")
	}
	if err := validateDataCellsFlags(true, false, true, false); err == nil {
		t.Fatal("expected dry-run + json conflict error")
	}
	if err := validateDataCellsFlags(false, true, false, false); err == nil {
		t.Fatal("expected json-envelope without json error")
	}
	if err := validateDataCellsFlags(false, false, true, false); err != nil {
		t.Fatalf("dry-run alone should pass: %v", err)
	}
	if err := validateDataCellsFlags(true, true, false, false); err != nil {
		t.Fatalf("json + json-envelope should pass: %v", err)
	}

	root := t.TempDir()
	descs := []datacell.CellKindDescriptor{
		{Kind: objects.KindGoal, CellID: objects.KindGoal, StorageProfileWire: "cas_entity", ParsedProfile: datacell.ProfileCASEntity},
		{Kind: objects.KindAuditEvent, CellID: objects.KindAuditEvent, StorageProfileWire: "stream", ParsedProfile: datacell.ProfileStream},
		{Kind: "feature_flags", CellID: "feature_flags", StorageProfileWire: "light_file", ParsedProfile: datacell.ProfileLightFile},
		{Kind: "custom_unset", CellID: "custom_unset"},
	}
	if _, err := filterDataCellsByKind(descs, "nonexistent_kind"); err == nil {
		t.Fatal("expected error for nonexistent kind filter")
	}
	if filtered, err := filterDataCellsByKind(descs, objects.KindGoal); err != nil || len(filtered) != 1 {
		t.Fatalf("filterDataCellsByKind failed: %+v %v", filtered, err)
	}
	rows := buildDataCellJSONRows(root, descs)
	if len(rows) != 4 || contractField(false, "x") != "" || contractField(true, "x") != "x" {
		t.Fatalf("unexpected buildDataCellJSONRows: %d", len(rows))
	}
	if foot := operationalEnvelopeTableFooter(descs); !strings.Contains(foot, "Operational envelope") {
		t.Fatalf("expected operational envelope footer, got %q", foot)
	}
	if operationalEnvelopeTableFooter(nil) != "" {
		t.Fatal("expected empty footer for nil descs")
	}

	// test_bundle_health summary + agent feed bindings footer
	if testBundleHealthSummaryFooter(root) != "" {
		t.Fatal("expected empty footer when health summary missing")
	}
	sumDir := filepath.Join(root, paths.ProjectDataDir, "stream_summary")
	if err := fileutil.MkdirAll(sumDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir stream_summary: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(sumDir, "test_bundle_health.json"), []byte(`{"line_count":42,"updated_at_rfc3339":"2026-01-01T00:00:00Z"}`), 0600); err != nil {
		t.Fatalf("write health json: %v", err)
	}
	if foot := testBundleHealthSummaryFooter(root); !strings.Contains(foot, "42 line(s)") {
		t.Fatalf("unexpected health footer: %q", foot)
	}
	if formatAgentFeedBindingsFooter(nil) != "" {
		t.Fatal("expected empty footer for nil feed bindings")
	}
	feedFoot := formatAgentFeedBindingsFooter(&agentFeedBindingsSummary{
		TotalCount: 3, Listed: 1, Truncated: true,
		Bindings: []agentFeedBindingRow{{ID: "FEED-1", Enabled: true, DeliveryMode: "pull", Status: "active"}},
	})
	if !strings.Contains(feedFoot, "(no title)") || !strings.Contains(feedFoot, "showing 1") {
		t.Fatalf("unexpected feed footer: %q", feedFoot)
	}
}

func TestWave2SystemEnsureRetentionJobs_CoreParseSyncAndMessages(t *testing.T) {
	if cmd := NewEnsureRetentionJobsCmd(); cmd == nil {
		t.Fatal("expected NewEnsureRetentionJobsCmd")
	}
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	secCtx := pkgctx.NewSystemSecurityContext()
	if _, err := EnsureRetentionJobsInProject("", logger, nil); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	// parseTemplateScheduleAndEnv, stringSliceFromAny, commandArgsEqual, env maps
	yamlData := []byte("schedule_expression: '0 * * * *'\ncommand: zqk\ncommand_args:\n  - system\n  - check\nenvironment_variables:\n  K: V\n")
	sched, env, hasEnv, err := parseTemplateScheduleAndEnv(yamlData)
	if err != nil || sched != "0 * * * *" || !hasEnv || env["K"] != "V" {
		t.Fatalf("unexpected parseTemplateScheduleAndEnv: sched=%q env=%v hasEnv=%v err=%v", sched, env, hasEnv, err)
	}
	if _, _, _, err := parseTemplateScheduleAndEnv([]byte("[bad")); err == nil {
		t.Fatal("expected yaml parse error")
	}
	if !commandArgsEqual([]string{"a\r\n"}, []string{"a"}) || commandArgsEqual([]string{"a"}, []string{"a", "b"}) || commandArgsEqual([]string{"a"}, []string{"b"}) {
		t.Fatal("unexpected commandArgsEqual behavior")
	}
	if got := stringSliceFromAny([]any{"a", 2}); len(got) != 2 || got[1] != "2" {
		t.Fatalf("unexpected stringSliceFromAny: %v", got)
	}
	if stringSliceFromAny([]string{"x"})[0] != "x" || stringSliceFromAny(123) != nil {
		t.Fatal("unexpected stringSliceFromAny variants")
	}
	if !environmentStringMapsEqual(map[string]any{"a": 1}, map[string]any{"a": "1"}) ||
		environmentVariablesMapFromObject(nil) != nil ||
		environmentVariablesMapFromObject(map[string]any{objects.FieldKeyEnvironmentVariables: map[string]string{"k": "v"}})["k"] != "v" ||
		environmentVariablesMapFromObject(map[string]any{objects.FieldKeyEnvironmentVariables: map[any]any{"k": "v"}})["k"] != "v" {
		t.Fatal("unexpected environment variable helpers")
	}
	// setResultCreatedByID, setResultUpdatedByID, buildEnsureResultMessage
	res := &EnsureRetentionJobsResult{}
	setResultCreatedByID(res, "SCH-val", false)
	setResultCreatedByID(res, "SCH-val", true)
	setResultCreatedByID(res, "SCH-custom", true)
	setResultUpdatedByID(res, schedcore.RetentionToleranceCatchAllJobID, schedcore.RetentionToleranceCatchAllJobID)
	setResultUpdatedByID(res, schedcore.DefaultAuditEventAggregationSchedulerJobID, schedcore.DefaultAuditEventAggregationSchedulerJobID)
	res.MaintenanceJobUpdated = true
	res.JobsSyncedFromTemplate = []string{"SCH-val"}
	res.MissingRequiredJobIDs = []string{"SCH-miss"}
	msg := buildEnsureResultMessage(res)
	for _, want := range []string{"SCH-val", "SCH-custom", "SCH-maintenance-wal", "WARNING: missing required jobs"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in message: %q", want, msg)
		}
	}
	if buildEnsureResultMessage(&EnsureRetentionJobsResult{}) != "No jobs created or updated." {
		t.Fatal("unexpected empty buildEnsureResultMessage")
	}

	// reconcileExistingRequiredJob + ensureJobFromTemplateInProcess with stub storage
	root := t.TempDir()
	tmplPath := filepath.Join(root, "job.yaml")
	if err := fileutil.WriteFile(tmplPath, yamlData, 0600); err != nil {
		t.Fatalf("write template: %v", err)
	}
	var updatedIDs []string
	stub := &systemWave2UpgradeStubStorage{
		createFn: func(context.Context, *storage.SecurityContext, map[string]any) error {
			return errors.New("already exists")
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, _ map[string]any) error {
			updatedIDs = append(updatedIDs, id)
			return nil
		},
	}
	if created, upd := ensureJobFromTemplateInProcess(logger, stub, secCtx, root, tmplPath, "missing.yaml", "maintenance", "SCH-maintenance-wal"); created || upd != "SCH-maintenance-wal" {
		t.Fatalf("expected already-exists update fallback, got created=%v upd=%q", created, upd)
	}
	existing := map[string]any{objects.FieldKeyJobType: "wrong", objects.FieldKeyMaxRuntimeSeconds: 60}
	reconcileExistingRequiredJob(logger, stub, secCtx, schedcore.MaintenanceWALTriggerJobID, "maintenance", tmplPath, "missing.yaml", existing, res)
	if len(updatedIDs) < 3 {
		t.Fatalf("expected >=3 updates during reconcile, got %v", updatedIDs)
	}
}

func TestWave2SystemSyncGitHooks_InstallSyncDryRunAndSymlinkGuards(t *testing.T) {
	root := t.TempDir()
	tplDir := filepath.Join(root, "templates")
	hooksDir := filepath.Join(root, "hooks")
	if err := fileutil.MkdirAll(tplDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir tplDir: %v", err)
	}
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hooksDir: %v", err)
	}
	tplHook := filepath.Join(tplDir, "pre-commit")
	if err := writeHookTemplateSafely(tplHook, []byte("#!/bin/sh\necho ok\n")); err != nil {
		t.Fatalf("writeHookTemplateSafely: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(tplDir, "not-a-git-hook"), []byte("ignore"), 0600); err != nil {
		t.Fatalf("write non-hook: %v", err)
	}

	cmd := NewSyncGitHooksCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))

	// Dry-run detects out-of-sync missing hook
	cfg := wave5SyncGitHooksFlags{dryRun: true, sourceDir: tplDir, targetDir: hooksDir}
	if err := wave5SyncHookTemplates(cmd, cfg, tplDir, hooksDir); err == nil {
		t.Fatal("expected dry-run out-of-sync error")
	}
	// Live sync installs hook, second sync sees up to date
	cfg.dryRun = false
	if err := wave5SyncHookTemplates(cmd, cfg, tplDir, hooksDir); err != nil {
		t.Fatalf("live hook sync failed: %v", err)
	}
	if err := wave5SyncHookTemplates(cmd, cfg, tplDir, hooksDir); err != nil {
		t.Fatalf("idempotent hook sync failed: %v", err)
	}
	// Disabled hook is skipped
	if err := fileutil.WriteFile(filepath.Join(hooksDir, "pre-commit"+disabledHookSuffix), []byte("off"), 0600); err != nil {
		t.Fatalf("write disabled marker: %v", err)
	}
	if updated, oos, err := wave5SyncSingleHook(cmd, "pre-commit", tplDir, hooksDir, false); err != nil || updated || oos {
		t.Fatalf("expected disabled hook skipped, got updated=%v oos=%v err=%v", updated, oos, err)
	}
	// Missing target/source dirs are graceful no-ops
	if err := wave5SyncHookTemplates(cmd, cfg, filepath.Join(root, "nope"), hooksDir); err != nil {
		t.Fatalf("missing source dir should skip cleanly: %v", err)
	}
	if err := wave5SyncHookTemplates(cmd, cfg, tplDir, filepath.Join(root, "nope-hooks")); err != nil {
		t.Fatalf("missing target dir should skip cleanly: %v", err)
	}
}
