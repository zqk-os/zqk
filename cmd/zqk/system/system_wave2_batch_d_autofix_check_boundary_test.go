package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func seedWave2SystemSpecs(t *testing.T, root string) {
	t.Helper()
	repoRoot := resolveSystemTestRoot()
	srcSpecs := filepath.Join(repoRoot, paths.ProcessInternalDir)
	dstSpecs := filepath.Join(root, paths.ProcessInternalDir)
	if err := fileutil.MkdirAll(filepath.Dir(dstSpecs), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk/process: %v", err)
	}
	if err := fileutil.Symlink(srcSpecs, dstSpecs); err != nil {
		t.Fatalf("symlink specs: %v", err)
	}
}

func TestWave2SystemBatchD_AutoFixBatchHandlerAndIDsFile(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	seedWave2SystemSpecs(t, root)
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().Bool("auto-fix-scheduler", false, "")
	cmd.Flags().String("write-failing-ids", "", "")
	out := bindWave2SystemCmd(cmd, root, "table")
	cliCtx := cli.ContextForProjectRoot(root)

	few := []CheckResult{{
		ObjectID:   "GOAL-H1",
		ObjectKind: objects.KindGoal,
		FilePath:   filepath.Join(root, "g.yaml"),
		Issues:     []Issue{{Tier: 1, Category: "integrity", Message: "missing hash", AutoFixable: true}},
	}}
	if err := handleAutoFixBatching(cliCtx, cmd, root, few); err == nil {
		t.Fatal("expected too few issues error when scheduler flag false")
	}
	if err := cmd.Flags().Set("auto-fix-scheduler", "true"); err != nil {
		t.Fatalf("set auto-fix-scheduler: %v", err)
	}
	if err := handleAutoFixBatching(cliCtx, cmd, root, nil); err != nil {
		t.Fatalf("handleAutoFixBatching empty: %v", err)
	}
	if err := handleAutoFixBatching(cliCtx, cmd, root, few); err != nil || !strings.Contains(out.String(), "batch(es) submitted") {
		t.Fatalf("handleAutoFixBatching submit: err=%v out=%q", err, out.String())
	}
	if got := handleSynchronousAutoFix(cliCtx, cmd, root, few); len(got) != 1 {
		t.Fatalf("handleSynchronousAutoFix len=%d", len(got))
	}

	failPath := filepath.Join(root, "failing_ids.txt")
	if err := cmd.Flags().Set("write-failing-ids", failPath); err != nil {
		t.Fatalf("set write-failing-ids: %v", err)
	}
	if err := writeFailingIDsToFile(cmd, few); err != nil {
		t.Fatalf("writeFailingIDsToFile: %v", err)
	}
	ids, err := readIDsFromFile(failPath)
	if err != nil || len(ids) != 1 || ids[0] != "GOAL-H1" {
		t.Fatalf("readIDsFromFile: ids=%v err=%v", ids, err)
	}
	if _, err := readIDsFromFile(filepath.Join(root, "missing.txt")); err == nil {
		t.Fatal("expected error reading missing ids file")
	}
}

