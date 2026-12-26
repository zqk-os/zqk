package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave7BadYAML struct{}

func (wave7BadYAML) MarshalYAML() (any, error) {
	return nil, errors.New("wave7 marshal fail")
}

type wave7StubCASPutProvider struct {
	createErr   error
	filePath    string
	filePathErr error
	lastBucket  string
}

func (s *wave7StubCASPutProvider) Create(_ string, _ []byte, bucketDir ...string) error {
	if len(bucketDir) > 0 {
		s.lastBucket = bucketDir[0]
	}
	return s.createErr
}

func (s *wave7StubCASPutProvider) GetFilePathForID(_ string) (string, error) {
	if s.filePathErr != nil {
		return "", s.filePathErr
	}
	return s.filePath, nil
}

func seedWave7AuditEventCAS(t *testing.T, env *wave1TestEnv, id, createdAt, bucket string) string {
	t.Helper()
	cas, err := env.fos.getContentAddressableStorage(objects.KindAuditEvent)
	require.NoError(t, err)
	payload := []byte("id: " + id + "\nkind: audit_event\nstatus: completed\nevent_type: create\ncreated_at: \"" + createdAt + "\"\n")
	if bucket != "" {
		bucketDir := filepath.Join(env.fos.GetKindDir(objects.KindAuditEvent), bucket)
		require.NoError(t, fileutil.MkdirAll(bucketDir, paths.DirPerm755))
		require.NoError(t, cas.Create(id, payload, bucketDir))
	} else {
		require.NoError(t, cas.Create(id, payload))
	}
	p, pathErr := cas.GetFilePathForID(id)
	require.NoError(t, pathErr)
	return p
}

func TestStorageWave7FileCRUD_ProveCreateVisibility_DraftAndCASBranches(t *testing.T) {
	env := newWave1TestEnv(t)
	deniedSec := &pkgctx.SecurityContext{AccountID: "ACC-DENIED", Permissions: []string{"write:*"}}

	// Draft plane missing -> error
	err := env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, "GOAL-W7-MISS", objects.KindGoal, true)
	require.Error(t, err)

	// Draft plane path is a directory -> ReadFile error
	dirDraftID := "GOAL-W7-DRAFTDIR"
	dirDraftPath := env.fos.objectDraftPlanePath(objects.KindGoal, dirDraftID)
	require.NoError(t, fileutil.MkdirAll(dirDraftPath, paths.DirPerm755))
	err = env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, dirDraftID, objects.KindGoal, true)
	require.Error(t, err)

	// Draft plane file exists -> denied Read fails, authorized Read succeeds
	draftID := "GOAL-W7-DRAFT01"
	draftData := []byte("id: " + draftID + "\nkind: goal\ntitle: Draft Goal\ndescription: Desc\nstatus: originated\n")
	require.NoError(t, env.fos.WriteObjectToDraftPlane(draftID, objects.KindGoal, draftData))
	err = env.fos.attemptProveCreateVisibility(env.cliCtx, deniedSec, draftID, objects.KindGoal, true)
	require.Error(t, err)
	require.NoError(t, env.fos.proveCreateVisibility(env.cliCtx, env.secCtx, draftID, objects.KindGoal, true))
}

func TestStorageWave7FileCRUD_ProveCreateVisibility_CASScanHealHollowAndRetry(t *testing.T) {
	env := newWave1TestEnv(t)
	deniedSec := &pkgctx.SecurityContext{AccountID: "ACC-DENIED", Permissions: []string{"write:*"}}

	// Missing CAS entry and not on disk -> fails path discovery
	err := env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, "GOAL-W7-MISSING", objects.KindGoal, false)
	require.Error(t, err)

	// Indexed CAS entry whose disk blob is removed -> stat error.
	// Creating GOAL-W7-GONE first also populates the CAS index so GOAL-W7-HEAL01
	// triggers DiscoverCASFilePathByScanning + HealIndexMappingAsync.
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-GONE", "Gone Blob")
	cas, casErr := env.fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, casErr)
	gonePath, pathErr := cas.GetFilePathForID("GOAL-W7-GONE")
	require.NoError(t, pathErr)
	require.NoError(t, fileutil.Remove(gonePath))
	err = env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, "GOAL-W7-GONE", objects.KindGoal, false)
	require.Error(t, err)

	// CAS file on disk in bucket subdir with stale index mapping -> DiscoverCASFilePathByScanning heals it
	healID := "GOAL-W7-HEAL01"
	bucketDir := filepath.Join(env.fos.GetKindDir(objects.KindGoal), "2026-07")
	require.NoError(t, fileutil.MkdirAll(bucketDir, paths.DirPerm755))
	healPayload := []byte("id: " + healID + "\nkind: goal\ntitle: Healed Goal\ndescription: Valid desc\nstatus: active\n")
	healHash := CalculateSHA256Hash(healPayload)
	healPath := filepath.Join(bucketDir, healHash+".yaml")
	require.NoError(t, fileutil.WriteFile(healPath, healPayload, paths.FilePerm600))
	require.NoError(t, cas.GetIndex().SetMapping(healID, strings.Repeat("0", 64)))
	require.NoError(t, env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, healID, objects.KindGoal, false))

	// Hollow CAS object (missing status -> hits hollow check; denied read -> hits read error)
	hollowID := "GOAL-W7-HOLLOW"
	require.NoError(t, cas.Create(hollowID, []byte("id: "+hollowID+"\nkind: goal\ntitle: Hollow\ndescription: Missing status\n")))
	err = env.fos.attemptProveCreateVisibility(env.cliCtx, deniedSec, hollowID, objects.KindGoal, false)
	require.Error(t, err)
	err = env.fos.attemptProveCreateVisibility(env.cliCtx, env.secCtx, hollowID, objects.KindGoal, false)
	require.Error(t, err)

	// Exercise proveCreateVisibility retry loop failure exhaustion
	err = env.fos.proveCreateVisibility(env.cliCtx, env.secCtx, hollowID, objects.KindGoal, false)
	require.Error(t, err)
}

