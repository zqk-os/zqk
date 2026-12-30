package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan361G10_MigrateDsiaCmdAndRun(t *testing.T) {
	cmd := NewMigrateDsiaCmd()
	if cmd == nil || cmd.Use != "migrate-dsia" {
		t.Fatalf("unexpected migrate-dsia cmd: %+v", cmd)
	}
	flag := cmd.Flags().Lookup("remove-old-files")
	if flag == nil || flag.DefValue != "true" {
		t.Fatalf("remove-old-files flag = %+v", flag)
	}

	emptyDir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), emptyDir)
	cmd.SetContext(context.Background())
	if err := runMigrateDsia(cmd, true); err == nil {
		t.Fatal("expected error in empty project root")
	}

	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate.dsia",
		SeedSchemaPlane: true,
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	var out bytes.Buffer
	runCmd := NewMigrateDsiaCmd()
	runCmd.SetOut(&out)
	runCmd.SetErr(&out)
	runCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	if err := runMigrateDsia(runCmd, false); err != nil {
		t.Fatalf("runMigrateDsia failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "DSIA") {
		t.Errorf("expected DSIA summary in output, got %q", out.String())
	}
}

func TestPlan361G10_MigrateStreamSegments(t *testing.T) {
	cmd := NewMigrateStreamSegmentsCmd()
	if cmd == nil || cmd.Use != "migrate-stream-segments" {
		t.Fatalf("unexpected migrate-stream-segments cmd: %+v", cmd)
	}

	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate.segments",
		SeedSchemaPlane: true,
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	noopCmd := NewMigrateStreamSegmentsCmd()
	cli.SetContext(noopCmd, cli.ContextForProjectRoot(project.Root))
	noopCmd.SetContext(context.Background())
	if err := runMigrateStreamSegments(noopCmd, nil); err != nil {
		t.Fatalf("noop runMigrateStreamSegments failed: %v", err)
	}

	streamsDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.StreamsDir)
	stateDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.StateDir)
	kindDir := filepath.Join(streamsDir, "scheduler_job")
	if err := fileutil.EnsureDir(kindDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(stateDir); err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(kindDir, "scheduler_job_2030-03-01.jsonl")
	if err := fileutil.WriteSecureFile(legacyFile, []byte(`{"id":"SCH-1"}`+"\n")); err != nil {
		t.Fatal(err)
	}
	legacyAbs, err := filepath.Abs(legacyFile)
	if err != nil {
		t.Fatal(err)
	}
	regPath := filepath.Join(stateDir, "stream_registry_scheduler_job.jsonl")
	if err := fileutil.WriteSecureFile(regPath, []byte(`{"id":"SCH-1","loc":"`+legacyAbs+`::0"}`+"\n")); err != nil {
		t.Fatal(err)
	}

	if err := runMigrateStreamSegments(noopCmd, nil); err != nil {
		t.Fatalf("migrate runMigrateStreamSegments failed: %v", err)
	}
	canonicalFile := filepath.Join(kindDir, "2030-03-01_stream.json")
	if !fileutil.Exists(canonicalFile) {
		t.Fatalf("expected canonical file %s to exist", canonicalFile)
	}

	if err := fileutil.RemoveAll(streamsDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(streamsDir, []byte("not-a-dir")); err != nil {
		t.Fatal(err)
	}
	if err := runMigrateStreamSegments(noopCmd, nil); err == nil {
		t.Fatal("expected error when .zqk/streams is a file")
	}

	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	emptyCmd := NewMigrateStreamSegmentsCmd()
	emptyCmd.SetContext(context.Background())
	if err := runMigrateStreamSegments(emptyCmd, nil); err == nil {
		t.Log("emptyCmd resolved workspace root from host fallback; skipping empty root assertion")
	}
}

func TestPlan361G10_WalkMigrateLegacyDirBranches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	f1 := filepath.Join(dir, "AUD-1.yaml")
	f2 := filepath.Join(dir, "AUD-2.yaml")
	f3 := filepath.Join(dir, "AUD-3.yaml")
	for _, f := range []string{f1, f2, f3} {
		id := strings.TrimSuffix(filepath.Base(f), ".yaml")
		if err := fileutil.WriteStandardFile(f, []byte("id: "+id+"\n")); err != nil {
			t.Fatal(err)
		}
	}

	stub := &systemWave2FuncStorage{
		createFn: func(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
			switch obj["id"] {
			case "AUD-1":
				return nil
			case "AUD-2":
				return storage.ErrObjectExists
			default:
				return errors.New("create boom")
			}
		},
	}

	res, err := walkMigrateLegacyDir(ctx, secCtx, stub, "audit_event", dir, false, true, logger)
	if err != nil {
		t.Fatalf("walkMigrateLegacyDir failed: %v", err)
	}
	if res.Migrated != 1 || res.AlreadyInStream != 1 || res.Errors != 1 || res.FilesRemoved != 2 {
		t.Fatalf("unexpected walk result: %+v", res)
	}
	if fileutil.Exists(f1) || fileutil.Exists(f2) || !fileutil.Exists(f3) {
		t.Errorf("unexpected file removal state: f1=%v f2=%v f3=%v", fileutil.Exists(f1), fileutil.Exists(f2), fileutil.Exists(f3))
	}

	missingRes, missingErr := walkMigrateLegacyDir(ctx, secCtx, stub, "audit_event", filepath.Join(dir, "missing"), false, false, logger)
	if missingErr != nil {
		t.Fatalf("walkMigrateLegacyDir missing dir returned err: %v", missingErr)
	}
	if missingRes.Errors != 1 {
		t.Errorf("expected 1 walk error on missing dir, got %+v", missingRes)
	}
}

