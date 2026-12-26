package system

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func initWave2TempGitRepo(t *testing.T) string {
	t.Helper()
	repo := newSystemWave2TempRoot(t)
	runGit := func(args ...string) {
		c := execwrap.CommandContext(context.Background(), "git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Wave2 Tester")
	runGit("config", "user.email", "wave2@example.com")
	if err := fileutil.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial commit")
	if err := fileutil.WriteFile(filepath.Join(repo, "README2.md"), []byte("second\n"), 0600); err != nil {
		t.Fatalf("write readme2: %v", err)
	}
	runGit("add", "README2.md")
	runGit("commit", "-m", "second commit")
	return repo
}

func TestWave2SystemSyncGit_BranchStageCommitPullPushAndAnalyze(t *testing.T) {
	repo := initWave2TempGitRepo(t)
	logger := logging.GetLoggerFromContext(context.Background())
	cmd, out := newSystemWave2CmdOut(t, repo, "table", nil)

	if generateBranchName("PRI-123") != "feature/pri-123" {
		t.Fatalf("unexpected generateBranchName: %q", generateBranchName("PRI-123"))
	}
	if err := ensureBranch(repo, "main", logger, true); err != nil {
		t.Fatalf("ensureBranch current: %v", err)
	}
	if err := ensureBranch(repo, "feature/wave2", logger, true); err != nil {
		t.Fatalf("ensureBranch create dryRun: %v", err)
	}
	if err := ensureBranch(repo, "feature/wave2", logger, false); err != nil {
		t.Fatalf("ensureBranch create real: %v", err)
	}
	if err := ensureBranch(repo, "main", logger, true); err != nil {
		t.Fatalf("ensureBranch switch dryRun: %v", err)
	}
	if err := ensureBranch(repo, "main", logger, false); err != nil {
		t.Fatalf("ensureBranch switch real: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repo, "note.txt"), []byte("change\n"), 0600); err != nil {
		t.Fatalf("write note: %v", err)
	}
	if err := gitStage(cmd, repo, logger, true); err != nil {
		t.Fatalf("gitStage dryRun: %v", err)
	}
	if err := gitStage(cmd, repo, logger, false); err != nil {
		t.Fatalf("gitStage real: %v", err)
	}
	if msg, err := generateCommitMessage(repo, nil, context.Background(), map[string]any{"title": "Plan"}, logger); err != nil || msg == "" {
		t.Fatalf("generateCommitMessage: msg=%q err=%v", msg, err)
	}
	if err := gitCommit(cmd, repo, "wave2 test commit", logger, true); err != nil {
		t.Fatalf("gitCommit dryRun: %v", err)
	}
	if err := gitCommit(cmd, repo, "wave2 test commit", logger, false); err != nil {
		t.Fatalf("gitCommit real: %v", err)
	}
	if err := gitPull(repo, true, logger, true); err != nil {
		t.Fatalf("gitPull dryRun: %v", err)
	}
	if err := gitPush(cmd, repo, true, logger, true); err != nil || out.Len() == 0 {
		t.Fatalf("gitPush dryRun: err=%v out=%q", err, out.String())
	}
}

func TestWave2SystemGitAnalyzeHelpers_RepoWalkCommitsAndLink(t *testing.T) {
	repo := initWave2TempGitRepo(t)
	subDir := filepath.Join(repo, "nested", "dir")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subDir: %v", err)
	}
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore wd: %v", chErr)
		}
	})
	if err := fileutil.Chdir(subDir); err != nil {
		t.Fatalf("chdir subDir: %v", err)
	}
	found, err := findGitRepository()
	if err != nil || found == "" {
		t.Fatalf("findGitRepository from subdir: found=%q err=%v", found, err)
	}

	cmd, out := newSystemWave2CmdOut(t, repo, "table", &systemWave2FuncStorage{})
	analyzeCtx, err := initializeGitAnalyzeContext(cmd)
	if err != nil {
		t.Fatalf("initializeGitAnalyzeContext: %v", err)
	}
	analyzeCtx.Recent = 1
	commits, err := analyzeCommits(analyzeCtx, nil)
	if err != nil || len(commits) != 1 {
		t.Fatalf("analyzeCommits recent: len=%d err=%v", len(commits), err)
	}
	analyzeCtx.Recent = 0
	rangeCommits, err := analyzeCommits(analyzeCtx, []string{"HEAD~1..HEAD"})
	if err != nil || len(rangeCommits) == 0 {
		t.Fatalf("analyzeCommits range: len=%d err=%v", len(rangeCommits), err)
	}
	analyzeCtx.Hash = commits[0].Hash
	byHash, err := analyzeCommits(analyzeCtx, nil)
	if err != nil || len(byHash) != 1 {
		t.Fatalf("analyzeCommits byHash: len=%d err=%v", len(byHash), err)
	}
	if err := linkCommitsToWorkItems(analyzeCtx, byHash); err != nil {
		t.Fatalf("linkCommitsToWorkItems: %v", err)
	}
	if err := outputCommitsTable(cmd, byHash); err != nil || !strings.Contains(out.String(), "Analyzed 1 commits") {
		t.Fatalf("outputCommitsTable: err=%v out=%q", err, out.String())
	}
	jsonCmd, jsonOut := newSystemWave2CmdOut(t, repo, "json", &systemWave2FuncStorage{})
	if err := outputCommitsStructured(jsonCmd, byHash); err != nil || !strings.Contains(jsonOut.String(), "commits") {
		t.Fatalf("outputCommitsStructured: err=%v out=%q", err, jsonOut.String())
	}
	logGitMetrics(analyzeCtx.Logger)
	if git.GetMetrics() == nil {
		t.Fatal("expected non-nil git metrics")
	}
}

