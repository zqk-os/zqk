package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestStorageBoundary_IsBuiltIn_And_IsBuiltInByID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		obj  map[string]any
		want bool
	}{
		{"comp_type_numeric", map[string]any{objects.FieldKeyID: "COMP-TYPE-42"}, true},
		{"internal_type_prefix", map[string]any{objects.FieldKeyID: "TYPE-CUSTOM", objects.FieldKeySourceType: "internal"}, true},
		{"internal_builtin_prefix", map[string]any{objects.FieldKeyID: "BUILTIN-CORE", objects.FieldKeySourceType: "internal"}, true},
		{"internal_comp_type_alpha", map[string]any{objects.FieldKeyID: "COMP-TYPE-ALPHA", objects.FieldKeySourceType: "internal"}, true},
		{"internal_non_builtin_id", map[string]any{objects.FieldKeyID: "ATK-100", objects.FieldKeySourceType: "internal"}, false},
		{"external_type_prefix", map[string]any{objects.FieldKeyID: "TYPE-CUSTOM", objects.FieldKeySourceType: "external"}, false},
		{"metadata_builtin_true", map[string]any{objects.FieldKeyMetadata: map[string]any{"built_in": true}}, true},
		{"metadata_builtin_false", map[string]any{objects.FieldKeyMetadata: map[string]any{"built_in": false}}, false},
		{"empty_map", map[string]any{}, false},
		{"nil_map", nil, false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, IsBuiltIn(tc.obj), tc.name)
	}

	require.True(t, IsBuiltInByID("COMP-TYPE-7"))
	require.True(t, IsBuiltInByID("TYPE-ABC"))
	require.True(t, IsBuiltInByID("BUILTIN-XYZ"))
	require.False(t, IsBuiltInByID("COMP-TYPE-ABC"))
	require.False(t, IsBuiltInByID("ATK-1"))
	require.False(t, IsBuiltInByID(""))
}

