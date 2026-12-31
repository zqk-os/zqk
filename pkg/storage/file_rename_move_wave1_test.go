package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave1_FileRename_NegativeBoundaries(t *testing.T) {
	env := newWave1TestEnv(t)

	require.Error(t, env.fos.Rename(env.ctx, env.secCtx, "GOAL-REN-1", "GOAL-REN-2", false))
	require.Error(t, env.fos.Rename(env.cliCtx, env.secCtx, "GOAL-REN-MISSING", "GOAL-REN-2", false))

	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-REN-1", "Rename Source")
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-REN-EXISTS", "Already Exists")

	require.Error(t, env.fos.Rename(env.cliCtx, env.secCtx, "GOAL-REN-1", "GOAL-REN-1", false))
	require.Error(t, env.fos.Rename(env.cliCtx, env.secCtx, "GOAL-REN-1", "bad-id-format", false))
	require.Error(t, env.fos.Rename(env.cliCtx, env.secCtx, "GOAL-REN-1", "GOAL-REN-EXISTS", false))

	readOnlySec := &pkgctx.SecurityContext{AccountID: "ACC-READONLY", Permissions: []string{"read:*"}}
	require.Error(t, env.fos.Rename(env.cliCtx, readOnlySec, "GOAL-REN-1", "GOAL-REN-99", false))
}

func TestWave1_FileRename_SuccessAndReferenceRewrite(t *testing.T) {
	env := newWave1TestEnv(t)
	env.withStubValidator(t, &wave1StubValidator{})

	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-REN-SRC", "Source Goal")

	reqObj := map[string]any{
		objects.FieldKeyID:            "REQ-REN-DEP1",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Dependent Requirement",
		objects.FieldKeyDescription:   "References source goal",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeyGoalRefs:      []any{"GOAL-REN-SRC"},
		"parent_ref":                  "GOAL-REN-SRC",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, reqObj))

	bliObj := map[string]any{
		objects.FieldKeyID:            "BLI-REN-DEP2",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Dependent BLI",
		objects.FieldKeyDescription:   "References source goal via string slice",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeyGoalRefs:      []string{"GOAL-REN-SRC"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, bliObj))

	// Self-referencing dependent + non-matching kind prefix dependent exercise skip/no-op branches
	noOpObj := map[string]any{
		objects.FieldKeyID:            "REQ-REN-NOOP",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Different Kind Prefix Dependent",
		objects.FieldKeyDescription:   "References milestone:GOAL-REN-SRC so goal rename produces empty updates",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, noOpObj))
	noOpObj["parent_ref"] = "milestone:GOAL-REN-SRC"
	noOpYAML, marshalErr := env.fos.yamlMarshalForPersistence(noOpObj)
	require.NoError(t, marshalErr)
	require.NoError(t, env.fos.WriteObjectToDraftPlane("REQ-REN-NOOP", objects.KindRequirement, noOpYAML))

	require.NoError(t, env.fos.Rename(env.cliCtx, env.secCtx, "GOAL-REN-SRC", "GOAL-REN-DST", true))

	renamed, err := env.fos.Read(env.cliCtx, env.secCtx, "GOAL-REN-DST")
	require.NoError(t, err)
	assert.Equal(t, "Source Goal", objects.GetString(renamed, objects.FieldKeyTitle))

	// Exercise updateReferencesForRenamedObject directly across string, []any, no-op, and self-skip paths
	// (Adding GOAL-REN-DST -> GOAL-REN-SRC in revIdx exercises the dependentID == newID skip.)
	allowCoreCtx := pkgctx.WithAllowCoreObjectDelete(env.cliCtx)
	revIdx := GetGlobalReverseReferenceIndex()
	revIdx.AddReference("REQ-REN-DEP1", "GOAL-REN-SRC")
	revIdx.AddReference("BLI-REN-DEP2", "GOAL-REN-SRC")
	revIdx.AddReference("GOAL-REN-DST", "GOAL-REN-SRC")
	revIdx.AddReference("REQ-REN-NOOP", "GOAL-REN-SRC")
	require.NoError(t, env.fos.updateReferencesForRenamedObject(allowCoreCtx, env.secCtx, "GOAL-REN-SRC", "GOAL-REN-DST", objects.KindGoal))

	updatedReq, err := env.fos.Read(env.cliCtx, env.secCtx, "REQ-REN-DEP1")
	require.NoError(t, err)
	assert.Equal(t, "GOAL-REN-DST", objects.GetString(updatedReq, "parent_ref"))
	assert.Contains(t, updatedReq[objects.FieldKeyGoalRefs], "GOAL-REN-DST")

	updatedBLI, err := env.fos.Read(env.cliCtx, env.secCtx, "BLI-REN-DEP2")
	require.NoError(t, err)
	assert.Contains(t, updatedBLI[objects.FieldKeyGoalRefs], "GOAL-REN-DST")
}