func TestWave2SystemServiceLifecycle_MockAdapterStartStopStatusList(t *testing.T) {
	if NewServiceCmd() == nil {
		t.Fatal("expected NewServiceCmd")
	}
	mock := service.NewMockAdapter("mock", true)
	if err := mock.Install(context.Background(), service.ServiceSpec{ID: "memgraph", Executable: "/bin/true"}); err != nil {
		t.Fatalf("install mock memgraph: %v", err)
	}
	origFactory := activeServiceManagerFactory
	t.Cleanup(func() { SetDefaultServiceManagerFactory(origFactory) })
	SetDefaultServiceManagerFactory(func() *ServiceManager {
		return NewServiceManager(service.WithAdapter(mock))
	})

	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_GRAPH_USERNAME", "u")
	t.Setenv("ZQK_GRAPH_PASSWORD", "p")
	cmd, out := newSystemWave2CmdOut(t, root, "table", &systemWave2FuncStorage{})
	if err := runServiceStart(cmd, []string{"memgraph"}); err != nil || !strings.Contains(out.String(), "started") {
		t.Fatalf("runServiceStart table: err=%v out=%q", err, out.String())
	}
	if err := runServiceStart(cmd, []string{"unknown_svc_xyz"}); err == nil {
		t.Fatal("expected unknown service error")
	}
	jsonCmd, jsonOut := newSystemWave2CmdOut(t, root, "json", &systemWave2FuncStorage{})
	if err := runServiceStatus(jsonCmd, []string{"memgraph"}); err != nil || jsonOut.Len() == 0 {
		t.Fatalf("runServiceStatus json: err=%v out=%q", err, jsonOut.String())
	}
	out.Reset()
	if err := runServiceList(cmd, nil); err != nil || out.Len() == 0 {
		t.Fatalf("runServiceList: err=%v out=%q", err, out.String())
	}
	jsonOut.Reset()
	if err := runServiceStop(jsonCmd, []string{"memgraph"}); err != nil || jsonOut.Len() == 0 {
		t.Fatalf("runServiceStop json: err=%v out=%q", err, jsonOut.String())
	}
	if mgr := getActiveServiceManager(); mgr.HostManager() == nil {
		t.Fatal("expected non-nil HostManager")
	}
}

