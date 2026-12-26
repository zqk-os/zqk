package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type systemWave2UpgradeStubStorage struct {
	storage.ObjectStorageProvider
	listFn   func(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	existsFn func(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error)
	createFn func(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error
}

func (s *systemWave2UpgradeStubStorage) List(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func (s *systemWave2UpgradeStubStorage) Exists(ctx context.Context, secCtx *storage.SecurityContext, id string) (bool, error) {
	if s.existsFn != nil {
		return s.existsFn(ctx, secCtx, id)
	}
	return false, nil
}

func (s *systemWave2UpgradeStubStorage) Create(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *systemWave2UpgradeStubStorage) Update(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (s *systemWave2UpgradeStubStorage) Shutdown(context.Context) error { return nil }

func TestWave2SystemUpgradeSync_CommandLinePredicatesAndGuards(t *testing.T) {
	// hasInitializedProcessDir, shutdownSeedingStorage, uninitialized Sync* guards
	if hasInitializedProcessDir("") || hasInitializedProcessDir(t.TempDir()) {
		t.Fatal("expected uninitialized process dir false")
	}
	initDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(initDir, paths.ProcessDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	if !hasInitializedProcessDir(initDir) {
		t.Fatal("expected initialized process dir true")
	}
	shutdownSeedingStorage(nil, false)
	shutdownSeedingStorage(&systemWave2UpgradeStubStorage{}, true)

	if res, err := SyncSeededSchedulerJobs(t.TempDir(), true); err != nil || res == nil {
		t.Fatalf("SyncSeededSchedulerJobs(uninit): res=%v err=%v", res, err)
	}
	if res, err := SyncSeededPoliciesAndPrompts(t.TempDir(), true); err != nil || res == nil {
		t.Fatalf("SyncSeededPoliciesAndPrompts(uninit): res=%v err=%v", res, err)
	}

	// storageObjectExistsBestEffort
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	if storageObjectExistsBestEffort(ctx, &systemWave2UpgradeStubStorage{
		existsFn: func(context.Context, *storage.SecurityContext, string) (bool, error) {
			return false, errors.New("boom")
		},
	}, secCtx, "ID-1") {
		t.Fatal("expected false on Exists error")
	}

	// isRefreshableBuiltinJob + extractSingleBuiltinCommandLine + hasShellChaining + normalize + extractSubcommandPrefix
	tmplArgs := []string{"-c", "set -e\n# comment\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check --auto-fix --auto-remedy"}
	oldArgs := []string{"-c", "set -e\n\"$ZQK\" system check --auto-fix"}
	if !isRefreshableBuiltinJob("SCH-autofix-run", "sh", oldArgs, "sh", tmplArgs) {
		t.Fatal("expected valid builtin autofix job refreshable")
	}
	if isRefreshableBuiltinJob("SCH-autofix-run", "sh", []string{"-c", "zqk system check"}, "sh", tmplArgs) {
		t.Fatal("expected SCH-autofix-run without --auto-fix not refreshable")
	}
	if isRefreshableBuiltinJob("SCH-1", "bash", oldArgs, "sh", tmplArgs) {
		t.Fatal("expected cmd mismatch not refreshable")
	}
	if isRefreshableBuiltinJob("SCH-1", "sh", []string{"-x", "zqk system check"}, "sh", tmplArgs) {
		t.Fatal("expected non -c flag not refreshable")
	}
	if isRefreshableBuiltinJob("SCH-1", "sh", []string{"-c", "zqk system check && echo hi"}, "sh", tmplArgs) {
		t.Fatal("expected chained shell command not refreshable")
	}
	if isRefreshableBuiltinJob("SCH-1", "sh", []string{"-c", "echo one\necho two"}, "sh", tmplArgs) {
		t.Fatal("expected multi-line command not refreshable")
	}
	if normalizeBuiltinZQKCommand("") != "" || normalizeBuiltinZQKCommand("python3 x.py") != "" || normalizeBuiltinZQKCommand("/usr/local/bin/zqk system check") != "zqk system check" {
		t.Fatal("unexpected normalizeBuiltinZQKCommand result")
	}
	if extractSubcommandPrefix("zqk") != "" || extractSubcommandPrefix("zqk --flag") != "" || extractSubcommandPrefix("zqk system check --fast") != "zqk system check" {
		t.Fatal("unexpected extractSubcommandPrefix result")
	}
	if !hasShellChaining("a | b") || hasShellChaining("zqk system check") {
		t.Fatal("unexpected hasShellChaining result")
	}
	cloned := cloneTemplateWithDefaults(nil, objects.KindPolicy, "POL-X", objects.ObjectStatusActive, "2026-01-01T00:00:00Z")
	if cloned[objects.FieldKeyID] != "POL-X" || cloned[objects.FieldKeyCreatedBy] != pkgctx.SystemAccountID {
		t.Fatalf("unexpected cloned defaults: %v", cloned)
	}
}

func newWave2UpgradeTestEnv(t *testing.T) (context.Context, *pkgctx.SecurityContext, string) {
	t.Helper()
	return context.Background(), pkgctx.NewSystemSecurityContext(), t.TempDir()
}

func TestWave2SystemUpgradeSync_JobsPoliciesAndPromptsBackfill(t *testing.T) {
	ctx, secCtx, projDir := newWave2UpgradeTestEnv(t)

	// syncSeededSchedulerJobsWithProvider: missing config error, then List error
	errStub := &systemWave2UpgradeStubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list boom")
		},
	}
	if _, err := syncSeededSchedulerJobsWithProvider(ctx, errStub, secCtx, projDir, true); err == nil {
		t.Fatal("expected missing config error from syncSeededSchedulerJobsWithProvider")
	}
	cfgDir := filepath.Join(projDir, ".zqk", "specs", "configs")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir configs: %v", err)
	}
	cfgYAML := "required_jobs:\n  - id: SCH-autofix-run\n    job_type: run_wrapper\n    template_file: scripts/scheduler_jobs/autofix_run_periodic.yaml\n  - id: SCH-improvement-report\n    job_type: run_wrapper\n    template_file: scripts/scheduler_jobs/improvement_report_hourly.yaml\n"
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "scheduler_maintenance_config.yaml"), []byte(cfgYAML), 0600); err != nil {
		t.Fatalf("write maintenance config: %v", err)
	}
	if _, err := syncSeededSchedulerJobsWithProvider(ctx, errStub, secCtx, projDir, true); err == nil {
		t.Fatal("expected List error from syncSeededSchedulerJobsWithProvider")
	}

	// syncSeededSchedulerJobsWithProvider: dry-run & live update & custom skipped
	var updatedJobs []string
	jobStub := &systemWave2UpgradeStubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "SCH-autofix-run", objects.FieldKeyCommand: "sh", objects.FieldKeyCommandArgs: []any{"-c", "zqk system check --auto-fix"}},
				{objects.FieldKeyID: "SCH-improvement-report", objects.FieldKeyCommand: "sh", objects.FieldKeyCommandArgs: []any{"-c", "echo custom && true"}},
			}}, nil
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, _ map[string]any) error {
			updatedJobs = append(updatedJobs, id)
			return nil
		},
	}
	if resDry, err := syncSeededSchedulerJobsWithProvider(ctx, jobStub, secCtx, projDir, true); err != nil || resDry == nil {
		t.Fatalf("syncSeededSchedulerJobsWithProvider(dry): res=%+v err=%v", resDry, err)
	}
	resLive, err := syncSeededSchedulerJobsWithProvider(ctx, jobStub, secCtx, projDir, false)
	if err != nil || resLive == nil {
		t.Fatalf("syncSeededSchedulerJobsWithProvider(live): res=%+v err=%v", resLive, err)
	}
	if len(updatedJobs) != len(resLive.Updated) {
		t.Fatalf("updated job count mismatch: calls=%d reported=%d", len(updatedJobs), len(resLive.Updated))
	}
}

