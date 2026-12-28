package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type systemWave2FuncStorage struct {
	storage.ObjectStorageProvider
	listFn   func(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	readFn   func(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error)
	createFn func(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error
	existsFn func(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error)
}

func (s *systemWave2FuncStorage) Exists(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error) {
	if s.existsFn != nil {
		return s.existsFn(ctx, secCtx, id)
	}
	if s.readFn != nil {
		_, err := s.readFn(ctx, secCtx, id)
		return err == nil, nil
	}
	return false, nil
}

func (s *systemWave2FuncStorage) List(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func (s *systemWave2FuncStorage) Read(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, storage.ErrObjectNotFound
}

func (s *systemWave2FuncStorage) Create(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *systemWave2FuncStorage) Update(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (s *systemWave2FuncStorage) Shutdown(_ context.Context) error { return nil }

func newSystemWave2CmdWithProc(t *testing.T, root, format string, sp storage.ObjectStorageProvider) (*cobra.Command, *bytes.Buffer, *cli.Processor) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "test"}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.Flags().String("format", format, "")
	if format != "" {
		if err := cmd.Flags().Set("format", format); err != nil {
			t.Fatalf("set format %q: %v", format, err)
		}
	}
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &out)
	if sp != nil {
		ctx = cli.WithStorageProvider(ctx, sp)
	}
	cmd.SetContext(ctx)
	cliCtx := cli.ContextForProjectRoot(root)
	if format != "" {
		cliCtx.Format = cli.OutputFormat(format)
	}
	cli.SetContext(cmd, cliCtx)
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("NewProcessor: %v", err)
	}
	return cmd, &out, proc
}

func newSystemWave2CmdOut(t *testing.T, root, format string, sp storage.ObjectStorageProvider) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	cmd, out, proc := newSystemWave2CmdWithProc(t, root, format, sp)
	if proc == nil {
		t.Fatal("expected non-nil processor")
	}
	return cmd, out
}

func newSystemWave2CmdOnly(t *testing.T, root, format string, sp storage.ObjectStorageProvider) *cobra.Command {
	t.Helper()
	cmd, out := newSystemWave2CmdOut(t, root, format, sp)
	if out == nil {
		t.Fatal("expected non-nil output buffer")
	}
	return cmd
}

func newSystemWave2TempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)
	t.Cleanup(func() { teardownSystemWave2TempRoot(root) })
	return root
}

// teardownSystemWave2TempRoot joins background writers for root (incremental validation, then the
// object-id cache and reverse-reference builds they or a blocking check started) before draining
// deferred persists, so nothing writes under .zqk/cache while t.TempDir runs RemoveAll.
func teardownSystemWave2TempRoot(root string) {
	joinIncrementalValidationForProjectTeardown(root)
	objectidcache.TeardownObjectIDCacheTestRoot(root)
}

func TestTeardownSystemWave2TempRoot_JoinsInFlightBackgroundWriters(t *testing.T) {
	root := t.TempDir()
	inFlight := incrementalValidationStateFor(root)
	inFlight.add(1)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { inFlight.add(-1) }) }
	t.Cleanup(release)

	joined := make(chan struct{})
	goroutinelabels.NewGoroutine("system_test", "wave2 temp root teardown join").StartSimple(func() {
		teardownSystemWave2TempRoot(root)
		close(joined)
	})
	select {
	case <-joined:
		t.Fatal("teardown returned while a background writer for the root was still in flight")
	case <-time.After(100 * time.Millisecond):
	}

	release()
	select {
	case <-joined:
	case <-time.After(30 * time.Second):
		t.Fatal("teardown did not return after the background writer finished")
	}
}

