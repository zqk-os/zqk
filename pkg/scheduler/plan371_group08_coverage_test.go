package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type group08StorageCtx = storagepkg.StorageContext

type group08WrappedStorage struct {
	storagepkg.ObjectStorageProvider
	listErr       error
	readErr       error
	bulkDeleteErr error
}

func (s *group08WrappedStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *group08StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func (s *group08WrappedStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.ObjectStorageProvider.Read(ctx, secCtx, id)
}

func (s *group08WrappedStorage) BulkDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string, cascade bool) (*storagepkg.BulkResult, error) {
	if s.bulkDeleteErr != nil {
		return nil, s.bulkDeleteErr
	}
	return s.ObjectStorageProvider.BulkDelete(ctx, secCtx, ids, cascade)
}

func setupGroup08Env(t *testing.T) (*schedulerCompleteTestEnvironment, storagepkg.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	t.Cleanup(env.Cleanup)
	return env, env.Storage.(storagepkg.ObjectStorageProvider), context.Background(), pkgctx.NewSystemSecurityContext()
}

func writeGroup08MockZQKBin(t *testing.T, dir, scriptBody string) string {
	t.Helper()
	binPath := filepath.Join(dir, "mock-zqk.sh")
	content := "#!/bin/sh\n" + scriptBody + "\n"
	if err := fileutil.WriteFile(binPath, []byte(content), 0o755); err != nil {
		t.Fatalf("write mock binary: %v", err)
	}
	return binPath
}

// 1. handlers_integrity_check.go

func TestPlan371Group08_IntegrityCheckHelpers(t *testing.T) {
	t.Parallel()
	if got := extractValidatedCallbackIDs([]string{"BLI-1", "../bad", "bad id!"}); len(got) != 1 || got[0] != "BLI-1" {
		t.Fatalf("extractValidatedCallbackIDs([]string) = %v, want [BLI-1]", got)
	}
	if got := extractValidatedCallbackIDs([]any{"CRIT-1", 42, "../bad"}); len(got) != 1 || got[0] != "CRIT-1" {
		t.Fatalf("extractValidatedCallbackIDs([]any) = %v, want [CRIT-1]", got)
	}
	if got := extractValidatedCallbackIDs(123); got != nil {
		t.Fatalf("extractValidatedCallbackIDs(int) = %v, want nil", got)
	}
	if k, ids := extractIntegrityCheckTargets(context.Background()); k != nil || ids != nil {
		t.Fatalf("expected nil targets for empty ctx, got %v %v", k, ids)
	}
	badCtx := context.WithValue(context.Background(), evtDataKey{}, "not-a-map")
	if k, ids := extractIntegrityCheckTargets(badCtx); k != nil || ids != nil {
		t.Fatalf("expected nil targets for non-map ctx, got %v %v", k, ids)
	}
	for _, tc := range []struct {
		maxRuntime int
		want       int
	}{
		{0, 1500},
		{30, 60},
		{1000, 950},
	} {
		if got := computeIntegrityCheckTimeoutSeconds(&ScheduledJob{MaxRuntimeSeconds: tc.maxRuntime}); got != tc.want {
			t.Fatalf("computeIntegrityCheckTimeoutSeconds(%d) = %d, want %d", tc.maxRuntime, got, tc.want)
		}
	}
}

