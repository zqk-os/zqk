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
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave2SnapshotManagerStub struct {
	beginErr   error
	captureErr error
	endErr     error
	meta       *storage.SnapshotMetadata
}

func (s *wave2SnapshotManagerStub) BeginSnapshot() (time.Time, error) {
	if s.beginErr != nil {
		return time.Time{}, s.beginErr
	}
	return time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), nil
}

func (s *wave2SnapshotManagerStub) CaptureMetadata(_ context.Context, ids []string) (*storage.SnapshotMetadata, error) {
	if s.captureErr != nil {
		return nil, s.captureErr
	}
	if s.meta != nil {
		return s.meta, nil
	}
	return &storage.SnapshotMetadata{
		ObjectIDs:         ids,
		Hashes:            map[string]string{},
		HashSources:       map[string]string{},
		ModificationTimes: map[string]time.Time{},
	}, nil
}

func (s *wave2SnapshotManagerStub) EndSnapshot(_ context.Context) error {
	return s.endErr
}

func TestWave2SystemSnapshotScenario_WorkflowAndHelpers(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	var out bytes.Buffer
	g1 := map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal, "parent_ref": "G-2", "missing_ref": "G-MISS"}
	g2 := map[string]any{objects.FieldKeyID: "G-2", objects.FieldKeyKind: objects.KindGoal}
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "G-1":
				return g1, nil
			case "G-2":
				return g2, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error { return nil },
	}

	expInc, missInc := expandObjectIDsWithReferences(context.Background(), stub, []string{"G-1", "G-1"}, true)
	expNo, missNo := expandObjectIDsWithReferences(context.Background(), stub, []string{"G-1"}, false)
	if len(expInc) != 2 || len(missInc) != 1 || len(expNo) != 1 || len(missNo) != 2 {
		t.Fatalf("expandObjectIDsWithReferences: inc=(%v,%v) no=(%v,%v)", expInc, missInc, expNo, missNo)
	}
	if formatBoundedIDList([]string{"A", "B", "C"}, 2) != "A, B ... (+1 more)" || formatBoundedIDList(nil, 2) != "" {
		t.Fatal("unexpected formatBoundedIDList")
	}

	mgr := &wave2SnapshotManagerStub{
		meta: &storage.SnapshotMetadata{
			ObjectIDs:         []string{"G-1", "G-2"},
			Hashes:            map[string]string{"G-1": strings.Repeat("a", 32), "G-2": "short"},
			HashSources:       map[string]string{"G-1": "registry", "G-2": "calculated"},
			ModificationTimes: map[string]time.Time{"G-1": time.Now()},
		},
	}
	flags := &SnapshotScenarioFlags{
		Target:       filepath.Join(t.TempDir(), "snap"),
		ObjectIDs:    []string{"G-1"},
		ChangePolicy: "include",
		IncludeRefs:  true,
		Verbose:      true,
		Compress:     true,
	}
	if err := executeSnapshotWorkflow(context.Background(), stub, mgr, flags, logger, &out); err != nil {
		t.Fatalf("executeSnapshotWorkflow happy: %v", err)
	}
	if !strings.Contains(out.String(), "Snapshot captured successfully") {
		t.Fatalf("expected snapshot success output, got %q", out.String())
	}
	if err := executeSnapshotWorkflow(context.Background(), stub, &wave2SnapshotManagerStub{beginErr: errors.New("begin")}, flags, logger, &out); err == nil {
		t.Fatal("expected begin error")
	}
	if err := executeSnapshotWorkflow(context.Background(), stub, &wave2SnapshotManagerStub{captureErr: errors.New("cap")}, flags, logger, &out); err == nil {
		t.Fatal("expected capture error")
	}
	endSnapshotBestEffort(context.Background(), &wave2SnapshotManagerStub{endErr: errors.New("end")}, logger)
}

