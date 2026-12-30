package system

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan361G12_RebuildGraphProjection(t *testing.T) {
	rootFile := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), rootFile)

	// Non-projection mode returns descriptive error.
	t.Setenv("STORAGE_MODE", "file")
	cmdFail := NewRebuildGraphProjectionCmd()
	bindWave2SystemCmd(cmdFail, rootFile, "json")
	if err := cmdFail.RunE(cmdFail, nil); err == nil {
		t.Fatal("expected error when STORAGE_MODE is not file+projection")
	}

	// Projection mode with dry-run succeeds and emits JSON payload.
	rootProj := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), rootProj)
	fos, err := createSystemStorageProvider(pkgctx.NewSystemContext(), rootProj)
	if err != nil {
		t.Fatalf("createSystemStorageProvider: %v", err)
	}
	fileStorage := storage.UnwrapToFileObjectStorage(fos)
	if fileStorage == nil {
		t.Fatal("expected FileObjectStorage")
	}
	projStorage := storage.NewFileFirstProjectionStorage(fileStorage, nil)

	cmdDry := NewRebuildGraphProjectionCmd()
	out := bindWave2SystemCmd(cmdDry, rootProj, "json")
	cmdDry.SetContext(cli.WithStorageProvider(cmdDry.Context(), projStorage))
	if err := cmdDry.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := cmdDry.RunE(cmdDry, nil); err != nil {
		t.Fatalf("rebuild-graph-projection dry-run failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal output %q: %v", out.String(), err)
	}
	if payload["dry_run"] != true {
		t.Fatalf("expected dry_run=true, got %v", payload["dry_run"])
	}

	// Projection mode without dry-run exercises full rebuild path.
	cmdApply := NewRebuildGraphProjectionCmd()
	bindWave2SystemCmd(cmdApply, rootProj, "json")
	cmdApply.SetContext(cli.WithStorageProvider(cmdApply.Context(), projStorage))
	if err := cmdApply.RunE(cmdApply, nil); err != nil {
		t.Fatalf("rebuild-graph-projection apply failed: %v", err)
	}

	// Missing dry-run flag returns flag lookup error.
	cmdNoFlag := &cobra.Command{Use: "rebuild-graph-projection"}
	bindWave2SystemCmd(cmdNoFlag, rootProj, "json")
	if err := runRebuildGraphProjection(cmdNoFlag, nil); err == nil {
		t.Fatal("expected error when dry-run flag is missing")
	}
}

func TestPlan361G12_RelayAndRestart(t *testing.T) {
	// Occupy an ephemeral port so relay.Start() fails fast with bind error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	relayCmd := NewRelayCmd()
	if err := relayCmd.Flags().Set("listen", ln.Addr().String()); err != nil {
		t.Fatalf("set listen flag: %v", err)
	}
	if err := relayCmd.RunE(relayCmd, nil); err == nil {
		t.Fatal("expected bind error when port is already in use")
	}

	// Test NewRestartCmd invokes shutdown then start runners in order.
	origShutdown := newRestartShutdownCmd
	origStart := newRestartStartCmd
	defer func() {
		newRestartShutdownCmd = origShutdown
		newRestartStartCmd = origStart
	}()

	var order []string
	newRestartShutdownCmd = func() *cobra.Command {
		return &cobra.Command{
			Run: func(_ *cobra.Command, args []string) {
				order = append(order, "shutdown:"+strings.Join(args, ","))
			},
		}
	}
	newRestartStartCmd = func() *cobra.Command {
		return &cobra.Command{
			Run: func(_ *cobra.Command, args []string) {
				order = append(order, "start:"+strings.Join(args, ","))
			},
		}
	}

	restartCmd := NewRestartCmd()
	restartCmd.Run(restartCmd, []string{"--flag"})
	if len(order) != 2 || order[0] != "shutdown:--flag" || order[1] != "start:--flag" {
		t.Fatalf("unexpected restart sequence: %v", order)
	}
}