func TestPlan371Group08_IntegrityCheckExecute(t *testing.T) {
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	t.Cleanup(env.Cleanup)
	h := NewIntegrityCheckHandler(env.Storage.(storagepkg.ObjectStorageProvider))

	okBin := writeGroup08MockZQKBin(t, t.TempDir(), `echo "Tier 1 blocking check"; exit 0`)
	t.Setenv(zqkenv.Bin().Name(), okBin)
	ctxIDs := context.WithValue(context.Background(), evtDataKey{}, map[string]any{"object_ids": []string{"BLI-1"}})
	if err := h.Execute(ctxIDs, &ScheduledJob{ID: "SCH-IC-OK", MaxRuntimeSeconds: 120}); err != nil {
		t.Fatalf("Execute(ok) failed: %v", err)
	}

	failBin := writeGroup08MockZQKBin(t, t.TempDir(), `echo "boom" >&2; exit 1`)
	t.Setenv(zqkenv.Bin().Name(), failBin)
	ctxKinds := context.WithValue(context.Background(), evtDataKey{}, map[string]any{"kinds": []any{"backlog_item"}})
	if err := h.Execute(ctxKinds, &ScheduledJob{ID: "SCH-IC-FAIL"}); err == nil {
		t.Fatal("expected error when zqk system check exits non-zero")
	}

	noRootDir := t.TempDir()
	t.Chdir(noRootDir)
	noStorageHandler := NewIntegrityCheckHandler(nil)
	if err := noStorageHandler.Execute(context.Background(), &ScheduledJob{ID: "SCH-IC-NOROOT"}); err == nil {
		t.Fatal("expected error when project root cannot be resolved")
	}
}

// 2. handlers_operation_execution.go

func TestPlan371Group08_OperationExecutionErrors(t *testing.T) {
	t.Parallel()
	h := NewOperationExecutionHandler(nil)
	cases := []struct {
		name string
		ctx  context.Context
	}{
		{"nil_event_data", context.Background()},
		{"invalid_event_data", context.WithValue(context.Background(), evtDataKey{}, "bad")},
		{"missing_params", context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "create"})},
		{"bad_sec_ctx", context.WithValue(context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "create", "object_id": "X", objects.FieldKeyObjectKind: "task"}), secJobCtxKey{}, "bad")},
		{"create_nil_data", context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "create", "object_id": "X", objects.FieldKeyObjectKind: "task"})},
		{"create_bad_data", context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "create", "object_id": "X", objects.FieldKeyObjectKind: "task", "data": "bad"})},
		{"update_bad_data", context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "update", "object_id": "X", objects.FieldKeyObjectKind: "task", "data": "bad"})},
		{"unknown_op", context.WithValue(context.Background(), evtDataKey{}, map[string]any{"operation_type": "noop", "object_id": "X", objects.FieldKeyObjectKind: "task"})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := h.Execute(tc.ctx, &ScheduledJob{ID: "SCH-OP-ERR"}); err == nil {
				t.Fatalf("expected error for case %s", tc.name)
			}
		})
	}
}

func TestPlan371Group08_OperationExecutionCRUD(t *testing.T) {
	env, provider, _, secCtx := setupGroup08Env(t)
	storagepkg.BuildPathAliasCacheForProject(env.TestRoot)
	h := NewOperationExecutionHandler(provider)
	baseCtx := storagepkg.WithCLIOperation(context.WithValue(pkgctx.WithPromoteOnCreate(context.Background()), secJobCtxKey{}, secCtx))

	jobObj := map[string]any{
		objects.FieldKeyID: "SCH-OP-1", objects.FieldKeyKind: objects.KindSchedulerJob,
		objects.FieldKeyTitle: "Op Job", objects.FieldKeyJobType: JobTypeRunWrapper,
		objects.FieldKeyTriggerType: "manual", objects.FieldKeyExecutionMode: ExecutionModeOneTime,
		objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedBy: "ACC-TEST",
	}
	createCtx := context.WithValue(baseCtx, evtDataKey{}, map[string]any{"operation_type": "create", "object_id": "SCH-OP-1", objects.FieldKeyObjectKind: objects.KindSchedulerJob, "data": jobObj})
	if err := h.Execute(createCtx, &ScheduledJob{ID: "SCH-OP-C"}); err != nil {
		t.Fatalf("create failed: %v", err)
	}
	updCtx := context.WithValue(baseCtx, evtDataKey{}, map[string]any{"operation_type": "update", "object_id": "SCH-OP-1", objects.FieldKeyObjectKind: objects.KindSchedulerJob, "data": map[string]any{objects.FieldKeyTitle: "Updated"}})
	if err := h.Execute(updCtx, &ScheduledJob{ID: "SCH-OP-U"}); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	delCtx := context.WithValue(baseCtx, evtDataKey{}, map[string]any{"operation_type": "delete", "object_id": "SCH-OP-1", objects.FieldKeyObjectKind: objects.KindSchedulerJob, "cascade": true})
	if err := h.Execute(delCtx, &ScheduledJob{ID: "SCH-OP-D"}); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if err := h.Execute(delCtx, &ScheduledJob{ID: "SCH-OP-D2"}); err == nil {
		t.Fatal("expected error deleting missing object")
	}
}

