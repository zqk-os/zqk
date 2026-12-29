package system

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan361G02AutoFixIssuesPipelineStages_DefensiveBranches(t *testing.T) {
	issues := []Issue{{Message: "title required"}}
	ingest := autoFixIssuesIngestStage(issues)
	out, err := ingest(&pipeline.Context{}, "not-a-payload")
	if err != nil {
		t.Fatalf("ingest fallback: %v", err)
	}
	payload, ok := out.(*autoFixIssuesPipelinePayload)
	if !ok || payload == nil {
		t.Fatalf("ingest must allocate a payload, got %T", out)
	}

	normOut, err := autoFixIssuesNormalizeStage(issues)(&pipeline.Context{}, payload)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if normOut != payload {
		t.Fatal("normalize must return the same payload")
	}

	root := plan361G02Project(t)
	cmd := plan361G02Cmd()
	cmd.Flags().Bool("auto-fix", false, "")
	cmd.Flags().Bool("force", false, "")
	commit := autoFixIssuesCommitStage(plan361G02Ctx(root), cmd, plan361G02Obj("CRIT-PIPE-1", "criteria"), "x.yaml", "criteria", issues, nil, nil, nil, nil)
	if _, err := commit(&pipeline.Context{}, "bad"); err == nil || !strings.Contains(err.Error(), "COMMIT expected") {
		t.Fatalf("commit must reject the wrong payload, err=%v", err)
	}
	committed, err := commit(&pipeline.Context{}, payload)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	got, ok := committed.(*autoFixIssuesPipelinePayload)
	if !ok {
		t.Fatalf("commit payload type %T", committed)
	}
	if len(got.fixed) != 0 {
		t.Fatalf("auto-fix disabled must fix nothing, got %v", got.fixed)
	}

	finalOut, err := autoFixIssuesFinalizeStage()(&pipeline.Context{}, got)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if finalOut != got {
		t.Fatal("finalize must return the commit payload")
	}
}

func TestPlan361G02RunAutoFixIssuesViaPipeline_CanceledContextAndSuccess(t *testing.T) {
	root := plan361G02Project(t)
	cliCtx := plan361G02Ctx(root)
	obj := plan361G02Obj("CRIT-PIPE-2", "criteria")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := plan361G02Cmd()
	cmd.SetContext(canceled)
	cmd.Flags().Bool("auto-fix", false, "")
	cmd.Flags().Bool("force", false, "")
	if _, err := RunAutoFixIssuesViaPipeline(cliCtx, cmd, obj, "x.yaml", "criteria", nil, nil, nil, nil, nil); err == nil {
		t.Fatal("canceled command context must fail the pipeline")
	}

	live := plan361G02Cmd()
	live.Flags().Bool("auto-fix", false, "")
	live.Flags().Bool("force", false, "")
	fixed, err := RunAutoFixIssuesViaPipeline(cliCtx, live, obj, "x.yaml", "criteria", []Issue{{Message: "noop"}}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("live pipeline: %v", err)
	}
	if len(fixed) != 0 {
		t.Fatalf("disabled auto-fix must return no fixes, got %v", fixed)
	}
}