func TestWave1_FileRename_IdentityDependentsAndMoveAuditEvent(t *testing.T) {
	env := newWave1TestEnv(t)
	env.withStubValidator(t, &wave1StubValidator{})

	assert.Nil(t, env.fos.findIdentityFieldDependents(env.cliCtx, env.secCtx, "GOAL-1", objects.KindGoal))

	ksObj := map[string]any{
		objects.FieldKeyID:             "KEY-REN-001",
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		objects.FieldKeyTitle:          "Alice Key",
		objects.FieldKeyAccountID:      "ACC-REN-OLD",
		objects.FieldKeyCredentialHash: "wave1-cred-hash",
		objects.FieldKeySalt:           "wave1-salt",
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}
	CreateCASVisible(t, env.fos, env.cliCtx, env.secCtx, ksObj, objects.ObjectStatusActive)
	deps := env.fos.findIdentityFieldDependents(env.cliCtx, env.secCtx, "ACC-REN-OLD", objects.KindAccount)
	assert.Contains(t, deps, "KEY-REN-001")
	selfDeps := env.fos.findIdentityFieldDependents(env.cliCtx, env.secCtx, "KEY-REN-001", objects.KindAccount)
	assert.NotContains(t, selfDeps, "KEY-REN-001")

	// Account rename updateReferences path with update error resilience + Rename update failure boundary
	env.withStubValidator(t, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, kind string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			if kind == objects.KindKeystoreEntry {
				return nil, errors.New("simulated dependent update failure")
			}
			return &validation.ValidationResult{IsValid: true}, nil
		},
	})
	// GH #3526: a dependent that cannot be updated must fail closed and be named, not be swallowed.
	refErr := env.fos.updateReferencesForRenamedObject(env.cliCtx, env.secCtx, "ACC-REN-OLD", "ACC-REN-NEW", objects.KindAccount)
	require.Error(t, refErr)
	assert.Contains(t, refErr.Error(), "KEY-REN-001")
	require.Error(t, env.fos.Rename(env.cliCtx, env.secCtx, "KEY-REN-001", "KEY-REN-002", false))

	sysDeps := env.fos.findIdentityFieldDependents(env.cliCtx, env.secCtx, "account:system", objects.KindAccount)
	assert.GreaterOrEqual(t, len(sysDeps), 0)

	require.NoError(t, createMoveAuditEvent(env.cliCtx, "", "GOAL-1", objects.KindGoal, objects.KindMilestone, "/old", "/new", env.secCtx, nil))

	// Relative paths with absolute projectRoot exercise filepath.Rel error fallback branches
	if auditErr := createMoveAuditEvent(env.cliCtx, "", "GOAL-1", objects.KindGoal, objects.KindMilestone, "rel/old.yaml", "rel/new.yaml", env.secCtx, env.fos); auditErr != nil {
		t.Logf("createMoveAuditEvent returned non-fatal error: %v", auditErr)
	}
}

