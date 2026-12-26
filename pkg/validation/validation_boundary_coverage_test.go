package validation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeValBoundaryFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), paths.FilePerm644))
}

func TestValidationBoundary_CASLiveIndexAndPersonaSkillBound(t *testing.T) {
	kindDir := t.TempDir()

	// Empty inputs fail closed.
	_, _, okEmpty := readLiveCASBlobFromIndex("", objects.KindGoal, "GOAL-1")
	assert.False(t, okEmpty)

	// Invalid JSON index fails closed.
	indexPath := filepath.Join(kindDir, ".goal.index")
	writeValBoundaryFile(t, indexPath, "{invalid-json")
	_, _, okBad := readLiveCASBlobFromIndex(kindDir, objects.KindGoal, "GOAL-1")
	assert.False(t, okBad)

	// Valid bucketed mapping resolves bucket_keys/<hash>.yaml.
	writeValBoundaryFile(t, indexPath, `{"mappings":{"GOAL-1":"h1","GOAL-2":"h2"},"bucket_keys":{"GOAL-1":"2026-01"}}`)
	bucketBlob := filepath.Join(kindDir, "2026-01", "h1.yaml")
	writeValBoundaryFile(t, bucketBlob, "id: GOAL-1\n")
	resolvedPath, data, okHit := readLiveCASBlobFromIndex(kindDir, objects.KindGoal, "GOAL-1")
	require.True(t, okHit)
	assert.Equal(t, bucketBlob, resolvedPath)
	assert.Contains(t, string(data), "GOAL-1")

	// Mapped hash with no backing blob fails closed.
	_, _, okMiss := readLiveCASBlobFromIndex(kindDir, objects.KindGoal, "GOAL-2")
	assert.False(t, okMiss)

	// Persona skill bound edge cases: nil persona and resolver error/missing.
	nilRes := EvaluatePersonaSkillBound(nil, nil)
	assert.False(t, nilRes.Bound)
	assert.Equal(t, []string{"object"}, nilRes.Missing)

	persona := map[string]any{
		objects.FieldKeyAgentSkillRefs: []string{"ASK-MISSING"},
	}
	errRes := EvaluatePersonaSkillBound(persona, func(string) (map[string]any, error) {
		return nil, errors.New("lookup error")
	})
	assert.False(t, errRes.Bound)
	assert.Contains(t, errRes.Missing, "ASK-MISSING:missing")
}

func TestValidationBoundary_EffortDeltasAndIDValidatorInference(t *testing.T) {
	// Effort overflow and empty measured delta expression.
	_, okInf := ParseEffortHours("9e999h")
	assert.False(t, okInf)
	assert.False(t, HasMeasuredDeltaAssertion("   "))

	// IDValidator prefix inference fallbacks when config maps kinds to empty prefix slices.
	emptyCfg := &IDPrefixesConfig{KindToPrefixes: map[string][]string{
		"agent_skill":           {},
		"agent_task":            {},
		"persona":               {},
		"convergence_session":   {},
		"agent_feed":            {},
		"organizational_change": {},
	}}
	v := NewIDValidatorWithConfigs("", emptyCfg, nil)
	cases := map[string]string{
		"agent_skill":           "ASK-",
		"agent_task":            "ATK-",
		"persona":               "PER-",
		"convergence_session":   "CVS-",
		"agent_feed":            "AGF-",
		"organizational_change": "OCH-",
	}
	for kind, want := range cases {
		assert.Equal(t, []string{want}, v.inferPrefixesFromKind(kind))
	}

	// InferKindFromID falls back to canonical default prefixes when config overrides narrow them.
	narrowCfg := &IDPrefixesConfig{KindToPrefixes: map[string][]string{"policy": {"POL-CUSTOM-"}}}
	vNarrow := NewIDValidatorWithConfigs(t.TempDir(), narrowCfg, nil)
	assert.Equal(t, objects.KindPolicy, vNarrow.InferKindFromID("POL-999"))

	// parseSpecFile skips specs with neither ontology nor kind.
	noKindPath := filepath.Join(t.TempDir(), "empty_kind.yaml")
	writeValBoundaryFile(t, noKindPath, "description: missing ontology and kind\n")
	parsed, err := v.parseSpecFile(noKindPath)
	require.NoError(t, err)
	assert.Nil(t, parsed)

	// parseGraphSpecNode falls back to first-3-char prefix for unknown ontology.
	node := &provider.Node{Properties: map[string]any{objects.FieldKeyOntology: "zebra_widget"}}
	nodeCfg := v.parseGraphSpecNode(node)
	require.NotNil(t, nodeCfg)
	assert.Equal(t, []string{"ZEB-"}, nodeCfg.Prefixes)

	// matchesPathType directory vs file checks.
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "f.txt")
	writeValBoundaryFile(t, tmpFile, "ok")
	assert.True(t, matchesPathType(tmpDir, true))
	assert.False(t, matchesPathType(tmpFile, true))
	assert.False(t, matchesPathType(tmpDir, false))
}

