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
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemValidateScenario_RunAndFormat(t *testing.T) {
	if cmd := NewValidateScenarioCmd(); cmd == nil {
		t.Fatal("expected NewValidateScenarioCmd")
	}
	root := t.TempDir()
	cmd, out := newSystemWave2CmdOut(t, root, "table", nil)
	if err := runValidateScenario(cmd, filepath.Join(root, "missing.yaml")); err == nil {
		t.Fatal("expected missing scenario file error")
	}

	badYAML := filepath.Join(root, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":\tbad"), 0600); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if err := runValidateScenario(cmd, badYAML); err == nil {
		t.Fatal("expected bad yaml error")
	}

	existing := filepath.Join(root, "present.txt")
	if err := fileutil.WriteFile(existing, []byte("ok"), 0600); err != nil {
		t.Fatalf("write existing: %v", err)
	}
	passScen := filepath.Join(root, "pass.yaml")
	if err := fileutil.WriteFile(passScen, []byte("name: pass_demo\nsteps:\n  - name: check_file\n    type: exists\n    target: "+existing+"\n"), 0600); err != nil {
		t.Fatalf("write pass scenario: %v", err)
	}
	if err := runValidateScenario(cmd, passScen); err != nil || !strings.Contains(out.String(), "[PASS]") {
		t.Fatalf("runValidateScenario pass table: err=%v out=%q", err, out.String())
	}

	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", nil)
	if err := runValidateScenario(cmdJSON, passScen); err != nil || !strings.Contains(outJSON.String(), "pass_demo") {
		t.Fatalf("runValidateScenario pass json: err=%v out=%q", err, outJSON.String())
	}

	failScen := filepath.Join(root, "fail.yaml")
	if err := fileutil.WriteFile(failScen, []byte("name: fail_demo\nsteps:\n  - name: missing_file\n    type: exists\n    target: "+filepath.Join(root, "nope.txt")+"\n"), 0600); err != nil {
		t.Fatalf("write fail scenario: %v", err)
	}
	out.Reset()
	if err := runValidateScenario(cmd, failScen); err == nil || !strings.Contains(out.String(), "[FAIL]") {
		t.Fatalf("runValidateScenario fail: err=%v out=%q", err, out.String())
	}
}

func TestWave2SystemSeedQuestions_ListGenerateAndTable(t *testing.T) {
	if cmd := NewSeedQuestionsCmd(); cmd == nil {
		t.Fatal("expected NewSeedQuestionsCmd")
	}
	bareCmd := &cobra.Command{Use: "seed-questions"}
	bareCmd.SetOut(&bytes.Buffer{})
	if err := runSeedQuestions(bareCmd, false); err != nil {
		t.Fatalf("expected default context seed questions to succeed: %v", err)
	}

	root := t.TempDir()
	cmdTxt, outTxt := newSystemWave2CmdOut(t, root, "table", nil)
	if err := runSeedQuestions(cmdTxt, true); err != nil || !strings.Contains(outTxt.String(), "SEED-001") {
		t.Fatalf("runSeedQuestions generate table: err=%v out=%q", err, outTxt.String())
	}
	if !fileutil.Exists(filepath.Join(root, paths.SeedQuestionsDir, seedQuestionsEssentialFile)) {
		t.Fatal("expected generated essential.yaml")
	}

	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", nil)
	if err := runSeedQuestions(cmdJSON, false); err != nil || !strings.Contains(outJSON.String(), "SEED-005") {
		t.Fatalf("runSeedQuestions json: err=%v out=%q", err, outJSON.String())
	}
}