// 3. handlers_passive_test_sweeper.go

func TestPlan371Group08_PassiveTestSweeperBranches(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("test")
	if err := NewPassiveTestSweeperHandler(nil, "", logger).Execute(context.Background(), &ScheduledJob{ID: "SCH-PTS-NIL"}); err != nil {
		t.Fatalf("nil storage execute failed: %v", err)
	}
	if got := toStringSlice(nil); got != nil {
		t.Fatalf("toStringSlice(nil) = %v, want nil", got)
	}
	if got := toStringSlice([]string{"a"}); len(got) != 1 || got[0] != "a" {
		t.Fatalf("toStringSlice([]string) = %v", got)
	}
	if got := toStringSlice([]any{"a", "", 9}); len(got) != 1 || got[0] != "a" {
		t.Fatalf("toStringSlice([]any) = %v", got)
	}
	if got := toStringSlice(42); got != nil {
		t.Fatalf("toStringSlice(int) = %v, want nil", got)
	}
}

func TestPlan371Group08_PassiveTestSweeperStoragePaths(t *testing.T) {
	env, provider, ctx, secCtx := setupGroup08Env(t)
	logger := logging.GetLoggerFromProfile("test")

	failList := &group08WrappedStorage{ObjectStorageProvider: provider, listErr: errors.New("list boom")}
	if err := NewPassiveTestSweeperHandler(failList, env.TestRoot, logger).Execute(ctx, &ScheduledJob{ID: "SCH-PTS-ERR"}); err != nil {
		t.Fatalf("expected nil on list error, got: %v", err)
	}
	if err := NewPassiveTestSweeperHandler(provider, env.TestRoot, logger).Execute(ctx, &ScheduledJob{ID: "SCH-PTS-EMPTY"}); err != nil {
		t.Fatalf("expected nil with no in_progress BLIs, got: %v", err)
	}

	crit := map[string]any{
		objects.FieldKeyID: "CRIT-PTS-1", objects.FieldKeyKind: objects.KindCriteria,
		objects.FieldKeyTitle: "PTS Crit 1", objects.FieldKeyStatus: objects.ObjectStatusAwaitingVerification,
		objects.FieldKeyCategory: "functional",
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, crit, objects.ObjectStatusAwaitingVerification)
	bli := map[string]any{
		objects.FieldKeyID: "BLI-PTS-1", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "PTS BLI", objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-PTS-1"},
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, bli, objects.ObjectStatusInProgress)
	tcComplete := map[string]any{
		objects.FieldKeyID: "TST-PTS-DONE", objects.FieldKeyKind: objects.KindTestCase,
		objects.FieldKeyTitle: "Done TC", objects.FieldKeyStatus: objects.ObjectStatusComplete,
		objects.FieldKeyBacklogItemRefs: []any{"BLI-PTS-1"},
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, tcComplete, objects.ObjectStatusComplete)
	if err := NewPassiveTestSweeperHandler(provider, env.TestRoot, logger).Execute(ctx, &ScheduledJob{ID: "SCH-PTS-NOMATCH"}); err != nil {
		t.Fatalf("expected nil when only complete TC matches, got: %v", err)
	}
}