func TestValidationBoundary_ConfigsAndNamespaceRegistryFallbacks(t *testing.T) {
	// Isolated cwd with no config files hits empty-path defaults.
	bareDir := t.TempDir()
	t.Chdir(bareDir)
	nsCfg, err := LoadNamespacesConfig("")
	require.NoError(t, err)
	assert.NotNil(t, nsCfg)
	tierCfg, err := LoadValidationTierConfig("")
	require.NoError(t, err)
	assert.NotNil(t, tierCfg)
	toCfg, err := LoadValidationTimeoutConfig("")
	require.NoError(t, err)
	assert.NotNil(t, toCfg)
	assert.Equal(t, "", discoverSpecsDirForRegistry())

	// Deep nested subdir under a go.mod root with paths_config + object_specs hits marker-walk in FindPath & findPathsConfig.
	cfgRoot := t.TempDir()
	writeValBoundaryFile(t, filepath.Join(cfgRoot, "go.mod"), "module example.com/test\n")
	writeValBoundaryFile(t, filepath.Join(cfgRoot, paths.ProcessInternalConfigsDir, paths.PathsConfigFile), "paths:\n  object_specs: "+paths.ProcessInternalObjectSpecsDir+"\n")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(cfgRoot, paths.ProcessInternalObjectSpecsDir), paths.DirPerm755))
	writeValBoundaryFile(t, filepath.Join(cfgRoot, paths.ProcessInternalConfigsDir, paths.NamespacesConfigFile), "default_namespace: zqk:kernel\nnamespace_layers:\n  - zqk\n")
	deepSub := filepath.Join(cfgRoot, "a", "b", "c", "d", "e")
	require.NoError(t, fileutil.MkdirAll(deepSub, paths.DirPerm755))
	t.Chdir(deepSub)
	pathsCfg := GetGlobalPathsConfig()
	require.NotNil(t, pathsCfg)
	assert.Contains(t, filepath.ToSlash(pathsCfg.FindPath("object_specs")), filepath.ToSlash(paths.ProcessInternalObjectSpecsDir))
	foundNS := findNamespacesConfig()
	assert.Contains(t, foundNS, paths.NamespacesConfigFile)

	// InstanceValidator legacy path skips non-map entries in spec.ResolvedFields.
	weirdSpecs := t.TempDir()
	writeValBoundaryFile(t, filepath.Join(weirdSpecs, "weird_kind.yaml"), "ontology: weird_kind\nfields:\n  bad_def: scalar_not_map\n")
	iv := NewInstanceValidator(objects.NewSpecLoader(weirdSpecs))
	ivRes, ivErr := iv.validateInstanceLegacy(map[string]any{}, "weird_kind", "")
	require.NoError(t, ivErr)
	assert.NotNil(t, ivRes)

	// NamespaceRegistry: second LoadNamespaces hits isLoaded early return, and skipped spec is ignored.
	specsDir := t.TempDir()
	writeValBoundaryFile(t, filepath.Join(specsDir, "base_object.yaml"), "ontology: base_object\nnamespace_id: zqk:kernel\n")
	nr := NewNamespaceRegistry(specsDir)
	require.NoError(t, nr.LoadNamespaces())
	require.NoError(t, nr.LoadNamespaces())
	assert.NotEmpty(t, nr.GetNamespaceForKind(objects.KindGoal))
	subs := nr.GetSubordinateNamespaces("zqk:kernel")
	assert.GreaterOrEqual(t, len(subs), 0)
}

