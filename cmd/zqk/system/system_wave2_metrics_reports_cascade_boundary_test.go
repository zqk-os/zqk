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
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemMetricsFeedAndAuditReport_EndToEnd(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir, paths.LogsDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	checkJSON := `{"summary":{"blocking_issues":1,"warnings":2,"total_issues":3,"ghost_ref_count":1},"results":[{"issues":[{"tier":1,"message":"bad ref"}]}]}`
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json"), []byte(checkJSON), 0600); err != nil {
		t.Fatalf("write system-check.json: %v", err)
	}
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		FeedID:        "AGF-WAVE2",
	}); err != nil {
		t.Fatalf("write agent_chat_channel config: %v", err)
	}

	mfCmd := NewMetricsFeedCmd()
	var mfOut bytes.Buffer
	mfCmd.SetOut(&mfOut)
	mfCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &mfOut))
	cli.SetContext(mfCmd, cli.ContextForProjectRoot(root))
	if err := mfCmd.Flags().Set("notify", "false"); err != nil {
		t.Fatalf("set notify: %v", err)
	}
	if err := runMetricsFeed(mfCmd, nil); err != nil {
		t.Fatalf("runMetricsFeed: %v", err)
	}

	arCmd := NewAuditReportCmd()
	var arOut bytes.Buffer
	arCmd.SetOut(&arOut)
	arCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &arOut))
	cli.SetContext(arCmd, cli.ContextForProjectRoot(root))
	if err := runAuditReport(arCmd, nil); err != nil || arOut.Len() == 0 {
		t.Fatalf("runAuditReport stdout: err=%v out=%q", err, arOut.String())
	}
	repPath := filepath.Join(root, "reports", "audit.txt")
	if err := arCmd.Flags().Set("output", repPath); err != nil {
		t.Fatalf("set output: %v", err)
	}
	arOut.Reset()
	if err := runAuditReport(arCmd, nil); err != nil || !fileutil.Exists(repPath) {
		t.Fatalf("runAuditReport file: err=%v out=%q", err, arOut.String())
	}
}

func TestWave2SystemGitQueryCommit_IdentityTrailersAndFormatting(t *testing.T) {
	repo := initWave2TempGitRepo(t)
	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{
					objects.FieldKeyID:              "CREF-1",
					objects.FieldKeyCommitHash:      "HEAD",
					objects.FieldKeyBacklogItemRefs: []string{"BLI-1"},
					objects.FieldKeyMilestoneRefs:   []string{"MIL-1"},
					objects.FieldKeyGoalRefs:        []string{"GOAL-1"},
				},
			}}, nil
		},
	}
	cmd, out, proc := newSystemWave2CmdWithProc(t, repo, "table", stub)
	if err := runGitQueryCommit(cmd, proc, "-badref"); err == nil {
		t.Fatal("expected invalid commit ref error")
	}
	if err := runGitQueryCommit(cmd, proc, "HEAD"); err != nil || !strings.Contains(out.String(), "Linked Objects:") {
		t.Fatalf("runGitQueryCommit table: err=%v out=%q", err, out.String())
	}
	jsonCmd, jsonOut, jsonProc := newSystemWave2CmdWithProc(t, repo, "json", stub)
	if err := runGitQueryCommit(jsonCmd, jsonProc, "HEAD"); err != nil || !strings.Contains(jsonOut.String(), "linked_objects") {
		t.Fatalf("runGitQueryCommit json: err=%v out=%q", err, jsonOut.String())
	}

	fullText := string(formatCommitIdentityText(CommitIdentityQueryResult{
		Commit:  "abc1234",
		Carrier: "kernel",
		Identity: &pkgctx.IdentityRecord{
			AccountID:       "ACC-1",
			Roles:           []string{"admin"},
			PersonaID:       "PER-1",
			AgentID:         "agent-1",
			SessionID:       "SES-1",
			HostSessionID:   "HS-1",
			ParentSessionID: "PS-1",
		},
		LinkedObjects: []string{"GOAL-1"},
	}))
	for _, want := range []string{"Carrier: kernel", "Roles: admin", "Persona: PER-1", "Host Session: HS-1", "Parent Session: PS-1", "GOAL-1"} {
		if !strings.Contains(fullText, want) {
			t.Fatalf("formatCommitIdentityText missing %q:\n%s", want, fullText)
		}
	}
}