func TestPlan371Group08_PassiveTestSweeperCriteriaMatchAndRunErr(t *testing.T) {
	env, provider, ctx, secCtx := setupGroup08Env(t)
	t.Setenv(zqkenv.TestBypassGitevidence().Name(), "1")

	crit := map[string]any{
		objects.FieldKeyID: "CRIT-PTS-2", objects.FieldKeyKind: objects.KindCriteria,
		objects.FieldKeyTitle: "PTS Crit 2", objects.FieldKeyStatus: objects.ObjectStatusAwaitingVerification,
		objects.FieldKeyCategory: "functional",
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, crit, objects.ObjectStatusAwaitingVerification)
	bli := map[string]any{
		objects.FieldKeyID: "BLI-PTS-2", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "PTS BLI 2", objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-PTS-2"},
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, bli, objects.ObjectStatusInProgress)
	tcByCrit := map[string]any{
		objects.FieldKeyID: "TST-PTS-CRIT", objects.FieldKeyKind: objects.KindTestCase,
		objects.FieldKeyTitle: "Crit TC", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-PTS-2"},
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, tcByCrit, objects.ObjectStatusActive)

	h := NewPassiveTestSweeperHandler(provider, env.TestRoot, logging.GetLoggerFromProfile("test")).(*PassiveTestSweeperHandler)
	if err := h.Execute(ctx, &ScheduledJob{ID: "SCH-PTS-CRIT"}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	swept, passed := h.runSweeperTestCases(ctx, map[string]map[string]any{"TST-MISSING": {}})
	if swept != 1 || passed != 0 {
		t.Fatalf("runSweeperTestCases(missing) = (%d, %d), want (1, 0)", swept, passed)
	}
}

// 4. handlers_peer_ack_timeout.go

func TestPlan371Group08_PeerAckTimeoutBranches(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("test")
	hDefault := NewPeerAckTimeoutAuditHandlerWithMaxAge(t.TempDir(), logger, 0).(*PeerAckTimeoutAuditHandler)
	if hDefault.maxAge != DefaultPeerAckAwaitMaxAge {
		t.Fatalf("expected default maxAge %v, got %v", DefaultPeerAckAwaitMaxAge, hDefault.maxAge)
	}
	hDefault.Drain()

	badRoot := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(badRoot, ".zqk"), []byte("not-a-dir")); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if err := NewPeerAckTimeoutAuditHandler(badRoot, logger).Execute(context.Background(), &ScheduledJob{}); err == nil {
		t.Fatal("expected error when .zqk is a regular file")
	}

	root := t.TempDir()
	if _, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID: "AFE-LOG-1", FromAgentID: "sender-1", Action: agentfeed.AwaitActionWake,
	}); err != nil {
		t.Fatalf("register await: %v", err)
	}
	hShort := NewPeerAckTimeoutAuditHandlerWithMaxAge(root, logger, time.Nanosecond)
	if err := hShort.Execute(context.Background(), &ScheduledJob{}); err != nil {
		t.Fatalf("execute with logger failed: %v", err)
	}
}

// 5. handlers_retention_archive_promote.go

