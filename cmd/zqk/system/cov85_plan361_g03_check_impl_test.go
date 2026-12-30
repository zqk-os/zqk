package system

import (
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func plan361G03AwaitProcess(t *testing.T, ctx pkgctx.ProcessableContext) *pkgctx.ProcessingResult {
	t.Helper()
	res := <-pkgctx.ProcessContext(ctx)
	if res == nil {
		t.Fatal("nil processing result")
	}
	return res
}

func TestPlan361G03CheckImpl_ListenerBranches(t *testing.T) {
	root := plan361G03Wave2Root(t)

	emptyInv := pkgctx.NewCacheInvalidationContext(nil, root, "empty")
	if res := plan361G03AwaitProcess(t, emptyInv); res.FinalError != nil {
		t.Fatalf("empty invalidation: %v", res.FinalError)
	}

	prev := cacheInvalidationHandler
	cacheInvalidationHandler = nil
	t.Cleanup(func() { cacheInvalidationHandler = prev })
	missing := pkgctx.NewCacheInvalidationContext([]string{"GOAL-INV-G03"}, root, "missing-handler")
	if res := plan361G03AwaitProcess(t, missing); res.FinalError == nil {
		t.Fatal("nil invalidation handler should fail")
	}
	cacheInvalidationHandler = prev

	okInv := pkgctx.NewCacheInvalidationContext([]string{"GOAL-INV-G03"}, root, "ok")
	if res := plan361G03AwaitProcess(t, okInv); res.FinalError != nil {
		t.Fatalf("invalidation: %v", res.FinalError)
	}

	emptyFresh := pkgctx.NewCacheFreshnessContext("", "reason", "update")
	if res := plan361G03AwaitProcess(t, emptyFresh); res.FinalError != nil {
		t.Fatalf("empty freshness root: %v", res.FinalError)
	}
	prevFresh := cacheFreshnessHandler
	cacheFreshnessHandler = nil
	freshMissing := pkgctx.NewCacheFreshnessContext(root, "reason", "update")
	freshRes := plan361G03AwaitProcess(t, freshMissing)
	if freshRes.Errors["cache_freshness"] == nil {
		t.Fatal("nil freshness handler should record a listener error")
	}
	cacheFreshnessHandler = prevFresh
	freshOK := pkgctx.NewCacheFreshnessContext(root, "reason", "update").WithAffectedKinds([]string{objects.KindGoal})
	if res := plan361G03AwaitProcess(t, freshOK); res.FinalError != nil {
		t.Fatalf("freshness: %v", res.FinalError)
	}

	bypass := pkgctx.NewBlockingCheckContext(root, "update", objects.KindGoal, "GOAL-1").WithBypass(true)
	if res := plan361G03AwaitProcess(t, bypass); res.FinalError != nil {
		t.Fatalf("bypass blocking check: %v", res.FinalError)
	}
	plan361G03JoinRoot(t, root)
}

func TestPlan361G03CheckImpl_BlockingCheckWithKinds(t *testing.T) {
	root := plan361G03Wave2Root(t)
	plan361G03KindFile(t, root, objects.KindGoal, "GOAL-BLOCK-G03.yaml", "id: GOAL-BLOCK-G03\nkind: goal\ntitle: Block\nstatus: originated\n")
	auditDir := getKindDirectory(root, objects.KindAuditEvent)
	if auditDir != "" {
		if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	journalDir := getKindDirectory(root, objects.KindChangeJournalEntry)
	if journalDir != "" {
		if err := fileutil.MkdirAll(journalDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}

	res := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: root})
	if res == nil {
		t.Fatal("expected blocking check result")
	}
	plan361G03JoinRoot(t, root)

	onlyAudit := newSystemWave2TempRoot(t)
	plan361G03ProcessDir(t, onlyAudit)
	if auditDir := getKindDirectory(onlyAudit, objects.KindAuditEvent); auditDir != "" {
		if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	empty := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: onlyAudit})
	if empty.HasBlockingIssues {
		t.Fatal("audit-only workspace should not report blocking issues")
	}
	plan361G03JoinRoot(t, onlyAudit)
}

