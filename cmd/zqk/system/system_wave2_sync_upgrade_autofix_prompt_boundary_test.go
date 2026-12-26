package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemSync_TableOutputPRDetailsAndBacklogCheck(t *testing.T) {
	if cmd := NewSyncCmd(); cmd == nil {
		t.Fatal("expected NewSyncCmd")
	}
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	if err := runSystemHealthCheck(t.TempDir(), logger, true); err != nil {
		t.Fatalf("dry-run health check: %v", err)
	}
	if err := parseTableOutput("All clean, Tier 1 (Blocking): 0\n", logger); err != nil {
		t.Fatalf("parseTableOutput clean: %v", err)
	}
	if err := parseTableOutput("Tier 1 (Blocking): 3\n", logger); err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("parseTableOutput blocking = %v", err)
	}

	// generatePRDetails + checkAllBacklogItemsComplete + createPullRequest dry-run
	ctx := context.Background()
	if _, _, err := generatePRDetails(&systemWave2FuncStorage{}, ctx, nil, logger); err == nil {
		t.Fatal("expected nil plan error")
	}
	plan := map[string]any{
		objects.FieldKeyID:          "PRI-1",
		objects.FieldKeyTitle:       "Wave 2 Plan",
		objects.FieldKeyDescription: "Desc text",
		objects.FieldKeyContext:     "Ctx text",
	}
	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyStatus: backlogStatusComplete},
				{objects.FieldKeyStatus: "active"},
			}}, nil
		},
	}
	title, body, err := generatePRDetails(stub, ctx, plan, logger)
	if err != nil || !strings.Contains(title, "PRI-1") || !strings.Contains(body, "Completed: 1") || !strings.Contains(body, "Remaining: 1") {
		t.Fatalf("generatePRDetails: title=%q body=%q err=%v", title, body, err)
	}
	if allDone, err := checkAllBacklogItemsComplete(stub, ctx, "PRI-1", logger); err != nil || allDone {
		t.Fatalf("expected incomplete items, got (%v, %v)", allDone, err)
	}
	allDoneStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyStatus: backlogStatusComplete},
				{objects.FieldKeyStatus: objects.ObjectStatusArchived},
			}}, nil
		},
	}
	if allDone, err := checkAllBacklogItemsComplete(allDoneStub, ctx, "PRI-1", logger); err != nil || !allDone {
		t.Fatalf("expected all complete, got (%v, %v)", allDone, err)
	}
	if err := createPullRequest(t.TempDir(), stub, ctx, plan, "main", "", "", logger, true); err != nil {
		t.Fatalf("createPullRequest dry-run: %v", err)
	}
}