func TestStorageWave7FileCRUD_ValidatePrepareEnsureIDAndPath(t *testing.T) {
	env := newWave1TestEnv(t)
	deniedSec := &pkgctx.SecurityContext{AccountID: "ACC-DENIED", Permissions: []string{"read:*"}}

	// Infer kind from ID when kind missing
	inferredObj := map[string]any{objects.FieldKeyID: "GOAL-W7-INFER01"}
	kind, err := env.fos.validateAndPrepareObjectForCreation(env.cliCtx, inferredObj, env.secCtx)
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, kind)

	// Missing kind and uninferable ID -> error
	_, err = env.fos.validateAndPrepareObjectForCreation(env.cliCtx, map[string]any{"title": "no kind"}, env.secCtx)
	require.Error(t, err)

	// Permission denied -> error
	_, err = env.fos.validateAndPrepareObjectForCreation(env.cliCtx, map[string]any{objects.FieldKeyKind: objects.KindGoal}, deniedSec)
	require.Error(t, err)

	// Keystore entry preparation: missing account fails, valid account succeeds
	emptyAcctSec := &pkgctx.SecurityContext{AccountID: "", Roles: []string{"admin"}, Permissions: []string{"write:*"}}
	_, err = env.fos.validateAndPrepareObjectForCreation(env.cliCtx, map[string]any{objects.FieldKeyKind: objects.KindKeystoreEntry}, emptyAcctSec)
	require.Error(t, err)
	ksObj := map[string]any{objects.FieldKeyKind: objects.KindKeystoreEntry}
	kind, err = env.fos.validateAndPrepareObjectForCreation(env.cliCtx, ksObj, wave1AdminSecCtx("ACC-W7-KS"))
	require.NoError(t, err)
	assert.Equal(t, objects.KindKeystoreEntry, kind)

	// ensureObjectID: auto-generate CAS ID, unknown kind prefix error, recursive scheduler job normalization, too-long ID, bad format
	genObj := map[string]any{objects.FieldKeyKind: objects.KindGoal}
	genID, err := env.fos.ensureObjectID(env.cliCtx, genObj, objects.KindGoal)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(genID, "GOAL-"))

	_, err = env.fos.ensureObjectID(env.cliCtx, map[string]any{}, "wave7_unknown_kind")
	require.Error(t, err)

	recObj := map[string]any{objects.FieldKeyID: "SCH-100-scheduler-job-SCH-200-scheduler-job-loop"}
	normID, err := env.fos.ensureObjectID(env.cliCtx, recObj, objects.KindSchedulerJob)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(normID, "SCH-"))
	assert.NotEqual(t, "SCH-100-scheduler-job-SCH-200-scheduler-job-loop", normID)

	longID := "SCH-" + strings.Repeat("a", 210)
	_, err = env.fos.ensureObjectID(env.cliCtx, map[string]any{objects.FieldKeyID: longID}, objects.KindSchedulerJob)
	require.Error(t, err)

	_, err = env.fos.ensureObjectID(env.cliCtx, map[string]any{objects.FieldKeyID: "INVALID-FORMAT"}, objects.KindGoal)
	require.Error(t, err)
}