func TestPlan371Group08_RetentionArchiveCandidateEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	errStore := &group08WrappedStorage{readErr: errors.New("read fail")}
	cases := []struct {
		name string
		sp   objectReader
		kind string
		obj  map[string]any
		want bool
	}{
		{"nil_obj", nil, objects.KindTechnicalDebt, nil, false},
		{"empty_status", nil, objects.KindTechnicalDebt, map[string]any{objects.FieldKeyID: "TD-1"}, false},
		{"already_archived", nil, objects.KindTechnicalDebt, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusArchived}, false},
		{"bli_nil_store", nil, objects.KindBacklogItem, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete, objects.FieldKeyPriorityPlanRef: "PRI-1"}, false},
		{"bli_read_err", errStore, objects.KindBacklogItem, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete, objects.FieldKeyPriorityPlanRef: "PRI-1"}, false},
		{"default_kind", nil, objects.KindTechnicalDebt, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := retentionArchiveCandidate(ctx, sec, tc.sp, tc.kind, tc.obj, objects.ObjectStatusArchived); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlan371Group08_ArchiveViaPromoteMembrane(t *testing.T) {
	env, provider, ctx, secCtx := setupGroup08Env(t)

	var nilHandler *RetentionToleranceHandler
	if err := nilHandler.archiveViaPromoteMembrane(ctx, secCtx, "SCH-RET", "PRI-1"); err == nil {
		t.Fatal("expected error for nil handler")
	}

	h := &RetentionToleranceHandler{storage: provider, projectRoot: env.TestRoot, logger: logging.GetLoggerFromProfile("test")}
	if err := h.archiveViaPromoteMembrane(ctx, secCtx, "SCH-RET", "PRI-MISSING"); err == nil {
		t.Fatal("expected error for missing seed priority_plan")
	}

	pri := map[string]any{
		objects.FieldKeyID: "PRI-PROMOTE-1", objects.FieldKeyKind: objects.KindPriorityPlan,
		objects.FieldKeyTitle: "Promote Plan", objects.FieldKeyStatus: objects.ObjectStatusComplete,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion, objects.FieldKeyCreatedBy: "ACC-TEST",
	}
	storagepkg.CreateCASVisible(t, provider, ctx, secCtx, pri, objects.ObjectStatusComplete)
	if err := h.archiveViaPromoteMembrane(ctx, secCtx, "SCH-RET", "PRI-PROMOTE-1"); err != nil {
		t.Fatalf("archiveViaPromoteMembrane failed: %v", err)
	}
	updated, err := provider.Read(ctx, secCtx, "PRI-PROMOTE-1")
	if err != nil {
		t.Fatalf("read promoted plan: %v", err)
	}
	if updated[objects.FieldKeyStatus] != objects.ObjectStatusArchived {
		t.Fatalf("expected archived status, got %v", updated[objects.FieldKeyStatus])
	}
}

// 6. handlers_scheduler_events_aggregation.go

func TestPlan371Group08_SchedulerEventsAggregationExecute(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := NewSchedulerEventsAggregationHandler(root, nil)
	if err := h.Execute(context.Background(), &ScheduledJob{ID: "SCH-EVAG-OK"}); err != nil {
		t.Fatalf("Execute(ok) failed: %v", err)
	}
	if _, err := fileutil.Stat(SummaryPath(root)); err != nil {
		t.Fatalf("expected summary file at %s: %v", SummaryPath(root), err)
	}

	badRoot := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(badRoot, ".zqk"), []byte("block")); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if err := NewSchedulerEventsAggregationHandler(badRoot, logging.GetLoggerFromProfile("test")).Execute(context.Background(), &ScheduledJob{ID: "SCH-EVAG-ERR"}); err == nil {
		t.Fatal("expected error when .zqk is a regular file")
	}
}

// 7. handlers_scheduler_job_retention.go

func TestPlan371Group08_SchedulerJobRetentionConfigAndHelpers(t *testing.T) {
	t.Parallel()
	d, b, m := getSchedulerJobRetentionConfig(nil)
	if d != defaultSchedulerJobRetentionDays || b != defaultSchedulerJobRetentionBatchSize || m != defaultSchedulerJobRetentionMaxBatches {
		t.Fatalf("unexpected defaults: %d %d %d", d, b, m)
	}
	d, b, m = getSchedulerJobRetentionConfig(&ScheduledJob{EnvironmentVariables: map[string]string{
		EnvKeyRetentionDays: "0", EnvKeyBatchSize: "25", EnvKeyMaxBatches: "3",
	}})
	if d != 0 || b != 25 || m != 3 {
		t.Fatalf("unexpected parsed config: %d %d %d", d, b, m)
	}
	if ts := parseSchedulerJobTimestamp(map[string]any{objects.FieldKeyCreatedAt: "2025-01-01T00:00:00Z"}); ts.IsZero() {
		t.Fatal("expected CreatedAt fallback timestamp")
	}
	if ts := parseSchedulerJobTimestamp(map[string]any{objects.FieldKeyLastRunAt: "bad"}); !ts.IsZero() {
		t.Fatal("expected zero time for invalid timestamp")
	}
	autofixObj := map[string]any{objects.FieldKeyExecutionMode: ExecutionModeOneTime, objects.FieldKeyEnabled: true}
	if !isSchedulerJobRetentionCandidate("SCH-AUTOFIX-1", autofixObj, map[string]bool{}) {
		t.Fatal("expected SCH-AUTOFIX-* one_time job to be retention candidate")
	}
	if isSchedulerJobRetentionCandidate("SCH-AUTOFIX-1", autofixObj, map[string]bool{"SCH-AUTOFIX-1": true}) {
		t.Fatal("expected running job not to be retention candidate")
	}
}