func TestWave2SystemUpgradeSync_PoliciesAndPromptsBackfill(t *testing.T) {
	ctx, secCtx, projDir := newWave2UpgradeTestEnv(t)
	now := time.Now().UTC().Format(time.RFC3339)

	// syncMissingPolicies & syncMissingPrompts: dry-run, live backfill, duplicate skip, and create error
	dryRes := &SyncSeededObjectsResult{}
	if err := syncMissingPolicies(ctx, &systemWave2UpgradeStubStorage{}, secCtx, projDir, true, now, dryRes); err != nil || len(dryRes.PoliciesMissing) == 0 {
		t.Fatalf("syncMissingPolicies(dry): res=%+v err=%v", dryRes, err)
	}
	if err := syncMissingPrompts(ctx, &systemWave2UpgradeStubStorage{}, secCtx, projDir, true, now, dryRes); err != nil {
		t.Fatalf("syncMissingPrompts(dry): err=%v", err)
	}

	liveRes := &SyncSeededObjectsResult{}
	if err := syncMissingPolicies(ctx, &systemWave2UpgradeStubStorage{}, secCtx, projDir, false, now, liveRes); err != nil || len(liveRes.PoliciesBackfilled) == 0 {
		t.Fatalf("syncMissingPolicies(live): res=%+v err=%v", liveRes, err)
	}
	if err := syncMissingPrompts(ctx, &systemWave2UpgradeStubStorage{}, secCtx, projDir, false, now, liveRes); err != nil {
		t.Fatalf("syncMissingPrompts(live): err=%v", err)
	}

	dupStub := &systemWave2UpgradeStubStorage{
		createFn: func(context.Context, *storage.SecurityContext, map[string]any) error {
			return errors.New("already exists")
		},
	}
	if err := syncMissingPolicies(ctx, dupStub, secCtx, projDir, false, now, &SyncSeededObjectsResult{}); err != nil {
		t.Fatalf("duplicate policy create should be skipped, got %v", err)
	}
	failStub := &systemWave2UpgradeStubStorage{
		createFn: func(context.Context, *storage.SecurityContext, map[string]any) error { return errors.New("disk err") },
	}
	if err := syncMissingPolicies(ctx, failStub, secCtx, projDir, false, now, &SyncSeededObjectsResult{}); err == nil {
		t.Fatal("expected create error from syncMissingPolicies")
	}
}

