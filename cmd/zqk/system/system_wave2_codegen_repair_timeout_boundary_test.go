package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2SystemCodegen_OutcomeKeysAndAPIBuilders(t *testing.T) {
	if cmd := NewGeneratePipelineOutcomeKeysCmd(); cmd == nil {
		t.Fatal("expected NewGeneratePipelineOutcomeKeysCmd")
	}
	if cmd := NewGenerateAPIBuildersCmd(); cmd == nil {
		t.Fatal("expected NewGenerateAPIBuildersCmd")
	}

	root := newSystemWave2TempRoot(t)
	regRel := "reg.yaml"
	outRel := "out_keys.go"
	regPath := filepath.Join(root, regRel)
	if err := fileutil.WriteFile(regPath, []byte("schema_version: 1\nkeys:\n  - alpha_done\n  - beta_count\n"), 0600); err != nil {
		t.Fatalf("write reg: %v", err)
	}
	cmd := NewGeneratePipelineOutcomeKeysCmd()
	cmd.Flags().String("registry", regRel, "")
	cmd.Flags().String("output", outRel, "")
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	if err := runGeneratePipelineOutcomeKeys(cmd, nil); err != nil {
		t.Fatalf("runGeneratePipelineOutcomeKeys: %v", err)
	}
	if !fileutil.Exists(filepath.Join(root, outRel)) {
		t.Fatal("expected generated outcome_keys.go")
	}
	if err := cmd.Flags().Set("registry", filepath.Join(root, "missing.yaml")); err != nil {
		t.Fatalf("set missing registry: %v", err)
	}
	if err := runGeneratePipelineOutcomeKeys(cmd, nil); err == nil {
		t.Fatal("expected error for missing registry")
	}

	// generate_api_builders: missing dir skips cleanly, existing builder skipped, bad spec errors
	apiCmd := newSystemWave2CmdOnly(t, root, "table", nil)
	outDir := filepath.Join(root, "gen", "api_builders")
	if err := runGenerateAPIBuilders(apiCmd, filepath.Join(root, "no_api_specs"), outDir, false); err != nil {
		t.Fatalf("missing api specs dir should succeed: %v", err)
	}
	specsDir := filepath.Join(root, "api_specs")
	bldrDir := filepath.Join(root, "gen", "bldr_api_v1")
	for _, d := range []string{specsDir, bldrDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for p, body := range map[string]string{
		filepath.Join(specsDir, "ignore.txt"):         "skip",
		filepath.Join(specsDir, "._apple_api.yaml"):   "skip",
		filepath.Join(specsDir, "skip_api.yaml"):      "name: skip\n",
		filepath.Join(bldrDir, "skip_api_builder.go"): "package bldr_api_v1\n",
		filepath.Join(specsDir, "broken_api.yaml"):    ":\tinvalid\n",
	} {
		if err := fileutil.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	if err := runGenerateAPIBuilders(apiCmd, specsDir, outDir, false); err == nil {
		t.Fatal("expected error on broken_api.yaml")
	}
}

func TestWave2SystemInitDryRun_AndRepairYAMLStages(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore wd: %v", chErr)
		}
	})
	if err := fileutil.Chdir(root); err != nil {
		t.Fatalf("chdir root: %v", err)
	}

	seedFile := filepath.Join(root, "seed.yaml")
	if err := fileutil.WriteFile(seedFile, []byte("objects: []\n"), 0600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	initCmd := &cobra.Command{Use: "init"}
	var initOut bytes.Buffer
	initCmd.SetOut(&initOut)
	initCmd.Flags().Bool("no-starter", true, "")
	initCmd.Flags().String("seed", seedFile, "")
	initCmd.Flags().String("on-conflict", "skip", "")
	if err := renderInitDryRun(initCmd); err != nil || !strings.Contains(initOut.String(), "Seed archive:") {
		t.Fatalf("renderInitDryRun: err=%v out=%q", err, initOut.String())
	}

	// repair_yaml: findObjectFileByID (valid + corrupted) + stripGitConflictMarkerLines
	goalsDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindGoal))
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals: %v", err)
	}
	goodPath := filepath.Join(goalsDir, "G-FIND1.yaml")
	corruptPath := filepath.Join(goalsDir, "G-CORR2.yaml")
	if err := fileutil.WriteFile(goodPath, []byte("id: G-FIND1\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write good: %v", err)
	}
	if err := fileutil.WriteFile(corruptPath, []byte("id: G-CORR2\nkind: goal\nbad: [\n"), 0600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if found, err := findObjectFileByID(root, "G-FIND1"); err != nil || found != goodPath {
		t.Fatalf("findObjectFileByID good = (%q, %v)", found, err)
	}
	if found, err := findObjectFileByID(root, "G-CORR2"); err != nil || found != corruptPath {
		t.Fatalf("findObjectFileByID corrupt = (%q, %v)", found, err)
	}
	stripped := string(stripGitConflictMarkerLines([]byte("a: 1\n<<<<<<< HEAD\nb: old\n=======\nb: new\n>>>>>>> branch\nc: 3\n")))
	if strings.Contains(stripped, "b: old") || !strings.Contains(stripped, "b: new") {
		t.Fatalf("unexpected stripGitConflictMarkerLines: %q", stripped)
	}
}