func TestPlan371Group08_SchedulerJobRetentionOrphanLogsAndZeroRetention(t *testing.T) {
	env, provider, _, secCtx := setupGroup08Env(t)
	ctx := pkgctx.NewSystemContext()
	storagepkg.BuildPathAliasCacheForProject(env.TestRoot)

	h := NewSchedulerJobRetentionHandler(provider, "").(*SchedulerJobRetentionHandler)
	var progress []string
	h.SetProgressFunc(func(msg string) { progress = append(progress, msg) })

	oldJob := map[string]any{
		objects.FieldKeyID: "SCH-AUTOFIX-99", objects.FieldKeyKind: objects.KindSchedulerJob,
		objects.FieldKeyTitle: "Autofix", objects.FieldKeyJobType: JobTypeRunWrapper,
		objects.FieldKeyTriggerType: TriggerTypeManual, objects.FieldKeyExecutionMode: ExecutionModeOneTime,
		objects.FieldKeyEnabled: true, objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyCreatedAt: "2024-01-01T00:00:00Z", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedBy: "ACC-TEST",
	}
	if err := provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, oldJob); err != nil {
		t.Fatalf("create autofix job: %v", err)
	}
	if err := caspkg.GetGlobalListingIndexWriteQueue().FlushKind(objects.KindSchedulerJob, 2*time.Second); err != nil {
		t.Fatalf("flush listing queue: %v", err)
	}

	logRoot := filepath.Join(env.TestRoot, paths.ProjectDataDir, paths.LogsDir, "scheduler")
	orphanDir := filepath.Join(logRoot, "SCH-ORPHAN-DIR")
	if err := fileutil.MkdirAll(orphanDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(logRoot, "ignore.txt"), []byte("file")); err != nil {
		t.Fatalf("write ignore file: %v", err)
	}

	job := &ScheduledJob{ID: "SCH-RET-SELF", EnvironmentVariables: map[string]string{EnvKeyRetentionDays: "0"}}
	if err := h.Execute(storagepkg.WithCLIOperation(ctx), job); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(progress) == 0 {
		t.Fatal("expected progress callbacks")
	}
	if _, err := fileutil.Stat(orphanDir); !fileutil.IsNotExist(err) {
		t.Fatalf("expected orphan dir %s to be removed", orphanDir)
	}
}