func TestPlan361G03CheckImpl_KindCheckAndLegacyObjectCheck(t *testing.T) {
	root := plan361G03Wave2Root(t)
	goalPath := plan361G03KindFile(t, root, objects.KindGoal, "GOAL-KIND-G03.yaml", "id: GOAL-KIND-G03\nkind: goal\ntitle: Kind\nstatus: originated\n")

	cmd := NewCheckCmd()
	cliCtx := plan361G03BindCheckCmd(t, root, cmd)

	if _, _, err := CheckKindObjectsWithCache(cliCtx, cmd.Context(), cmd, "not_a_real_kind_g03", nil, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("unknown kind should fail")
	}

	kindDir := getKindDirectory(root, objects.KindRequirement)
	if err := fileutil.MkdirAll(filepath.Dir(kindDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(kindDir, []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	fileKindResults, _, fileKindErr := CheckKindObjectsWithCache(cliCtx, cmd.Context(), cmd, objects.KindRequirement, nil, nil, nil, nil, nil, nil)
	if fileKindErr != nil {
		t.Fatalf("kind path that is a file should scan without a hard error, got %v", fileKindErr)
	}
	if len(fileKindResults) != 0 {
		t.Fatalf("file kind path should yield no requirement results, got %d", len(fileKindResults))
	}
	if _, err := scanKindFiles(&CheckKindContext{KindDir: ""}); err == nil {
		t.Fatal("blank kind dir should fail scan")
	}

	if err := cmd.Flags().Set("refresh-cache", "true"); err != nil {
		t.Fatal(err)
	}
	if _, err := checkKindObjects(cliCtx, cmd, objects.KindGoal, []string{"GOAL-KIND-G03"}); err != nil {
		t.Fatalf("checkKindObjects refresh: %v", err)
	}

	res := initCheckSharedResources()
	obj := &parser.ParsedObject{ID: "GOAL-KIND-G03", Kind: objects.KindGoal, FilePath: goalPath}
	missing := checkObjectWithCache(cliCtx, cmd, obj, filepath.Join(root, "missing.yaml"), objects.KindGoal, res.SpecLoader, res.LifecycleLoader, res.Validator, nil, res.ObjectIDCache, res.HashRegistryCache)
	if len(missing.Issues) == 0 || missing.Issues[0].Category != "integrity" {
		t.Fatalf("missing file result = %+v", missing)
	}

	fileRegistry := getHashRegistryForFile(cmd.Context(), goalPath, objects.KindGoal, root, res.HashRegistryCache)
	same := checkObjectWithCache(cliCtx, cmd, obj, goalPath, objects.KindGoal, res.SpecLoader, res.LifecycleLoader, res.Validator, fileRegistry, res.ObjectIDCache, res.HashRegistryCache)
	if same.ObjectID != "GOAL-KIND-G03" {
		t.Fatalf("same registry check id = %q", same.ObjectID)
	}
	otherReg := storage.NewHashRegistry(cmd.Context(), objects.KindGoal, filepath.Dir(goalPath))
	diff := checkObjectWithCache(cliCtx, cmd, obj, goalPath, objects.KindGoal, res.SpecLoader, res.LifecycleLoader, validation.GetGlobalRegistry().Get(""), otherReg, res.ObjectIDCache, res.HashRegistryCache)
	if diff.ObjectID != "GOAL-KIND-G03" {
		t.Fatalf("different registry check id = %q", diff.ObjectID)
	}
	plan361G03JoinRoot(t, root)
}

func TestPlan361G03CheckImpl_RunCheckEarlyBranches(t *testing.T) {
	root := plan361G03Wave2Root(t)

	cmd := NewCheckCmd()
	plan361G03BindCheckCmd(t, root, cmd)
	if err := cmd.Flags().Set("incremental", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheck(cmd, nil); err != nil {
		t.Fatalf("incremental check: %v", err)
	}

	cmd = NewCheckCmd()
	plan361G03BindCheckCmd(t, root, cmd)
	if err := cmd.Flags().Set("cache-only", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheck(cmd, nil); err != nil {
		t.Fatalf("cache-only check: %v", err)
	}

	cmd = NewCheckCmd()
	plan361G03BindCheckCmd(t, root, cmd)
	if err := cmd.Flags().Set("background", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheck(cmd, []string{"all"}); err != nil {
		t.Fatalf("background check: %v", err)
	}
	plan361G03JoinRoot(t, root)

	if shouldUseAsyncFollowForBackground() {
		t.Fatal("job id should be empty in this test")
	}
	t.Setenv(zqkenv.JobID().Name(), "job-g03")
	if !shouldUseAsyncFollowForBackground() {
		t.Fatal("job id should enable async follow")
	}
}

func TestPlan361G03CheckImpl_FilterDebugAutoFixAndDefaultRun(t *testing.T) {
	root := plan361G03Wave2Root(t)
	plan361G03KindFile(t, root, objects.KindGoal, "GOAL-KEEP-G03.yaml", "id: GOAL-KEEP-G03\nkind: goal\ntitle: Keep\nstatus: originated\n")
	plan361G03KindFile(t, root, objects.KindGoal, "GOAL-SKIP-G03.yaml", "id: GOAL-SKIP-G03\nkind: goal\ntitle: Skip\nstatus: originated\n")
	debugPath := plan361G03KindFile(t, root, objects.KindPolicy, "POL-DEBUG-001.yaml", "id: POL-DEBUG-001\nkind: policy\ntitle: Debug\nstatus: originated\n")

	cmd := NewCheckCmd()
	cliCtx := plan361G03BindCheckCmd(t, root, cmd)
	shared := initCheckSharedResources()

	filtered, deferred, err := CheckKindObjectsWithCache(cliCtx, cmd.Context(), cmd, objects.KindGoal, []string{"GOAL-KEEP-G03"}, shared.SpecLoader, shared.LifecycleLoader, shared.Validator, shared.HashRegistryCache, shared.ObjectIDCache)
	if err != nil {
		t.Fatalf("id-filtered kind check: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ObjectID != "GOAL-KEEP-G03" {
		t.Fatalf("filtered results = %+v", filtered)
	}
	if deferred != nil {
		t.Fatalf("non-fix mode should not defer hash checks, got %d", len(deferred))
	}

	if err := cmd.Flags().Set("auto-fix", "true"); err != nil {
		t.Fatal(err)
	}
	fixed, deferredFix, err := CheckKindObjectsWithCache(cliCtx, cmd.Context(), cmd, objects.KindGoal, []string{"GOAL-KEEP-G03"}, shared.SpecLoader, shared.LifecycleLoader, shared.Validator, shared.HashRegistryCache, shared.ObjectIDCache)
	if err != nil {
		t.Fatalf("auto-fix kind check: %v", err)
	}
	if len(fixed) != 1 {
		t.Fatalf("auto-fix results = %d", len(fixed))
	}
	if deferredFix == nil {
		t.Fatal("auto-fix should collect deferred hash checks")
	}

	plain, err := checkKindObjects(cliCtx, cmd, objects.KindGoal, []string{"GOAL-KEEP-G03"})
	if err != nil {
		t.Fatalf("checkKindObjects without refresh: %v", err)
	}
	if len(plain) != 1 || plain[0].ObjectID != "GOAL-KEEP-G03" {
		t.Fatalf("plain kind check = %+v", plain)
	}

	res := initCheckSharedResources()
	debugObj := &parser.ParsedObject{ID: "POL-DEBUG-001", Kind: objects.KindPolicy, FilePath: debugPath}
	debugResult := checkObjectWithCache(cliCtx, cmd, debugObj, debugPath, objects.KindPolicy, res.SpecLoader, res.LifecycleLoader, res.Validator, nil, res.ObjectIDCache, res.HashRegistryCache)
	if debugResult.ObjectID != "POL-DEBUG-001" {
		t.Fatalf("debug object id = %q", debugResult.ObjectID)
	}

	blocking := plan361G03AwaitProcess(t, pkgctx.NewBlockingCheckContext(root, "update", objects.KindGoal, "GOAL-KEEP-G03"))
	if blocking.FinalError != nil {
		t.Fatalf("blocking check listener: %v", blocking.FinalError)
	}

	runCmd := NewCheckCmd()
	plan361G03BindCheckCmd(t, root, runCmd)
	if err := runCheck(runCmd, []string{"all"}); err == nil {
		t.Fatal("incomplete goal YAML should fail the default check")
	}

	autoCmd := NewCheckCmd()
	plan361G03BindCheckCmd(t, root, autoCmd)
	if err := autoCmd.Flags().Set("auto-fix", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runCheck(autoCmd, []string{"goal"}); err == nil {
		t.Fatal("incomplete goal YAML should fail the auto-fix check")
	}
	plan361G03JoinRoot(t, root)
}