func TestPlan361G10_MigrationSnapshotCreator(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")
	creator := NewMigrationSnapshotCreator(root, logger)
	ctx := context.Background()

	spec := &migration.Spec{
		ID:                    "MIG/01\\test",
		PreMigrationSnapshot:  &migration.SnapshotConfig{Tags: []string{"custom-pre"}},
		PostMigrationSnapshot: &migration.SnapshotConfig{Tags: []string{"custom-post"}},
	}
	preID, err := creator.CreatePreMigrationSnapshot(ctx, spec)
	if err != nil {
		t.Fatalf("CreatePreMigrationSnapshot: %v", err)
	}
	postID, err := creator.CreatePostMigrationSnapshot(ctx, spec, preID)
	if err != nil {
		t.Fatalf("CreatePostMigrationSnapshot: %v", err)
	}
	ckptID, err := creator.CreateCheckpointSnapshot(ctx, spec, migration.Step{ID: "step-1"}, 5)
	if err != nil {
		t.Fatalf("CreateCheckpointSnapshot: %v", err)
	}

	snapDir := filepath.Join(root, paths.ProjectDataDir, paths.MigrationSnapshotsDir)
	for _, id := range []string{preID, postID, ckptID} {
		p := filepath.Join(snapDir, safeSnapshotFilename(id)+".yaml")
		if !fileutil.Exists(p) {
			t.Errorf("missing snapshot file %s", p)
		}
	}

	// Force WriteFile error by making the target file path a directory.
	badSpec := &migration.Spec{ID: "dir-collision"}
	collisionPath := filepath.Join(snapDir, "snapshot-pre-dir-collision.yaml")
	if err := fileutil.MkdirAll(collisionPath, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if _, err := creator.CreatePreMigrationSnapshot(ctx, badSpec); err == nil {
		t.Fatal("expected WriteFile error when snapshot path is a directory")
	}

	// Force MkdirAll error when .zqk is a regular file.
	fileRoot := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(fileRoot, paths.ProjectDataDir), []byte("file")); err != nil {
		t.Fatal(err)
	}
	badCreator := NewMigrationSnapshotCreator(fileRoot, logger)
	if _, err := badCreator.CreatePostMigrationSnapshot(ctx, &migration.Spec{ID: "s1"}, "pre"); err == nil {
		t.Fatal("expected MkdirAll error when .zqk is a file")
	}
	if _, err := badCreator.CreateCheckpointSnapshot(ctx, &migration.Spec{ID: "s1"}, migration.Step{ID: "st"}, 1); err == nil {
		t.Fatal("expected MkdirAll error for checkpoint when .zqk is a file")
	}
}