func TestStorageWave7FileCRUD_PreparePathExistsDualPlaneAndMarshal(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave1TestEnv(t)

	// prepareObjectPath: stream kind returns empty, unknown kind errors, account: prefix, keystore chmod, MkdirAll fail
	p, err := env.fos.prepareObjectPath("CMD-W7-01", objects.KindCommandMetric)
	require.NoError(t, err)
	assert.Empty(t, p)

	_, err = env.fos.prepareObjectPath("UNK-1", "wave7_unknown_kind")
	require.Error(t, err)

	acctPath, err := env.fos.prepareObjectPath("account:alice", objects.KindAccount)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(acctPath, "account-alice.yaml"))

	ksPath, err := env.fos.prepareObjectPath("KEY-W7-01", objects.KindKeystoreEntry)
	require.NoError(t, err)
	assert.NotEmpty(t, ksPath)

	// Block kindDir with a regular file to trigger MkdirAll failure, and nested dirPath blocker
	blockedDir := env.fos.GetKindDir(objects.KindDecision)
	require.NoError(t, fileutil.RemoveAll(blockedDir))
	require.NoError(t, fileutil.WriteFile(blockedDir, []byte("file-blocker"), paths.FilePerm600))
	_, err = env.fos.prepareObjectPath("DEC-W7-01", objects.KindDecision)
	require.Error(t, err)
	subBlocker := filepath.Join(env.fos.GetKindDir(objects.KindGoal), "subblocker")
	require.NoError(t, fileutil.WriteFile(subBlocker, []byte("sub-blocker"), paths.FilePerm600))
	_, err = env.fos.prepareObjectPath("subblocker/GOAL-W7-SUB", objects.KindGoal)
	require.Error(t, err)

	// checkObjectExists: stream kind absent vs present
	require.NoError(t, env.fos.checkObjectExists(env.cliCtx, "CMD-W7-EX", objects.KindCommandMetric, ""))
	env.fos.setStreamLocation("CMD-W7-EX", objects.KindCommandMetric, "/tmp/seg.json:0")
	assert.ErrorIs(t, env.fos.checkObjectExists(env.cliCtx, "CMD-W7-EX", objects.KindCommandMetric, ""), ErrObjectExists)

	// checkObjectExists: draft plane exists
	draftID := "GOAL-W7-EXDRAFT"
	require.NoError(t, env.fos.WriteObjectToDraftPlane(draftID, objects.KindGoal, []byte("id: "+draftID+"\nkind: goal\n")))
	assert.ErrorIs(t, env.fos.checkObjectExists(env.cliCtx, draftID, objects.KindGoal, ""), ErrObjectExists)

	// checkObjectExists: CAS normal & bulk defer + stale index repair + legacy file fallback
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-EXCAS", "Existing CAS")
	assert.ErrorIs(t, env.fos.checkObjectExists(env.cliCtx, "GOAL-W7-EXCAS", objects.KindGoal, ""), ErrObjectExists)
	bulkCtx := crud.WithBulkCreateDeferFlushAll(env.cliCtx)
	assert.ErrorIs(t, env.fos.checkObjectExists(bulkCtx, "GOAL-W7-EXCAS", objects.KindGoal, ""), ErrObjectExists)
	require.NoError(t, env.fos.checkObjectExists(bulkCtx, "MS-W7-EMPTYIDX", objects.KindMilestone, ""))

	// errIfDraftCreateWouldDualPlane while GOAL-W7-EXCAS is live in CAS index
	var nilFOS *FileObjectStorage
	require.NoError(t, nilFOS.errIfDraftCreateWouldDualPlane("GOAL-1", objects.KindGoal))
	require.NoError(t, env.fos.errIfDraftCreateWouldDualPlane("", objects.KindGoal))
	require.NoError(t, env.fos.errIfDraftCreateWouldDualPlane("CMD-1", objects.KindCommandMetric))
	require.NoError(t, env.fos.errIfDraftCreateWouldDualPlane("UNK-1", "wave7_unknown_kind"))
	require.NoError(t, env.fos.errIfDraftCreateWouldDualPlane("GOAL-W7-ABSENT", objects.KindGoal))
	require.Error(t, env.fos.errIfDraftCreateWouldDualPlane("GOAL-W7-EXCAS", objects.KindGoal))

	cas, err := env.fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	casBlob, err := cas.GetFilePathForID("GOAL-W7-EXCAS")
	require.NoError(t, err)
	require.NoError(t, fileutil.Remove(casBlob))
	require.NoError(t, env.fos.checkObjectExists(env.cliCtx, "GOAL-W7-EXCAS", objects.KindGoal, ""))

	legacyFile := filepath.Join(env.root, "legacy-exists.yaml")
	require.NoError(t, fileutil.WriteFile(legacyFile, []byte("id: GOAL-W7-LEG\n"), paths.FilePerm600))
	assert.ErrorIs(t, env.fos.checkObjectExists(env.cliCtx, "GOAL-W7-LEG", objects.KindGoal, legacyFile), ErrObjectExists)

	// marshalObjectForCreation: valid and error path
	data, err := env.fos.marshalObjectForCreation(map[string]any{objects.FieldKeyID: "GOAL-W7-M1", objects.FieldKeyKind: objects.KindGoal}, "m.yaml")
	require.NoError(t, err)
	assert.NotEmpty(t, data)
	_, err = env.fos.marshalObjectForCreation(map[string]any{"bad": wave7BadYAML{}}, "bad.yaml")
	require.Error(t, err)
}

func TestStorageWave7FileCRUD_WriteObjectToStreamAndCASHelpers(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave1TestEnv(t)

	// writeObjectToStream: invalid YAML, new record with & without created_at, duplicate record update
	err := env.fos.writeObjectToStream(env.cliCtx, "CMD-W7-BAD", objects.KindCommandMetric, []byte(":\t[invalid"))
	require.Error(t, err)

	cmdData := []byte("id: CMD-W7-S1\nkind: command_metric\nstatus: completed\nevent_type: run\ncreated_at: 2026-06-01T10:00:00Z\n")
	require.NoError(t, env.fos.writeObjectToStorage(env.cliCtx, "CMD-W7-S1", objects.KindCommandMetric, "", cmdData, env.secCtx, false))
	// Second write for same ID hits duplicate stream location branch
	require.NoError(t, env.fos.writeObjectToStream(env.cliCtx, "CMD-W7-S1", objects.KindCommandMetric, cmdData))

	noTSData := []byte("id: CMD-W7-S2\nkind: command_metric\nstatus: completed\n")
	require.NoError(t, env.fos.writeObjectToStream(env.cliCtx, "CMD-W7-S2", objects.KindCommandMetric, noTSData))

	// writeObjectToStorage repo write guard failure on non-temp project root
	guardFOS := &FileObjectStorage{projectRoot: "/nonexistent/non-temp/zqk-repo-guard"}
	require.Error(t, guardFOS.writeObjectToStorage(env.cliCtx, "GOAL-W7-GUARD", objects.KindGoal, "", []byte("id: GOAL-W7-GUARD\n"), env.secCtx, false))

	// writeObjectToCAS unknown kind error
	err = env.fos.writeObjectToCAS(env.cliCtx, "UNK-1", "wave7_unknown_kind", "x.yaml", []byte("id: UNK-1\n"), env.secCtx)
	require.Error(t, err)

	// createCASObjectWithTracking: with bucketDir, without bucketDir, and error
	stub := &wave7StubCASPutProvider{}
	require.NoError(t, env.fos.createCASObjectWithTracking(env.cliCtx, env.secCtx, stub, "GOAL-W7-P1", objects.KindGoal, []byte("a: 1\n"), "/tmp/b1"))
	assert.Equal(t, "/tmp/b1", stub.lastBucket)
	require.NoError(t, env.fos.createCASObjectWithTracking(env.cliCtx, env.secCtx, stub, "GOAL-W7-P2", objects.KindGoal, []byte("a: 1\n"), ""))
	stub.createErr = errors.New("cas put failed")
	require.Error(t, env.fos.createCASObjectWithTracking(env.cliCtx, env.secCtx, stub, "GOAL-W7-P3", objects.KindGoal, []byte("a: 1\n"), ""))

	// applyKeystoreCASPermissions: non-keystore, GetFilePathForID error, Chmod error, success chmod
	applyKeystoreCASPermissions(stub, "GOAL-W7-P1", objects.KindGoal)
	stub.filePathErr = errors.New("missing path")
	applyKeystoreCASPermissions(stub, "KEY-W7-P1", objects.KindKeystoreEntry)
	stub.filePathErr = nil
	stub.filePath = filepath.Join(env.root, "does-not-exist-ks.yaml")
	applyKeystoreCASPermissions(stub, "KEY-W7-P1", objects.KindKeystoreEntry)
	ksFile := filepath.Join(env.root, "ks-perm.yaml")
	require.NoError(t, fileutil.WriteFile(ksFile, []byte("secret: true\n"), paths.FilePerm644))
	stub.filePath = ksFile
	applyKeystoreCASPermissions(stub, "KEY-W7-P1", objects.KindKeystoreEntry)

	// registerCreatedObjectHash: stream skip, unknown kind skip, normal & bulk async
	env.fos.registerCreatedObjectHash(env.cliCtx, "CMD-W7-S1", objects.KindCommandMetric, "x.yaml", cmdData)
	env.fos.registerCreatedObjectHash(env.cliCtx, "UNK-1", "wave7_unknown_kind", "x.yaml", cmdData)
	env.fos.registerCreatedObjectHash(crud.WithBulkCreateDeferFlushAll(env.cliCtx), "GOAL-W7-H1", objects.KindGoal, "GOAL-W7-H1.yaml", []byte("id: GOAL-W7-H1\n"))
	env.fos.registerCreatedObjectHash(env.cliCtx, "GOAL-W7-H2", objects.KindGoal, "GOAL-W7-H2.yaml", []byte("id: GOAL-W7-H2\n"))
}