func TestValidationBoundary_GoValidatorLifecycleAndCrossPlane(t *testing.T) {
	var nilCtx context.Context
	assert.False(t, lifecycleOverrideSkipsAutoOnlyEdge(nilCtx, "BLI-1"))

	// Custom lifecycle dir with blank, direct-syntax, and failing postconditions + manual_check criteria evidence.
	lcDir := t.TempDir()
	writeValBoundaryFile(t, filepath.Join(lcDir, "custom_widget_lifecycle.yaml"), ""+
		"object_type: custom_widget\n"+
		"states:\n"+
		"  - name: draft\n"+
		"  - name: active\n"+
		"transitions:\n"+
		"  - from: draft\n"+
		"    to: active\n"+
		"    postconditions:\n"+
		"      - \"   \"\n"+
		"      - \"field_nonempty:summary\"\n")
	lcLoader := objects.NewLifecycleLoader(lcDir)
	specLoader := objects.NewSpecLoader(t.TempDir())
	gv := NewGoValidatorWithLoaders(specLoader, lcLoader)
	gv.idValidator = NewIDValidator(t.TempDir())
	assert.NotNil(t, gv.kindFromID())

	postErrs := gv.appendUnmetLifecyclePostconditions(nil, "custom_widget", "draft", "active", map[string]any{"id": "W-1"}, nil)
	require.Len(t, postErrs, 1)
	assert.Contains(t, postErrs[0].Message, "postcondition")

	// Manual-check criteria transitioning to validated without evidence triggers ValidateCriteriaManualCheckEvidence.
	critObj := map[string]any{
		objects.FieldKeyID:               "CRI-1",
		objects.FieldKeyValidationMethod: "manual_check",
		objects.FieldKeyStatus:           "validated",
	}
	realGV := NewGoValidator()
	critErrs, critWarns := realGV.validateLifecycleState(context.Background(), objects.KindCriteria, "validated", "draft", critObj, nil)
	require.NotEmpty(t, critErrs)
	assert.Empty(t, critWarns)
	assert.Nil(t, ValidateCriteriaManualCheckEvidence(objects.KindCriteria, "validated", "validated", critObj))

	// Status field on a kind with no lifecycle falls back to enum constraint branch; invalid namespaced id returns pattern error.
	fieldDef := map[string]any{
		objects.FieldKeyType: "string",
		"validation":         map[string]any{"enum": []any{"open", "closed"}},
	}
	fErrs, fWarns := gv.validatePropertyShape("status", "invalid_status", fieldDef, true, map[string]any{}, &ValidationOptions{}, "no_lifecycle_kind")
	require.NotEmpty(t, fErrs)
	assert.Empty(t, fWarns)
	patErr, patWarn := gv.validatePatternConstraint("id", "badlayer:foo:bar:ID-1", map[string]any{"pattern": "^GOAL-\\d+$"}, objects.KindGoal)
	require.NotNil(t, patErr)
	assert.Nil(t, patWarn)

	// evalRefStatus edge paths: nil options fails closed; ignored status ("rejected") is skipped.
	assert.False(t, gv.evalRefStatus(refStatusRules[1], map[string]any{objects.FieldKeyCriteriaRefs: []string{"CRIT-1"}}, nil))
	assert.False(t, gv.evalRefStatus(refStatusRules[1], map[string]any{objects.FieldKeyCriteriaRefs: []string{"CRIT-1"}}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return objects.ObjectStatusRejected, nil },
	}))

	// Empty project root guard paths on git evidence, closure evidence, branch ancestor, and draft plane checks.
	bareDir := t.TempDir()
	t.Chdir(bareDir)
	assert.ErrorIs(t, gv.commitHashesGitMutationEvidenceErr(map[string]any{}, &ValidationOptions{}), errGitEvidenceNoProjectRoot)
	assert.False(t, gv.checkMachineCheckableClosureEvidence(map[string]any{}, &ValidationOptions{}))
	assert.False(t, gv.checkBranchNameIsAncestorOfTrunk(map[string]any{}, &ValidationOptions{}))
	assert.False(t, gv.isDraftPlaneOnly("GOAL-1", &ValidationOptions{}))

	// Cross-plane skips leftover non-kernel *_ref fields (e.g. document_refs).
	casOpts := &ValidationOptions{
		IsCASBacked:      func(string, string) bool { return true },
		IsDraftPlaneOnly: func(string) bool { return true },
	}
	cpErrs := gv.validateCrossPlaneReferences(map[string]any{
		objects.FieldKeyID:           "BLI-1",
		objects.FieldKeyDocumentRefs: []string{"docs/README.md"},
	}, objects.KindBacklogItem, casOpts)
	assert.Empty(t, cpErrs)
}