func TestPlan371Group08_SchedulerJobRetentionNonFileStorageFallback(t *testing.T) {
	env, provider, ctx, secCtx := setupGroup08Env(t)
	storageCtx := pkgctx.GetStorageContext()

	wrappedOK := &group08WrappedStorage{ObjectStorageProvider: provider}
	hOK := NewSchedulerJobRetentionHandler(wrappedOK, env.TestRoot).(*SchedulerJobRetentionHandler)
	if _, ok := hOK.buildSchedulerJobIDSet(ctx, secCtx, storageCtx); !ok {
		t.Fatal("expected buildSchedulerJobIDSet fallback via List to succeed")
	}
	storagepkg.BuildPathAliasCacheForProject(env.TestRoot)
	cliCtx := storagepkg.WithCLIOperation(pkgctx.WithPromoteOnCreate(ctx))
	bdJob := map[string]any{
		objects.FieldKeyID: "SCH-BD-1", objects.FieldKeyKind: objects.KindSchedulerJob,
		objects.FieldKeyTitle: "BD Job", objects.FieldKeyJobType: JobTypeRunWrapper,
		objects.FieldKeyTriggerType: TriggerTypeManual, objects.FieldKeyExecutionMode: ExecutionModeOneTime,
		objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedBy: "ACC-TEST",
	}
	if err := provider.Create(cliCtx, secCtx, bdJob); err != nil {
		t.Fatalf("create bd job: %v", err)
	}
	if n, ok := hOK.deleteSchedulerJobRetentionBatch(cliCtx, secCtx, "SCH-RET", []string{"SCH-BD-1"}); !ok || n != 1 {
		t.Fatalf("expected BulkDelete via non-FileObjectStorage to delete 1 job, got n=%d ok=%v", n, ok)
	}

	wrappedErr := &group08WrappedStorage{
		ObjectStorageProvider: provider,
		listErr:               errors.New("list fail"),
		readErr:               storagepkg.ErrObjectNotFound,
		bulkDeleteErr:         errors.New("bulk delete fail"),
	}
	hErr := NewSchedulerJobRetentionHandler(wrappedErr, env.TestRoot).(*SchedulerJobRetentionHandler)
	if _, ok := hErr.deleteSchedulerJobRetentionBatch(ctx, secCtx, "SCH-RET", []string{"SCH-X"}); ok {
		t.Fatal("expected false on BulkDelete error")
	}
	orphanDir := filepath.Join(env.TestRoot, paths.ProjectDataDir, paths.LogsDir, "scheduler", "SCH-ORPHAN-2")
	if err := fileutil.MkdirAll(orphanDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}
	hErr.cleanupOrphanedJobLogDirs(ctx, secCtx, storageCtx, "SCH-RET")
	if _, err := fileutil.Stat(orphanDir); !fileutil.IsNotExist(err) {
		t.Fatalf("expected orphan dir %s removed via Read fallback", orphanDir)
	}
}

// 8. handlers_strategic_pulse.go

func TestPlan371Group08_StrategicPulseExecute(t *testing.T) {
	env, provider, ctx, secCtx := setupGroup08Env(t)
	h := NewStrategicPulseHandler(provider, env.TestRoot)
	if err := h.Execute(pkgctx.WithSecurityContext(ctx, secCtx), &ScheduledJob{ID: "SCH-SP-OK"}); err != nil {
		t.Fatalf("StrategicPulseHandler.Execute failed: %v", err)
	}
	entries, err := fileutil.ReadDir(filepath.Join(env.TestRoot, "docs/reports/metrics"))
	if err != nil || len(entries) < 2 {
		t.Fatalf("expected pcs/edd metric files, got %v (err=%v)", entries, err)
	}

	failStorage := &group08WrappedStorage{ObjectStorageProvider: provider, listErr: errors.New("metrics list fail")}
	if err := NewStrategicPulseHandler(failStorage, env.TestRoot).Execute(context.Background(), &ScheduledJob{ID: "SCH-SP-LISTERR"}); err == nil || !strings.Contains(err.Error(), "calculate project metrics") {
		t.Fatalf("expected calculate project metrics error, got: %v", err)
	}

	badRoot := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(badRoot, "docs"), []byte("block")); err != nil {
		t.Fatalf("write blocking docs file: %v", err)
	}
	if err := NewStrategicPulseHandler(provider, badRoot).Execute(context.Background(), &ScheduledJob{ID: "SCH-SP-DIRERR"}); err == nil || !strings.Contains(err.Error(), "create metrics dir") {
		t.Fatalf("expected create metrics dir error, got: %v", err)
	}
}