func TestPlan361G12_ResetTriggerQueueBoundaries(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("HOME", emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Chdir(emptyDir)

	if got := ProjectRootOrResolve(""); got == "" {
		cmdNoRoot := NewResetTriggerQueueCmd()
		if err := cmdNoRoot.Execute(); err == nil {
			t.Fatal("expected error when project root cannot be resolved")
		}
	}

	// Read-only parent directory causes RemoveAll to fail.
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	schedDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerSubdir)
	triggersDir := filepath.Join(schedDir, "triggers")
	if err := fileutil.MkdirAll(triggersDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir triggersDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(triggersDir, "t.json"), []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write trigger: %v", err)
	}
	if err := os.Chmod(schedDir, 0555); err != nil {
		t.Fatalf("chmod schedDir: %v", err)
	}
	defer func() {
		_ = os.Chmod(schedDir, 0755)
	}()

	cmdPermErr := NewResetTriggerQueueCmd()
	var out bytes.Buffer
	cmdPermErr.SetOut(&out)
	if err := cmdPermErr.Execute(); err == nil {
		t.Fatal("expected RemoveAll error on read-only scheduler dir")
	}
}

func TestPlan361G12_RecoverCAS(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("HOME", emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Chdir(emptyDir)
	if ProjectRootOrResolve("") == "" {
		cmdNoRoot := NewRecoverCASCmd()
		if err := cmdNoRoot.RunE(cmdNoRoot, []string{"G-1"}); err == nil {
			t.Fatal("expected project root not found error")
		}
	}

	root := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProcessInternalObjectSpecsDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir object_specs: %v", err)
	}
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	sp, err := createSystemStorageProvider(ctx, root)
	if err != nil {
		t.Fatalf("createSystemStorageProvider: %v", err)
	}

	goalsDir := filepath.Join(datacell.ProcessPrimaryDir(root), "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goalsDir: %v", err)
	}
	fileStorage := storage.UnwrapToFileObjectStorage(sp)
	if fileStorage == nil {
		t.Fatal("expected FileObjectStorage")
	}
	casStore, err := fileStorage.GetContentAddressableStorage(objects.KindGoal)
	if err != nil {
		t.Fatalf("GetContentAddressableStorage: %v", err)
	}

	// GOAL-G12-1 has a valid hash file (skipped), GOAL-G12-2 & GOAL-G12-3 have missing hash files.
	g1Data := []byte("id: GOAL-G12-1\nkind: goal\ntitle: ok\n")
	g1Sum := sha256.Sum256(g1Data)
	g1Hash := hex.EncodeToString(g1Sum[:])
	if err := fileutil.WriteFile(filepath.Join(goalsDir, g1Hash+".yaml"), g1Data, paths.FilePerm600); err != nil {
		t.Fatalf("write GOAL-G12-1 blob: %v", err)
	}
	if err := casStore.GetIndex().SetMapping("GOAL-G12-1", g1Hash); err != nil {
		t.Fatalf("SetMapping GOAL-G12-1: %v", err)
	}
	if err := casStore.GetIndex().SetMapping("GOAL-G12-2", strings.Repeat("b", 64)); err != nil {
		t.Fatalf("SetMapping GOAL-G12-2: %v", err)
	}
	if err := casStore.GetIndex().SetMapping("GOAL-G12-3", strings.Repeat("c", 64)); err != nil {
		t.Fatalf("SetMapping GOAL-G12-3: %v", err)
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	noRecoverOpts := &caspkg.CASRecoveryOptions{
		RemoveFromIndexIfMissing: false,
		RecreateFromIDBased:      false,
		Logger:                   logger,
	}
	if err := recoverKindObjects(ctx, root, objects.KindGoal, noRecoverOpts, logger); err != nil {
		t.Fatalf("recoverKindObjects noRecover: %v", err)
	}

	opts := &caspkg.CASRecoveryOptions{
		RemoveFromIndexIfMissing: true,
		RecreateFromIDBased:      true,
		Logger:                   logger,
	}
	if err := recoverSpecificObjects(ctx, sec, sp, []string{"GOAL-G12-1", "GOAL-G12-2", "UNKNOWN-ID"}, opts, logger); err != nil {
		t.Fatalf("recoverSpecificObjects: %v", err)
	}
	if err := recoverKindObjects(ctx, root, objects.KindGoal, opts, logger); err != nil {
		t.Fatalf("recoverKindObjects: %v", err)
	}
	if err := recoverKindObjects(ctx, root, "", opts, logger); err == nil {
		t.Fatal("expected error for empty kind in recoverKindObjects")
	}
}