func TestStorageWave7FileCRUD_ResolveBucketWriteToFileFinalizeAndApplyBuffer(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	env := newWave1TestEnv(t)

	// resolveCASBucketDir: invalid YAML, registry lookup, and empty-registry month fallback
	assert.Empty(t, env.fos.resolveCASBucketDir(env.cliCtx, env.secCtx, "AUD-BAD", objects.KindAuditEvent, "a.yaml", []byte(":\t[bad")))
	audYAML := []byte("id: AUD-W7-B1\nkind: audit_event\ncreated_at: \"2026-08-15T12:00:00Z\"\n")
	bucketDir := env.fos.resolveCASBucketDir(env.cliCtx, env.secCtx, "AUD-W7-B1", objects.KindAuditEvent, "AUD-W7-B1.yaml", audYAML)
	assert.Contains(t, bucketDir, "2026-08")
	initCtx := WithBucketStrategyRegistryInitialization(env.cliCtx)
	fallbackBucket := env.fos.resolveCASBucketDir(initCtx, env.secCtx, "AUD-W7-B2", objects.KindAuditEvent, "AUD-W7-B2.yaml", audYAML)
	assert.Contains(t, fallbackBucket, "2026-08")

	// writeObjectToFile: normal file, keystore file perm, write error (target is directory)
	outFile := filepath.Join(env.root, "direct-goal.yaml")
	require.NoError(t, env.fos.writeObjectToFile(env.cliCtx, "GOAL-W7-F1", objects.KindGoal, outFile, []byte("id: GOAL-W7-F1\nkind: goal\n")))
	ksFile := filepath.Join(env.root, "direct-ks.yaml")
	require.NoError(t, env.fos.writeObjectToFile(env.cliCtx, "KEY-W7-F1", objects.KindKeystoreEntry, ksFile, []byte("id: KEY-W7-F1\nkind: keystore_entry\n")))
	dirTarget := filepath.Join(env.root, "is-a-dir")
	require.NoError(t, fileutil.MkdirAll(dirTarget, paths.DirPerm755))
	require.Error(t, env.fos.writeObjectToFile(env.cliCtx, "GOAL-W7-F2", objects.KindGoal, dirTarget, []byte("id: GOAL-W7-F2\n")))

	// applyCreateFromBuffer: empty data error, unknown kind error, membrane write error, draft, live, superseded
	require.Error(t, env.fos.applyCreateFromBuffer(env.cliCtx, "GOAL-W7-EMPTY", objects.KindGoal, nil, env.secCtx))
	require.Error(t, env.fos.applyCreateFromBuffer(env.cliCtx, "UNK-1", "wave7_unknown_kind", []byte("id: UNK-1\n"), env.secCtx))
	promoteCtx := pkgctx.WithPromoteOnCreate(env.cliCtx)
	require.Error(t, env.fos.applyCreateFromBuffer(promoteCtx, "CRIT-W7-NOCAT", objects.KindCriteria, []byte("id: CRIT-W7-NOCAT\nkind: criteria\nstatus: active\n"), env.secCtx))

	draftBufID := "GOAL-W7-BUFDRAFT"
	draftBufYAML := []byte("id: " + draftBufID + "\nkind: goal\ntitle: Buffer Draft\ndescription: Buffer draft desc\nstatus: originated\n")
	require.NoError(t, env.fos.applyCreateFromBuffer(env.cliCtx, draftBufID, objects.KindGoal, draftBufYAML, env.secCtx))

	liveBufID := "GOAL-W7-BUFLIVE"
	liveBufYAML := []byte("id: " + liveBufID + "\nkind: goal\ntitle: Buffer Live\ndescription: Buffer live desc\nstatus: active\n")
	require.NoError(t, env.fos.applyCreateFromBuffer(env.cliCtx, liveBufID, objects.KindGoal, liveBufYAML, env.secCtx))

	// Superseded draft create when CAS already maps ID -> returns nil cleanly
	supersededYAML := []byte("id: " + liveBufID + "\nkind: goal\ntitle: Draft Shadow\ndescription: Desc\nstatus: originated\n")
	require.NoError(t, env.fos.applyCreateFromBuffer(env.cliCtx, liveBufID, objects.KindGoal, supersededYAML, env.secCtx))

	// resolveActualObjectFilePath: fallback when object missing, real path when present
	assert.Equal(t, "/fallback.yaml", env.fos.resolveActualObjectFilePath("GOAL-W7-NONE", objects.KindGoal, "/fallback.yaml"))
	assert.NotEqual(t, "/fallback.yaml", env.fos.resolveActualObjectFilePath(liveBufID, objects.KindGoal, "/fallback.yaml"))

	// finalizeObjectCreation workstream constraint failure rolls back filePath
	wsTemp := filepath.Join(env.root, "ws-rollback.yaml")
	require.NoError(t, fileutil.WriteFile(wsTemp, []byte("id: WS-W7-MISSING\n"), paths.FilePerm600))
	require.Error(t, env.fos.finalizeObjectCreation(env.cliCtx, "WS-W7-MISSING", objects.KindWorkstream, wsTemp, env.secCtx))
	assert.False(t, fileutil.Exists(wsTemp))

	// Empty data on stream-enabled kind returns nil
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	require.NoError(t, env.fos.applyCreateFromBuffer(env.cliCtx, "CMD-W7-MIN", objects.KindCommandMetric, nil, env.secCtx))
}