func TestWave2SystemCheckBaseline_MetricsSaveAndRun(t *testing.T) {
	if cmd := NewCheckBaselineCmd(); cmd == nil || cmd.Flags().Lookup("baseline-output") == nil {
		t.Fatal("expected NewCheckBaselineCmd with baseline-output flag")
	}

	results := []CheckResult{
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: "schema"}, {Tier: 2, Category: ""}}},
		{ObjectID: "G-2", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: "schema"}}},
		{ObjectID: "", ObjectKind: objects.KindRequirement},
	}
	metrics := collectBaselineMetrics(results, 2*time.Second, true)
	if metrics.TotalObjects != 2 || metrics.TotalIssues != 3 || metrics.IssuesByTier[1] != 2 || metrics.IssueCategories["schema"] != 2 || len(metrics.Results) != 3 {
		t.Fatalf("unexpected baseline metrics: %+v", metrics)
	}
	noRes := collectBaselineMetrics(results, 0, false)
	if len(noRes.Results) != 0 || noRes.ObjectsPerSec != 0 {
		t.Fatalf("expected empty results & 0 ops/s: %+v", noRes)
	}

	outFile := filepath.Join(t.TempDir(), "sub", "baseline.json")
	if err := saveBaselineMetrics(outFile, &metrics); err != nil {
		t.Fatalf("saveBaselineMetrics: %v", err)
	}
	if err := writeJSONFile(outFile, make(chan int)); err == nil {
		t.Fatal("expected marshal error on channel")
	}

	// runCheckAllSynchronous missing process dir error + runCheckBaseline on empty process dir
	root := t.TempDir()
	cmd := NewCheckBaselineCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cliCtx := cli.ContextForProjectRoot(root)
	if _, err := runCheckAllSynchronous(root, cmd, cliCtx); err == nil {
		t.Fatal("expected missing process dir error")
	}
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(root), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	savedOut := filepath.Join(root, "out", "base.json")
	if err := cmd.Flags().Set("baseline-output", savedOut); err != nil {
		t.Fatalf("set baseline-output: %v", err)
	}
	if err := runCheckBaseline(cmd, cliCtx, nil); err != nil {
		t.Fatalf("runCheckBaseline empty dir: %v", err)
	}
	if !strings.Contains(out.String(), "Synchronous Check Baseline") || !fileutil.Exists(savedOut) {
		t.Fatalf("expected baseline output and saved file: %q", out.String())
	}
}

func TestWave2SystemCheckAsyncBaseline_CompareLoadAndSave(t *testing.T) {
	if cmd := NewCheckAsyncBaselineCmd(); cmd == nil || cmd.Flags().Lookup("workers") == nil {
		t.Fatal("expected NewCheckAsyncBaselineCmd with workers flag")
	}

	conv := convertValidationIssues([]validation.ValidationIssue{
		{Tier: 1, Category: "schema", Message: "bad", AutoFixable: true},
	})
	if len(conv) != 1 || conv[0].Category != "schema" || !conv[0].AutoFixable {
		t.Fatalf("unexpected converted issues: %+v", conv)
	}

	base := BaselineMetrics{
		Timestamp:       time.Now().UTC(),
		TotalObjects:    10,
		TotalResults:    10,
		Duration:        4 * time.Second,
		ObjectsPerSec:   2.5,
		IssuesByTier:    map[int]int{1: 2},
		TotalIssues:     2,
		IssueCategories: map[string]int{"schema": 2},
	}
	async := collectAsyncBaselineMetrics([]CheckResult{
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: "schema"}}},
	}, 2*time.Second, 4, true)
	async.TotalObjects = 10
	async.TotalIssues = 2
	async.IssuesByTier = map[int]int{1: 2}
	async.IssueCategories = map[string]int{"schema": 2}
	async.ObjectsPerSec = 5.0

	cmp := compareBaselines(&base, &async)
	if cmp.Correctness.CorrectnessScore < 0.99 || cmp.Improvement.Speedup != 2.0 {
		t.Fatalf("unexpected comparison: %+v", cmp)
	}

	cmd, out := newSystemWave2CmdOut(t, t.TempDir(), "table", nil)
	if err := outputComparison(cmd, &base, &async, &cmp); err != nil || !strings.Contains(out.String(), "Correctness Score:  100.0%") {
		t.Fatalf("outputComparison: err=%v out=%q", err, out.String())
	}

	// saveComparisonResult + loadBaselineMetrics (missing, invalid JSON, valid with bad tier/ts)
	dir := t.TempDir()
	cmpFile := filepath.Join(dir, "cmp.json")
	if err := saveComparisonResult(cmpFile, &cmp); err != nil || !fileutil.Exists(cmpFile) {
		t.Fatalf("saveComparisonResult: %v", err)
	}
	if _, err := loadBaselineMetrics(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("expected missing baseline error")
	}
	badPath := filepath.Join(dir, "bad.json")
	if err := fileutil.WriteFile(badPath, []byte("{"), 0600); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := loadBaselineMetrics(badPath); err == nil {
		t.Fatal("expected parse error")
	}
	goodPath := filepath.Join(dir, "good.json")
	if err := fileutil.WriteFile(goodPath, []byte(`{"timestamp":"2026-01-01T00:00:00Z","total_objects":5,"duration_ms":100,"issues_by_tier":{"1":3,"bad":1}}`), 0600); err != nil {
		t.Fatalf("write good json: %v", err)
	}
	loaded, err := loadBaselineMetrics(goodPath)
	if err != nil || loaded.TotalObjects != 5 || loaded.IssuesByTier[1] != 3 {
		t.Fatalf("loadBaselineMetrics: %+v err=%v", loaded, err)
	}
	badTSPath := filepath.Join(dir, "badts.json")
	if err := fileutil.WriteFile(badTSPath, []byte(`{"timestamp":"not-a-ts","total_objects":1}`), 0600); err != nil {
		t.Fatalf("write badts json: %v", err)
	}
	if _, err := loadBaselineMetrics(badTSPath); err != nil {
		t.Fatalf("bad timestamp should be tolerated: %v", err)
	}
}