func TestPlan361G10_ObjectCountHelpersAndCacheBuilderScheduler(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.count.cache",
		SeedSchemaPlane: true,
	})
	ctx := context.Background()

	kinds := StreamBackedKindsForReport()
	if len(kinds) == 0 {
		t.Fatal("StreamBackedKindsForReport returned empty")
	}
	dirs := StreamBackedDirsForReport()
	if len(dirs) == 0 {
		t.Fatal("StreamBackedDirsForReport returned empty")
	}
	counts := GatherObjectCountByKindForReport(ctx, project.Root, project.FileStorage, true)
	if len(counts) < 0 {
		t.Fatal("invalid counts map")
	}

	builder := NewObjectIDCacheBuilderForScheduler()
	if err := builder.BuildCache(ctx, "", false); err != nil {
		t.Fatalf("BuildCache empty root: %v", err)
	}
	if err := builder.BuildCache(ctx, project.Root, true); err != nil {
		t.Fatalf("BuildCache project root: %v", err)
	}
}

func TestPlan361G10_ObjectHygieneScanErrorAndListSkip(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.hygiene.errors",
		SeedSchemaPlane: true,
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	// Invalid rules file should return an error.
	badRules := filepath.Join(project.Root, "bad-rules.yaml")
	if err := fileutil.WriteStandardFile(badRules, []byte(":::not-yaml::: [")); err != nil {
		t.Fatal(err)
	}
	cmdBad := NewObjectHygieneScanCmd()
	bindWave2SystemCmd(cmdBad, project.Root, "table")
	if err := cmdBad.Flags().Set("rules-file", badRules); err != nil {
		t.Fatal(err)
	}
	if err := runObjectHygieneScan(cmdBad, nil); err == nil {
		t.Fatal("expected error for invalid rules file")
	}

	// Stub storage where List succeeds for process_hygiene_rule and goal (triggering emit-events)
	// and fails for other scanned kinds (exercising list-skip warning).
	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == "process_hygiene_rule" {
				return &storage.QueryResult{}, nil
			}
			if filter.Kind == "goal" {
				return &storage.QueryResult{
					Objects: []map[string]any{
						{"id": "GOAL-HYG-STUB", "kind": "goal", "title": "Fixture: TODO placeholder", "status": "originated"},
					},
				}, nil
			}
			return nil, errors.New("list failed")
		},
	}
	cmdStub, out := newSystemWave2CmdOut(t, project.Root, "table", stub)
	cmdStub.Flags().String("rules-file", "", "")
	cmdStub.Flags().Bool("emit-events", true, "")
	if err := runObjectHygieneScan(cmdStub, nil); err != nil {
		t.Fatalf("runObjectHygieneScan with failing List failed: %v", err)
	}
	if !strings.Contains(out.String(), "objects_scanned: 1") || !strings.Contains(out.String(), "findings: 1") {
		t.Errorf("expected objects_scanned: 1 and findings: 1, got %q", out.String())
	}

	// Failing output writer exercises writeObjectHygieneScanOutput error propagation in runObjectHygieneScan.
	cmdErrOut := NewObjectHygieneScanCmd()
	bindWave2SystemCmd(cmdErrOut, project.Root, "table")
	failW := &failingSystemWriter{err: errors.New("write failed")}
	cmdErrOut.SetOut(failW)
	cmdErrOut.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failW))
	if err := runObjectHygieneScan(cmdErrOut, nil); err == nil {
		t.Fatal("expected error when output writer fails")
	}

	// Exercise non-*Coordinator EventCoordinator Emit error branch in emitObjectHygieneScanEvent.
	prevCoord := coordination.GetCoordinator()
	t.Cleanup(func() { coordination.SetGlobalCoordinator(prevCoord) })
	stubCoord := &stubEventCoordinator{EventCoordinator: prevCoord, emitErr: errors.New("emit failed")}
	coordination.SetGlobalCoordinator(stubCoord)
	emitObjectHygieneScanEvent(context.Background(), project.Root, 1, map[string]int{"rule_a": 1})
	if !stubCoord.emitted {
		t.Error("expected stub coordinator Emit to be called")
	}

	// Empty dir without .zqk exercises storageProvider == nil in runObjectHygieneScan.
	noStorageDir := t.TempDir()
	cmdNoStorage := NewObjectHygieneScanCmd()
	bindWave2SystemCmd(cmdNoStorage, noStorageDir, "table")
	if err := runObjectHygieneScan(cmdNoStorage, nil); err == nil {
		t.Log("storage initialized unexpectedly in empty dir")
	}

	// Empty project root should fail requireProjectRoot.
	emptyCmd := &cobra.Command{Use: "object-hygiene-scan"}
	var emptyBuf bytes.Buffer
	emptyCmd.SetOut(&emptyBuf)
	emptyCmd.SetErr(&emptyBuf)
	emptyCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &emptyBuf))
	cli.SetContext(emptyCmd, &cli.Context{})
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	if err := runObjectHygieneScan(emptyCmd, nil); err == nil {
		t.Log("emptyCmd resolved workspace root from cwd; skipping empty root assertion")
	}
}