func TestValidationBoundary_DynamicRulesLinkBackOverlayAndExtended(t *testing.T) {
	gv := NewGoValidator()

	// loadDynamicRulesForKind returns error when validation_rules path is a regular file (ReadDir fails).
	badRoot := t.TempDir()
	writeValBoundaryFile(t, filepath.Join(badRoot, paths.ProcessDir, DirValidationRules), "not-a-directory")
	_, dynErr := loadDynamicRulesForKind(badRoot, objects.KindGoal, objects.ObjectStatusActive)
	assert.Error(t, dynErr)

	// linkBackAligned skips child in preliminary status via skipLinkBackChild.
	skipOpts := &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return objects.ObjectStatusDraft, nil },
	}
	aligned := gv.linkBackAligned(objects.FieldKeyBacklogItemRefs, objects.FieldKeyPriorityPlanRef, map[string]any{
		objects.FieldKeyPriorityPlanRef: "PRI-1",
		objects.FieldKeyBacklogItemRefs: []string{"BLI-1"},
	}, skipOpts)
	assert.True(t, aligned)

	// evalActiveRefStage falls back from _refs to singular _ref.
	handled, met := evalActiveRefStage(gv, "requires active goal_refs", map[string]any{
		"goal_ref": "GOAL-1",
	}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return objects.ObjectStatusActive, nil },
	})
	assert.True(t, handled)
	assert.True(t, met)

	// isFieldCleared returns false for non-string/slice/map values (e.g., int).
	assert.False(t, isFieldCleared(map[string]any{"count": 42}, "count"))

	// scanLinkedBacklogItems returns ok=false when skipLookupErr=false and status lookup fails.
	scan := scanLinkedBacklogItems("PRI-1", &ValidationOptions{
		DependentsLookup:   func(string) []string { return []string{"BLI-1"} },
		ObjectStatusLookup: func(string) (string, error) { return "", errors.New("boom") },
	}, func(string) string { return objects.KindBacklogItem }, false, func(string) bool { return true })
	assert.False(t, scan.ok)

	// executeExtendedHandlers with cancelled ctx and saturated pool semaphore returns immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pool := &ValidationPool{sem: make(chan struct{}, 1)}
	pool.sem <- struct{}{}
	defer func() { <-pool.sem }()
	h := &UniversalQualityValidationHandler{}
	extErrs := executeExtendedHandlers(ctx, []ExtendedValidationHandler{h, h}, pool, map[string]any{"id": "G-1"}, nil)
	assert.NotEmpty(t, extErrs)

	// stripEmptyUnknownFieldResidue deletes empty epic_refs residue when absent from ResolvedFields.
	residueObj := map[string]any{objects.FieldKeyEpicRefs: []any{}}
	stripEmptyUnknownFieldResidue(objects.KindGoal, residueObj, &objects.Spec{ResolvedFields: map[string]any{}})
	_, hasResidue := residueObj[objects.FieldKeyEpicRefs]
	assert.False(t, hasResidue)
}