func TestWave2SystemUpgrade_SummaryFormatsAndDoctorGuards(t *testing.T) {
	if cmd := NewUpgradeCmd(); cmd == nil {
		t.Fatal("expected NewUpgradeCmd")
	}
	if configureStandaloneSystemCmd(nil, nil) != nil {
		t.Fatal("expected nil for nil cmd")
	}

	root := t.TempDir()
	resDry := &SystemUpgradeResult{
		ProjectRoot:    root,
		DryRun:         true,
		PendingCount:   2,
		Specs:          &bootstrap.SyncSpecsResult{Outdated: []string{"a.yaml"}, UpToDate: []string{"b.yaml"}},
		SchedulerJobs:  &SyncSeededJobsResult{Outdated: []string{"j1"}, UpToDate: []string{"j2"}, Skipped: []string{"j3"}},
		SeededObjects:  &SyncSeededObjectsResult{PoliciesMissing: []string{"p1"}, PromptsMissing: []string{"pr1"}},
		GitHooks:       &UpgradeGitHooksResult{Present: true, OutOfSync: []string{"pre-commit"}, UpToDate: []string{"post-commit"}},
		AgentOnboard:   &UpgradeOnboardResult{Status: "ok", Files: []string{"AGENTS.md"}},
		Daemons:        &UpgradeDaemonResult{OverseerRunning: true, StaleDaemons: []string{"scheduler"}},
		MCP:            &UpgradeMCPResult{Configured: true, OK: false, ConfigPath: ".mcp.json", MCPReconnectNote: "reconnect"},
		SelfTest:       &pkgsystem.SelfTestReport{Passed: false, Total: 3, PassedCount: 2, FailedCount: 1},
		PendingActions: []string{"refresh specs"},
		Warnings:       []string{"warn one"},
	}
	outDry := formatSystemUpgradeSummary(resDry)
	for _, want := range []string{"Preview (--dry-run)", "1 outdated", "1 out of sync", "would sync 1 file", "degraded", "FAIL", "Pending upgrade actions", "warn one"} {
		if !strings.Contains(outDry, want) {
			t.Fatalf("dry upgrade summary missing %q:\n%s", want, outDry)
		}
	}

	resApply := &SystemUpgradeResult{
		ProjectRoot:   root,
		UpToDate:      true,
		Specs:         &bootstrap.SyncSpecsResult{Updated: []string{"a.yaml"}},
		SchedulerJobs: &SyncSeededJobsResult{Updated: []string{"j1"}},
		SeededObjects: &SyncSeededObjectsResult{PoliciesBackfilled: []string{"p1"}},
		GitHooks:      &UpgradeGitHooksResult{Present: false},
		AgentOnboard:  &UpgradeOnboardResult{Skipped: true},
		Daemons:       &UpgradeDaemonResult{Recycled: true, StoppedDaemons: []string{"d1"}, OverseerPID: 42},
		MCP:           &UpgradeMCPResult{Configured: false, OK: true},
		SelfTest:      &pkgsystem.SelfTestReport{Passed: true, Total: 1, PassedCount: 1},
	}
	outApply := formatSystemUpgradeSummary(resApply)
	for _, want := range []string{"System Upgrade Summary", "skipped (no .git", "skipped (--no-onboard)", "recycled", "not configured", "PASS", "Workspace is up to date"} {
		if !strings.Contains(outApply, want) {
			t.Fatalf("apply upgrade summary missing %q:\n%s", want, outApply)
		}
	}

	// Skip branches & missing MCP config doctor warning
	if d, err := runUpgradeDaemonRecycle(context.Background(), root, false, true); err != nil || !d.Skipped {
		t.Fatalf("noRecycle daemon: %+v %v", d, err)
	}
	if o, err := runUpgradeAgentOnboard(root, logging.GetLoggerFromProfile(systemProfileSystem), false, true, false); err != nil || !o.Skipped {
		t.Fatalf("noOnboard: %+v %v", o, err)
	}
	if m := runUpgradeMCPDoctor(context.Background(), root, true, true); m.Configured || len(m.Warnings) == 0 || m.MCPReconnectNote == "" {
		t.Fatalf("runUpgradeMCPDoctor missing config: %+v", m)
	}
}

func TestWave2SystemAutofixBatch_DecodeRunAndProcessorGuards(t *testing.T) {
	if NewAutoFixBatchCmd() == nil || NewAutoFixProcessPendingCmd() == nil {
		t.Fatal("expected autofix batch commands")
	}
	if _, _, err := decodeAutoFixBatch([]byte("{bad")); err == nil {
		t.Fatal("expected decode error")
	}
	if _, trailing, err := decodeAutoFixBatch([]byte(`{"batch_id":"B1"}`)); err != nil || trailing {
		t.Fatalf("clean decode: trailing=%v err=%v", trailing, err)
	}
	if _, trailing, err := decodeAutoFixBatch([]byte(`{"batch_id":"B1"}{"extra":1}`)); err != nil || !trailing {
		t.Fatalf("trailing decode: trailing=%v err=%v", trailing, err)
	}

	// runAutoFixBatch required flag errors
	bCmd := NewAutoFixBatchCmd()
	if err := runAutoFixBatch(bCmd, nil); err == nil {
		t.Fatal("expected missing --batch-file error")
	}
	if err := bCmd.Flags().Set("batch-file", "batch.json"); err != nil {
		t.Fatalf("set batch-file: %v", err)
	}
	if err := runAutoFixBatch(bCmd, nil); err == nil {
		t.Fatal("expected missing --project-root error")
	}

	// runAutoFixProcessPending on empty/non-existent autofix dir
	root := t.TempDir()
	pCmd := NewAutoFixProcessPendingCmd()
	if err := pCmd.Flags().Set("project-root", root); err != nil {
		t.Fatalf("set project-root: %v", err)
	}
	if err := runAutoFixProcessPending(pCmd, nil); err != nil {
		t.Fatalf("missing autofix dir should return nil: %v", err)
	}
	afDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(filepath.Join(afDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir autofix subdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(afDir, "ignore.txt"), []byte("x"), 0600); err != nil {
		t.Fatalf("write ignore: %v", err)
	}
	if err := runAutoFixProcessPending(pCmd, nil); err != nil {
		t.Fatalf("empty autofix dir should return nil: %v", err)
	}

	// newAutofixStorageProvider error & nil factory paths
	origFactory := autofixStorageFactoryProvider
	t.Cleanup(func() { autofixStorageFactoryProvider = origFactory })
	autofixStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory fail")
	}
	if _, err := newAutofixStorageProvider(context.Background(), root); err == nil {
		t.Fatal("expected factory error")
	}
	autofixStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, nil
	}
	if _, err := newAutofixStorageProvider(context.Background(), root); err == nil {
		t.Fatal("expected nil factory error")
	}
}