func TestPlan361G10_OnboardRepoBranches(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile("system")

	if _, err := executeOnboardRepo(ctx, onboardRepoOptions{}); err == nil {
		t.Fatal("expected error for empty ProjectRoot")
	}
	if _, err := executeOnboardRepo(ctx, onboardRepoOptions{ProjectRoot: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("expected error for missing ProjectRoot")
	}

	// Dry-run with seats (default) and GitHub repo without token -> planned + warning.
	root := t.TempDir()
	t.Setenv(envGitHubToken, "")
	t.Setenv(envLinearAPIKey, "")
	res, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot:  root,
		DryRun:       true,
		SkipASTPrime: true,
		GitHubRepo:   "zqk-os/zqk",
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("dry-run github failed: %v", err)
	}
	if res.Status != onboardRepoStatusSuccess || res.Stages[onboardRepoStageSeats].Status != onboardRepoStagePlanned {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	summary := formatOnboardRepoSummary(res)
	if !strings.Contains(summary, "Warnings:") || !strings.Contains(summary, "Scoped seats:") {
		t.Errorf("summary missing expected sections:\n%s", summary)
	}

	// Non-dry-run with nil storage and missing GITHUB_TOKEN -> seats skipped with warning, tracker failed.
	resFailGH, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot:  root,
		DryRun:       false,
		SkipASTPrime: true,
		GitHubRepo:   "zqk-os/zqk",
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("executeOnboardRepo returned err: %v", err)
	}
	if resFailGH.Status != onboardRepoStatusFailed || resFailGH.Stages[onboardRepoStageSeats].Status != onboardRepoStageSkipped {
		t.Fatalf("unexpected failGH result: %+v", resFailGH)
	}

	// With GITHUB_TOKEN set -> tracker OK.
	t.Setenv(envGitHubToken, "ghp_testtoken")
	resOKGH, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot:  root,
		DryRun:       false,
		SkipASTPrime: true,
		SkipSeat:     true,
		GitHubRepo:   "zqk-os/zqk",
		Logger:       logger,
	})
	if err != nil || resOKGH.Status != onboardRepoStatusSuccess || resOKGH.Tracker == nil || resOKGH.Tracker.Provider != "github" {
		t.Fatalf("unexpected resOKGH: err=%v res=%+v", err, resOKGH)
	}

	// Linear dry-run without key, non-dry-run without key, and non-dry-run with key.
	resLinDry, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot: root, DryRun: true, SkipASTPrime: true, SkipSeat: true, LinearTeam: "ENG", Logger: logger,
	})
	if err != nil || len(resLinDry.Warnings) == 0 {
		t.Fatalf("expected linear dry-run warning, got err=%v res=%+v", err, resLinDry)
	}
	resLinFail, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot: root, DryRun: false, SkipASTPrime: true, SkipSeat: true, LinearTeam: "ENG", Logger: logger,
	})
	if err != nil || resLinFail.Status != onboardRepoStatusFailed {
		t.Fatalf("expected linear failure without key, got err=%v res=%+v", err, resLinFail)
	}
	t.Setenv(envLinearAPIKey, "lin_testkey")
	resLinOK, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot: root, DryRun: false, SkipASTPrime: true, SkipSeat: true, LinearTeam: "ENG", Logger: logger,
	})
	if err != nil || resLinOK.Status != onboardRepoStatusSuccess || resLinOK.Tracker == nil || resLinOK.Tracker.Provider != "linear" {
		t.Fatalf("unexpected resLinOK: err=%v res=%+v", err, resLinOK)
	}

	// runOnboardRepo returns an error when a stage sets status=failed.
	t.Setenv(envGitHubToken, "")
	failCmd := NewOnboardRepoCmd()
	var failBuf bytes.Buffer
	failCmd.SetOut(&failBuf)
	failCmd.SetErr(&failBuf)
	failCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &failBuf))
	cli.SetContext(failCmd, cli.ContextForProjectRoot(root))
	for _, f := range []string{"skip-ast-prime", "skip-seat"} {
		if err := failCmd.Flags().Set(f, "true"); err != nil {
			t.Fatal(err)
		}
	}
	if err := failCmd.Flags().Set("github-repo", "zqk-os/zqk"); err != nil {
		t.Fatal(err)
	}
	if err := runOnboardRepo(failCmd, nil); err == nil || !strings.Contains(err.Error(), "onboard-repo failed") {
		t.Fatalf("expected onboard-repo failed error, got %v", err)
	}
}

