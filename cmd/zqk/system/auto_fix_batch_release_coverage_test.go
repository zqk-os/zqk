package system

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/spf13/cobra"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNormalizeAutoFixBatchIssues_FlattensGroupedObjects(t *testing.T) {
	if got := normalizeAutoFixBatchIssues(nil); got != nil {
		t.Errorf("nil batch = %v", got)
	}
	if got := normalizeAutoFixBatchIssues(&AutoFixBatch{}); got != nil {
		t.Errorf("empty batch = %v", got)
	}
	legacy := []AutoFixBatchIssue{{ObjectID: "BLI-1", Issue: Issue{Message: "legacy"}}}
	if got := normalizeAutoFixBatchIssues(&AutoFixBatch{Issues: legacy, Objects: []AutoFixBatchObject{{ObjectID: "BLI-2"}}}); !reflect.DeepEqual(got, legacy) {
		t.Errorf("legacy issues = %#v", got)
	}
	grouped := &AutoFixBatch{Objects: []AutoFixBatchObject{
		{ObjectID: "BLI-1", ObjectKind: "backlog_item", FilePath: "a.yaml", Issues: []Issue{{Message: "one"}, {Message: "two"}}},
		{ObjectID: "BLI-2", ObjectKind: "backlog_item", FilePath: "b.yaml", Issues: []Issue{{Message: "three"}}},
	}}
	got := normalizeAutoFixBatchIssues(grouped)
	if len(got) != 3 {
		t.Fatalf("grouped issues = %#v", got)
	}
	if got[1].ObjectID != "BLI-1" || got[1].FilePath != "a.yaml" || got[1].Issue.Message != "two" || got[2].ObjectID != "BLI-2" || got[2].ObjectKind != "backlog_item" {
		t.Errorf("grouped issues = %#v", got)
	}
}

func TestRenameBatchFileAfterProcessing_AddsStatusPrefix(t *testing.T) {
	dir := t.TempDir()
	if err := renameBatchFileAfterProcessing(filepath.Join(dir, "missing.json"), true); err != nil {
		t.Errorf("missing batch file = %v", err)
	}

	success := filepath.Join(dir, "AUTOFIX-1.json")
	if err := fileutil.WriteStandardFile(success, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := renameBatchFileAfterProcessing(success, true); err != nil {
		t.Fatalf("rename success: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(dir, "FIXED_AUTOFIX-1.json")); err != nil {
		t.Errorf("successful batch was not renamed with FIXED_: %v", err)
	}

	failed := filepath.Join(dir, "AUTOFIX-2.json")
	if err := fileutil.WriteStandardFile(failed, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := renameBatchFileAfterProcessing(failed, false); err != nil {
		t.Fatalf("rename failure: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(dir, "PROCESSED_AUTOFIX-2.json")); err != nil {
		t.Errorf("failed batch was not renamed with PROCESSED_: %v", err)
	}

	for _, name := range []string{"FIXED_AUTOFIX-3.json", "PROCESSED_AUTOFIX-4.json"} {
		path := filepath.Join(dir, name)
		if err := fileutil.WriteStandardFile(path, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if err := renameBatchFileAfterProcessing(path, true); err != nil {
			t.Errorf("rename %s: %v", name, err)
		}
		if _, err := fileutil.Stat(path); err != nil {
			t.Errorf("already renamed file %s moved: %v", name, err)
		}
	}
}

func TestAutoFixBatchHelpers_ResolvePathsAndLogMessages(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "BLI-1.yaml")
	if err := fileutil.WriteStandardFile(existing, []byte("id: BLI-1\n")); err != nil {
		t.Fatal(err)
	}
	if path, ok := resolveBatchIssueFilePath(nil, "BLI-1", "backlog_item", existing); !ok || path != existing {
		t.Errorf("existing stored path = %q, %v", path, ok)
	}
	stale := filepath.Join(dir, "stale.yaml")
	if path, ok := resolveBatchIssueFilePath(nil, "BLI-404", "backlog_item", stale); ok || path != stale {
		t.Errorf("stale stored path = %q, %v", path, ok)
	}

	if got := autofixChunkCommitLogMessage(0, 2); got != "Autofix chunk committed (skipped = no fix applied: already fixed or not applicable)" {
		t.Errorf("skipped chunk message = %q", got)
	}
	if got := autofixChunkCommitLogMessage(1, 2); got != "Autofix chunk committed" {
		t.Errorf("fixed chunk message = %q", got)
	}

	invalidateStaleCachesForMissingObject(nil, nil, "")
	invalidateStaleCachesForMissingObject(nil, nil, "BLI-1")

	emitBatchStartEvent("AUTOFIX-EVT", 3)
	emitBatchProgressEvent("AUTOFIX-EVT", 2, 1, 0, 3)
	emitBatchCompleteEvent("AUTOFIX-EVT", &ProcessBatchResult{Processed: 3, Fixed: 2, Failed: 1}, time.Second)

	if cmd := NewAutoFixBatchCmd(); cmd == nil || cmd.Name() == "" {
		t.Error("auto-fix batch command is missing")
	}
	if cmd := NewAutoFixProcessPendingCmd(); cmd == nil || cmd.Name() == "" {
		t.Error("auto-fix process pending command is missing")
	}
	ctx, err := getAutofixCLIContext(&cobra.Command{Use: "auto-fix"}, dir)
	if err != nil {
		t.Fatalf("getAutofixCLIContext: %v", err)
	}
	if ctx == nil {
		t.Fatal("autofix CLI context is nil")
	}
}