func TestWave2SystemSnapshotRunHelpers_MetadataAdaptorsAndCompression(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	if f := parseSnapshotScenarioFlags(nil); f == nil {
		t.Fatal("expected empty flags for nil cmd")
	}
	if err := validateSnapshotInputs(&SnapshotScenarioFlags{}); err == nil {
		t.Fatal("expected missing object-ids/kinds error")
	}
	if err := validateSnapshotInputs(&SnapshotScenarioFlags{ObjectIDs: []string{"G-1"}, ChangePolicy: "bogus"}); err == nil {
		t.Fatal("expected invalid change-policy error")
	}
	if err := validateSnapshotInputs(&SnapshotScenarioFlags{ObjectIDs: []string{"G-1"}, ChangePolicy: "reject"}); err != nil {
		t.Fatalf("valid snapshot inputs: %v", err)
	}
	if dir := resolveTargetDirectory(""); !strings.HasPrefix(dir, "test-scenarios/snapshot-") {
		t.Fatalf("resolveTargetDirectory default = %q", dir)
	}
	root := t.TempDir()
	if gotRoot, err := getProjectRootForSnapshot(cli.ContextForProjectRoot(root)); err != nil || gotRoot != root {
		t.Fatalf("getProjectRootForSnapshot = (%q, %v)", gotRoot, err)
	}

	var out bytes.Buffer
	flags := &SnapshotScenarioFlags{
		Target:         filepath.Join(root, "snap_out"),
		ObjectIDs:      []string{"G-1"},
		Kinds:          []string{objects.KindGoal},
		ChangePolicy:   "include",
		Adaptors:       []string{"id_prefix"},
		IDPrefix:       "TST-",
		FieldOverrides: map[string]string{"owner": "qa"},
		DryRun:         true,
		Verbose:        true,
		Compress:       true,
	}
	outputSnapshotConfiguration(flags, &out)
	handleDryRun(flags, &out)
	cfg := buildAdaptorConfig(flags)
	objs := []map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal, "title": "Goal"}}
	if err := applyAdaptorsToObjects(context.Background(), objs, []string{"unknown_adaptor_xyz"}, cfg, logger, true, &out); err == nil {
		t.Fatal("expected unknown adaptor error")
	}
	if err := applyAdaptorsToObjects(context.Background(), objs, nil, cfg, logger, false, &out); err != nil {
		t.Fatalf("empty adaptors should succeed: %v", err)
	}
	if err := fileutil.MkdirAll(flags.Target, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir snap target: %v", err)
	}
	csPath, err := createCompressedSnapshot(objs, time.Now(), flags, logger, &out)
	if err != nil || !fileutil.Exists(csPath) {
		t.Fatalf("createCompressedSnapshot: path=%q err=%v", csPath, err)
	}
	origFact := snapshotStorageFactoryProvider
	t.Cleanup(func() { snapshotStorageFactoryProvider = origFact })
	snapshotStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory boom")
	}
	if _, _, err := setupSnapshotStorage(context.Background(), root); err == nil {
		t.Fatal("expected setupSnapshotStorage error")
	}
}

func TestWave2SystemPathCachePipeline_StagesAndRun(t *testing.T) {
	if decidePathCacheAction(false, false, false, false) != pathCacheActionBuild ||
		decidePathCacheAction(true, false, false, false) != pathCacheActionNone ||
		decidePathCacheAction(true, true, true, false) != pathCacheActionRefreshWait ||
		decidePathCacheAction(true, true, false, true) != pathCacheActionRefreshWait ||
		decidePathCacheAction(true, true, false, false) != pathCacheActionRefreshAsync {
		t.Fatal("unexpected decidePathCacheAction matrix")
	}
	if err := RunPathCacheViaPipeline(nil, nil); err == nil {
		t.Fatal("expected nil cmd error")
	}

	root := t.TempDir()
	cmd, out := newSystemWave2CmdOut(t, root, "table", nil)
	cmd.Flags().Bool("wait", true, "")
	cmd.Flags().Bool("show-paths", true, "")
	if err := cmd.Flags().Set("show-paths", "true"); err != nil {
		t.Fatalf("set show-paths: %v", err)
	}
	if err := RunPathCacheViaPipeline(cmd, nil); err != nil {
		t.Fatalf("RunPathCacheViaPipeline: %v", err)
	}
	if !strings.Contains(out.String(), "datacell.feature_flags:") {
		t.Fatalf("expected show-paths output, got %q", out.String())
	}

	pctx := &pipeline.Context{}
	ensurePathCacheOutcome(pctx)
	if _, err := normalizePathCacheStage(pctx, "bad"); err == nil {
		t.Fatal("expected normalize bad payload error")
	}
	if _, err := decidePathCacheStage(pctx, "bad"); err == nil {
		t.Fatal("expected decide bad payload error")
	}
	if _, err := commitPathCacheStage(pctx, cmd, "bad"); err == nil {
		t.Fatal("expected commit bad payload error")
	}
	badAction := &pathCachePipelinePayload{projectRoot: root, action: "invalid", logger: logging.GetLoggerFromProfile(systemProfileSystem)}
	if err := executePathCacheCommitAction(cmd, badAction); err == nil {
		t.Fatal("expected unknown path cache action error")
	}
	noneAction := &pathCachePipelinePayload{projectRoot: root, action: pathCacheActionNone, logger: logging.GetLoggerFromProfile(systemProfileSystem)}
	if err := executePathCacheCommitAction(cmd, noneAction); err != nil {
		t.Fatalf("none action: %v", err)
	}
}