func TestStorageWave7FileCRUD_DeleteImplGuardsDraftStreamAndCAS(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave1TestEnv(t)

	// Non-CLI context rejected
	require.Error(t, env.fos.deleteImpl(env.ctx, env.secCtx, "GOAL-W7-NOEXIST", false))
	// Missing object rejected
	require.Error(t, env.fos.deleteImpl(env.cliCtx, env.secCtx, "GOAL-W7-NOEXIST", false))

	// Permission denied
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-DELPERM", "Perm Goal")
	readOnlySec := &pkgctx.SecurityContext{AccountID: "ACC-RO", Permissions: []string{"read:*"}}
	require.Error(t, env.fos.deleteImpl(env.cliCtx, readOnlySec, "GOAL-W7-DELPERM", false))

	// Protected scheduler job SCH-maintenance-wal
	schCAS, err := env.fos.getContentAddressableStorage(objects.KindSchedulerJob)
	require.NoError(t, err)
	require.NoError(t, schCAS.Create("SCH-maintenance-wal", []byte("id: SCH-maintenance-wal\nkind: scheduler_job\nstatus: pending\n")))
	err = env.fos.deleteImpl(env.cliCtx, env.secCtx, "SCH-maintenance-wal", false)
	require.Error(t, err)

	// Clear WAL/write buffer so deleteImpl exercises direct draft, stream, and CAS delete paths
	env.fos.storeWriteBuffer(nil)
	env.fos.storeWAL(nil)

	// Draft plane delete via deleteImpl
	draftID := "GOAL-W7-DELDRAFT"
	draftData := []byte("id: " + draftID + "\nkind: goal\ntitle: Draft Delete\ndescription: Desc\nstatus: originated\n")
	require.NoError(t, env.fos.WriteObjectToDraftPlane(draftID, objects.KindGoal, draftData))
	allowCtx := pkgctx.WithAllowCoreObjectDelete(env.cliCtx)
	require.NoError(t, env.fos.deleteImpl(allowCtx, env.secCtx, draftID, false))
	assert.False(t, env.fos.objectDraftPlaneExists(objects.KindGoal, draftID))

	// Stream-backed delete via deleteImpl
	cmdData := []byte("id: CMD-W7-DELSTR\nkind: command_metric\nstatus: completed\ncreated_at: 2026-06-02T10:00:00Z\n")
	require.NoError(t, env.fos.writeObjectToStream(env.cliCtx, "CMD-W7-DELSTR", objects.KindCommandMetric, cmdData))
	require.NoError(t, env.fos.deleteImpl(env.cliCtx, env.secCtx, "CMD-W7-DELSTR", false))

	// CAS delete via deleteImpl (goal + audit_event high-volume cache cleanup) + unknown kind error on deleteCASObject
	require.NoError(t, env.fos.deleteImpl(allowCtx, env.secCtx, "GOAL-W7-DELPERM", false))
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	seedWave7AuditEventCAS(t, env, "AUD-W7-DELCAS", "2026-06-11T00:00:00Z", "2026-06")
	require.NoError(t, env.fos.deleteImpl(allowCtx, env.secCtx, "AUD-W7-DELCAS", false))
	err = env.fos.deleteCASObject(env.cliCtx, env.secCtx, "UNK-1", "wave7_unknown_kind", map[string]any{}, false, nil)
	require.Error(t, err)
}