func TestWave2SystemCheckAsyncBaseline_RunAndUpgradeProbeHelpers(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(root), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process: %v", err)
	}
	basePath := filepath.Join(root, "baseline.json")
	compPath := filepath.Join(root, "comparison.json")
	rawBase, err := json.Marshal(map[string]any{
		"timestamp":          time.Now().UTC().Format(time.RFC3339),
		"total_objects":      0,
		"total_results":      0,
		"duration_ms":        100.0,
		"objects_per_second": 1.0,
		"issues_by_tier":     map[string]int{"1": 0},
		"total_issues":       0,
		"object_kinds":       map[string]int{},
		"issue_categories":   map[string]int{},
	})
	if err != nil {
		t.Fatalf("marshal baseline: %v", err)
	}
	if err := fileutil.WriteFile(basePath, rawBase, 0600); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	cmd, out := newSystemWave2CmdOut(t, root, "table", &systemWave2FuncStorage{})
	cmd.Flags().String("baseline-file", basePath, "")
	cmd.Flags().Int("workers", 1, "")
	cmd.Flags().Bool("include-results", true, "")
	cmd.Flags().String("comparison-output", compPath, "")
	if err := runCheckAsyncBaseline(cmd, cli.ContextForProjectRoot(root), nil); err != nil {
		t.Fatalf("runCheckAsyncBaseline: %v", err)
	}
	if !strings.Contains(out.String(), "Async Validator Baseline Comparison") || !fileutil.Exists(compPath) {
		t.Fatalf("expected baseline comparison output & file, out=%q", out.String())
	}

	// upgrade probeSystemOverseer + detectStaleDaemons + runUpgradeDaemonRecycle + runUpgradeMCPDoctor
	if d, err := runUpgradeDaemonRecycle(context.Background(), root, true, false); err != nil || d.OverseerRunning {
		t.Fatalf("runUpgradeDaemonRecycle dryRun: d=%+v err=%v", d, err)
	}
	if d, err := runUpgradeDaemonRecycle(context.Background(), root, false, false); err != nil || d.Recycled {
		t.Fatalf("runUpgradeDaemonRecycle idle: d=%+v err=%v", d, err)
	}
	mcpPath := filepath.Join(root, ".mcp.json")
	if err := fileutil.WriteFile(mcpPath, []byte(`{"mcpServers":{"zqk":{"command":"zqk"}}}`), 0600); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	if m := runUpgradeMCPDoctor(context.Background(), root, false, false); !m.Configured {
		t.Fatalf("expected configured MCP doctor result: %+v", m)
	}
}