func TestStorageBoundary_BlockingCheckConfig_LoadParseAndGlobal(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing file falls back to default config.
	missingCfg, err := LoadBlockingCheckConfig(filepath.Join(tmpDir, "missing.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, missingCfg.GetBypassKinds())

	// Malformed YAML falls back to default config.
	badPath := filepath.Join(tmpDir, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badPath, []byte(":::not-valid-yaml:::\n\t["), paths.FilePerm644))
	badCfg, err := LoadBlockingCheckConfig(badPath)
	require.NoError(t, err)
	require.NotEmpty(t, badCfg.GetBypassKinds())

	// Valid YAML with system_level_blocking populated avoids nil-default merge and validates cleanly.
	validPath := filepath.Join(tmpDir, "valid.yaml")
	validYAML := `version: "1.0.0"
workflow_profile: custom
bypass_kinds:
  - audit_event
system_level_blocking:
  enabled: true
  check_tiers: [1]
  bypass_kinds: []
`
	require.NoError(t, fileutil.WriteFile(validPath, []byte(validYAML), paths.FilePerm644))
	validCfg, err := LoadBlockingCheckConfig(validPath)
	require.NoError(t, err)
	require.Equal(t, "custom", validCfg.WorkflowProfile)
	require.NotNil(t, validCfg.PerKindRules)
	require.NotNil(t, validCfg.PerOperationRules)

	// Empty configPath in an isolated directory without config file uses defaults.
	t.Chdir(tmpDir)
	paths.ResetCwdDiscovery()
	t.Cleanup(paths.ResetCwdDiscovery)
	emptyPathCfg, err := LoadBlockingCheckConfig("")
	require.NoError(t, err)
	require.NotNil(t, emptyPathCfg)
	globalCfg := GetGlobalBlockingCheckConfig()
	require.NotNil(t, globalCfg)

	var nilCfg *BlockingCheckConfig
	require.Nil(t, nilCfg.GetBypassKinds())
	require.Nil(t, cloneBlockingCheckConfig(nil))

	// validate() fills empty WorkflowProfile, nil BypassKinds, and nil SystemLevelBlocking.
	emptyCfg := &BlockingCheckConfig{}
	emptyCfg.validate()
	require.Equal(t, "moderate", emptyCfg.WorkflowProfile)
	require.NotEmpty(t, emptyCfg.BypassKinds)
	require.NotNil(t, emptyCfg.PerKindRules)
	require.NotNil(t, emptyCfg.PerOperationRules)
}

func TestStorageBoundary_BlockingCheckConfig_ProfilesAndClone(t *testing.T) {
	t.Parallel()

	strictCfg := &BlockingCheckConfig{WorkflowProfile: "strict"}
	strictCfg.applyWorkflowProfile()
	require.Equal(t, []int{1, 2, 3}, strictCfg.ValidationTierBlocking.BlockingTiers)
	require.True(t, strictCfg.SystemLevelBlocking.Enabled)
	require.Equal(t, []int{1, 2}, strictCfg.SystemLevelBlocking.CheckTiers)

	moderateCfg := &BlockingCheckConfig{WorkflowProfile: "moderate"}
	moderateCfg.applyWorkflowProfile()
	require.Equal(t, "moderate", moderateCfg.WorkflowProfile)

	lenientCfg := &BlockingCheckConfig{WorkflowProfile: "lenient"}
	lenientCfg.applyWorkflowProfile()
	require.Equal(t, []int{1}, lenientCfg.ValidationTierBlocking.BlockingTiers)
	require.True(t, lenientCfg.SystemLevelBlocking.Enabled)
	require.Equal(t, []int{1}, lenientCfg.SystemLevelBlocking.CheckTiers)

	customCfg := &BlockingCheckConfig{WorkflowProfile: "custom"}
	customCfg.applyWorkflowProfile()
	require.Nil(t, customCfg.ValidationTierBlocking)

	unknownCfg := &BlockingCheckConfig{WorkflowProfile: "unknown-mode"}
	unknownCfg.applyWorkflowProfile()
	require.Equal(t, "moderate", unknownCfg.WorkflowProfile)

	// Full deep clone verification.
	full := &BlockingCheckConfig{
		Version:           "1.0.0",
		BypassKinds:       []string{"audit_event"},
		BypassPatterns:    []string{"^AUD-"},
		PerKindRules:      map[string]KindBlockingRules{"goal": {Bypass: true, BlockingTiersOverride: []int{1}}},
		PerOperationRules: map[string]OperationBlockingRules{"create": {BlockingTiersOverride: []int{1, 2}}},
		ValidationTierBlocking: &ValidationTierBlockingConfig{
			BlockingTiers:     []int{1, 2},
			RuleToTierMapping: map[string]int{"r1": 1},
		},
		SystemLevelBlocking: &SystemLevelBlockingConfig{
			Enabled:     true,
			CheckTiers:  []int{1},
			BypassKinds: []string{"audit_event"},
		},
	}
	cloned := cloneBlockingCheckConfig(full)
	cloned.PerKindRules["goal"].BlockingTiersOverride[0] = 9
	cloned.ValidationTierBlocking.RuleToTierMapping["r1"] = 9
	cloned.SystemLevelBlocking.CheckTiers[0] = 9
	require.Equal(t, 1, full.PerKindRules["goal"].BlockingTiersOverride[0])
	require.Equal(t, 1, full.ValidationTierBlocking.RuleToTierMapping["r1"])
	require.Equal(t, 1, full.SystemLevelBlocking.CheckTiers[0])
}

func TestStorageBoundary_BlockingCheckConfig_RulesAndFiltering(t *testing.T) {
	t.Parallel()

	// Nil ValidationTierBlocking defaults: tier 2 for unknown rule, tiers 1 and 2 block.
	bare := &BlockingCheckConfig{BypassKinds: []string{"audit_event"}}
	require.Equal(t, 2, bare.GetTierForRule("any_rule"))
	require.True(t, bare.IsBlockingTier(1, "", ""))
	require.True(t, bare.IsBlockingTier(2, "", ""))
	require.False(t, bare.IsBlockingTier(3, "", ""))
	require.False(t, bare.ShouldRequireSystemLevelCheck("goal", "create"))

	cfg := &BlockingCheckConfig{
		BypassKinds: []string{"audit_event"},
		PerKindRules: map[string]KindBlockingRules{
			"goal":      {BlockingTiersOverride: []int{1}, RequireSystemLevelCheck: true},
			"draft_doc": {Bypass: true},
		},
		PerOperationRules: map[string]OperationBlockingRules{
			"delete": {BlockingTiersOverride: []int{3}, RequireSystemLevelCheck: true},
		},
		ValidationTierBlocking: &ValidationTierBlockingConfig{
			BlockingTiers:     []int{1, 2},
			RuleToTierMapping: map[string]int{"critical_rule": 1, "info_rule": 4},
		},
		SystemLevelBlocking: &SystemLevelBlockingConfig{Enabled: true},
	}

	require.Equal(t, 1, cfg.GetTierForRule("critical_rule"))
	require.Equal(t, 2, cfg.GetTierForRule("unmapped_rule"))

	// Per-kind override, per-operation override, and default tier list.
	require.True(t, cfg.IsBlockingTier(1, "goal", "create"))
	require.False(t, cfg.IsBlockingTier(2, "goal", "create"))
	require.True(t, cfg.IsBlockingTier(3, "other", "delete"))
	require.False(t, cfg.IsBlockingTier(1, "other", "delete"))
	require.True(t, cfg.IsBlockingTier(2, "other", "create"))
	require.False(t, cfg.IsBlockingTier(4, "other", "create"))

	// Bypass and system-level checks.
	require.True(t, cfg.ShouldBypassBlockingCheck("draft_doc"))
	require.True(t, cfg.ShouldBypassBlockingCheck("audit_event"))
	require.False(t, cfg.ShouldBypassBlockingCheck("goal"))
	require.True(t, cfg.ShouldRequireSystemLevelCheck("goal", "create"))
	require.True(t, cfg.ShouldRequireSystemLevelCheck("audit_event", "delete"))
	require.False(t, cfg.ShouldRequireSystemLevelCheck("audit_event", "create"))
	require.True(t, cfg.ShouldRequireSystemLevelCheck("other", "create"))

	// GetBlockingValidationErrors filters non-blocking rules out.
	errs := []validation.ValidationError{
		{Rule: "critical_rule", Message: "must block"},
		{Rule: "info_rule", Message: "should pass"},
	}
	blocking := cfg.GetBlockingValidationErrors(errs, "other", "create")
	require.Len(t, blocking, 1)
	require.Equal(t, "critical_rule", blocking[0].Rule)
}

func TestStorageBoundary_CascadeDeleteBFS_HelpersAndEmptyCycle(t *testing.T) {
	t.Parallel()

	require.Empty(t, filterBlockingDependents(nil))
	filtered := filterBlockingDependents([]string{"AUD-1", "CHA-2", "ATK-3", "OBJ-4"})
	require.Equal(t, []string{"ATK-3", "OBJ-4"}, filtered)

	rem := map[string]bool{"ATK-3": true}
	require.True(t, hasRemainingDependent([]string{"AUD-1", "ATK-3"}, rem))
	require.False(t, hasRemainingDependent([]string{"AUD-1", "CHA-2", "ATK-9"}, rem))

	fos := &FileObjectStorage{}
	require.NoError(t, fos.breakCascadeCycle(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]bool{}))
}

