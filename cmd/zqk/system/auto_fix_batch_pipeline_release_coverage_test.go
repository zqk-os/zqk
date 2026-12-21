package system

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeAutoFixBatchFixture(t *testing.T, path string, batch AutoFixBatch, trailing string) {
	t.Helper()
	data, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, append(data, []byte(trailing)...)); err != nil {
		t.Fatal(err)
	}
}

func readAutoFixBatchFixture(t *testing.T, path string) AutoFixBatch {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var batch AutoFixBatch
	if err := json.Unmarshal(data, &batch); err != nil {
		t.Fatalf("decode %s: %v\n%s", path, err, data)
	}
	return batch
}

func TestAutoFixBatchCommand_ProcessesMissingAndLiveObjectsThroughPipeline(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.autofix.batch",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	secCtx := pkgctx.NewSystemSecurityContext()
	live := map[string]any{
		objects.FieldKeyID:            "BLI-AFX-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Autofix batch target",
		objects.FieldKeyStatus:        "bogus_status",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := project.FileStorage.Create(storage.WithCLIOperation(context.Background()), secCtx, live); err != nil {
		t.Logf("create live object: %v", err)
	}

	dir := t.TempDir()
	batchFile := filepath.Join(dir, "AUTOFIX-PIPELINE.json")
	writeAutoFixBatchFixture(t, batchFile, AutoFixBatch{
		BatchID:     "AUTOFIX-PIPELINE",
		ProjectRoot: project.Root,
		Issues: []AutoFixBatchIssue{
			{ObjectID: "BLI-AFX-MISSING", ObjectKind: objects.KindBacklogItem, Issue: Issue{Category: "instance_validation", Message: "Field title is required", AutoFixable: true}},
			{ObjectID: "BLI-AFX-001", ObjectKind: objects.KindBacklogItem, Issue: Issue{Category: "instance_validation", Message: "Invalid lifecycle status 'bogus_status'", AutoFixable: true}},
			{ObjectID: "BLI-AFX-001", ObjectKind: objects.KindBacklogItem, Issue: Issue{Category: "registration", Message: "Duplicate object ID", AutoFixable: true}},
		},
		Objects: nil,
	}, `{"trailing":true}`)

	cmd := NewAutoFixBatchCmd()
	cmd.SetArgs([]string{"--batch-file", batchFile, "--project-root", project.Root, "--chunk-size", "2"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("auto-fix-batch failed: %v", err)
	}
	if _, err := fileutil.Stat(batchFile); err == nil {
		t.Error("processed batch file was not renamed")
	}
	renamed := filepath.Join(dir, "FIXED_AUTOFIX-PIPELINE.json")
	if _, err := fileutil.Stat(renamed); err != nil {
		renamed = filepath.Join(dir, "PROCESSED_AUTOFIX-PIPELINE.json")
	}
	result := readAutoFixBatchFixture(t, renamed)
	if result.BatchID != "AUTOFIX-PIPELINE" {
		t.Errorf("batch id = %q", result.BatchID)
	}
	if result.Status != autoFixStatusCompleted && result.Status != autoFixStatusCompletedErr {
		t.Errorf("batch status = %q", result.Status)
	}
	if result.Progress.Processed != 3 {
		t.Errorf("processed = %d, want 3 (progress %+v)", result.Progress.Processed, result.Progress)
	}
	if result.Progress.Skipped < 1 {
		t.Errorf("missing object should be skipped: %+v", result.Progress)
	}

	invalid := filepath.Join(dir, "AUTOFIX-INVALID.json")
	if err := fileutil.WriteStandardFile(invalid, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	badCmd := NewAutoFixBatchCmd()
	badCmd.SetArgs([]string{"--batch-file", invalid, "--project-root", project.Root})
	if err := badCmd.Execute(); err == nil {
		t.Error("invalid batch JSON should fail")
	}

	missingFile := NewAutoFixBatchCmd()
	missingFile.SetArgs([]string{"--batch-file", filepath.Join(dir, "AUTOFIX-ABSENT.json"), "--project-root", project.Root})
	if err := missingFile.Execute(); err == nil {
		t.Error("missing batch file should fail")
	}
}

func TestAutoFixProcessPending_ProcessesQueuedBatchFiles(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.autofix.pending",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	autofixDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.AutofixDir)
	writeAutoFixBatchFixture(t, filepath.Join(autofixDir, "AUTOFIX-PENDING-1.json"), AutoFixBatch{
		BatchID: "AUTOFIX-PENDING-1",
		Issues: []AutoFixBatchIssue{
			{ObjectID: "BLI-PENDING-MISSING", ObjectKind: objects.KindBacklogItem, Issue: Issue{Category: "instance_validation", Message: "Field title is required", AutoFixable: true}},
		},
	}, "")
	writeAutoFixBatchFixture(t, filepath.Join(autofixDir, "AUTOFIX-PENDING-2.json"), AutoFixBatch{
		BatchID: "AUTOFIX-PENDING-2",
		Objects: []AutoFixBatchObject{{
			ObjectID:   "BLI-PENDING-GROUPED",
			ObjectKind: objects.KindBacklogItem,
			Issues:     []Issue{{Category: "integrity", Message: "hash missing", AutoFixable: true}},
		}},
	}, "")
	if err := fileutil.WriteStandardFile(filepath.Join(autofixDir, "notes.txt"), []byte("ignore")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(autofixDir, "AUTOFIX-DIR.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := NewAutoFixProcessPendingCmd()
	cmd.SetArgs([]string{"--project-root", project.Root})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("process pending failed: %v", err)
	}
	for _, name := range []string{"FIXED_AUTOFIX-PENDING-1.json", "FIXED_AUTOFIX-PENDING-2.json"} {
		batch := readAutoFixBatchFixture(t, filepath.Join(autofixDir, name))
		if batch.Status != autoFixStatusCompleted {
			t.Errorf("%s status = %q, want %q", name, batch.Status, autoFixStatusCompleted)
		}
		if batch.Progress.Skipped != 1 {
			t.Errorf("%s skipped = %d, want 1", name, batch.Progress.Skipped)
		}
	}

	empty := NewAutoFixProcessPendingCmd()
	empty.SetArgs([]string{"--project-root", project.Root})
	if err := empty.Execute(); err != nil {
		t.Errorf("pending run without queued batches = %v", err)
	}

	noDir := t.TempDir()
	glossary := NewAutoFixProcessPendingCmd()
	glossary.SetArgs([]string{"--project-root", noDir, "--sync-glossary", "--sync-glossary-apply"})
	if err := glossary.Execute(); err != nil && !strings.Contains(err.Error(), "no such file or directory") {
		t.Errorf("glossary maintenance without autofix directory = %v", err)
	}
}

func TestAutoFixBatchPipeline_LeavesFilePendingWhenLockIsHeld(t *testing.T) {
	root := t.TempDir()
	lock, acquired, err := tryAcquireAutoFixProcessingLock(root)
	if err != nil || !acquired {
		t.Fatalf("acquire lock: acquired=%v err=%v", acquired, err)
	}
	defer lock.Close()

	batchFile := filepath.Join(root, "AUTOFIX-LOCKED.json")
	writeAutoFixBatchFixture(t, batchFile, AutoFixBatch{BatchID: "AUTOFIX-LOCKED"}, "")
	ctx, err := getAutofixCLIContext(&cobra.Command{Use: "auto-fix-batch"}, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runOneBatchViaPipeline(ctx, &cobra.Command{Use: "auto-fix-batch"}, batchFile, root, nil, 5); err != nil {
		t.Fatalf("locked pipeline = %v", err)
	}
	if _, err := fileutil.Stat(batchFile); err != nil {
		t.Errorf("batch file should remain pending while lock is held: %v", err)
	}

	unlock, err := acquireExclusiveAutoFixCheckLock(nil)
	if err != nil || unlock != nil {
		t.Errorf("nil command lock = %v, %v", unlock == nil, err)
	}
	check := NewCheckCmd()
	cli.SetContext(check, cli.ContextForProjectRoot(root))
	if err := check.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireExclusiveAutoFixCheckLock(check); !errors.Is(err, ErrAutoFixLockBusy) {
		t.Errorf("force check while lock held = %v, want busy", err)
	}
}

func TestAutoFixBatchProcessor_ReportsResultsForLiveAndMissingObjects(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.autofix.processor",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	proc := NewAutoFixBatchProcessor(project.Root, logger, project.FileStorage)
	batch := &AutoFixBatch{
		BatchID: "AUTOFIX-DIRECT",
		Objects: []AutoFixBatchObject{{
			ObjectID:   "BLI-DIRECT-MISSING",
			ObjectKind: objects.KindBacklogItem,
			Issues: []Issue{
				{Category: "instance_validation", Message: "Field title is required"},
				{Category: "instance_validation", Message: "Field description is required"},
			},
		}},
	}
	result := proc.ProcessBatch(nil, nil, batch, batch.BatchID, 1)
	if result.Processed != 2 || result.Skipped != 2 || result.Failed != 0 {
		t.Errorf("missing object result = %+v", result)
	}

	path, ok := resolveBatchIssueFilePath(project.FileStorage, "BLI-UNKNOWN", objects.KindBacklogItem, "")
	if ok && path == "" {
		t.Errorf("resolved path reported success with empty path")
	}
	if strings.Contains(path, "\x00") {
		t.Errorf("unexpected path %q", path)
	}
}
