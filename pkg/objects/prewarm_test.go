package objects

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrewarm_InitializeKindMapperSync(t *testing.T) {
	ResetGlobalKindMapperForTesting()
	t.Cleanup(ResetGlobalKindMapperForTesting)

	// Negative boundary: empty project root must be a safe no-op without panicking.
	require.NotPanics(t, func() {
		InitializeKindMapperForProjectRoot("")
	})

	tmpDir := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(tmpDir)
	specsDir := filepath.Join(tmpDir, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(processDir, "backlog_items")))
	require.NoError(t, fileutil.EnsureDir(specsDir))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(specsDir, "backlog_item.yaml"),
		[]byte("ontology: backlog_item\n"),
	))

	// Operational proof: synchronous kind mapper initialization configures directories
	// and discovers kinds immediately without spawning background prewarm work.
	require.NotPanics(t, func() {
		InitializeKindMapperForProjectRoot(tmpDir)
	})

	mapper := GetGlobalKindMapper()
	require.NotNil(t, mapper)
	gotProcessDir, gotSpecsDir := mapper.GetDirectories()
	assert.Equal(t, processDir, gotProcessDir)
	assert.Equal(t, specsDir, gotSpecsDir)
	assert.Contains(t, mapper.GetAllKinds(), "backlog_item", "global kind mapper should discover kinds synchronously")

	// DrainPrewarmForTesting returns immediately because no background prewarm goroutine was launched.
	DrainPrewarmForTesting()
}