func TestWave2SystemAsyncCheckHelpers_DiscoveryCacheAndMetricsSave(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	cmd := newSystemWave2CmdOnly(t, root, "table", nil)
	cmd.Flags().String("metrics-file", filepath.Join(root, "metrics.json"), "")
	cmd.Flags().Int("workers", 1, "")
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("clear-cache", true, "")
	if err := cmd.Flags().Set("auto-fix", "true"); err != nil {
		t.Fatalf("set auto-fix: %v", err)
	}
	if err := cmd.Flags().Set("clear-cache", "true"); err != nil {
		t.Fatalf("set clear-cache: %v", err)
	}
	chkCtx := &AsyncCheckContext{
		Cmd:         cmd,
		Ctx:         cli.ContextForProjectRoot(root),
		ProjectRoot: root,
		Logger:      logger,
		Metrics:     validation.NewValidationMetrics(),
		OperationID: "op-wave2",
	}
	if err := initializeAsyncValidator(chkCtx); err != nil {
		t.Fatalf("initializeAsyncValidator: %v", err)
	}
	t.Cleanup(func() { stopAsyncValidatorBestEffort(chkCtx.AsyncValidator) })
	initializeLoggingAndValidators(chkCtx)

	origFactory := wave3StorageFactoryProvider
	t.Cleanup(func() { wave3StorageFactoryProvider = origFactory })
	wave3StorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory fail")
	}
	spErr, cleanupErr := openAsyncCheckStorageProvider(chkCtx)
	cleanupErr()
	if spErr != nil {
		t.Fatal("expected nil storage on factory error")
	}
	chkCtx.StorageProvider = &systemWave2FuncStorage{}
	spReuse, cleanupReuse := openAsyncCheckStorageProvider(chkCtx)
	cleanupReuse()
	if spReuse == nil {
		t.Fatal("expected reused storage provider")
	}

	// cachedTargetEntryExistsOnDisk + resolveDiscoveryKinds + validateObjectIDCacheFreshness + setupMetricsAndCleanup
	samplePath := filepath.Join(root, "sample.yaml")
	if err := fileutil.WriteFile(samplePath, []byte("id: G-1\n"), 0600); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	if !cachedTargetEntryExistsOnDisk(chkCtx, &ObjectIDCacheEntry{FilePath: samplePath, Kind: objects.KindGoal}, root, nil) {
		t.Fatal("expected abs entry exists")
	}
	if !cachedTargetEntryExistsOnDisk(chkCtx, &ObjectIDCacheEntry{FilePath: "sample.yaml", Kind: objects.KindGoal}, root, errors.New("no proc")) {
		t.Fatal("expected relative entry exists")
	}
	if cachedTargetEntryExistsOnDisk(chkCtx, &ObjectIDCacheEntry{FilePath: "missing.yaml", Kind: objects.KindGoal}, root, nil) {
		t.Fatal("expected missing entry false")
	}
	chkCtx.TargetKind = objects.KindGoal
	if ks := resolveDiscoveryKinds(chkCtx, root, GetGlobalObjectIDCache(), false); len(ks) != 1 {
		t.Fatalf("TargetKind discovery: %v", ks)
	}
	chkCtx.TargetKind = ""
	chkCtx.TargetIDs = []string{"GOAL-1"}
	if ks := resolveDiscoveryKinds(chkCtx, root, GetGlobalObjectIDCache(), false); len(ks) == 0 {
		t.Fatalf("TargetIDs discovery: %v", ks)
	}
	if !validateObjectIDCacheFreshness(chkCtx, GetGlobalObjectIDCache(), nil) {
		t.Fatal("nil storage provider should report fresh")
	}
	setupMetricsAndCleanup(chkCtx)
	if !fileutil.Exists(filepath.Join(root, "metrics.json")) {
		t.Fatal("expected saved metrics.json")
	}
}

func TestWave2SystemAutoFixBatch_GlossaryMaintenanceAndPipelineErrors(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := newSystemWave2CmdOnly(t, root, "table", &systemWave2FuncStorage{})
	// runAutoFixIngestStage bad payload + missing file
	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: map[string]any{}}
	if _, err := runAutoFixIngestStage(root, "b.json", time.Now(), pctx, 123); err == nil {
		t.Fatal("expected non-string payload error")
	}
	if _, err := runAutoFixIngestStage(root, "missing.json", time.Now(), pctx, filepath.Join(root, "missing.json")); err == nil {
		t.Fatal("expected missing file error")
	}
	// runGlossaryMaintenanceAfterAutofix with empty specs dirs returns nil cleanly
	for _, sub := range []string{autoFixGlossarySpecsDir, paths.CLICommandSpecsDir, autoFixGlossaryLifeDir, autoFixGlossaryConfigDir} {
		if err := fileutil.MkdirAll(filepath.Join(root, sub), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}
	if err := runGlossaryMaintenanceAfterAutofix(cmd, root, &systemWave2FuncStorage{}, false); err != nil {
		t.Fatalf("runGlossaryMaintenanceAfterAutofix empty: %v", err)
	}
	// check_impl_audit_buffer: ensure we exercise AuditEventBuffer helper paths cleanly
	ResetAuditEventBuffer()
	t.Cleanup(ResetAuditEventBuffer)
	buf := GetAuditEventBuffer(cli.ContextForProjectRoot(root))
	if buf == nil {
		t.Fatal("expected non-nil AuditEventBuffer")
	}
	buf.Add("hash_mismatch_fix", "G-1", objects.KindGoal, filepath.Join(root, "G-1.yaml"), "fix", "info", map[string]any{"k": "v"})
	buf.Add("hash_mismatch_fix", "G-1", objects.KindGoal, filepath.Join(root, "G-1.yaml"), "fix", "info", map[string]any{"k2": "v2"})
}