func TestPlan361G12_RepairCASCorruptionAndPipeline(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	evLogger := logging.NewEventLogger(context.Background())

	// Best-effort scheduler helpers tolerate missing ./zqk binary.
	if err := runSchedulerStopBestEffort(root); err != nil {
		t.Fatalf("runSchedulerStopBestEffort: %v", err)
	}
	if err := runSchedulerStartBestEffort(root); err != nil {
		t.Fatalf("runSchedulerStartBestEffort: %v", err)
	}

	// Prepare valid-hash file (skipped) and corrupt-hash file (fixed).
	goalsRelDir := filepath.Join(paths.ProjectDataDir, paths.ProcessSubdir, "goals")
	goalsDir := filepath.Join(root, goalsRelDir)
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals: %v", err)
	}
	validContent := []byte("id: GOAL-VALID\nkind: goal\ntitle: valid\n")
	validSum := sha256.Sum256(validContent)
	validHash := hex.EncodeToString(validSum[:])
	validRel := filepath.Join(goalsRelDir, validHash+".yaml")
	if err := fileutil.WriteFile(filepath.Join(root, validRel), validContent, paths.FilePerm600); err != nil {
		t.Fatalf("write valid CAS file: %v", err)
	}

	corruptContent := []byte("id: GOAL-CORRUPT\nkind: goal\ntitle: corrupt\n")
	corruptName := strings.Repeat("a", 64) + ".yaml"
	corruptRel := filepath.Join(goalsRelDir, corruptName)
	if err := fileutil.WriteFile(filepath.Join(root, corruptRel), corruptContent, paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt CAS file: %v", err)
	}

	var tsv strings.Builder
	tsv.WriteString("object_kind\tobject_id\tfile_path\tmessage\n")
	tsv.WriteString("\n")
	tsv.WriteString("bad_line_without_tabs\n")
	tsv.WriteString("goal\tGOAL-VALID\t" + validRel + "\tmismatch\n")
	tsv.WriteString("goal\tGOAL-CORRUPT\t" + corruptRel + "\tmismatch\n")
	for i := 0; i < 8; i++ {
		tsv.WriteString("goal\tGOAL-MISS\t" + filepath.Join(root, "missing.yaml") + "\tmismatch\n")
	}
	tsvPath := filepath.Join(root, "repair.tsv")
	if err := fileutil.WriteFile(tsvPath, []byte(tsv.String()), paths.FilePerm600); err != nil {
		t.Fatalf("write tsv: %v", err)
	}

	cmd := NewRepairCASCorruptionCmd()
	bindWave2SystemCmd(cmd, root, "table")
	if err := cmd.Flags().Set("input-file", "repair.tsv"); err != nil {
		t.Fatalf("set input-file: %v", err)
	}
	if err := cmd.Flags().Set("quarantine-dir", "quarantine"); err != nil {
		t.Fatalf("set quarantine-dir: %v", err)
	}
	if err := cmd.Flags().Set("stop-scheduler", "true"); err != nil {
		t.Fatalf("set stop-scheduler: %v", err)
	}
	if err := cmd.Flags().Set("restart-scheduler", "true"); err != nil {
		t.Fatalf("set restart-scheduler: %v", err)
	}
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("repair-cas-corruption apply failed: %v", err)
	}

	// Missing input file fails in NORMALIZE.
	if err := RunRepairCASCorruptionViaPipeline(cmd, root, "does-not-exist.tsv", false, "", false, false, evLogger); err == nil {
		t.Fatal("expected error for missing input TSV")
	}

	// Stage type-mismatch errors.
	pctx := &pipeline.Context{}
	for _, fn := range []func(*pipeline.Context, any) (any, error){
		ingestRepairCASCorruptionStage,
		normalizeRepairCASCorruptionStage,
		decideRepairCASCorruptionStage,
		commitRepairCASCorruptionStage,
		finalizeRepairCASCorruptionStage,
	} {
		if _, err := fn(pctx, "wrong-type"); err == nil {
			t.Fatal("expected payload type error")
		}
	}
}

