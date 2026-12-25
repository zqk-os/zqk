package migration

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type mockSpecStore struct {
	storage.ObjectStorageProvider
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
}

func (m *mockSpecStore) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	return m.readFn(ctx, secCtx, id)
}

func (m *mockSpecStore) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	return m.createFn(ctx, secCtx, obj)
}

func (m *mockSpecStore) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	return m.updateFn(ctx, secCtx, id, updates)
}

func newBoundarySpecWant(id string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyTitle:         "Sample Specification",
		objects.FieldKeyOntology:      "sample_spec",
		objects.FieldKeyFilePath:      ".zqk/specs/objects/sample.yaml",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeySourceType:    "internal",
		objects.FieldKeyStatus:        objects.ObjectStatusImplemented,
		objects.FieldKeyVisibility:    "internal",
	}
}

func newBoundaryProcessKindDir(t *testing.T, root string) (string, string) {
	t.Helper()
	processDir := filepath.Join(root, paths.ProjectDataDir, "process")
	kindDir := filepath.Join(processDir, "backlog_items")
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	return processDir, kindDir
}

type mockDSIAErrorStore struct {
	createErr error
	updateErr error
}

func (m *mockDSIAErrorStore) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return m.createErr
}

func (m *mockDSIAErrorStore) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return m.updateErr
}

func newSpecMigratorTestInputs(id string) (context.Context, *pkgctx.SecurityContext, logging.Logger, map[string]any) {
	return pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), newBoundarySpecWant(id)
}

func TestBundledSpecMigrator_FallbackReadAndMutationErrors(t *testing.T) {
	t.Parallel()

	ctx, secCtx, logger, want := newSpecMigratorTestInputs("OBJ-100123")

	// existingByID == nil: Read non-not-found error records non-path failure.
	m := &bundledSpecMigrator{store: &mockSpecStore{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, errors.New("io failure")
		},
	}, secCtx: secCtx, logger: logger}
	m.upsertBundledSpec(ctx, ctx, want)
	assert.Equal(t, 1, m.stats.Errors)

	// existingByID == nil: Read ErrObjectNotFound -> Create fails -> records error.
	m.store = &mockSpecStore{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, storage.ErrObjectNotFound
		},
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("create boom")
		},
	}
	m.upsertBundledSpec(ctx, ctx, want)
	assert.Equal(t, 2, m.stats.Errors)

	// Create leaves proposed status -> promote fails on Update -> records error.
	m.store = &mockSpecStore{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, errors.New("ID not found")
		},
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
			obj[objects.FieldKeyStatus] = objects.ObjectStatusProposed
			return nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update boom")
		},
	}
	wantClone := map[string]any{}
	for k, v := range want {
		wantClone[k] = v
	}
	m.upsertBundledSpec(ctx, ctx, wantClone)
	assert.Equal(t, 3, m.stats.Errors)
}

func TestBundledSpecMigrator_SkipUpdateAndValidateBoundaries(t *testing.T) {
	t.Parallel()

	ctx, secCtx, logger, want := newSpecMigratorTestInputs("OBJ-100124")

	// existingByID == nil: Read matching spec increments Skipped.
	m := &bundledSpecMigrator{store: &mockSpecStore{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return want, nil
		},
	}, secCtx: secCtx, logger: logger}
	m.upsertBundledSpec(ctx, ctx, want)
	assert.Equal(t, 1, m.stats.Skipped)

	// existingByID == nil: differing status triggers updateBundledSpec (success then failure).
	diffExisting := map[string]any{
		objects.FieldKeyID:     "OBJ-100124",
		objects.FieldKeyStatus: objects.ObjectStatusProposed,
	}
	m.store = &mockSpecStore{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return diffExisting, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return nil
		},
	}
	m.upsertBundledSpec(ctx, ctx, want)
	assert.Equal(t, 1, m.stats.Updated)

	m.updateBundledSpec(ctx, "OBJ-100124", diffExisting, want)
	m.store = &mockSpecStore{
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update fail")
		},
	}
	m.updateBundledSpec(ctx, "OBJ-100124", diffExisting, want)
	assert.Equal(t, 1, m.stats.Errors)

	// promoteBundledObjectSpecLeaveStatus empty leave is a no-op; isNotFoundErr nil is false.
	require.NoError(t, promoteBundledObjectSpecLeaveStatus(ctx, m.store, secCtx, "OBJ-100124", ""))
	assert.False(t, isNotFoundErr(nil))

	// ValidateObjectSpecInstance error branches and relative path fallback when projectRoot is empty.
	for _, bad := range []map[string]any{
		{objects.FieldKeyID: "bad"},
		{objects.FieldKeyID: "OBJ-100001", objects.FieldKeyDescription: "short"},
		{objects.FieldKeyID: "OBJ-100001", objects.FieldKeyDescription: "valid long description"},
		{objects.FieldKeyID: "OBJ-100001", objects.FieldKeyDescription: "valid long description", objects.FieldKeyFilePath: "a.yaml"},
		{objects.FieldKeyID: "OBJ-100001", objects.FieldKeyDescription: "valid long description", objects.FieldKeyFilePath: "a.yaml", objects.FieldKeyOntology: "goal", objects.FieldKeySourceType: "bogus"},
	} {
		require.Error(t, ValidateObjectSpecInstance(bad))
	}
	specPath := filepath.Join("/tmp/root", paths.ProcessInternalObjectSpecsDir, "demo.yaml")
	built, err := buildObjectSpecObjectFromBundledFile("", specPath, []byte("ontology: demo\nschema_version: \"1.0.0\"\ndescription: ok\n"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(paths.ProcessInternalObjectSpecsDir, "demo.yaml"), built[objects.FieldKeyFilePath])
}