func TestStorageWave7FileCRUD_DeleteWALWriteBehindLegacyAndDependents(t *testing.T) {
	env := newWave1TestEnv(t)

	// appendDeleteToWAL: nil wal returns nil, wal+nil buf returns nil, wal+buf appends
	env.fos.storeWAL(nil)
	env.fos.storeWriteBuffer(nil)
	require.NoError(t, env.fos.appendDeleteToWAL(objects.KindGoal, "GOAL-W7-W1"))
	wal, err := NewObjectWAL(env.root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("close wal: %v", closeErr)
		}
	})
	buf := NewObjectWriteBuffer()
	env.fos.storeWAL(wal)
	require.NoError(t, env.fos.appendDeleteToWAL(objects.KindGoal, "GOAL-W7-W1"))
	env.fos.storeWriteBuffer(buf)
	require.NoError(t, env.fos.appendDeleteToWAL(objects.KindGoal, "GOAL-W7-W2"))
	assert.Equal(t, 1, buf.Len())

	// deleteImpl with WAL+buf hits applyCLIDurableDelete; enqueueWriteBehindDelete also succeeds
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-DURDEL", "Durable Del")
	existing, err := env.fos.Read(env.cliCtx, env.secCtx, "GOAL-W7-DURDEL")
	require.NoError(t, err)
	allowCtx := pkgctx.WithAllowCoreObjectDelete(env.cliCtx)
	require.NoError(t, env.fos.deleteImpl(allowCtx, env.secCtx, "GOAL-W7-DURDEL", false))
	require.NoError(t, env.fos.enqueueWriteBehindDelete(allowCtx, env.secCtx, "GOAL-W7-WB", objects.KindGoal, existing, false, nil))

	// resolveDeleteDependents: leaf kind skips lookup
	deps, err := env.fos.resolveDeleteDependents(env.cliCtx, env.secCtx, "SCH-W7-LEAF", objects.KindSchedulerJob, false)
	require.NoError(t, err)
	assert.Empty(t, deps)

	// resolveDeleteDependents: non-leaf with dependent -> blocked, unlink, and cascade
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-PARENT", "Parent Goal")
	reqObj := map[string]any{
		objects.FieldKeyID:            "REQ-W7-CHILD",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Child Req",
		objects.FieldKeyDescription:   "References parent goal",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyGoalRefs:      []string{"GOAL-W7-PARENT"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	CreateCASVisible(t, env.fos, env.cliCtx, env.secCtx, reqObj, "active")
	updateReverseReferenceIndexOnCreateForProject(env.root, "REQ-W7-CHILD", reqObj)

	_, err = env.fos.resolveDeleteDependents(allowCtx, env.secCtx, "GOAL-W7-PARENT", objects.KindGoal, false)
	require.Error(t, err)
	deps, err = env.fos.resolveDeleteDependents(WithUnlinkReferencesBeforeDelete(allowCtx), env.secCtx, "GOAL-W7-PARENT", objects.KindGoal, false)
	require.NoError(t, err)
	assert.Empty(t, deps)

	// Fresh child and test cascade=true branch
	reqObj2 := map[string]any{
		objects.FieldKeyID:            "REQ-W7-CHILD2",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Child Req 2",
		objects.FieldKeyDescription:   "References parent goal for cascade",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyGoalRefs:      []string{"GOAL-W7-PARENT"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	CreateCASVisible(t, env.fos, env.cliCtx, env.secCtx, reqObj2, "active")
	updateReverseReferenceIndexOnCreateForProject(env.root, "REQ-W7-CHILD2", reqObj2)
	deps, err = env.fos.resolveDeleteDependents(allowCtx, env.secCtx, "GOAL-W7-PARENT", objects.KindGoal, true)
	require.NoError(t, err)
	assert.NotEmpty(t, deps)
}

func TestStorageWave7FileCRUD_DeleteLegacyFileObjectBranches(t *testing.T) {
	env := newWave1TestEnv(t)

	// Missing object -> getObjectFilePath error
	err := env.fos.deleteLegacyFileObject(env.cliCtx, env.secCtx, "GOAL-W7-LEG-MISS", objects.KindGoal, map[string]any{}, false, nil)
	require.Error(t, err)

	// Existing CAS/file object deleted via deleteLegacyFileObject + hash registry cleanup
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-LEG-OK", "Legacy Del OK")
	existing, err := env.fos.Read(env.cliCtx, env.secCtx, "GOAL-W7-LEG-OK")
	require.NoError(t, err)
	require.NoError(t, env.fos.deleteLegacyFileObject(env.cliCtx, env.secCtx, "GOAL-W7-LEG-OK", objects.KindGoal, existing, false, nil))

	// Audit event legacy delete hits high-volume cache cleanup branch
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	seedWave7AuditEventCAS(t, env, "AUD-W7-LEG01", "2026-06-10T00:00:00Z", "2026-06")
	audExisting := map[string]any{objects.FieldKeyID: "AUD-W7-LEG01", objects.FieldKeyKind: objects.KindAuditEvent}
	require.NoError(t, env.fos.deleteLegacyFileObject(env.cliCtx, env.secCtx, "AUD-W7-LEG01", objects.KindAuditEvent, audExisting, false, nil))
}

func TestStorageWave7FileCRUD_DeleteErrorAndStreamLegacyBranches(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave1TestEnv(t)
	allowCtx := pkgctx.WithAllowCoreObjectDelete(env.cliCtx)

	// Core kernel hard delete denied without allow flag
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-COREDEL", "Core Goal")
	require.Error(t, env.fos.deleteImpl(env.cliCtx, env.secCtx, "GOAL-W7-COREDEL", false))

	// deleteImpl with dependents fails closed when cascade=false
	reqObj := map[string]any{
		objects.FieldKeyID: "REQ-W7-DELDEP", objects.FieldKeyKind: objects.KindRequirement,
		objects.FieldKeyTitle: "Dep Req", objects.FieldKeyDescription: "Refs core goal",
		objects.FieldKeyStatus: "active", objects.FieldKeyGoalRefs: []string{"GOAL-W7-COREDEL"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	CreateCASVisible(t, env.fos, env.cliCtx, env.secCtx, reqObj, "active")
	updateReverseReferenceIndexOnCreateForProject(env.root, "REQ-W7-DELDEP", reqObj)
	require.Error(t, env.fos.deleteImpl(allowCtx, env.secCtx, "GOAL-W7-COREDEL", false))

	// deleteCASObject returns wrapped error when CAS blob does not exist
	require.Error(t, env.fos.deleteCASObject(allowCtx, env.secCtx, "GOAL-W7-CASMISS", objects.KindGoal, map[string]any{}, false, nil))

	// applyCLIDurableDelete & enqueueWriteBehindDelete error paths (unknown kind + closed WAL)
	wal, err := NewObjectWAL(env.root)
	require.NoError(t, err)
	env.fos.storeWAL(wal)
	env.fos.storeWriteBuffer(NewObjectWriteBuffer())
	require.Error(t, env.fos.applyCLIDurableDelete(allowCtx, env.secCtx, "UNK-1", "wave7_unknown_kind", map[string]any{}))
	require.NoError(t, wal.Close())
	require.Error(t, env.fos.applyCLIDurableDelete(allowCtx, env.secCtx, "GOAL-W7-COREDEL", objects.KindGoal, map[string]any{}))
	require.Error(t, env.fos.enqueueWriteBehindDelete(allowCtx, env.secCtx, "GOAL-W7-COREDEL", objects.KindGoal, map[string]any{}, false, nil))
	env.fos.storeWAL(nil)
	env.fos.storeWriteBuffer(nil)

	// deleteLegacyFileObject stream location path (segment:offset) and non-empty dir remove error
	cmdData := []byte("id: CMD-W7-LEGSTR\nkind: command_metric\nstatus: completed\ncreated_at: 2026-06-03T10:00:00Z\n")
	require.NoError(t, env.fos.writeObjectToStream(env.cliCtx, "CMD-W7-LEGSTR", objects.KindCommandMetric, cmdData))
	require.NoError(t, env.fos.deleteLegacyFileObject(env.cliCtx, env.secCtx, "CMD-W7-LEGSTR", objects.KindCommandMetric, map[string]any{objects.FieldKeyID: "CMD-W7-LEGSTR"}, false, nil))

	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-W7-DIRERR", "Dir Err")
	cas, err := env.fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	blobPath, err := cas.GetFilePathForID("GOAL-W7-DIRERR")
	require.NoError(t, err)
	require.NoError(t, fileutil.Remove(blobPath))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blobPath, "nested"), paths.DirPerm755))
	require.Error(t, env.fos.deleteLegacyFileObject(allowCtx, env.secCtx, "GOAL-W7-DIRERR", objects.KindGoal, map[string]any{objects.FieldKeyID: "GOAL-W7-DIRERR"}, false, nil))

	// deleteLegacyFileObject on stream current-state overlay file (IsStreamCurrentPath)
	curData := []byte("id: CMD-W7-CUR\nkind: command_metric\nstatus: completed\n")
	require.NoError(t, WriteStreamBackedCurrentState(env.root, objects.KindCommandMetric, "CMD-W7-CUR", curData))
	require.NoError(t, env.fos.deleteLegacyFileObject(env.cliCtx, env.secCtx, "CMD-W7-CUR", objects.KindCommandMetric, map[string]any{objects.FieldKeyID: "CMD-W7-CUR"}, false, nil))

	// deleteDraftPlaneObject remove error when draft path is a non-empty directory
	dirDraftPath := env.fos.objectDraftPlanePath(objects.KindGoal, "GOAL-W7-DELDIR")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirDraftPath, "nested"), paths.DirPerm755))
	require.Error(t, env.fos.deleteDraftPlaneObject(allowCtx, env.secCtx, "GOAL-W7-DELDIR", objects.KindGoal, map[string]any{}, false, nil))

	// Unknown kind lookupBucketDirFromRegistry returns empty
	assert.Empty(t, env.fos.lookupBucketDirFromRegistry(env.cliCtx, env.secCtx, "UNK-1", "wave7_unknown_kind", "x.yaml", map[string]any{}))

	// touchProcessDirectory & stream-delete error branches using an isolated FileObjectStorage (race-free)
	badFOS := &FileObjectStorage{
		processDir:  filepath.Join(env.root, "bad\x00proc"),
		projectRoot: filepath.Join(env.root, "bad\x00root"),
		casCache:    env.fos.casCache,
	}
	require.NoError(t, badFOS.finalizeObjectCreation(WithDeferAuditEvents(env.cliCtx), "GOAL-W7-TOUCH", objects.KindGoal, "", env.secCtx))
	require.NoError(t, badFOS.deleteStreamBackedObject(WithDeferAuditEvents(env.cliCtx), env.secCtx, "CMD-W7-TOUCH", objects.KindCommandMetric, map[string]any{}))
}