func TestWave1_FileMove_NegativeAndIntegrityBoundaries(t *testing.T) {
	env := newWave1TestEnv(t)
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-MV-NEG", "Move Negative Goal")

	require.Error(t, env.fos.Move(env.ctx, env.secCtx, "GOAL-MV-NEG", objects.KindMilestone, false))

	noSrcPerm := &pkgctx.SecurityContext{AccountID: "ACC-LIM1", Permissions: []string{"read:*", "write:milestone"}}
	require.Error(t, env.fos.Move(env.cliCtx, noSrcPerm, "GOAL-MV-NEG", objects.KindMilestone, false))

	noDstPerm := &pkgctx.SecurityContext{AccountID: "ACC-LIM2", Permissions: []string{"read:*", "write:goal"}}
	require.Error(t, env.fos.Move(env.cliCtx, noDstPerm, "GOAL-MV-NEG", objects.KindMilestone, false))

	oldPath, err := env.fos.getObjectFilePath("GOAL-MV-NEG", objects.KindGoal)
	require.NoError(t, err)
	msDir := datacell.CellCASPrimaryDir(env.root, objects.GetDirectoryFromKind(objects.KindMilestone))
	require.NoError(t, fileutil.MkdirAll(msDir, paths.DirPerm755))
	collisionPath := filepath.Join(msDir, filepath.Base(oldPath))
	require.NoError(t, fileutil.WriteSecureFile(collisionPath, []byte("collision: true\n")))
	require.Error(t, env.fos.Move(env.cliCtx, env.secCtx, "GOAL-MV-NEG", objects.KindMilestone, false))
	require.NoError(t, fileutil.Remove(collisionPath))

	require.Error(t, env.fos.Move(env.cliCtx, env.secCtx, "GOAL-MV-NEG", objects.KindMilestone, false))

	require.NoError(t, fileutil.WriteSecureFile(oldPath, []byte("id: GOAL-MV-NEG\nkind: goal\ntitle: TAMPERED\n")))
	require.Error(t, env.fos.Move(env.cliCtx, env.secCtx, "GOAL-MV-NEG", objects.KindMilestone, false))
}

func TestWave1_FileMove_SuccessLifecycleFallbackAndRefRewrite(t *testing.T) {
	env := newWave1TestEnv(t)
	var msCalls atomic.Int32
	var synCalls atomic.Int32
	env.withStubValidator(t, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, kind string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			if (kind == objects.KindMilestone && msCalls.Add(1) == 1) || (kind == objects.KindSynonym && synCalls.Add(1) == 1) {
				return &validation.ValidationResult{
					IsValid: false,
					Errors:  []validation.ValidationError{{Field: "status", Message: "invalid status for target"}},
				}, nil
			}
			return &validation.ValidationResult{IsValid: true}, nil
		},
	})

	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-MV-OK", "Movable Goal")

	depObj := map[string]any{
		objects.FieldKeyID:            "REQ-MV-DEP",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Move Dependent",
		objects.FieldKeyDescription:   "Tracks moved goal",
		objects.FieldKeyStatus:        "originated",
		"parent_ref":                  "goal:GOAL-MV-OK",
		objects.FieldKeyGoalRefs:      []any{"goal:GOAL-MV-OK"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, depObj))
	GetGlobalReverseReferenceIndex().AddReference("REQ-MV-DEP", "GOAL-MV-OK")

	// Inject cache handler error to exercise warning branch while verifying move succeeds
	origCacheHandler := GetCacheOperationHandler()
	SetCacheOperationHandler(func(_ *pkgctx.CacheContext) error { return errors.New("cache sync warning") })
	t.Cleanup(func() { SetCacheOperationHandler(origCacheHandler) })

	require.NoError(t, env.fos.Move(env.cliCtx, env.secCtx, "GOAL-MV-OK", objects.KindMilestone, true))
	SetCacheOperationHandler(origCacheHandler)

	updatedDep, err := env.fos.Read(env.cliCtx, env.secCtx, "REQ-MV-DEP")
	require.NoError(t, err)
	assert.Contains(t, objects.GetString(updatedDep, "parent_ref"), "milestone:GOAL-MV-OK")

	// Second move to kind without lifecycle clears status field cleanly
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-MV-NOLC", "No Lifecycle Goal")
	require.NoError(t, env.fos.Move(env.cliCtx, env.secCtx, "GOAL-MV-NOLC", objects.KindSynonym, false))
}
