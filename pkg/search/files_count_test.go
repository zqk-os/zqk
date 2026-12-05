package search

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_FilesWithMatchesAndCount(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n// needle\n// needle again\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "b.go"), []byte("package b\n// needle\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "c.go"), []byte("package c\n// nothing here\n"), paths.FilePerm644))

	engine := NewEngine(dir)

	t.Run("files with matches", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Query:            "needle",
			FilesWithMatches: true,
			OutputFormat:     "compact",
		})
		require.NoError(t, err)
		assert.Empty(t, res.Matches)
		assert.Equal(t, []string{"a.go", "b.go"}, res.Files)
		assert.Equal(t, 2, res.TotalFiles)
		assert.Equal(t, "a.go\nb.go\n", FormatFilesWithMatches(res))

		proj := ToFilesWithMatchesResult(res)
		assert.Equal(t, []string{"a.go", "b.go"}, proj.Files)
		assert.Equal(t, 2, proj.TotalFiles)
	})

	t.Run("count per file", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Query:        "needle",
			Count:        true,
			OutputFormat: "compact",
		})
		require.NoError(t, err)
		assert.Empty(t, res.Matches)
		assert.Equal(t, []FileMatchCount{
			{File: "a.go", Count: 2},
			{File: "b.go", Count: 1},
		}, res.FileCounts)
		assert.Equal(t, 2, res.TotalFiles)
		assert.Equal(t, 3, res.TotalMatches)
		assert.Equal(t, "a.go: 2\nb.go: 1\n", FormatFileCounts(res))

		proj := ToCountResult(res)
		assert.Equal(t, 2, proj.TotalFiles)
		assert.Equal(t, 3, proj.TotalMatches)
		assert.Len(t, proj.Counts, 2)
	})

	t.Run("mutually exclusive options return error", func(t *testing.T) {
		_, err := engine.Search(context.Background(), SearchOptions{
			Query:            "needle",
			FilesWithMatches: true,
			Count:            true,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "-l/--files-with-matches")
		assert.Contains(t, err.Error(), "-c/--count")
	})

	t.Run("nil result formatting helpers are safe", func(t *testing.T) {
		assert.Equal(t, "", FormatFilesWithMatches(nil))
		assert.Equal(t, "", FormatFileCounts(nil))
		assert.Empty(t, ToFilesWithMatchesResult(nil).Files)
		assert.Empty(t, ToCountResult(nil).Counts)
	})
}