func makeGlossaryTermFixture(id string, aliasRefs []string) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   objects.KindGlossaryTerm,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyTitle:  "Term " + id,
		"definition":           "Boundary test glossary term " + id,
		"category":             "testing",
		"context_scope":        "storage_boundary",
		"agent_prompts":        "test prompt",
		"machine_hints":        "test hint",
	}
	if len(aliasRefs) > 0 {
		obj["alias_refs"] = aliasRefs
	}
	return obj
}

func TestStorageBoundary_CascadeDeleteBFS_ChainDiamondAndCycle(t *testing.T) {
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	ctx := WithTestHardDelete(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Diamond + chain: ROOT <- A, ROOT <- B, A <- C, B <- C (leaf-first skip + duplicate queue edge).
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-BFS-ROOT", nil)))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-BFS-A", []string{"GLS-BFS-ROOT"})))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-BFS-B", []string{"GLS-BFS-ROOT"})))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-BFS-C", []string{"GLS-BFS-A", "GLS-BFS-B"})))
	FlushAllOrFail(t, fos.GetProjectRoot())

	require.NoError(t, fos.cascadeDeleteDependentsBFS(ctx, secCtx, "GLS-BFS-ROOT"))
	for _, id := range []string{"GLS-BFS-A", "GLS-BFS-B", "GLS-BFS-C"} {
		_, readErr := fos.Read(ctx, secCtx, id)
		require.Error(t, readErr, "expected %s cascade-deleted", id)
	}

	// Cycle: CYC-ROOT <- CYC-1 <-> CYC-2 (exercises breakCascadeCycle progress==false branch).
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-CYC-ROOT", nil)))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-CYC-1", []string{"GLS-CYC-ROOT"})))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-CYC-2", []string{"GLS-CYC-ROOT", "GLS-CYC-1"})))
	require.NoError(t, fos.Update(ctx, secCtx, "GLS-CYC-1", map[string]any{
		"alias_refs": []string{"GLS-CYC-ROOT", "GLS-CYC-2"},
	}))
	FlushAllOrFail(t, fos.GetProjectRoot())

	require.NoError(t, fos.cascadeDeleteDependentsBFS(ctx, secCtx, "GLS-CYC-ROOT"))
	for _, id := range []string{"GLS-CYC-1", "GLS-CYC-2"} {
		_, readErr := fos.Read(ctx, secCtx, id)
		require.Error(t, readErr, "expected %s cycle-deleted", id)
	}
}