func TestPlan361G12_RepairYAMLPipeline(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	specsObjDir := filepath.Join(root, ".zqk", "specs", "objects")
	if err := fileutil.MkdirAll(specsObjDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specs/objects: %v", err)
	}
	for _, repoSpecsDir := range []string{
		filepath.Join("..", "..", "..", ".zqk", "specs", "objects"),
		filepath.Join("..", "..", "..", "packs", "work", "specs"),
	} {
		if walkErr := filepath.WalkDir(repoSpecsDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
				return nil
			}
			data, readErr := fileutil.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			return fileutil.WriteFile(filepath.Join(specsObjDir, d.Name()), data, paths.FilePerm600)
		}); walkErr != nil {
			t.Fatalf("copy repo specs from %s: %v", repoSpecsDir, walkErr)
		}
	}
	cmd := &cobra.Command{Use: "repair-yaml"}
	bindWave2SystemCmd(cmd, root, "table")
	evLogger := logging.NewEventLogger(context.Background())

	goalsDir := filepath.Join(datacell.ProcessPrimaryDir(root), "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals: %v", err)
	}
	brokenPath := filepath.Join(goalsDir, "GOAL-G12-YAML.yaml")
	brokenContent := "id: GOAL-G12-YAML\nkind: goal\ntitle: Broken\nbody: |\n\tbad: [\n"
	if err := fileutil.WriteFile(brokenPath, []byte(brokenContent), paths.FilePerm600); err != nil {
		t.Fatalf("write broken goal: %v", err)
	}

	// Repair by --id end-to-end (non-dry-run).
	if err := RunRepairYAMLViaPipeline(cmd, root, "", "GOAL-G12-YAML", "", false, evLogger); err != nil {
		t.Fatalf("RunRepairYAMLViaPipeline by id failed: %v", err)
	}

	// Missing --id and missing file errors.
	if err := RunRepairYAMLViaPipeline(cmd, root, "", "GOAL-NO-SUCH-ID", "", false, evLogger); err == nil {
		t.Fatal("expected error for missing object ID")
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, "missing.yaml", "", "", false, evLogger); err == nil {
		t.Fatal("expected error for missing file")
	}

	// Missing eventLogger during commit fails.
	if err := RunRepairYAMLViaPipeline(cmd, root, brokenPath, "", objects.KindGoal, false, nil); err == nil {
		t.Fatal("expected error when eventLogger is nil on commit")
	}

	// Missing kind and missing id in DECIDE.
	noKindPath := filepath.Join(root, "nokind.yaml")
	if err := fileutil.WriteFile(noKindPath, []byte("id: G-1\n\tbad: [\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write nokind.yaml: %v", err)
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, noKindPath, "", "", false, evLogger); err == nil {
		t.Fatal("expected error when kind cannot be determined")
	}
	noIDPath := filepath.Join(root, "noid.yaml")
	if err := fileutil.WriteFile(noIDPath, []byte("kind: goal\n\tbad: [\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write noid.yaml: %v", err)
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, noIDPath, "", objects.KindGoal, false, evLogger); err == nil {
		t.Fatal("expected error when id is missing")
	}

	// Stage type-mismatch errors.
	pctx := &pipeline.Context{}
	for _, fn := range []func(*pipeline.Context, any) (any, error){
		repairYAMLStageIngest,
		repairYAMLStageNormalize,
		repairYAMLStageDecide,
		repairYAMLStageCommit,
		repairYAMLStageFinalize,
	} {
		if _, err := fn(pctx, "wrong-type"); err == nil {
			t.Fatal("expected payload type error")
		}
	}
}