func TestCASMigration_BoundaryErrorsAndSkipPaths(t *testing.T) {
	env := newMigrationTestStore(t, "cas-boundary")
	processDir, kindDir := newBoundaryProcessKindDir(t, env.root)
	fos := storage.UnwrapToFileObjectStorage(env.store)
	require.NotNil(t, fos)
	cas, err := fos.GetContentAddressableStorage("backlog_item")
	require.NoError(t, err)

	idVal := validation.GetIDValidator()
	objID := "BLI-701"
	facade := &mockStorageFacade{
		projectRoot: env.root,
		processDir:  processDir,
		idValidator: idVal,
		casMap:      map[string]*filecas.ContentAddressableStorage{"backlog_item": cas},
		usesCAS:     map[string]bool{"backlog_item": true, "goal": false},
		objects: map[string]map[string]any{
			objID: {
				objects.FieldKeyID:          objID,
				objects.FieldKeyKind:        "backlog_item",
				objects.FieldKeyTitle:       "CAS Migration Boundary",
				objects.FieldKeyDescription: "Testing CAS migration boundary paths",
				objects.FieldKeyStatus:      "proposed",
			},
		},
	}
	util := NewCASMigrationUtility(facade)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Pre-populate CAS so alreadyInCAS=true, then call with removeOldFile=false (skip branch).
	require.NoError(t, util.MigrateObjectToCAS(ctx, secCtx, objID, false))
	require.NoError(t, util.MigrateObjectToCAS(ctx, secCtx, objID, false))

	// removeOldFile=true with relative oldFilePath resolves under projectRoot and removes file.
	relPath := filepath.Join(paths.ProjectDataDir, "process", "backlog_items", objID+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(env.root, relPath), []byte("id: "+objID+"\n")))
	require.NoError(t, util.MigrateObjectToCAS(ctx, secCtx, objID, true, relPath))
	_, statErr := fileutil.Stat(filepath.Join(env.root, relPath))
	assert.True(t, fileutil.IsNotExist(statErr))

	// removeOldFile=true when GetObjectFilePath fails logs and returns nil.
	facade.objectPathErr = errors.New("path lookup failed")
	require.NoError(t, util.MigrateObjectToCAS(ctx, secCtx, objID, true))
	facade.objectPathErr = nil

	// removeOldFile=true when oldFilePath is a non-empty directory fails Remove.
	nonEmptyDir := filepath.Join(kindDir, "non-empty-old-file")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(nonEmptyDir, "child.txt"), []byte("x")))
	require.Error(t, util.MigrateObjectToCAS(ctx, secCtx, objID, true, nonEmptyDir))

	// Missing CAS provider for a CAS-enabled kind fails cleanly.
	delete(facade.casMap, "backlog_item")
	require.Error(t, util.MigrateObjectToCAS(ctx, secCtx, objID, false))

	// MigrateKindToCAS rejects non-CAS kind and unknown kind.
	_, errsNonCAS := util.MigrateKindToCAS(ctx, secCtx, "goal", false)
	require.NotEmpty(t, errsNonCAS)
	facade.usesCAS["unknown_kind_xyz"] = true
	_, errsUnknown := util.MigrateKindToCAS(ctx, secCtx, "unknown_kind_xyz", false)
	require.NotEmpty(t, errsUnknown)
}

