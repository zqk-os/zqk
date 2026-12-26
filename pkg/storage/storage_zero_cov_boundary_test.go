package storage

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type blockingCASIndexTarget struct {
	kindDir   string
	idx       *filecas.IDIndex
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
}

func (b *blockingCASIndexTarget) GetKindDir() string {
	return b.kindDir
}

func (b *blockingCASIndexTarget) GetIndex() *filecas.IDIndex {
	b.enterOnce.Do(func() {
		close(b.entered)
	})
	<-b.release
	return b.idx
}

func TestStorageBoundary_SyncCASIndexMapping_EmptyAndHappyPath(t *testing.T) {
	require.NoError(t, SyncCASIndexMapping("", objects.KindAgentTask, "ATK-EMPTY-1"))

	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:     "ATK-SYNC-1",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyTitle:  "Sync CAS Index Target",
	}
	require.NoError(t, fos.Create(ctx, secCtx, obj))

	require.NoError(t, SyncCASIndexMapping(tmpDir, objects.KindAgentTask, "ATK-SYNC-1"))
	require.NoError(t, SyncCASIndexMapping(tmpDir, objects.KindAgentTask, ""))
}

func TestStorageBoundary_SyncCASIndexMapping_FlushError(t *testing.T) {
	tmpDir := t.TempDir()
	kind := objects.KindAgentTask
	kindDir := filepath.Join(tmpDir, paths.ProcessDir, objects.GetDirectoryFromKind(kind))
	require.NoError(t, fileutil.EnsureDir(kindDir))

	casStore := filecas.NewContentAddressableStorage(kindDir, kind)
	require.NotNil(t, casStore)

	target := &blockingCASIndexTarget{
		kindDir: kindDir,
		idx:     casStore.GetIndex(),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}

	q := caspkg.NewListingIndexWriteQueueForTest()
	caspkg.SetListingIndexWriteQueueFactory(func(root string) *caspkg.ListingIndexWriteQueue {
		if root == tmpDir {
			return q
		}
		return caspkg.GetGlobalListingIndexWriteQueue()
	})
	t.Cleanup(func() {
		close(target.release)
		require.NoError(t, q.Shutdown())
		caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()
	})

	const sampleHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	require.NoError(t, q.EnqueueUpdate(kind, "ATK-BLOCKED-1", sampleHash, target))
	<-target.entered

	err := SyncCASIndexMapping(tmpDir, kind, "ATK-BLOCKED-1")
	require.Error(t, err)
}

func TestStorageBoundary_DeleteObjectDraftFile_EmptyArgsAndNotExist(t *testing.T) {
	tmpDir := t.TempDir()

	require.NoError(t, DeleteObjectDraftFile("", objects.KindAgentTask, "ATK-1"))
	require.NoError(t, DeleteObjectDraftFile(tmpDir, "", "ATK-1"))
	require.NoError(t, DeleteObjectDraftFile(tmpDir, objects.KindAgentTask, ""))

	// Non-existent file hits IsNotExist skip and best-effort shard/parent cleanup error paths.
	require.NoError(t, DeleteObjectDraftFile(tmpDir, objects.KindAgentTask, "ATK-MISSING-1"))
}

func TestStorageBoundary_DeleteObjectDraftFile_RemovesFileAndEmptyDirs(t *testing.T) {
	tmpDir := t.TempDir()
	kind := objects.KindAgentTask
	id := "ATK-DRAFT-SINGLE-1"

	draftPath := ObjectDraftPlanePath(tmpDir, kind, id)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(draftPath)))
	require.NoError(t, fileutil.WriteFile(draftPath, []byte("id: "+id+"\n"), paths.FilePerm644))

	require.NoError(t, DeleteObjectDraftFile(tmpDir, kind, id))

	_, statErr := fileutil.Stat(draftPath)
	require.True(t, fileutil.IsNotExist(statErr))
	_, shardErr := fileutil.Stat(filepath.Dir(draftPath))
	require.True(t, fileutil.IsNotExist(shardErr))
	_, kindErr := fileutil.Stat(filepath.Dir(filepath.Dir(draftPath)))
	require.True(t, fileutil.IsNotExist(kindErr))
}

func TestStorageBoundary_DeleteObjectDraftFile_NonEmptyShardAndRemoveError(t *testing.T) {
	tmpDir := t.TempDir()
	kind := objects.KindAgentTask
	id := "ATK-DRAFT-SIBLING-1"

	draftPath := ObjectDraftPlanePath(tmpDir, kind, id)
	shardDir := filepath.Dir(draftPath)
	require.NoError(t, fileutil.EnsureDir(shardDir))
	require.NoError(t, fileutil.WriteFile(draftPath, []byte("id: "+id+"\n"), paths.FilePerm644))
	siblingPath := filepath.Join(shardDir, "sibling.yaml")
	require.NoError(t, fileutil.WriteFile(siblingPath, []byte("id: sibling\n"), paths.FilePerm644))

	require.NoError(t, DeleteObjectDraftFile(tmpDir, kind, id))
	_, statSiblingErr := fileutil.Stat(siblingPath)
	require.NoError(t, statSiblingErr)

	// Place a non-empty directory at the draft file path so fileutil.Remove fails with ENOTEMPTY.
	blockedID := "ATK-DRAFT-BLOCKED-1"
	blockedPath := ObjectDraftPlanePath(tmpDir, kind, blockedID)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(blockedPath, "nested")))

	err := DeleteObjectDraftFile(tmpDir, kind, blockedID)
	require.Error(t, err)
	require.Contains(t, err.Error(), blockedID)
}