func TestWave2SystemRepairYAMLPipelineStages(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	corruptPath := filepath.Join(root, "G-CORR2.yaml")
	if err := fileutil.WriteFile(corruptPath, []byte("id: G-CORR2\nkind: goal\nbody: |\n  corrupted body\n"), 0600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	// repair_yaml_pipeline stages: Decide (bad payload, skip, dry-run, extract), Commit, Finalize
	pctx := &pipeline.Context{Outcome: map[string]any{}}
	if _, err := repairYAMLStageDecide(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in decide")
	}
	if _, err := repairYAMLStageCommit(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in commit")
	}
	if _, err := repairYAMLStageFinalize(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in finalize")
	}
	skipP := &repairYAMLPipelinePayload{shouldRepair: false}
	if _, err := repairYAMLStageDecide(pctx, skipP); err != nil {
		t.Fatalf("decide skip: %v", err)
	}
	if _, err := repairYAMLStageCommit(pctx, skipP); err != nil {
		t.Fatalf("commit skip: %v", err)
	}
	dryP := &repairYAMLPipelinePayload{shouldRepair: true, dryRun: true, resolvedFilePath: corruptPath}
	if _, err := repairYAMLStageDecide(pctx, dryP); err != nil || dryP.shouldRepair {
		t.Fatalf("decide dryRun: err=%v shouldRepair=%v", err, dryP.shouldRepair)
	}
	realP := &repairYAMLPipelinePayload{shouldRepair: true, resolvedFilePath: corruptPath, kindArg: objects.KindGoal}
	if _, err := repairYAMLStageDecide(pctx, realP); err != nil || realP.objectID != "G-CORR2" {
		t.Fatalf("decide real: err=%v id=%q", err, realP.objectID)
	}
	if _, err := repairYAMLStageCommit(pctx, realP); err == nil {
		t.Fatal("expected nil eventLogger error in commit")
	}
	if _, err := repairYAMLStageFinalize(pctx, realP); err != nil {
		t.Fatalf("finalize: %v", err)
	}
}

func TestWave2SystemValidationTimeout_HandlersAndFallback(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	v := validation.NewAsyncValidator(context.Background(), root, 1, time.Minute)
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	cmd := newSystemWave2CmdOnly(t, root, "json", nil)
	drainCh := make(chan struct{})
	close(drainCh)

	vpc := &ValidationProgressContext{
		Cmd:                cmd,
		Ctx:                cli.ContextForProjectRoot(root),
		ProjectRoot:        root,
		Validator:          v,
		Metrics:            validation.NewValidationMetrics(),
		Logger:             logger,
		TotalTasks:         2,
		Completed:          1,
		Failed:             0,
		Timeout:            time.Second,
		ValidationStart:    time.Now(),
		OperationID:        "op-timeout",
		CompletedObjectIDs: map[string]bool{"G-1": true},
		FailedObjectIDs:    map[string]string{},
		EnqueuedObjectIDs:  map[string]bool{"G-1": true, "G-2": true},
		CachedCheckResults: map[string]CheckResult{},
		DrainDone:          drainCh,
		StorageProvider:    &systemWave2FuncStorage{},
	}

	// calculateFallbackTimeout (default, >50% cached, >10000 enqueued)
	if calculateFallbackTimeout(vpc, 0) != 10*time.Second || calculateFallbackTimeout(vpc, 2) != 5*time.Second {
		t.Fatal("unexpected calculateFallbackTimeout")
	}
	// handleFallbackTimeout nil QueueEmptySince -> false
	if done, err := handleFallbackTimeout(vpc); done || err != nil {
		t.Fatalf("nil QueueEmptySince = (%v, %v)", done, err)
	}
	// logUnaccountedFallbackProgress both branches
	logUnaccountedFallbackProgress(vpc, 0, 0, 5, 0, 2, 10.0, 45*time.Second)
	logUnaccountedFallbackProgress(vpc, 1, 0, 1, 0, 1, 50.0, 5*time.Second)

	// handleFallbackTimeout with <95% accounted returns (false, nil)
	past := time.Now().Add(-30 * time.Second)
	vpc.QueueEmptySince = &past
	if done, err := handleFallbackTimeout(vpc); done || err != nil {
		t.Fatalf("low accounted fallback = (%v, %v)", done, err)
	}

	// handleValidationTimeout with StorageProvider & without StorageProvider
	if err := handleValidationTimeout(vpc, context.Background()); err == nil || !strings.Contains(err.Error(), "validation timeout") {
		t.Fatalf("handleValidationTimeout with store = %v", err)
	}
	vpc.StorageProvider = nil
	if err := handleValidationTimeout(vpc, context.Background()); err == nil || !strings.Contains(err.Error(), "validation timeout") {
		t.Fatalf("handleValidationTimeout without store = %v", err)
	}
}