func TestWave2SystemFixCommandPlaceholder_AndDeadlineWake(t *testing.T) {
	secCtx := pkgctx.NewSystemSecurityContext()
	if cmd, ok, _, err := ResolveFixCommandPlaceholder(context.Background(), &systemWave2FuncStorage{}, secCtx, "no placeholder"); err != nil || ok || cmd != "no placeholder" {
		t.Fatalf("no placeholder: cmd=%q ok=%v err=%v", cmd, ok, err)
	}
	if _, ok, _, err := ResolveFixCommandPlaceholder(context.Background(), &systemWave2FuncStorage{}, secCtx, "upd <MILESTONE_ID>"); err != nil || ok {
		t.Fatalf("no query hint: ok=%v err=%v", ok, err)
	}
	uniqueStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "MIL-045"}}}, nil
		},
	}
	resCmd, resolved, cands, err := ResolveFixCommandPlaceholder(context.Background(), uniqueStub, secCtx, "zqk object update BLI-1 --field milestone_refs+=<MILESTONE_ID:category=feature&tags=a,b&status=planned>")
	if err != nil || !resolved || len(cands) != 1 || !strings.Contains(resCmd, "MIL-045") {
		t.Fatalf("unique resolve: cmd=%q ok=%v cands=%v err=%v", resCmd, resolved, cands, err)
	}
	multiStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "M-1"}, {objects.FieldKeyID: "M-2"}}}, nil
		},
	}
	if _, ok, mc, err := ResolveFixCommandPlaceholder(context.Background(), multiStub, secCtx, "upd <GOAL_ID:status=active>"); err != nil || ok || len(mc) != 2 {
		t.Fatalf("multi resolve: ok=%v mc=%v err=%v", ok, mc, err)
	}
	errStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list boom")
		},
	}
	if _, _, _, err := ResolveFixCommandPlaceholder(context.Background(), errStub, secCtx, "upd <WORKSTREAM_ID:status=active>"); err == nil {
		t.Fatal("expected list error")
	}

	// ScheduleDeadlineWakeSignal: empty, invalid, date-only, RFC3339
	root := newSystemWave2TempRoot(t)
	ScheduleDeadlineWakeSignal(context.Background(), "", objects.KindGoal, "G-1", "2026-12-31")
	ScheduleDeadlineWakeSignal(context.Background(), root, objects.KindGoal, "G-1", "not-a-date")
	ScheduleDeadlineWakeSignal(context.Background(), root, objects.KindGoal, "G-DATE", "2026-12-31")
	ScheduleDeadlineWakeSignal(context.Background(), root, objects.KindGoal, "G-RFC", "2026-12-31T12:00:00Z")
	hgDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "hourglass")
	if !fileutil.Exists(filepath.Join(hgDir, "G-DATE.json")) || !fileutil.Exists(filepath.Join(hgDir, "G-RFC.json")) {
		t.Fatalf("expected hourglass deadline files in %s", hgDir)
	}
	emitDiscoveryCancellationEventViaCoordinator(context.Background(), root, nil, objects.KindGoal, "before_semaphore", 3, errors.New("cancelled"), systemProfileSystem)
}