func TestWave2SystemOnboardRepo_ExecuteTrackersAndOutput(t *testing.T) {
	if cmd := NewOnboardRepoCmd(); cmd == nil {
		t.Fatal("expected NewOnboardRepoCmd")
	}
	ctx := context.Background()
	if _, err := executeOnboardRepo(ctx, onboardRepoOptions{}); err == nil {
		t.Fatal("expected empty root error")
	}
	if _, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Fatal("expected missing root error")
	}

	root := t.TempDir()
	t.Setenv(envGitHubToken, "")
	t.Setenv(envLinearAPIKey, "")

	// Dry-run with GitHub unset token -> warning + planned stages
	resGH, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, DryRun: true, GitHubRepo: "org/repo"})
	if err != nil || resGH.Status != onboardRepoStatusSuccess || len(resGH.Warnings) == 0 {
		t.Fatalf("dry-run github: res=%+v err=%v", resGH, err)
	}
	// Non-dry-run GitHub without token -> failed tracker stage
	resGHFail, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, SkipASTPrime: true, SkipSeat: true, GitHubRepo: "org/repo"})
	if err != nil || resGHFail.Status != onboardRepoStatusFailed {
		t.Fatalf("expected failed github tracker stage: res=%+v err=%v", resGHFail, err)
	}
	// Dry-run Linear unset token + non-dry-run Linear without token + with token + nil storage seat skip
	resLinDry, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, DryRun: true, SkipASTPrime: true, LinearTeam: "ENG"})
	if err != nil || len(resLinDry.Warnings) == 0 {
		t.Fatalf("dry-run linear: res=%+v err=%v", resLinDry, err)
	}
	resLinFail, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, SkipASTPrime: true, SkipSeat: true, LinearTeam: "ENG"})
	if err != nil || resLinFail.Status != onboardRepoStatusFailed {
		t.Fatalf("expected failed linear tracker stage: res=%+v err=%v", resLinFail, err)
	}
	t.Setenv(envLinearAPIKey, "lin-test-key")
	t.Setenv(envGitHubToken, "gh-test-token")
	resNilStore, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, SkipASTPrime: true, LinearTeam: "ENG"})
	if err != nil || resNilStore.Stages[onboardRepoStageSeats].Status != onboardRepoStageSkipped {
		t.Fatalf("expected nil storage seat skip: res=%+v err=%v", resNilStore, err)
	}
	resGHOk, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: root, SkipASTPrime: true, SkipSeat: true, GitHubRepo: "org/repo"})
	if err != nil || resGHOk.Stages[onboardRepoStageTracker].Status != onboardRepoStageOK {
		t.Fatalf("expected github ok with token: res=%+v err=%v", resGHOk, err)
	}

	// emitOnboardRepoOutput (JSON & text) + parseOnboardRepoFlags
	jsonCmd, jsonOut := newSystemWave2CmdOut(t, root, "json", nil)
	if err := emitOnboardRepoOutput(jsonCmd, resGH); err != nil || !strings.Contains(jsonOut.String(), onboardRepoResultSchema) {
		t.Fatalf("emitOnboardRepoOutput json: err=%v out=%q", err, jsonOut.String())
	}
	txtCmd, txtOut, proc := newSystemWave2CmdWithProc(t, root, "table", nil)
	if err := emitOnboardRepoOutput(txtCmd, resGH); err != nil || !strings.Contains(txtOut.String(), "Brownfield Onboard-Repo") {
		t.Fatalf("emitOnboardRepoOutput text: err=%v out=%q", err, txtOut.String())
	}
	flagCmd := NewOnboardRepoCmd()
	if _, err := parseOnboardRepoFlags(flagCmd, root, proc); err != nil {
		t.Fatalf("parseOnboardRepoFlags: %v", err)
	}
}