func TestWave2SystemRetentionTolerance_AndFeatureFlags(t *testing.T) {
	rtCmd := NewRetentionToleranceCmd()
	if rtCmd == nil {
		t.Fatal("expected NewRetentionToleranceCmd")
	}
	root := newSystemWave2TempRoot(t)
	rtCmd.SetContext(cli.WithStorageProvider(context.Background(), &systemWave2FuncStorage{}))
	cli.SetContext(rtCmd, cli.ContextForProjectRoot(root))
	// Hold singleton lock so runRetentionToleranceWithKinds exercises lock setup + conflict guard deterministically
	lock, err := scheduler.NewJobLock(scheduler.RetentionToleranceSingletonLockID, root)
	if err != nil {
		t.Fatalf("NewJobLock: %v", err)
	}
	acquired, err := lock.TryAcquire()
	if err != nil || !acquired {
		t.Fatalf("TryAcquire: acquired=%v err=%v", acquired, err)
	}
	t.Cleanup(func() {
		if relErr := lock.Release(); relErr != nil {
			t.Errorf("release lock: %v", relErr)
		}
	})
	if err := runRetentionToleranceWithKinds(rtCmd, []string{objects.KindAuditEvent}, 100, 2, 4); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected singleton lock conflict error, got %v", err)
	}

	// feature_flags: empty args, list, get (missing/usage), enable/disable usage, unknown subcommand
	ffCmd, ffOut := newSystemWave2CmdOut(t, root, "table", nil)
	cliCtx := cli.ContextForProjectRoot(root)
	if err := runFeatureFlags(ffCmd, cliCtx, nil); err != nil || !strings.Contains(ffOut.String(), "Feature Flags:") {
		t.Fatalf("runFeatureFlags default: err=%v out=%q", err, ffOut.String())
	}
	ffOut.Reset()
	if err := runFeatureFlags(ffCmd, cliCtx, []string{"list"}); err != nil || !strings.Contains(ffOut.String(), "Feature Flags:") {
		t.Fatalf("runFeatureFlags list: err=%v out=%q", err, ffOut.String())
	}
	for _, badArgs := range [][]string{{"get"}, {"get", "no_such_flag_wave2"}, {"enable"}, {"disable"}, {"bogus"}} {
		if err := runFeatureFlags(ffCmd, cliCtx, badArgs); err == nil {
			t.Fatalf("expected error for feature-flags %v", badArgs)
		}
	}
}

func TestWave2SystemUpdateSpecs_RunTraitGroupsAndDiff(t *testing.T) {
	if NewUpdateSpecsCmd() == nil {
		t.Fatal("expected NewUpdateSpecsCmd")
	}
	var diffBuf bytes.Buffer
	showDiff(&diffBuf, "line1\nold\n", "line1\nnew\nextra\n")
	if !strings.Contains(diffBuf.String(), "- old") || !strings.Contains(diffBuf.String(), "+ new") {
		t.Fatalf("unexpected showDiff output: %q", diffBuf.String())
	}

	// updateFieldTraitGroups & stepFieldTraitContentLine & findFieldTraitGroupReplacement
	patterns := getFieldTraitGroupPatterns()
	if len(patterns) > 0 {
		for _, pat := range patterns {
			traits := strings.Split(pat, ",")
			if got := findFieldTraitGroupReplacement(traits, patterns, nil); got == "" {
				t.Fatalf("findFieldTraitGroupReplacement(%v) returned empty", traits)
			}
			break
		}
	}
	if got := findFieldTraitGroupReplacement([]string{"zz_never_matches"}, patterns, nil); got != "" {
		t.Fatalf("expected empty replacement, got %q", got)
	}
	specYAML := "ontology: goal\nfields:\n  title:\n    traits:\n      - required\n      - immutable\n    type: string\n"
	lines := strings.Split(specYAML, "\n")
	if extracted := extractFieldTraits(lines, 5, 2); len(extracted) != 2 {
		t.Fatalf("extractFieldTraits = %v", extracted)
	}
	changed, newText, chList := updateFieldTraitGroups(specYAML, map[string]any{"title": map[string]any{}}, objects.NewTraitRegistry())
	if changed && (newText == "" || len(chList) == 0) {
		t.Fatalf("unexpected field trait group update: changed=%v len=%d", changed, len(chList))
	}
	objChanged, objText, objCh := updateObjectTraitGroups("traits:\n  - a\n", "nonexistent_base", []string{"a"}, objects.NewTraitRegistry())
	if objChanged || objText == "" || len(objCh) != 0 {
		t.Fatal("unknown extends must not update object traits")
	}

	// runUpdateSpecs validation error path (no flags set)
	root := t.TempDir()
	uCmd := NewUpdateSpecsCmd()
	uCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &diffBuf))
	cli.SetContext(uCmd, cli.ContextForProjectRoot(root))
	if err := runUpdateSpecs(uCmd, nil); err == nil {
		t.Fatal("expected validation error when no update-specs flags are provided")
	}
}