func TestStorageWave7FileCRUD_ListCAS_HelpersAndDateRange(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	env := newWave1TestEnv(t)

	// Pure helper boundary checks
	assert.Nil(t, idxFromCAS(nil))
	assert.Equal(t, []string{"b", "c"}, slicePageIDs([]string{"a", "b", "c", "d"}, 1, 2))
	assert.Equal(t, []string{"b", "c", "d"}, slicePageIDs([]string{"a", "b", "c", "d"}, 1, 0))
	objs := []map[string]any{{"id": "1"}, {"id": "2"}}
	assert.Empty(t, sliceObjectPage(objs, 5, 2))
	assert.Len(t, sliceObjectPage(objs, 0, 0), 2)
	assert.Equal(t, 2000, computeOlderThanCacheRequestCount(0, 0))
	assert.Equal(t, 200, computeOlderThanCacheRequestCount(50, 50))
	assert.Equal(t, 2000, computeOlderThanCacheRequestCount(1000, 500))
	assert.Equal(t, 2500, computeOlderThanCacheRequestCount(2000, 500))

	// Unknown kind error in listCASPath and loadCASListPageByIDs
	_, err := env.fos.listCASPath(env.cliCtx, env.secCtx, env.storageCtx, ListFilter{Kind: "wave7_unknown_kind"}, 10, false, env.eventLogger)
	require.Error(t, err)
	_, err = env.fos.loadCASListPageByIDs(env.cliCtx, ListFilter{Kind: "wave7_unknown_kind"}, []string{"X-1"})
	require.Error(t, err)

	// Seed 2 bucketed audit events in CAS
	t1 := time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	seedWave7AuditEventCAS(t, env, "AUD-W7-L1", t1.Format(time.RFC3339), "2026-06")
	seedWave7AuditEventCAS(t, env, "AUD-W7-L2", t2.Format(time.RFC3339), "2026-06")

	// listAuditEventDateRange (cache not populated for this root yet)
	rangeFilter := ListFilter{
		Kind:    objects.KindAuditEvent,
		SortBy:  objects.FieldKeyCreatedAt,
		SortAsc: true,
		Filters: map[string]any{
			objects.FieldKeyCreatedAt: map[string]any{
				"$gte": "2026-06-09T00:00:00Z",
				"$lte": "2026-06-15T00:00:00Z",
			},
		},
	}
	dateRes, handled, err := env.fos.listAuditEventDateRange(env.cliCtx, rangeFilter, 10, true)
	require.NoError(t, err)
	require.True(t, handled)
	assert.Len(t, dateRes.Objects, 2)

	// Empty date range returns handled=false
	emptyRangeFilter := rangeFilter
	emptyRangeFilter.Filters = map[string]any{
		objects.FieldKeyCreatedAt: map[string]any{
			"$gte": "2020-01-01T00:00:00Z",
			"$lte": "2020-01-02T00:00:00Z",
		},
	}
	_, handled, err = env.fos.listAuditEventDateRange(env.cliCtx, emptyRangeFilter, 10, false)
	require.NoError(t, err)
	assert.False(t, handled)
}