func TestWave2SystemDashboard_PillarsCollectAndPCSStatus(t *testing.T) {
	if cmd := NewDashboardCmd(); cmd == nil {
		t.Fatal("expected NewDashboardCmd")
	}
	for _, tc := range []struct {
		pcs  float64
		want string
	}{{90, "Excellent"}, {65, "Good"}, {45, "Fair"}, {25, "Poor"}, {5, "Critical"}} {
		if got := getPCSStatus(tc.pcs); got != tc.want {
			t.Fatalf("getPCSStatus(%v) = %q, want %q", tc.pcs, got, tc.want)
		}
	}

	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			switch filter.Kind {
			case objects.KindPriorityPlan:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "P-ARCH", objects.FieldKeyStatus: "archived"},
					{objects.FieldKeyID: "P-DRAFT", objects.FieldKeyStatus: "draft", objects.FieldKeyPlanDate: "2026-03-01"},
					{objects.FieldKeyID: "P-ACT-OLD", objects.FieldKeyStatus: "active", objects.FieldKeyPlanDate: "2026-01-01", objects.FieldKeyTitle: "Old"},
					{objects.FieldKeyID: "P-ACT-NEW", objects.FieldKeyStatus: "active", objects.FieldKeyPlanDate: "2026-04-01", objects.FieldKeyTitle: "Current Plan", objects.FieldKeyTargetDate: "2026-05-01", objects.FieldKeyBacklogItemRefs: []any{"B-1", "B-2"}},
				}}, nil
			case "evolution_management":
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyTitle: "Track Alpha"}}}, nil
			case objects.KindCapacityAdvertisement:
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "OFF-1"}}}, nil
			case objects.KindZqkSession:
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SES-1"}}}, nil
			case objects.KindWorkstream:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyStatus: "active"}, {objects.FieldKeyStatus: "draft"},
				}}, nil
			case objects.KindRemoteKernel:
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "RK-1"}}}, nil
			default:
				return &storage.QueryResult{}, nil
			}
		},
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "B-1" {
				return map[string]any{objects.FieldKeyStatus: "complete"}, nil
			}
			return map[string]any{objects.FieldKeyStatus: "active"}, nil
		},
	}

	root := t.TempDir()
	cmdTxt, outTxt, proc := newSystemWave2CmdWithProc(t, root, "table", stub)
	if err := displayDashboard(cmdTxt, proc, context.Background()); err != nil {
		t.Fatalf("displayDashboard text: %v", err)
	}
	for _, want := range []string{"Current Plan", "50.0", "Track Alpha", "ACCELERATING", "50.0%", "1 Trusted Peers"} {
		if !strings.Contains(outTxt.String(), want) {
			t.Fatalf("dashboard text missing %q:\n%s", want, outTxt.String())
		}
	}

	cmdJSON, outJSON, procJSON := newSystemWave2CmdWithProc(t, root, "json", stub)
	if err := displayDashboard(cmdJSON, procJSON, context.Background()); err != nil || !strings.Contains(outJSON.String(), "Current Plan") {
		t.Fatalf("displayDashboard json: err=%v out=%q", err, outJSON.String())
	}

	// Empty storage fallback branches
	cmdEmpty, outEmpty, procEmpty := newSystemWave2CmdWithProc(t, root, "table", &systemWave2FuncStorage{})
	if err := displayDashboard(cmdEmpty, procEmpty, context.Background()); err != nil || !strings.Contains(outEmpty.String(), "STATIC") {
		t.Fatalf("displayDashboard empty: err=%v out=%q", err, outEmpty.String())
	}
}