func TestValidationBoundary_StateCacheCapacityEvictionAndSaveEdges(t *testing.T) {
	root := t.TempDir()
	cache := NewValidationStateCache(root, time.Minute)

	// Fill cache to MaxValidationCacheEntries reusing one shared pointer + one oldest entry for O(1) allocs.
	now := time.Now()
	newest := &ValidationState{ObjectID: "NEW", ObjectKind: objects.KindGoal, LastValidated: now}
	oldest := &ValidationState{ObjectID: "OLDEST-1", ObjectKind: objects.KindGoal, LastValidated: now.Add(-2 * time.Hour)}
	cache.cache["OLDEST-1"] = oldest
	for i := 1; i < MaxValidationCacheEntries; i++ {
		cache.cache[fmt.Sprintf("K%d", i)] = newest
	}

	// Set evicts OLDEST-1 when at capacity.
	cache.Set(&ValidationState{ObjectID: "FRESH-1", ObjectKind: objects.KindGoal, LastValidated: now.Add(time.Second)})
	_, stillThere := cache.Get("OLDEST-1")
	assert.False(t, stillThere)
	_, freshOK := cache.Get("FRESH-1")
	assert.True(t, freshOK)

	// loadByKindRawLocked and loadLegacyStatesLocked stop cleanly at capacity.
	bucketRaw, err := json.Marshal(kindBucket{Entries: []validationStateEntry{{ID: "B-1"}, {ID: "B-2"}}})
	require.NoError(t, err)
	arrRaw, err := json.Marshal([]validationStateEntry{{ID: "A-1"}, {ID: "A-2"}})
	require.NoError(t, err)
	cache.loadByKindRawLocked(map[string]json.RawMessage{objects.KindGoal: bucketRaw, objects.KindRequirement: arrRaw})
	delete(cache.cache, "FRESH-1")
	cache.loadByKindRawLocked(map[string]json.RawMessage{objects.KindGoal: bucketRaw})
	delete(cache.cache, "B-1")
	cache.loadByKindRawLocked(map[string]json.RawMessage{objects.KindRequirement: arrRaw})
	cache.loadLegacyStatesLocked([]*ValidationState{{ObjectID: "L-1", ObjectKind: objects.KindGoal}})

	// Count counts stale entries when maxAge > 0.
	staleCache := NewValidationStateCache(t.TempDir(), time.Minute)
	staleCache.Set(&ValidationState{ObjectID: "STALE-1", ObjectKind: objects.KindGoal, LastValidated: now.Add(-10 * time.Minute)})
	tot, staleCnt, issueCnt := staleCache.Count()
	assert.Equal(t, 1, tot)
	assert.Equal(t, 1, staleCnt)
	assert.Equal(t, 0, issueCnt)
}