func TestWave2SystemExportGate_AndStreamingTemplateUpdateLoop(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cleanDir := filepath.Join(root, "clean_tree")
	if err := fileutil.MkdirAll(cleanDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir clean_tree: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cleanDir, "ok.txt"), []byte("clean community file\n"), 0600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	egCmd := NewExportGateCmd()
	var egOut bytes.Buffer
	egCmd.SetOut(&egOut)
	egCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &egOut))
	cli.SetContext(egCmd, cli.ContextForProjectRoot(cleanDir))
	_, _, proc := newSystemWave2CmdWithProc(t, cleanDir, "table", nil)
	if err := runExportGate(egCmd, nil, proc); err != nil || !strings.Contains(egOut.String(), "PASS") {
		t.Fatalf("runExportGate clean: err=%v out=%q", err, egOut.String())
	}
	if err := fileutil.WriteFile(filepath.Join(cleanDir, "secret.pem"), []byte("private key\n"), 0600); err != nil {
		t.Fatalf("write secret.pem: %v", err)
	}
	egOut.Reset()
	if err := runExportGate(egCmd, nil, proc); err == nil || !strings.Contains(egOut.String(), "FAIL") {
		t.Fatalf("runExportGate violation: err=%v out=%q", err, egOut.String())
	}

	// StreamingTemplateUpdateLoop: ProcessUpdateLoop + formatValue + GetFieldsToElicit
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "G-1" {
				return map[string]any{
					objects.FieldKeyID:          "G-1",
					objects.FieldKeyKind:        objects.KindGoal,
					objects.FieldKeyTitle:       "Old Title",
					objects.FieldKeyDescription: "Old Desc",
					"tags":                      []any{"a"},
					"meta":                      map[string]any{"k": "v"},
				}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
	ulp := NewUpdateLoopProcessor(interactive.NewTemplateGenerator(objects.NewFieldRegistry(objects.GetGlobalSpecLoader())), stub)
	if _, err := ulp.ProcessUpdateLoop(context.Background(), pkgctx.NewSystemSecurityContext(), "G-MISS", nil, nil); err == nil {
		t.Fatal("expected read error for missing object")
	}
	state, err := ulp.ProcessUpdateLoop(context.Background(), pkgctx.NewSystemSecurityContext(), "G-1", []string{objects.FieldKeyTitle, objects.FieldKeyDescription}, map[string]any{objects.FieldKeyTitle: "New Title"})
	if err != nil || !state.AwaitingConfirmation || !strings.Contains(state.PreviewDiff, "New Title") {
		t.Fatalf("ProcessUpdateLoop: state=%+v err=%v", state, err)
	}
	elicit := ulp.GetFieldsToElicit(state)
	if len(elicit) == 0 || formatValue(nil) != "(none)" || formatValue([]any{1}) != "[1 items]" || formatValue(map[string]any{}) != "{object}" {
		t.Fatalf("GetFieldsToElicit/formatValue: elicit=%d", len(elicit))
	}
}

func TestWave2SystemAutoFixSchedulerBatcher_SubmitAndReuse(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	seedWave2SystemSpecs(t, root)
	batcher := NewAutoFixSchedulerBatcher(root, logging.GetLoggerFromProfile("system"))
	results := []CheckResult{
		{
			ObjectID:   "GOAL-AF1",
			ObjectKind: objects.KindGoal,
			FilePath:   filepath.Join(root, "goal.yaml"),
			Issues: []Issue{
				{Category: "integrity", Message: "missing hash", AutoFixable: true},
				{Category: "policy", Message: "manual only", AutoFixable: false},
			},
		},
	}
	collected := batcher.CollectAutoFixableIssues(results)
	if len(collected) != 1 {
		t.Fatalf("expected 1 auto-fixable issue, got %d", len(collected))
	}
	batches := batcher.CreateBatches(collected)
	if len(batches) != 1 {
		t.Fatalf("expected 1 batch, got %d", len(batches))
	}
	cliCtx := cli.ContextForProjectRoot(root)
	jobIDs, err := batcher.SubmitAllBatches(cliCtx, batches)
	if err != nil || len(jobIDs) != 1 {
		t.Fatalf("SubmitAllBatches: jobIDs=%v err=%v", jobIDs, err)
	}
	now := time.Now().UTC()
	jobData := batcher.buildSchedulerJobData(jobIDs[0], batches[0], "zqk", []string{"system", "auto-fix-batch"}, now)
	// Reusing an existing once-mode job either updates it (nil) or is rejected by
	// storage provenance immutability (error); both are valid, so only exercise the path.
	reuseErr := batcher.persistAutoFixSchedulerJob(jobIDs[0], jobData, batches[0], "zqk", []string{"system", "auto-fix-batch"}, now)
	t.Logf("reuse update result: %v", reuseErr)
	if _, err := batcher.SubmitAllBatches(cliCtx, nil); err == nil {
		t.Fatal("expected error when submitting zero batches")
	}
	badFile := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(badFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write badFile: %v", err)
	}
	badBatcher := NewAutoFixSchedulerBatcher(badFile, logging.GetLoggerFromProfile("system"))
	if _, err := badBatcher.SubmitAllBatches(cliCtx, batches); err == nil {
		t.Fatal("expected error when batch directory cannot be created")
	}
}