func TestPlan361G02PrunePendingAutofixBatches_SkipAndRewritePaths(t *testing.T) {
	if rewritten, deleted := PrunePendingAutofixBatchesForObjectID("", "QUE-1"); rewritten != 0 || deleted != 0 {
		t.Fatalf("empty root must no-op, rewritten=%d deleted=%d", rewritten, deleted)
	}

	root := t.TempDir()
	if rewritten, deleted := PrunePendingAutofixBatchesForObjectID(root, "QUE-1"); rewritten != 0 || deleted != 0 {
		t.Fatalf("missing autofix dir must no-op, rewritten=%d deleted=%d", rewritten, deleted)
	}

	autofixDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(autofixDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(autofixDir, "nested"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	plan361G02Write(t, filepath.Join(autofixDir, "notes.txt"), "QUE-KEEP")
	plan361G02Write(t, filepath.Join(autofixDir, "AUTOFIX-bad.json"), "{QUE-DROP")
	plan361G02Write(t, filepath.Join(autofixDir, "AUTOFIX-other.json"), `{"batch_id":"other","issues":[{"object_id":"QUE-OTHER","issue":{"message":"x"}}]}`)
	plan361G02Write(t, filepath.Join(autofixDir, "AUTOFIX-issues.json"), `{
  "batch_id": "issues",
  "issues": [
    {"object_id": "QUE-DROP", "issue": {"message": "drop"}},
    {"object_id": "QUE-KEEP", "issue": {"message": "keep"}}
  ]
}`)

	rewritten, deleted := PrunePendingAutofixBatchesForObjectID(root, "QUE-DROP")
	if rewritten != 1 || deleted != 0 {
		t.Fatalf("issue prune rewritten=%d deleted=%d want 1,0", rewritten, deleted)
	}
	data, err := fileutil.ReadFile(filepath.Join(autofixDir, "AUTOFIX-issues.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "QUE-DROP") || !strings.Contains(string(data), "QUE-KEEP") {
		t.Fatalf("rewritten batch = %s", data)
	}

	if systemCheckIsFullKernelScan(nil) {
		t.Fatal("nil command is not a full scan")
	}
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().String("ids-from-file", "", "")
	if err := cmd.ParseFlags(nil); err != nil {
		t.Fatal(err)
	}
	if !systemCheckIsFullKernelScan(cmd) {
		t.Fatal("check with no args must be a full scan")
	}
}

func TestPlan361G02IssueStillApplies_BoundaryPredicates(t *testing.T) {
	if issueStillAppliesToObject("question", nil, Issue{Message: "anything"}) {
		t.Fatal("nil props must fail closed as not applying")
	}

	lifecycle := Issue{Category: objects.KindLifecycle, Message: "status drift"}
	if !issueStillAppliesToObject("question", map[string]any{}, lifecycle) {
		t.Fatal("empty status must keep a lifecycle issue live")
	}

	if !issueStillAppliesToObject("priority_plan", map[string]any{}, Issue{Message: "reference cannot be empty"}) {
		t.Fatal("empty-ref message without a field prefix must stay live")
	}
	if !issueStillAppliesToObject("question", map[string]any{}, Issue{Message: "is required"}) {
		t.Fatal("required message without a field must stay live")
	}
	if fieldNameFromRequiredMessage("title is required") != "" {
		t.Fatal("required parser needs the Field prefix")
	}
	if fieldNameFromRequiredMessage("Field title") != "" {
		t.Fatal("required parser needs a trailing token")
	}
	if fieldNamePrefixFromIssueMessage("") != "" || fieldNamePrefixFromIssueMessage("two words: x") != "" {
		t.Fatal("field prefix must reject empty or spaced heads")
	}

	if !issueStillAppliesToObject("backlog_item", map[string]any{}, Issue{Message: "Referenced object does not exist"}) {
		t.Fatal("unparseable missing-ref message must stay live")
	}

	enum := Issue{Message: "status: Field status must be one of: active, inactive"}
	if !issueStillAppliesToObject("organization", map[string]any{}, enum) {
		t.Fatal("missing enum value must stay live")
	}
	if issueStillAppliesToObject("organization", map[string]any{"status": "inactive"}, enum) {
		t.Fatal("allowed enum value must be stale")
	}

	if propertyIsEmptyOrMissing(map[string]any{"tags": []any{}}, "tags") != true {
		t.Fatal("empty []any must count as missing")
	}
	if propertyIsEmptyOrMissing(map[string]any{"tags": []string{}}, "tags") != true {
		t.Fatal("empty []string must count as missing")
	}
	if propertyIsEmptyOrMissing(map[string]any{"n": 3}, "n") {
		t.Fatal("non-empty non-string values must not count as missing")
	}

	if !propertyStillReferences(map[string]any{"refs": []string{"A", "B"}}, "refs", "B") {
		t.Fatal("[]string refs must match")
	}
	if !propertyStillReferences(map[string]any{"refs": []any{"A", "B"}}, "refs", "A") {
		t.Fatal("[]any refs must match")
	}
	if propertyStillReferences(map[string]any{"refs": []any{1}}, "refs", "A") {
		t.Fatal("non-string slice items must not match")
	}

	if indexFoldASCII("abc", "") != 0 {
		t.Fatal("empty needle matches at 0")
	}
	if indexFoldASCII("ab", "abcd") != -1 {
		t.Fatal("needle longer than haystack must miss")
	}
	if parseMustBeOneOfValues("no enum here") != nil {
		t.Fatal("message without must-be-one-of must return nil")
	}
	if parseMustBeOneOfValues("must be one of: ") != nil {
		t.Fatal("empty enum list must return nil")
	}

	live, stale := filterStaleAutoFixBatchIssues("question", map[string]any{objects.FieldKeyTitle: "ok"}, []AutoFixBatchIssue{
		{Issue: Issue{Message: "unrelated finding"}},
	})
	if len(live) != 1 || len(stale) != 0 {
		t.Fatalf("unknown issues stay live, live=%d stale=%d", len(live), len(stale))
	}
}

func TestPlan361G02CanSkipAutofixRun_RemainingGates(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("auto-fix-scheduler", false, "")
	cmd.Flags().Bool("skip-if-locked", false, "")
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().Bool("clear-cache", false, "")
	cmd.Flags().Bool("refresh-cache", false, "")
	if canSkipAutofixRun(cmd, nil) {
		t.Fatal("interactive auto-fix must not skip")
	}

	plan361G02IsolateUnresolvedRoot(t)
	sched := &cobra.Command{}
	sched.Flags().Bool("auto-fix", true, "")
	sched.Flags().Bool("auto-fix-scheduler", true, "")
	sched.Flags().Bool("skip-if-locked", false, "")
	sched.Flags().Bool("force", false, "")
	sched.Flags().Bool("clear-cache", false, "")
	sched.Flags().Bool("refresh-cache", false, "")
	if canSkipAutofixRun(sched, []string{"all"}) {
		t.Fatal("unresolved project root must not skip")
	}

	tempRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), tempRoot)
	if err := fileutil.MkdirAll(filepath.Join(tempRoot, paths.ProjectDataDir, paths.CacheDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	cache := validation.SharedValidationStateCache(tempRoot)
	if cache == nil {
		t.Fatal("shared cache must exist for a temp root")
	}
	if canSkipAutofixRun(sched, nil) {
		t.Fatal("empty validation cache must not skip")
	}

	validation.ApplySharedValidationCacheMaxAge(tempRoot, time.Hour)
	cache.Set(&validation.ValidationState{
		ObjectID:      "GOAL-STALE",
		ObjectKind:    "goal",
		LastValidated: time.Now().Add(-48 * time.Hour),
	})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	if canSkipAutofixRun(sched, nil) {
		t.Fatal("stale validation cache must not skip")
	}

	cache.Set(&validation.ValidationState{
		ObjectID:      "GOAL-FRESH",
		ObjectKind:    "goal",
		LastValidated: time.Now(),
	})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	walDir := filepath.Join(tempRoot, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.MkdirAll(walDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	walPath := filepath.Join(walDir, "lifecycle_events.wal")
	if err := fileutil.WriteFile(walPath, []byte("event"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if canSkipAutofixRun(sched, nil) {
		t.Fatal("WAL newer than the cache must not skip")
	}
}