func TestWave2SystemDefaultPolicies_LoadDescribeAndSeedWithStorage(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// Embedded templates + stable ID + description fallback
	if embedded := embeddedDefaultPolicyTemplates(); len(embedded) == 0 {
		t.Fatal("expected non-empty embedded default policy templates")
	}
	id1 := stableDefaultPolicyID("  My Policy ")
	id2 := stableDefaultPolicyID("my policy")
	if id1 != id2 || !strings.HasPrefix(id1, "POL-DEFAULT-") {
		t.Fatalf("unexpected stableDefaultPolicyID: %q vs %q", id1, id2)
	}
	ensureDefaultPolicyDescription(nil)
	fromBody := map[string]any{objects.FieldKeyBody: "First   line\ncontinues.\n\nSecond paragraph"}
	ensureDefaultPolicyDescription(fromBody)
	if fromBody[objects.FieldKeyDescription] != "First line continues." {
		t.Fatalf("body description fallback = %q", fromBody[objects.FieldKeyDescription])
	}
	fromTitle := map[string]any{objects.FieldKeyTitle: "Fallback Title"}
	ensureDefaultPolicyDescription(fromTitle)
	if fromTitle[objects.FieldKeyDescription] != "Fallback Title" {
		t.Fatalf("title description fallback = %q", fromTitle[objects.FieldKeyDescription])
	}

	// loadDefaultPolicyTemplates from projectRoot/scripts/default_policies (valid + ignored + invalid yaml)
	projDir := t.TempDir()
	polDir := filepath.Join(projDir, defaultPoliciesRelDir)
	if err := fileutil.MkdirAll(filepath.Join(polDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir polDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(polDir, "p1.yaml"), []byte("title: Policy One\nbody: Body one\n"), 0600); err != nil {
		t.Fatalf("write p1.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(polDir, "p2.yml"), []byte("title: Policy Two\n"), 0600); err != nil {
		t.Fatalf("write p2.yml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(polDir, "._skip.yaml"), []byte("title: Skip\n"), 0600); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(polDir, "README.md"), []byte("ignore"), 0600); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	loaded, err := loadDefaultPolicyTemplates(projDir)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("loadDefaultPolicyTemplates: len=%d err=%v", len(loaded), err)
	}

	// seedDefaultPolicyPackWithStorage: creates new, skips existing title, handles list error & already-exists
	stub := &systemWave2UpgradeStubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyTitle: "Policy One"}}}, nil
		},
	}
	created, err := seedDefaultPolicyPackWithStorage(ctx, projDir, stub, secCtx, logger)
	if err != nil || created != 1 {
		t.Fatalf("seedDefaultPolicyPackWithStorage: created=%d err=%v", created, err)
	}
	// Already satisfied path (Exists returns true)
	existsStub := &systemWave2UpgradeStubStorage{
		existsFn: func(context.Context, *storage.SecurityContext, string) (bool, error) { return true, nil },
	}
	if c2, err := seedDefaultPolicyPackWithStorage(ctx, projDir, existsStub, secCtx, logger); err != nil || c2 != 0 {
		t.Fatalf("already satisfied seed: created=%d err=%v", c2, err)
	}

	// Invalid YAML returns parse error
	if err := fileutil.WriteFile(filepath.Join(polDir, "bad.yaml"), []byte("title: [unterminated\n"), 0600); err != nil {
		t.Fatalf("write bad.yaml: %v", err)
	}
	if _, err := loadDefaultPolicyTemplates(projDir); err == nil {
		t.Fatal("expected YAML parse error from loadDefaultPolicyTemplates")
	}
}
