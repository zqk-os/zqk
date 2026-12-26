package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave2MockChunkTx struct {
	storage.ObjectStorageProvider
	commitErr error
	rolled    bool
}

func (m *wave2MockChunkTx) Commit(_ context.Context) error { return m.commitErr }
func (m *wave2MockChunkTx) Rollback(_ context.Context) error {
	m.rolled = true
	return nil
}

func TestWave2SystemBatchH_RepairYAMLAndRepairCASPipelines(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := &cobra.Command{Use: "repair"}
	bindWave2SystemCmd(cmd, root, "table")
	evLogger := logging.NewEventLogger(context.Background())

	if err := RunRepairYAMLViaPipeline(nil, root, "", "", "", true, evLogger); err == nil {
		t.Fatal("expected nil cmd error")
	}
	if err := RunRepairYAMLViaPipeline(cmd, "", "", "", "", true, evLogger); err == nil {
		t.Fatal("expected empty root error")
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, "", "", "", true, evLogger); err == nil {
		t.Fatal("expected must specify --file or --id error")
	}
	validFile := filepath.Join(root, "valid.yaml")
	if err := fileutil.WriteFile(validFile, []byte("id: G-1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write valid.yaml: %v", err)
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, validFile, "", objects.KindGoal, false, evLogger); err != nil {
		t.Fatalf("RunRepairYAMLViaPipeline valid yaml: %v", err)
	}
	brokenFile := filepath.Join(root, "broken.yaml")
	if err := fileutil.WriteFile(brokenFile, []byte("id: G-2\n\tbroken: [\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write broken.yaml: %v", err)
	}
	if err := RunRepairYAMLViaPipeline(cmd, root, brokenFile, "", objects.KindGoal, true, evLogger); err != nil {
		t.Fatalf("RunRepairYAMLViaPipeline broken dry-run: %v", err)
	}

	if err := RunRepairCASCorruptionViaPipeline(nil, root, "", true, "", false, false, evLogger); err == nil {
		t.Fatal("expected nil cmd error")
	}
	if err := RunRepairCASCorruptionViaPipeline(cmd, "", "", true, "", false, false, evLogger); err == nil {
		t.Fatal("expected empty root error")
	}
	tsv := filepath.Join(root, "cas.tsv")
	rowContent := "object_kind\tobject_id\tfile_path\tmessage\ngoal\tG-99\t" + validFile + "\tmismatch\n"
	if err := fileutil.WriteFile(tsv, []byte(rowContent), paths.FilePerm600); err != nil {
		t.Fatalf("write cas.tsv: %v", err)
	}
	if err := RunRepairCASCorruptionViaPipeline(cmd, root, tsv, true, filepath.Join(root, "q"), false, false, evLogger); err != nil {
		t.Fatalf("RunRepairCASCorruptionViaPipeline dry-run: %v", err)
	}
	fixed, skipped, failed := executeRepairCASCorruptionCore(context.Background(), root, []casCorruptionTSVRow{
		{Kind: objects.KindGoal, ObjectID: "G-99", FilePath: filepath.Join(root, "absent.yaml")},
	}, true, filepath.Join(root, "q"), evLogger)
	if fixed+skipped+failed != 1 {
		t.Fatalf("expected 1 row processed, got %d/%d/%d", fixed, skipped, failed)
	}
}