func TestWave2SystemSyncPRParseAndValidators_Boundaries(t *testing.T) {
	logger := logging.GetLoggerFromContext(context.Background())
	if err := parseTableOutput("Tier 1 (Blocking): 0\n", logger); err != nil {
		t.Fatalf("parseTableOutput clean: %v", err)
	}
	if err := parseTableOutput("Tier 1 (Blocking): 2\n", logger); err == nil {
		t.Fatal("expected parseTableOutput blocking error")
	}

	repo := initWave2TempGitRepo(t)
	if _, err := detectGitHostingPlatform(repo); err == nil {
		t.Fatal("expected error without origin remote")
	}
	setOrigin := func(url string) {
		c := execwrap.CommandContext(context.Background(), "git", "remote", "set-url", "origin", url)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			add := execwrap.CommandContext(context.Background(), "git", "remote", "add", "origin", url)
			add.Dir = repo
			if out2, err2 := add.CombinedOutput(); err2 != nil {
				t.Fatalf("git remote add/set-url: %v (%s) / %v (%s)", err, string(out), err2, string(out2))
			}
		}
	}
	setOrigin("https://github.com/org/repo.git")
	if p, err := detectGitHostingPlatform(repo); err != nil || p != "github" {
		t.Fatalf("detect github: p=%q err=%v", p, err)
	}
	setOrigin("https://gitlab.com/org/repo.git")
	if p, err := detectGitHostingPlatform(repo); err != nil || p != "gitlab" {
		t.Fatalf("detect gitlab: p=%q err=%v", p, err)
	}
	setOrigin("https://example.org/org/repo.git")
	if _, err := detectGitHostingPlatform(repo); err == nil {
		t.Fatal("expected unknown hosting platform error")
	}

	sp := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "B-1", objects.FieldKeyStatus: backlogStatusComplete},
				{objects.FieldKeyID: "B-2", objects.FieldKeyStatus: "in_progress"},
			}}, nil
		},
	}
	if err := createPullRequest(repo, sp, context.Background(), nil, "main", "T", "B", logger, true); err != nil {
		t.Fatalf("createPullRequest dryRun: %v", err)
	}
	if _, _, err := generatePRDetails(sp, context.Background(), nil, logger); err == nil {
		t.Fatal("expected nil plan error")
	}
	plan := map[string]any{objects.FieldKeyID: "PLAN-1", objects.FieldKeyTitle: "Demo", objects.FieldKeyDescription: "Desc", objects.FieldKeyContext: "Ctx"}
	if title, body, err := generatePRDetails(sp, context.Background(), plan, logger); err != nil || !strings.Contains(title, "PLAN-1") || !strings.Contains(body, "Completed: 1") {
		t.Fatalf("generatePRDetails: title=%q body=%q err=%v", title, body, err)
	}
	if done, err := checkAllBacklogItemsComplete(sp, context.Background(), "PLAN-1", logger); err != nil || done {
		t.Fatalf("checkAllBacklogItemsComplete: done=%v err=%v", done, err)
	}

	logDebugValidatorInput(logging.GetLoggerFromProfile(systemProfileSystem), objects.KindPolicy, map[string]any{"body": "b"})
	logDebugValidatorResult(logging.GetLoggerFromProfile(systemProfileSystem), nil, errors.New("val err"))
	logDebugValidatorResult(logging.GetLoggerFromProfile(systemProfileSystem), &validation.ValidationResult{Errors: []validation.ValidationError{{Field: "f", Message: "m", Rule: "r"}}}, nil)
	if iss := checkRegistration(&parser.ParsedObject{ID: "G-1", Kind: objects.KindGoal}, objects.KindGoal); len(iss) > 10 {
		t.Fatalf("unexpected registration issues: %d", len(iss))
	}
}