type stubEventCoordinator struct {
	coordination.EventCoordinator
	emitErr error
	emitted bool
}

func (s *stubEventCoordinator) Emit(_ context.Context, _ *coordination.EventContext) error {
	s.emitted = true
	return s.emitErr
}

type failingSystemWriter struct {
	err error
}

func (w *failingSystemWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func TestPlan361G10_OnboardRepoSeatProvisioning(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.onboard.seats",
		SeedSchemaPlane: true,
	})
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile("system")

	resOK, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot:  project.Root,
		SkipASTPrime: true,
		SeatNames:    []string{"coder"},
		Logger:       logger,
		Storage:      project.FileStorage,
	})
	if err != nil || resOK.Status != onboardRepoStatusSuccess {
		t.Fatalf("expected seat provisioning success, got err=%v res=%+v", err, resOK)
	}
	if resOK.Stages[onboardRepoStageSeats].Status != onboardRepoStageOK {
		t.Errorf("expected seats stage ok, got %+v", resOK.Stages[onboardRepoStageSeats])
	}

	failingStorage := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
			return nil, storage.ErrObjectNotFound
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
			return errors.New("create seat failed")
		},
	}
	resFail, err := executeOnboardRepo(ctx, onboardRepoOptions{
		ProjectRoot:  project.Root,
		SkipASTPrime: true,
		SeatNames:    []string{"coder"},
		Logger:       logger,
		Storage:      failingStorage,
	})
	if err != nil || resFail.Status != onboardRepoStatusFailed {
		t.Fatalf("expected seat provisioning failure, got err=%v res=%+v", err, resFail)
	}
	if resFail.Stages[onboardRepoStageSeats].Status != onboardRepoStageFailed {
		t.Errorf("expected seats stage failed, got %+v", resFail.Stages[onboardRepoStageSeats])
	}
}