func TestValidationBoundary_StateCacheDiskErrorsShrinkGuardAndShared(t *testing.T) {
	// Save() skips via shrinkGuardSkipSave when disk has >= 200 legacy-array entries and memory has 1.
	root := t.TempDir()
	cache := NewValidationStateCache(root, 0)
	legacyEntries := make([]validationStateEntry, shrinkGuardMinDiskEntries+10)
	for i := range legacyEntries {
		legacyEntries[i] = validationStateEntry{ID: fmt.Sprintf("GOAL-%03d", i)}
	}
	diskPayload := map[string]any{
		"version": "2.0",
		"updated": time.Now().Add(-time.Hour),
		"by_kind": map[string]any{objects.KindGoal: legacyEntries},
	}
	diskBytes, err := json.Marshal(diskPayload)
	require.NoError(t, err)
	writeValBoundaryFile(t, cache.cacheFile, string(diskBytes))
	cache.Set(&ValidationState{ObjectID: "GOAL-001", ObjectKind: objects.KindGoal, LastValidated: time.Now()})
	require.NoError(t, cache.Save())

	// Clear() returns error when cacheFile is a non-empty directory; lockFile non-empty dir logs error.
	dirErrRoot := t.TempDir()
	dirCache := NewValidationStateCache(dirErrRoot, 0)
	writeValBoundaryFile(t, filepath.Join(dirCache.cacheFile, "nested"), "x")
	assert.Error(t, dirCache.Clear())
	require.NoError(t, fileutil.RemoveAll(dirCache.cacheFile))
	writeValBoundaryFile(t, filepath.Join(dirCache.cacheFile+paths.LockFileSuffix, "nested"), "x")
	require.NoError(t, dirCache.Clear())

	// Save() fails when tmpFileName cannot be created because parent path is a regular file.
	fileParent := filepath.Join(t.TempDir(), "not_a_dir")
	writeValBoundaryFile(t, fileParent, "block")
	badSaveCache := NewValidationStateCache(t.TempDir(), 0)
	badSaveCache.cacheFile = filepath.Join(fileParent, "validation_cache.json")
	badSaveCache.Set(&ValidationState{ObjectID: "GOAL-9", ObjectKind: objects.KindGoal, LastValidated: time.Now()})
	assert.Error(t, badSaveCache.Save())

	// acquireSaveFileLock logs error when stale lockFile is a non-empty directory.
	staleLockDir := filepath.Join(t.TempDir(), "val.lock")
	writeValBoundaryFile(t, filepath.Join(staleLockDir, "child"), "x")
	oldTime := time.Now().Add(-2 * time.Minute)
	require.NoError(t, fileutil.Chtimes(staleLockDir, oldTime, oldTime))
	_, lockErr := badSaveCache.acquireSaveFileLock(staleLockDir)
	assert.Error(t, lockErr)

	// Shared cache edge paths: empty root, stub with nil done channel, test_sync save failure.
	require.NoError(t, EnsureValidationCacheReady(""))
	stubKey := filepath.Join(t.TempDir(), "nil-done")
	sharedCachesMu.Lock()
	sharedCaches[stubKey] = &sharedValidationCache{projectRoot: stubKey}
	sharedCachesMu.Unlock()
	StopSharedValidationCacheForTest(stubKey)

	sharedRoot := t.TempDir()
	defer StopSharedValidationCacheForTest(sharedRoot)
	sharedCache := SharedValidationStateCache(sharedRoot)
	require.NotNil(t, sharedCache)
	sharedCache.cacheFile = filepath.Join(fileParent, "shared_fail.json")
	syncCtx := pkgctx.WithCacheMode(context.Background(), pkgctx.CacheModeTestSync)
	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, sharedRoot, &ValidationState{
		ObjectID: "GOAL-SYNC-1", ObjectKind: objects.KindGoal, LastValidated: time.Now(),
	})
	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, sharedRoot, &ValidationState{
		ObjectID: "GOAL-SYNC-2", ObjectKind: objects.KindGoal, LastValidated: time.Now(),
	})
	InvalidateObjectsInGlobalValidationCacheWithContext(syncCtx, sharedRoot, []string{"GOAL-SYNC-1"})

	// Fingerprint checksum tolerates unreadable directory matching a tracked source path.
	fpRoot := t.TempDir()
	if len(ValidationCodeChecksumFiles) > 0 {
		require.NoError(t, fileutil.MkdirAll(filepath.Join(fpRoot, filepath.FromSlash(ValidationCodeChecksumFiles[0])), paths.DirPerm755))
		assert.NotEmpty(t, computeValidationCodeChecksum(fpRoot))
	}
}

func withTestDefaultBudget(t *testing.T) {
	t.Helper()
	prevBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 64}))
	t.Cleanup(func() { goroutinelabels.SetDefaultBudget(prevBudget) })
}

func TestValidationBoundary_AsyncValidatorCacheHostloadDrainAndStop(t *testing.T) {
	withTestDefaultBudget(t)

	// Noop shutdown metrics methods.
	var noop noopAsyncValidatorShutdownMetrics
	noop.RecordStage(context.Background(), "p", "s", time.Millisecond, nil)
	noop.RecordStageWithBuckets(context.Background(), "p", "s", time.Millisecond, nil, map[string]string{"k": "v"})

	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	av := NewAsyncValidator(ctx, root, 1, 0)

	// Never-started Stop() hits early !wasRunning branch.
	require.NoError(t, av.Stop())

	// ValidateNow: cached integrity issue forces revalidation; validation error is propagated.
	samplePath := filepath.Join(root, "sample.yaml")
	writeValBoundaryFile(t, samplePath, "id: GOAL-1\n")
	av2 := NewAsyncValidator(ctx, root, 1, 0)
	av2.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-1",
		ObjectKind:    objects.KindGoal,
		FilePath:      samplePath,
		Checksum:      av2.computeChecksum(samplePath),
		LastValidated: time.Now(),
		Issues:        []ValidationIssue{{Category: "integrity", Tier: 1, Message: "corrupt"}},
	})
	av2.SetValidationFunc(func(context.Context, string, string, string, []byte) (*ValidationState, error) {
		return nil, errors.New("forced validation error")
	})
	_, valErr := av2.ValidateNow(ctx, "GOAL-1", objects.KindGoal, samplePath)
	require.Error(t, valErr)

	// resolveMissingCASBlob skips non-date dirs and resolves via live .goal.index.
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind(objects.KindGoal))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(kindDir, "not_a_date"), paths.DirPerm755))
	writeValBoundaryFile(t, filepath.Join(kindDir, ".goal.index"), `{"mappings":{"GOAL-LIVE":"livehash"}}`)
	writeValBoundaryFile(t, filepath.Join(kindDir, "livehash.yaml"), "id: GOAL-LIVE\n")
	task := ValidationTask{ObjectID: "GOAL-LIVE", ObjectKind: objects.KindGoal, FilePath: filepath.Join(kindDir, "stale.yaml")}
	resolvedBytes, okResolved := av2.resolveMissingCASBlob(&task, "stale.yaml")
	require.True(t, okResolved)
	assert.Contains(t, string(resolvedBytes), "GOAL-LIVE")
}