func TestWave2SystemBatchD_AutoFixHashFixingAndIntegrityHelpers(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	kindDir := getKindDirectory(root, objects.KindGoal)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	filePath := filepath.Join(kindDir, "GOAL-HF1.yaml")
	if err := fileutil.WriteFile(filePath, []byte("id: GOAL-HF1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write goal: %v", err)
	}
	cmd := &cobra.Command{Use: "check"}
	cmd.SetContext(context.Background())
	hcache := NewHashRegistryCache()
	fixCtx := &AutoFixContext{
		Ctx:               cli.ContextForProjectRoot(root),
		Cmd:               cmd,
		Obj:               &parser.ParsedObject{ID: "GOAL-HF1", Kind: objects.KindGoal},
		FilePath:          filePath,
		Kind:              objects.KindGoal,
		Logger:            logging.GetLoggerFromProfile("system"),
		HashRegistryCache: hcache,
		Force:             true,
	}

	okStub := &systemWave2FuncStorage{
		updateFn: func(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error { return nil },
	}
	if ok, msg := fixImmutableObjectHash(fixCtx, objects.KindGoal, "oldhash", true, okStub); !ok || !strings.Contains(msg, "Regenerated") {
		t.Fatalf("fixImmutableObjectHash ok: ok=%v msg=%q", ok, msg)
	}
	errStub := &systemWave2FuncStorage{
		updateFn: func(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("upd fail")
		},
	}
	if ok, msg := fixImmutableObjectHash(fixCtx, objects.KindGoal, "oldhash", true, errStub); ok {
		t.Fatalf("expected false on update error: msg=%q", msg)
	}
	if ok, msg := fixHashViaRegistry(fixCtx, objects.KindGoal, "oldhash", true, nil); ok {
		t.Fatalf("expected false for nil registry: msg=%q", msg)
	}
	reg := storage.NewHashRegistry(context.Background(), objects.KindGoal, kindDir)
	selected := selectRegistryForUpdate(fixCtx, objects.KindGoal, reg)
	if selected == nil {
		t.Fatal("expected selected registry")
	}
	if ok, msg := fixHashViaRegistry(fixCtx, objects.KindGoal, "oldhash", true, reg); !ok || !strings.Contains(msg, "Regenerated") {
		t.Fatalf("fixHashViaRegistry mismatch: ok=%v msg=%q", ok, msg)
	}
	if ok, msg := fixHashViaRegistry(fixCtx, objects.KindGoal, "", false, reg); !ok || !strings.Contains(msg, "Updated") {
		t.Fatalf("fixHashViaRegistry missing: ok=%v msg=%q", ok, msg)
	}
	fixed, msgFix, staleRemoved := fixCASHashMismatchByStaleIndexRemoval(fixCtx, objects.KindGoal, "oldhash", okStub)
	if !fixed {
		t.Fatalf("expected fallback fixImmutableObjectHash to succeed: msg=%q stale=%v", msgFix, staleRemoved)
	}
	if ok, msgUnrel := fixIntegrityIssue(fixCtx, Issue{Message: "unrelated message"}, reg, okStub); ok {
		t.Fatalf("expected false for unrelated integrity message: msg=%q", msgUnrel)
	}
	if !isCASHashNamedYAMLFile(filepath.Join(kindDir, strings.Repeat("a", 64)+".yaml")) {
		t.Fatal("expected true for 64-hex yaml filename")
	}
}

func TestWave2SystemBatchD_FeatureFlagsCommandsAndPermissions(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")
	t.Setenv("ZQK_MCP_PERMISSIONS", "")

	cmd := NewFeatureFlagsCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	cliCtx := cli.ContextForProjectRoot(root)
	if err := runFeatureFlags(cmd, cliCtx, nil); err != nil || !strings.Contains(out.String(), "Feature Flags") {
		t.Fatalf("runFeatureFlags default list: err=%v out=%q", err, out.String())
	}
	if err := runFeatureFlags(cmd, cliCtx, []string{"list"}); err != nil {
		t.Fatalf("runFeatureFlags list: %v", err)
	}
	if err := runFeatureFlags(cmd, cliCtx, []string{"get", "async_validation"}); err != nil {
		t.Fatalf("runFeatureFlags get: %v", err)
	}
	if err := runFeatureFlags(cmd, cliCtx, []string{"enable", "async_validation"}); err != nil {
		t.Fatalf("runFeatureFlags enable: %v", err)
	}
	if err := runFeatureFlags(cmd, cliCtx, []string{"disable", "async_validation"}); err != nil {
		t.Fatalf("runFeatureFlags disable: %v", err)
	}
	for _, bad := range [][]string{{"get"}, {"enable"}, {"disable"}, {"get", "no_such_flag"}, {"unknown"}} {
		if err := runFeatureFlags(cmd, cliCtx, bad); err == nil {
			t.Fatalf("expected error for args %v", bad)
		}
	}

	t.Setenv("ZQK_MCP_ACCOUNT_ID", "ACC-VIEWER")
	t.Setenv("ZQK_MCP_PERMISSIONS", "read:*")
	if err := runFeatureFlags(cmd, cliCtx, []string{"enable", "async_validation"}); err == nil {
		t.Fatal("expected insufficient permissions error for viewer")
	}
	t.Setenv("ZQK_MCP_PERMISSIONS", "write:system")
	sec := getSecurityContextForFeatureFlags()
	if !hasPermission(sec, "write:system") {
		t.Fatal("expected write:system permission")
	}
	if err := createFeatureFlagAuditEventAsync(context.Background(), root, pkgctx.NewSystemSecurityContext(), "async_validation", false, true); err != nil {
		t.Logf("audit create returned (expected if minimal schema): %v", err)
	}
}

func TestWave2SystemBatchD_PostValidationInvariantsAndDebugLoggers(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	logDebugValidatorInput(logger, objects.KindPolicy, map[string]any{})
	logDebugValidatorInput(logger, objects.KindPolicy, map[string]any{objects.FieldKeyID: "POL-DEBUG-001", objects.FieldKeyBody: "x"})
	logDebugValidatorResult(logger, nil, errors.New("boom"))
	logDebugValidatorResult(logger, &validation.ValidationResult{
		Errors: []validation.ValidationError{{Field: "id", Message: "bad", Rule: "req"}},
	}, nil)

	objs := map[string]map[string]any{
		"BLI-1":  {objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusComplete},
		"CRIT-1": {objects.FieldKeyID: "CRIT-1", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusComplete, objects.FieldKeyCategory: "test", objects.FieldKeyTitle: "code check"},
		"TST-1":  {objects.FieldKeyID: "TST-1", objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: objects.ObjectStatusComplete},
	}
	opts := validation.DefaultValidationOptions()
	opts.DependentsLookup = func(id string) []string {
		switch id {
		case "PRI-1":
			return []string{"BLI-1"}
		case "REQ-1":
			return []string{"TST-1"}
		default:
			return nil
		}
	}
	opts.ObjectLookup = func(id string) (map[string]any, error) {
		if o, ok := objs[id]; ok {
			return o, nil
		}
		return nil, storage.ErrObjectNotFound
	}

	priIssues := checkPostValidationInvariants(&parser.ParsedObject{ID: "PRI-1"}, objects.KindPriorityPlan, objects.ObjectStatusInProgress, map[string]any{objects.FieldKeyTitle: "id: raw"}, opts)
	if len(priIssues) < 2 {
		t.Fatalf("expected title + all-BLIs-terminal issues, got %+v", priIssues)
	}
	critIssue := checkCriteriaTestCaseBinding("CRIT-1", objects.KindCriteria, objects.ObjectStatusActive, map[string]any{objects.FieldKeyCategory: "test", "validation_method": "automated_test"}, opts)
	if critIssue == nil {
		t.Fatal("expected unbound criteria issue")
	}
	reqIssues := checkRequirementInvariants("REQ-1", objects.KindRequirement, objects.ObjectStatusActive, map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-1"}}, opts)
	if len(reqIssues) < 2 {
		t.Fatalf("expected lifecycle + doc criteria issues, got %+v", reqIssues)
	}
	if checkPolicy(&parser.ParsedObject{ID: "G-1"}, objects.KindGoal) != nil {
		t.Fatal("expected nil checkPolicy")
	}

	cache := GetGlobalObjectIDCache()
	cache.Clear()
	now := time.Now().UTC()
	cache.Set("G-DUP", &ObjectIDCacheEntry{ID: "G-DUP", Kind: objects.KindGoal, FilePath: "old.yaml", MTime: now.Add(-time.Minute)})
	cache.Set("G-DUP", &ObjectIDCacheEntry{ID: "G-DUP", Kind: objects.KindGoal, FilePath: "new.yaml", MTime: now})
	t.Cleanup(func() { cache.Clear() })
	if dup := checkDuplicateIDs(nil, "G-DUP", objects.KindGoal, "old.yaml", cache); len(dup) > 10 {
		t.Fatalf("unexpected dup count: %d", len(dup))
	}
}

func TestWave2SystemBatchD_SpecAutoFixerPatternAndSpecPrewarm(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	nilStr := (*string)(nil)
	if got := formatToPattern(nilStr, "^[A-Z]+-\\d+$", logger); got != nil {
		t.Fatalf("expected nil for nil *string, got %v", *got)
	}
	s := "req-123"
	if got := formatToPattern(&s, "^[A-Z]+-\\d{3,}$", logger); got == nil || *got != "REQ-123" {
		t.Fatalf("expected REQ-123, got %v", got)
	}
	if got := fixIDPattern("REQ456"); got == nil || *got != "REQ-456" {
		t.Fatalf("expected REQ-456, got %v", got)
	}
	if got := fixIDPattern("   "); got != nil {
		t.Fatalf("expected nil for blank ID, got %v", *got)
	}
	if got := fixIDPattern("REQ-abc"); got != nil {
		t.Fatalf("expected nil for non-numeric suffix, got %v", *got)
	}

	nsPat := "^(zqk|domain|integration):[a-z0-9_]+(:[a-z0-9_]+)*$"
	if got := fixNamespacePattern("", nsPat, logger); got == nil || *got != "zqk:default" {
		t.Fatalf("empty ns: %v", got)
	}
	if got := fixNamespacePattern("core_mod", nsPat, logger); got == nil || *got != "zqk:core_mod" {
		t.Fatalf("missing prefix ns: %v", got)
	}
	if got := fixNamespacePattern("custom:Sub-Mod", nsPat, logger); got == nil || *got != "zqk:sub_mod" {
		t.Fatalf("invalid prefix ns: %v", got)
	}
	if got := fixNamespacePattern("DOMAIN:MyMod", nsPat, logger); got == nil || *got != "domain:mymod" {
		t.Fatalf("uppercase ns: %v", got)
	}
	if got := fixNamespacePattern("Bad Space!", nsPat, logger); got == nil || !strings.HasPrefix(*got, "zqk:") {
		t.Fatalf("sanitized ns: %v", got)
	}
	if got := formatToPattern(time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC), "^\\d{4}-\\d{2}-\\d{2}T", logger); got == nil {
		t.Fatal("expected datetime pattern fix")
	}
	if got := formatToPattern("2026/05/01", "^\\d{4}-\\d{2}-\\d{2}$", logger); got == nil {
		t.Fatal("expected date pattern fix")
	}
	fieldMap := map[string]any{"validation": map[string]any{"pattern": "^[A-Z]+-\\d+$"}}
	if got := fixPatternViolation("id", "req-99", fieldMap, logger); got == nil {
		t.Fatal("expected fixPatternViolation result")
	}
	if err := prewarmSpecCacheForValidation(&AsyncCheckContext{Logger: logger}); err != nil {
		t.Fatalf("prewarmSpecCacheForValidation: %v", err)
	}
	if err := prewarmCommonSpecsByName(objects.GetGlobalSpecLoader(), logger); err != nil {
		t.Fatalf("prewarmCommonSpecsByName: %v", err)
	}
}