func TestWave2SystemBatchH_CheckObjectHelpersAndBatchCommitHelpers(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	logger := logging.GetLoggerFromProfile("system")
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().Bool("verbose", true, "")
	bindWave2SystemCmd(cmd, root, "table")

	objFile := filepath.Join(root, "pol.yaml")
	if err := fileutil.WriteFile(objFile, []byte("id: POL-DEBUG-001\nkind: policy\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write pol.yaml: %v", err)
	}
	checkCtx := &CheckObjectContext{
		Cmd:           cmd,
		Obj:           &parser.ParsedObject{ID: "POL-DEBUG-001", Properties: map[string]any{"id": "POL-DEBUG-001"}},
		FilePath:      objFile,
		Kind:          objects.KindAuditEvent,
		Content:       []byte("id: POL-DEBUG-001\nkind: policy\nbody: hi\n"),
		Logger:        logger,
		IsDebugObject: true,
	}
	if data, err := readLatestContent(checkCtx); err != nil || len(data) == 0 {
		t.Fatalf("readLatestContent: err=%v len=%d", err, len(data))
	}
	parsed := parseObjectContent(checkCtx, []byte("id: POL-DEBUG-001\nkind: policy\nbody: fresh\n"))
	if parsed["body"] != "fresh" {
		t.Fatalf("parseObjectContent fresh: %v", parsed)
	}
	fallback := parseObjectContent(checkCtx, []byte(":::bad\n["))
	if fallback["id"] != "POL-DEBUG-001" {
		t.Fatalf("parseObjectContent fallback: %v", fallback)
	}
	checkCtx.Content = nil
	if got := parseObjectContent(checkCtx, nil); got["id"] != "POL-DEBUG-001" {
		t.Fatalf("parseObjectContent nil content: %v", got)
	}
	logValidationPhaseStart(checkCtx, "integrity")
	logValidationPhaseStart(checkCtx, "other")

	res := &ProcessBatchResult{
		Processed: 2,
		Fixed:     1,
		Failed:    0,
		Trace:     []AutoFixIssueTrace{{Status: autoFixTraceStatusFixedPersisted, Persisted: true}},
	}
	okTx := &wave2MockChunkTx{}
	commitAutoFixChunk(context.Background(), okTx, "BATCH-1", 0, 1, 1, 0, 0, logger, res)
	failTx := &wave2MockChunkTx{commitErr: errors.New("commit boom")}
	commitAutoFixChunk(context.Background(), failTx, "BATCH-1", 0, 1, 1, 0, 0, logger, res)
	if !failTx.rolled || res.Failed != 1 || res.Trace[0].Status != autoFixTraceStatusChunkRolledBack {
		t.Fatalf("commitAutoFixChunk rollback mismatch: rolled=%v res=%+v", failTx.rolled, res)
	}
	if msg := autofixChunkCommitLogMessage(0, 2); !strings.Contains(msg, "skipped") {
		t.Fatalf("autofixChunkCommitLogMessage: %q", msg)
	}
	if p, ok := resolveBatchIssueFilePath(nil, "G-1", objects.KindGoal, objFile); !ok || p != objFile {
		t.Fatalf("resolveBatchIssueFilePath: p=%q ok=%v", p, ok)
	}
	if err := renameBatchFileAfterProcessing(filepath.Join(root, "absent.json"), true); err != nil {
		t.Fatalf("renameBatchFileAfterProcessing missing: %v", err)
	}
	createBatchAuditEvent(context.Background(), root, "BATCH-1", res, 0, &systemWave2FuncStorage{})
	markAllInternalObjectsAsRecentlyUpdated(cli.ContextForProjectRoot(root))
	markRecentlyCreatedObjects(cli.ContextForProjectRoot(root), objects.KindGoal, "G-1")
}

func TestWave2SystemBatchH_OutputHelpersPendingPruneAndAuditCAS(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("auto-fix-scheduler", true, "")
	cmd.Flags().String("delimiter", "\\t", "")
	cmd.Flags().String("ids-from-file", "", "")
	cmd.Flags().Int("layer", 1, "")
	out := bindWave2SystemCmd(cmd, root, "ids")

	manyIssues := make([]Issue, 12)
	for i := range manyIssues {
		manyIssues[i] = Issue{Category: "integrity", Message: "missing hash", AutoFixable: true}
	}
	if resolveEffectiveAutoFix(cmd, []CheckResult{{ObjectID: "G-1", Issues: manyIssues}}) {
		t.Fatal("expected resolveEffectiveAutoFix=false when >=10 batchable issues")
	}
	if checkIntFlag(cmd, "layer") != 1 || checkStringFlag(cmd, "delimiter") != "\\t" || !checkBoolFlag(cmd, "auto-fix") {
		t.Fatal("check*Flag helpers mismatch")
	}
	if err := outputResultsIDs(cmd, []CheckResult{{ObjectID: "G-1"}, {ObjectID: "G-2"}}); err != nil || !strings.Contains(out.String(), "G-1\tG-2") {
		t.Fatalf("outputResultsIDs: err=%v out=%q", err, out.String())
	}

	autofixDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(autofixDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir autofixDir: %v", err)
	}
	batchDel := filepath.Join(autofixDir, "AUTOFIX-1.json")
	batchRewrite := filepath.Join(autofixDir, "AUTOFIX-2.json")
	if err := fileutil.WriteFile(batchDel, []byte(`{"batch_id":"1","objects":[{"object_id":"G-PRUNE"}]}`), paths.FilePerm600); err != nil {
		t.Fatalf("write batchDel: %v", err)
	}
	if err := fileutil.WriteFile(batchRewrite, []byte(`{"batch_id":"2","objects":[{"object_id":"G-PRUNE"},{"object_id":"G-KEEP"}],"issues":[{"object_id":"G-PRUNE"}]}`), paths.FilePerm600); err != nil {
		t.Fatalf("write batchRewrite: %v", err)
	}
	rewritten, deleted := PrunePendingAutofixBatchesForObjectID(root, "G-PRUNE")
	if rewritten != 1 || deleted != 1 {
		t.Fatalf("PrunePendingAutofixBatchesForObjectID: rewritten=%d deleted=%d", rewritten, deleted)
	}
	EnqueueAutofixPendingPrune(root, "G-KEEP")
	if !systemCheckIsFullKernelScan(cmd) {
		t.Fatal("expected systemCheckIsFullKernelScan true")
	}
	if !isObjectKind(objects.KindGoal) || isObjectKind("not_a_kind") {
		t.Fatal("isObjectKind mismatch")
	}
	auditDir := filepath.Join(root, paths.ProjectDataDir, "process", "audit_event")
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir auditDir: %v", err)
	}
	if err := writeAuditEventWithCAS(root, auditDir, "AUD-W2-1", map[string]any{objects.FieldKeyID: "AUD-W2-1", objects.FieldKeyKind: objects.KindAuditEvent}); err != nil {
		t.Logf("writeAuditEventWithCAS returned: %v", err)
	}
}