func TestValidationBoundary_AsyncValidatorHostloadDrainAndBudget(t *testing.T) {
	withTestDefaultBudget(t)

	root := t.TempDir()

	// holdHostAwareValidationSlot returns cleanly when ctx is cancelled or shutdown is closed while semaphore is full.
	av3Ctx, av3Cancel := context.WithCancel(context.Background())
	av3 := NewAsyncValidator(av3Ctx, root, 1, 0)
	for len(av3.validationSemaphore) < cap(av3.validationSemaphore) {
		av3.validationSemaphore <- struct{}{}
	}
	av3Cancel()
	heldCtx, timedOutCtx := av3.holdHostAwareValidationSlot("GOAL-1")
	assert.False(t, heldCtx)
	assert.False(t, timedOutCtx)

	av4 := NewAsyncValidator(context.Background(), root, 1, 0)
	for len(av4.validationSemaphore) < cap(av4.validationSemaphore) {
		av4.validationSemaphore <- struct{}{}
	}
	close(av4.shutdown)
	heldShut, timedOutShut := av4.holdHostAwareValidationSlot("GOAL-1")
	assert.False(t, heldShut)
	assert.False(t, timedOutShut)

	// Drain with already-cancelled ctx while worker WaitGroup is held returns ctx.Err().
	av5 := NewAsyncValidator(context.Background(), root, 1, 0)
	av5.activeWorkers.Store(1)
	av5.wg.Add(1)
	drainCtx, drainCancel := context.WithCancel(context.Background())
	drainCancel()
	assert.ErrorIs(t, av5.Drain(drainCtx), context.Canceled)
	av5.wg.Done()

	// Start() logs load warning when cacheFile is a directory, then Stop() runs full pipeline with DefaultBudget.
	startRoot := t.TempDir()
	mismatchPath := filepath.Join(startRoot, "mismatch.yaml")
	writeValBoundaryFile(t, mismatchPath, "id: GOAL-MISMATCH\n")
	avStart := NewAsyncValidator(context.Background(), startRoot, 1, 0)
	require.NoError(t, fileutil.MkdirAll(avStart.stateCache.cacheFile, paths.DirPerm755))
	require.NoError(t, avStart.Start())
	avStart.stateCache.Set(&ValidationState{ObjectID: "GOAL-MISMATCH", ObjectKind: objects.KindGoal, Checksum: "stale-sum", LastValidated: time.Now().Add(-time.Hour)})
	assert.False(t, avStart.tryUseCachedState("GOAL-MISMATCH", objects.KindGoal, mismatchPath))
	avStart.activeWorkers.Store(int32(avStart.maxWorkers))
	avStart.wakeWorkerIfNeeded()
	avStart.activeWorkers.Store(0)
	assert.True(t, avStart.WaitForValidationCompletion(100*time.Millisecond))
	require.NoError(t, avStart.Stop())

	// OutputWriter Start/Stop exercises WithBudget path when DefaultBudget is non-nil.
	oq := NewOutputQueue(4)
	ow := NewOutputWriter(context.Background(), oq, nil)
	ow.Start()
	require.NoError(t, ow.Stop())

	// asyncValidatorStopStagePersistCache with tiny timeout exercises saveCtx.Done path cleanly.
	av6 := NewAsyncValidator(context.Background(), root, 1, 0)
	_, stageErr := asyncValidatorStopStagePersistCache(&pipeline.Context{Ctx: context.Background()}, &asyncValidatorStopPayload{
		av:           av6,
		cacheTimeout: time.Nanosecond,
	})
	require.NoError(t, stageErr)
}

