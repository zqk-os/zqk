package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRebuildCASKindIndexAndHashes_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	kindDir := filepath.Join(t.TempDir(), "goals")
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))

	data := []byte("id: GOAL-379\nkind: goal\ntitle: Rebuild index and hashes\n")
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	filename := hashHex + ".yaml"
	require.NoError(t, fileutil.WriteFile(filepath.Join(kindDir, filename), data, paths.FilePerm644))

	ctx := context.Background()
	res, err := RebuildCASKindIndexAndHashes(ctx, kindDir, "goal", false)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 1, res.IndexedCount)
	assert.Equal(t, 1, res.HashesCount)

	// Verify .goal.index was rebuilt.
	cas := filecas.NewContentAddressableStorage(kindDir, "goal")
	gotHash, err := cas.GetHashForID("GOAL-379")
	require.NoError(t, err)
	assert.Equal(t, hashHex, gotHash)

	// Verify .goal.hashes was rebuilt.
	hr := NewHashRegistry(ctx, "goal", kindDir)
	hr.SetSkipShutdownCoordinatorCheck(true)
	defer func() {
		_ = hr.Drain(ctx)
	}()
	require.NoError(t, hr.Load())
	assert.Equal(t, hashHex, hr.GetHash(filename))
}