func TestStorageBoundary_CascadeDeleteBFS_UnlinkAndErrors(t *testing.T) {
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	ctx := WithTestHardDelete(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Validated CAS criteria + in_progress backlog_item referencing it via criteria_refs (composition -> unlink).
	CreateCASVisible(t, fos, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     "CRIT-UNLINK-1",
		objects.FieldKeyKind:   objects.KindCriteria,
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:  "Unlink Criteria",
		"category":             "functional",
	}, "")
	require.NoError(t, fos.Update(pkgctx.WithLifecycleBreakGlassReason(ctx, "validate criteria"), secCtx, "CRIT-UNLINK-1", map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusValidated,
	}))
	CreateCASVisible(t, fos, ctx, secCtx, map[string]any{
		objects.FieldKeyID:           "BLI-UNLINK-1",
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyStatus:       objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:        "In Progress Item",
		objects.FieldKeyCriteriaRefs: []string{"CRIT-UNLINK-1"},
	}, "")
	FlushAllOrFail(t, fos.GetProjectRoot())

	require.NoError(t, fos.cascadeDeleteDependentsBFS(ctx, secCtx, "CRIT-UNLINK-1"))
	gotBLI, readErr := fos.Read(ctx, secCtx, "BLI-UNLINK-1")
	require.NoError(t, readErr)
	require.NotNil(t, gotBLI)

	// breakCascadeCycle delete failure on missing ID.
	require.Error(t, fos.breakCascadeCycle(ctx, secCtx, map[string]bool{"GLS-DOES-NOT-EXIST": true}))

	// Unlink error in collectCascadeDeleteSet: complete BLI referencing CRIT refuses unlink.
	require.NoError(t, fos.Update(pkgctx.WithLifecycleBreakGlassReason(ctx, "test complete status"), secCtx, "BLI-UNLINK-1", map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeyCriteriaRefs: []string{"CRIT-UNLINK-1"},
	}))
	FlushAllOrFail(t, fos.GetProjectRoot())
	_, collectErr := fos.collectCascadeDeleteSet(ctx, secCtx, "CRIT-UNLINK-1")
	require.Error(t, collectErr)

	// findDependents error on root when reverse-ref index is unready and projectRoot is empty.
	revIdx := GetGlobalReverseReferenceIndex()
	prevReady := revIdx.isReady.Swap(false)
	defer revIdx.isReady.Store(prevReady)
	require.Error(t, (&FileObjectStorage{}).cascadeDeleteDependentsBFS(ctx, secCtx, "GLS-UNREADY-INDEX"))
}

func TestStorageBoundary_CascadeDeleteBFS_BreakCycleAndDeleteErrors(t *testing.T) {
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	ctx := WithTestHardDelete(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-ERR-ROOT", nil)))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-ERR-1", []string{"GLS-ERR-ROOT"})))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-ERR-2", []string{"GLS-ERR-ROOT", "GLS-ERR-1"})))
	require.NoError(t, fos.Update(ctx, secCtx, "GLS-ERR-1", map[string]any{
		"alias_refs": []string{"GLS-ERR-ROOT", "GLS-ERR-2"},
	}))
	FlushAllOrFail(t, fos.GetProjectRoot())

	// Denied security context forces breakCascadeCycle unlink failure inside cascadeDeleteDependentsBFS.
	readOnlySec := &pkgctx.SecurityContext{AccountID: "ACC-RO-TEST", Permissions: []string{"read:glossary_term"}}
	require.Error(t, fos.cascadeDeleteDependentsBFS(ctx, readOnlySec, "GLS-ERR-ROOT"))

	// Denied security context also forces f.Delete failure on a non-cyclic dependent.
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-DEL-ROOT", nil)))
	require.NoError(t, fos.Create(ctx, secCtx, makeGlossaryTermFixture("GLS-DEL-CHILD", []string{"GLS-DEL-ROOT"})))
	FlushAllOrFail(t, fos.GetProjectRoot())
	require.Error(t, fos.cascadeDeleteDependentsBFS(ctx, readOnlySec, "GLS-DEL-ROOT"))
}