func TestDSIAMigration_BoundaryErrorsAndFallbacks(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	processDir, kindDir := newBoundaryProcessKindDir(t, tmpDir)

	facade := &mockStorageFacade{
		projectRoot: tmpDir,
		processDir:  processDir,
		kinds:       []string{"backlog_item", "unknown_kind_xyz"},
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Missing YAML file returns ReadYAMLMapFile error.
	util := NewDSIAMigrationUtility(facade)
	require.Error(t, util.MigrateObjectToDSIA(ctx, secCtx, "backlog_item", "abc", filepath.Join(tmpDir, "missing.yaml"), false))

	// Valid hash-named YAML file with failing Create ("object already exists") and failing Update.
	hashHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	hashFile := filepath.Join(kindDir, hashHex+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(hashFile, []byte("id: BLI-901\nkind: backlog_item\n")))

	util.dsiaProvider = func(_ string) DSIAObjectStore {
		return &mockDSIAErrorStore{
			createErr: errors.New("object already exists"),
			updateErr: errors.New("dsia update boom"),
		}
	}
	migratedByKind, errsByKind := util.MigrateAllToDSIA(ctx, secCtx, false)
	assert.Empty(t, migratedByKind)
	require.NotEmpty(t, errsByKind["backlog_item"])

	// Non-exists Create error returns Create error directly.
	util.dsiaProvider = func(_ string) DSIAObjectStore {
		return &mockDSIAErrorStore{createErr: errors.New("create disk error")}
	}
	require.Error(t, util.MigrateObjectToDSIA(ctx, secCtx, "backlog_item", hashHex, hashFile, false))

	// Unknown kind in MigrateKindToDSIA returns (0, nil).
	count, errs := util.MigrateKindToDSIA(ctx, secCtx, "unknown_kind_xyz", false)
	assert.Equal(t, 0, count)
	assert.Empty(t, errs)
}

func TestHashMigration_VerboseSkipRegistryErrorsAndCleanup(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())

	// Missing rootPath returns findHashFiles error.
	missingHM := NewHashMigration(filepath.Join(tmpDir, "does-not-exist"))
	missingHM.SetLogger(logger)
	missingHM.SetVerbose(true)
	_, err := missingHM.Migrate(false)
	require.Error(t, err)

	// Setup valid root with:
	// 1) A directory ending in .yaml.hash (ReadFile failure)
	// 2) An already-indexed hash (verbose HashesSkipped++)
	// 3) A kind with a corrupt .hash-index.yaml (registry.Load failure in writeKindHashRegistries)
	// 4) Non-empty dir in cleanupOldHashFiles (Remove failure)
	backlogDir := filepath.Join(tmpDir, "backlog_items")
	goalsDir := filepath.Join(tmpDir, "goals")
	require.NoError(t, fileutil.MkdirAll(backlogDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(goalsDir, paths.DirPerm755))

	dirAsHash := filepath.Join(backlogDir, "BLI-DIR.yaml.hash")
	require.NoError(t, fileutil.MkdirAll(dirAsHash, paths.DirPerm755))

	skippedHash := filepath.Join(backlogDir, "BLI-SKIP.yaml.hash")
	require.NoError(t, fileutil.WriteStandardFile(skippedHash, []byte("same-hash-value")))
	reg := storage.NewHashRegistry(pkgctx.NewSystemContext(), "backlog_item", backlogDir)
	reg.SetHash("BLI-SKIP.yaml", "same-hash-value")
	require.NoError(t, reg.Save())

	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goalsDir, ".goal.hashes"), []byte(":\t:[\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goalsDir, "GOAL-1.yaml.hash"), []byte("goal-hash")))

	hm := NewHashMigration(tmpDir)
	hm.SetLogger(logger)
	hm.SetVerbose(true)
	res, err := hm.Migrate(false)
	require.NoError(t, err)
	assert.Equal(t, 1, res.HashesSkipped)
	require.GreaterOrEqual(t, len(res.Errors), 1)

	// Direct collectPendingHashes on a directory path exercises ReadFile failure.
	readErrRes := &MigrationResult{}
	hm.collectPendingHashes([]string{dirAsHash}, readErrRes)
	require.Len(t, readErrRes.Errors, 1)

	// cleanupOldHashFiles error when target is a non-empty directory.
	nonEmptyDir := filepath.Join(tmpDir, "non-empty-dir")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(nonEmptyDir, "keep"), []byte("1")))
	cleanRes := &MigrationResult{}
	hm.cleanupOldHashFiles([]string{nonEmptyDir}, cleanRes)
	require.Len(t, cleanRes.Errors, 1)
}