func TestWave2SystemFixHashMismatches_AndUpdateSpecs(t *testing.T) {
	if cmd := NewFixHashMismatchesCmd(); cmd == nil {
		t.Fatal("expected NewFixHashMismatchesCmd")
	}
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	for _, name := range []string{"remove-stale-index", "recompute-hash", "force-reindex"} {
		if st, err := createStrategy(name, logger); err != nil || st == nil {
			t.Fatalf("createStrategy(%s): %v", name, err)
		}
	}
	if _, err := createStrategy("unknown-strat", logger); err == nil {
		t.Fatal("expected unknown strategy error")
	}

	root := t.TempDir()
	idFile := filepath.Join(root, "ids.txt")
	if err := fileutil.WriteFile(idFile, []byte("# comment\nG-1\nG-2\nG-1\n\n"), 0600); err != nil {
		t.Fatalf("write idFile: %v", err)
	}
	ids, err := readObjectIDs([]string{"G-0"}, idFile)
	if err != nil || len(ids) != 3 {
		t.Fatalf("readObjectIDs = (%v, %v)", ids, err)
	}
	if _, err := readObjectIDs(nil, filepath.Join(root, "missing.txt")); err == nil {
		t.Fatal("expected missing input file error")
	}

	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "G-1"}, {objects.FieldKeyID: ""}}}, nil
		},
	}
	cmd, out := newSystemWave2CmdOut(t, root, "table", stub)
	listed, err := listObjectIDsByKind(cmd, objects.KindGoal)
	if err != nil || len(listed) != 1 || listed[0] != "G-1" {
		t.Fatalf("listObjectIDsByKind = (%v, %v)", listed, err)
	}
	strat, err := createStrategy("remove-stale-index", logger)
	if err != nil {
		t.Fatalf("createStrategy: %v", err)
	}
	reportHashMismatchFixResults(cmd, strat, []string{"G-1", "G-2", "G-3"}, []storage.HashMismatchFixResult{
		{ObjectID: "G-1", Kind: objects.KindGoal, Fixed: true, Strategy: strat.Name()},
		{ObjectID: "G-2", Kind: objects.KindGoal, Fixed: false},
		{ObjectID: "G-3", Kind: objects.KindGoal, Error: errors.New("corrupt")},
	}, logger)
	if !strings.Contains(out.String(), "Fixed: 1") || !strings.Contains(out.String(), "Errors: 1") {
		t.Fatalf("unexpected hash fix report:\n%s", out.String())
	}

	// update_specs helpers: NewUpdateSpecsCmd, showDiff, processSpecFile
	if cmd := NewUpdateSpecsCmd(); cmd == nil {
		t.Fatal("expected NewUpdateSpecsCmd")
	}
	var diffBuf bytes.Buffer
	showDiff(&diffBuf, "a\nb\n", "a\nc\nd\n")
	if !strings.Contains(diffBuf.String(), "- b") || !strings.Contains(diffBuf.String(), "+ c") {
		t.Fatalf("unexpected showDiff: %q", diffBuf.String())
	}
	badSpec := filepath.Join(root, "bad.yaml")
	if err := fileutil.WriteFile(badSpec, []byte(":\tbad"), 0600); err != nil {
		t.Fatalf("write badSpec: %v", err)
	}
	if upd, err := processSpecFile(badSpec, false, nil, logger, false); err != nil || upd != nil {
		t.Fatalf("bad yaml should skip cleanly: upd=%v err=%v", upd, err)
	}
	noOntSpec := filepath.Join(root, "noont.yaml")
	if err := fileutil.WriteFile(noOntSpec, []byte("traits: []\n"), 0600); err != nil {
		t.Fatalf("write noOntSpec: %v", err)
	}
	if upd, err := processSpecFile(noOntSpec, false, nil, logger, false); err != nil || upd != nil {
		t.Fatalf("no ontology should skip cleanly: upd=%v err=%v", upd, err)
	}
	if _, err := processSpecFile(filepath.Join(root, "missing.yaml"), false, nil, logger, false); err == nil {
		t.Fatal("expected error for missing spec file")
	}
}