func TestStorageWave7FileCRUD_ListCAS_HighVolumeAndOldestIDs(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	env := newWave1TestEnv(t)

	t1 := time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	p1 := seedWave7AuditEventCAS(t, env, "AUD-W7-HV1", t1.Format(time.RFC3339), "2026-06")
	p2 := seedWave7AuditEventCAS(t, env, "AUD-W7-HV2", t2.Format(time.RFC3339), "2026-06")

	rangeFilter := ListFilter{
		Kind: objects.KindAuditEvent, SortBy: objects.FieldKeyCreatedAt, SortAsc: true,
		Filters: map[string]any{objects.FieldKeyCreatedAt: map[string]any{"$gte": "2026-06-09T00:00:00Z", "$lte": "2026-06-15T00:00:00Z"}},
	}

	ResetGlobalHighVolumeEventCacheForTesting()
	cache := GetGlobalHighVolumeEventCache()
	require.NotNil(t, cache)
	t.Cleanup(func() { ResetGlobalHighVolumeEventCacheForTesting() })
	cache.Set(&HighVolumeEventCacheEntry{ID: "AUD-W7-HV1", Kind: objects.KindAuditEvent, CreatedAt: t1, FilePath: p1, Exists: true})
	cache.Set(&HighVolumeEventCacheEntry{ID: "AUD-W7-HV2", Kind: objects.KindAuditEvent, CreatedAt: t2, FilePath: p2, Exists: true})
	cache.mu.Lock()
	cache.metadata = &HighVolumeEventCacheMetadata{Version: highVolumeEventCacheVersion, BuildTime: time.Now().UTC(), ProjectRoot: env.root, EntryCount: 2}
	cache.mu.Unlock()

	hvRes, handled, err := env.fos.listHighVolumeCacheTimeWindow(env.cliCtx, rangeFilter, 10, true, env.eventLogger)
	require.NoError(t, err)
	require.True(t, handled)
	assert.Len(t, hvRes.Objects, 2)

	sparseFilter := rangeFilter
	sparseFilter.Offset = 10
	_, handled, err = env.fos.listHighVolumeCacheTimeWindow(env.cliCtx, sparseFilter, 0, false, env.eventLogger)
	require.NoError(t, err)
	assert.False(t, handled)

	olderFilter := ListFilter{
		Kind:    objects.KindAuditEvent,
		SortBy:  objects.FieldKeyCreatedAt,
		SortAsc: true,
		Filters: map[string]any{objects.FieldKeyCreatedAt: map[string]any{"$lt": "2026-06-15T00:00:00Z"}},
	}
	olderRes, handled, err := env.fos.listHighVolumeCacheOlderThan(env.cliCtx, olderFilter, 10)
	require.NoError(t, err)
	require.True(t, handled)
	assert.Len(t, olderRes.Objects, 2)

	noneOlderFilter := olderFilter
	noneOlderFilter.Filters = map[string]any{objects.FieldKeyCreatedAt: map[string]any{"$lt": "2020-01-01T00:00:00Z"}}
	_, handled, err = env.fos.listHighVolumeCacheOlderThan(env.cliCtx, noneOlderFilter, 10)
	require.NoError(t, err)
	assert.False(t, handled)

	cas, err := env.fos.getContentAddressableStorage(objects.KindAuditEvent)
	require.NoError(t, err)
	oldestFilter := ListFilter{Kind: objects.KindAuditEvent, SortBy: objects.FieldKeyCreatedAt, SortAsc: true}
	oldestRes, handled, err := env.fos.listCASOldestIDs(env.cliCtx, idxFromCAS(cas), oldestFilter, 10, true)
	require.NoError(t, err)
	require.True(t, handled)
	assert.Len(t, oldestRes.Objects, 2)

	oldestFilter.Offset = 50
	_, handled, err = env.fos.listCASOldestIDs(env.cliCtx, idxFromCAS(cas), oldestFilter, 10, false)
	require.NoError(t, err)
	assert.False(t, handled)

	fullRes, err := env.fos.listCASPath(env.cliCtx, env.secCtx, env.storageCtx, rangeFilter, 10, true, env.eventLogger)
	require.NoError(t, err)
	assert.Len(t, fullRes.Objects, 2)
}