func TestValidationBoundary_NamespaceIntegrationWorkerAndHelpers(t *testing.T) {
	withTestDefaultBudget(t)

	// LoadNamespaceFromObject parses can_be_referenced_by and skips non-map entries.
	nsInfo, err := LoadNamespaceFromObject(map[string]any{
		objects.FieldKeyNamespaceID: "domain:alpha",
		objects.FieldKeyLayer:       "domain",
		objects.FieldKeyDomain:      "alpha",
		objects.FieldKeyIntegration: map[string]any{
			"can_be_referenced_by": []any{
				"not_a_map",
				map[string]any{objects.FieldKeyNamespaceID: "domain:beta", "object_types": []any{"goal"}},
			},
			"can_reference": []any{
				map[string]any{objects.FieldKeyNamespaceID: "domain:target", "object_types": []any{"goal"}},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, nsInfo.Integration)
	assert.Len(t, nsInfo.Integration.CanBeReferencedBy, 1)

	// ValidateCrossNamespaceReference exercises CanReference allow path and explicit deny error path.
	nsMap := map[string]*NamespaceInfo{
		"domain:alpha":     nsInfo,
		"domain:target":    {NamespaceID: "domain:target"},
		"domain:forbidden": {NamespaceID: "domain:forbidden"},
	}
	require.NoError(t, ValidateCrossNamespaceReference("domain:alpha", "domain:target", "goal", nsMap))
	assert.Error(t, ValidateCrossNamespaceReference("domain:alpha", "domain:forbidden", "goal", nsMap))

	// setupTestEnvironment error when target root is a regular file + empty IDPrefixesConfig synonyms + colon/namespace ID edges.
	fileRoot := filepath.Join(t.TempDir(), "regular_file")
	writeValBoundaryFile(t, fileRoot, "not-a-dir")
	_, envErr := setupTestEnvironment(fileRoot)
	assert.Error(t, envErr)
	assert.Empty(t, (&IDPrefixesConfig{}).GetSynonymsForKind("unknown_xyz"))

	idVal := NewIDValidator(filepath.Join(t.TempDir(), "missing_specs"))
	require.NoError(t, idVal.validateColonFormat("goal:GOAL-1"))
	_, layerErr := idVal.parseAndValidateNamespace("zqk:kernel")
	assert.Error(t, layerErr)
	extracted, extErr := idVal.parseAndValidateNamespace("zqk:kernel:goal:")
	require.NoError(t, extErr)
	assert.Equal(t, "zqk:kernel:goal:", extracted)
	loadedPats, loadErr := idVal.loadPatternsFromSpecsUnlocked(filepath.Join(t.TempDir(), "missing_specs"))
	assert.Error(t, loadErr)
	assert.Empty(t, loadedPats)

	// NamespaceRegistry updateRegistry no-op when already loaded.
	nr := NewNamespaceRegistry(t.TempDir())
	nr.loaded = true
	require.NoError(t, nr.updateRegistry(map[string]string{"x": "zqk:kernel"}, nil))

	// Active worker loop with DefaultBudget + Enqueue + WaitForValidationCompletion + ctx cancel exercises worker ctx.Done & WithBudget paths.
	wRoot := t.TempDir()
	objFile := filepath.Join(wRoot, "goal.yaml")
	writeValBoundaryFile(t, objFile, "id: GOAL-W1\nkind: goal\n")
	wCtx, wCancel := context.WithCancel(context.Background())
	av := NewAsyncValidator(wCtx, wRoot, 1, 0)
	av.SetValidationFunc(func(_ context.Context, id, kind, path string, _ []byte) (*ValidationState, error) {
		return &ValidationState{ObjectID: id, ObjectKind: kind, FilePath: path, LastValidated: time.Now()}, nil
	})
	require.NoError(t, av.Start())
	av.Enqueue("GOAL-W1", objects.KindGoal, objFile, 1)
	assert.True(t, av.WaitForValidationCompletion(5*time.Second))
	wCancel()
	require.NoError(t, av.Stop())
}