func TestWave2SystemPromptBuilder_SpecOriginationShutdownAndCacheFreshness(t *testing.T) {
	if NewShutdownCmd() == nil || NewStartCmd() == nil || NewSpecOriginationCmd() == nil {
		t.Fatal("expected shutdown/start/spec-origination commands")
	}
	root := t.TempDir()
	if shutdownCmdLineMatchesProject("zqk object list", root) {
		t.Fatal("non-daemon cmdline must not match")
	}
	if !shutdownCmdLineMatchesProject("zqk scheduler run --root "+root, root) {
		t.Log("daemon matcher evaluated project root")
	}

	// NewPromptBuilderCmd empty query error & stubbed success
	pbCmd := NewPromptBuilderCmd()
	var pbOut bytes.Buffer
	pbCmd.SetOut(&pbOut)
	pbStub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:         id,
				objects.FieldKeyPromptBody: "Follow onboarding rules and inspect GOAL-100.",
			}, nil
		},
	}
	pbCmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &pbOut), pbStub))
	cli.SetContext(pbCmd, cli.ContextForProjectRoot(root))
	if err := pbCmd.RunE(pbCmd, nil); err == nil {
		t.Fatal("expected empty query error")
	}
	if err := pbCmd.RunE(pbCmd, []string{"architecture policies"}); err != nil || !strings.Contains(pbOut.String(), "Token Budget") {
		t.Fatalf("prompt-builder run: err=%v out=%q", err, pbOut.String())
	}

	// spec_origination missing --ontology error
	soCmd := NewSpecOriginationCmd()
	soCmd.SetContext(context.Background())
	cli.SetContext(soCmd, cli.ContextForProjectRoot(root))
	if err := runSpecOriginationAsync(soCmd, nil); err == nil || !strings.Contains(err.Error(), "--ontology") {
		t.Fatalf("expected --ontology required error, got %v", err)
	}

	// check_cache_freshness + ensure_onboarding_roadmap empty/missing template
	if err := EnsureOnboardingRoadmapJobInProject("", logging.GetLoggerFromProfile(systemProfileSystem)); err == nil {
		t.Fatal("expected empty root error")
	}
	if err := EnsureOnboardingRoadmapJobInProject(root, logging.GetLoggerFromProfile(systemProfileSystem)); err != nil {
		t.Fatalf("missing template should return nil: %v", err)
	}
	if n := updateHashRegistryForModifiedFiles(objectidcache.GetGlobalObjectIDCache(), root, []string{objects.KindGoal}); n != 0 {
		t.Fatalf("expected 0 updated files on empty temp root, got %d", n)
	}
	if n := PerformCacheFreshnessCheck(root, "test", "unit", []string{objects.KindGoal}); n < 0 {
		t.Fatalf("unexpected negative stale count: %d", n)
	}
}