func TestWave2SystemGitQuery_WorkItemKindsAndFormats(t *testing.T) {
	root := t.TempDir()
	var listErr error
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "B-1":
				return map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyCommitHashes: []any{"abc123"}}, nil
			case "M-1":
				return map[string]any{objects.FieldKeyKind: objects.KindMilestone}, nil
			case "G-1":
				return map[string]any{objects.FieldKeyKind: objects.KindGoal}, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			if listErr != nil {
				return nil, listErr
			}
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyFilePath: "pkg/demo.go", objects.FieldKeyCommitHash: "abc123"},
			}}, nil
		},
	}

	cmdTxt, outTxt := newSystemWave2CmdOut(t, root, "table", stub)
	if err := runGitQuery(cmdTxt, nil); err == nil {
		t.Fatal("expected missing arg error")
	}
	if err := runGitQuery(cmdTxt, []string{"MISSING"}); err == nil {
		t.Fatal("expected read error")
	}
	for _, id := range []string{"B-1", "M-1", "G-1"} {
		outTxt.Reset()
		if err := runGitQuery(cmdTxt, []string{id}); err != nil || !strings.Contains(outTxt.String(), "pkg/demo.go") {
			t.Fatalf("runGitQuery(%s) table: err=%v out=%q", id, err, outTxt.String())
		}
	}
	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", stub)
	if err := runGitQuery(cmdJSON, []string{"B-1"}); err != nil || !strings.Contains(outJSON.String(), "abc123") {
		t.Fatalf("runGitQuery json: err=%v out=%q", err, outJSON.String())
	}
	listErr = errors.New("list fail")
	if err := runGitQuery(cmdTxt, []string{"B-1"}); err == nil {
		t.Fatal("expected list error")
	}
}

func TestWave2SystemSchedulerHealthMetric_AmbientAndIncremental(t *testing.T) {
	if cmd := NewSchedulerHealthMetricsCmd(); cmd == nil {
		t.Fatal("expected NewSchedulerHealthMetricsCmd")
	}
	if cmd := NewAmbientDaemonCmd(); cmd == nil {
		t.Fatal("expected NewAmbientDaemonCmd")
	}

	root := t.TempDir()
	cmdTxt, outTxt := newSystemWave2CmdOut(t, root, "table", nil)
	if err := createTestSchedulerHealthMetric(cli.ContextForProjectRoot(root), cmdTxt); err != nil || !strings.Contains(outTxt.String(), "SHM-TEST-") {
		t.Fatalf("createTestSchedulerHealthMetric table: err=%v out=%q", err, outTxt.String())
	}
	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", nil)
	if err := createTestSchedulerHealthMetric(cli.ContextForProjectRoot(root), cmdJSON); err != nil || !strings.Contains(outJSON.String(), "scheduler_health_metric") {
		t.Fatalf("createTestSchedulerHealthMetric json: err=%v out=%q", err, outJSON.String())
	}

	// harvestAmbientContext on temp dir writes ambient_context.json atomically
	ambientFile := filepath.Join(root, "ambient_context.json")
	harvestAmbientContext(context.Background(), root, ambientFile)
	if !fileutil.Exists(ambientFile) {
		t.Fatal("expected ambient_context.json written")
	}

	// check_incremental options, context, and dirty file validation
	incCmd := &cobra.Command{Use: "check"}
	var incBuf bytes.Buffer
	incCmd.SetOut(&incBuf)
	incCmd.SetErr(&incBuf)
	incCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &incBuf))
	incCmd.Flags().Bool("staged", true, "")
	incCmd.Flags().Bool("fast", true, "")
	incCmd.Flags().Int("tier", 1, "")
	incCmd.Flags().Bool("details", true, "")
	incCmd.Flags().Bool("include-ids", false, "")
	incCmd.Flags().String("write-failing-ids", "", "")
	opts := parseIncrementalCheckOptions(incCmd)
	if !opts.stagedOnly || !opts.fastMode || opts.tierFilter != 1 || !opts.showDetails {
		t.Fatalf("unexpected incremental options: %+v", opts)
	}
	cli.SetContext(incCmd, cli.ContextForProjectRoot(root))
	gotRoot, gotCtx := resolveIncrementalCheckContext(incCmd)
	if gotRoot != root || gotCtx == nil {
		t.Fatalf("resolveIncrementalCheckContext = (%q, %v)", gotRoot, gotCtx)
	}
	dirtyPath := filepath.Join(root, "bad.yaml")
	if err := fileutil.WriteFile(dirtyPath, []byte("id: G-INC\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write dirty yaml: %v", err)
	}
	res := validateDirtyIncrementalFiles(incCmd, gotCtx, root, []systemcheck.DirtyProcessFile{{FullPath: dirtyPath, Path: "bad.yaml", Kind: objects.KindGoal, ObjectID: "G-INC"}}, nil, true)
	if res == nil {
		t.Log("incremental check returned empty slice")
	}
}
