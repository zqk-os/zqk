package cleanup

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSelectKeeperCASPath_SemanticPrecedenceOverMtimeAndGit_GH3713(t *testing.T) {
	t.Parallel()

	t.Run("prefers_completed_newer_updated_at_over_stale_blob_with_newer_mtime", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stalePath := filepath.Join(dir, strings.Repeat("a", 64)+".yaml")
		completePath := filepath.Join(dir, strings.Repeat("b", 64)+".yaml")

		require.NoError(t, fileutil.WriteStandardFile(stalePath, []byte(
			"id: BLI-3713-1\nkind: backlog_item\nstatus: planned\npercent_complete: 0\nupdated_at: \"2026-12-30T10:00:00Z\"\n",
		)))
		require.NoError(t, fileutil.WriteStandardFile(completePath, []byte(
			"id: BLI-3713-1\nkind: backlog_item\nstatus: complete\npercent_complete: 100\nupdated_at: \"2026-12-30T12:00:00Z\"\n",
		)))

		// Simulate stale blob touched more recently on disk.
		older := time.Now().Add(-1 * time.Hour)
		require.NoError(t, fileutil.Chtimes(completePath, older, older))

		cas := storage.NewContentAddressableStorage(dir, objects.KindBacklogItem)
		require.NoError(t, cas.GetIndex().SetMapping("BLI-3713-1", strings.Repeat("a", 64)))

		keeper := SelectKeeperCASPath([]string{stalePath, completePath}, "BLI-3713-1", cas, dir)
		assert.Equal(t, completePath, keeper)
	})

	t.Run("prefers_untracked_completed_blob_over_stale_clean_tracked_git_blob", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepo(t)
		staleTracked := filepath.Join(repo, strings.Repeat("c", 64)+".yaml")
		completeUntracked := filepath.Join(repo, strings.Repeat("d", 64)+".yaml")

		require.NoError(t, fileutil.WriteStandardFile(staleTracked, []byte(
			"id: BLI-3713-2\nkind: backlog_item\nstatus: planned\npercent_complete: 0\nupdated_at: \"2026-12-30T10:00:00Z\"\n",
		)))
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "stale planned blob")

		require.NoError(t, fileutil.WriteStandardFile(completeUntracked, []byte(
			"id: BLI-3713-2\nkind: backlog_item\nstatus: complete\npercent_complete: 100\nupdated_at: \"2026-12-30T12:00:00Z\"\n",
		)))

		keeper := SelectKeeperCASPath([]string{staleTracked, completeUntracked}, "BLI-3713-2", nil, repo)
		assert.Equal(t, completeUntracked, keeper)
	})

	t.Run("prefers_merged_clean_tracked_completed_blob_over_stale_indexed_blob", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepo(t)
		mergedComplete := filepath.Join(repo, strings.Repeat("e", 64)+".yaml")
		staleIndexed := filepath.Join(repo, strings.Repeat("f", 64)+".yaml")

		require.NoError(t, fileutil.WriteStandardFile(mergedComplete, []byte(
			"id: BLI-3713-3\nkind: backlog_item\nstatus: complete\npercent_complete: 100\nupdated_at: \"2026-12-30T13:00:00Z\"\n",
		)))
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "merged complete blob")

		require.NoError(t, fileutil.WriteStandardFile(staleIndexed, []byte(
			"id: BLI-3713-3\nkind: backlog_item\nstatus: planned\npercent_complete: 0\nupdated_at: \"2026-12-30T09:00:00Z\"\n",
		)))

		casDir := t.TempDir()
		cas := storage.NewContentAddressableStorage(casDir, objects.KindBacklogItem)
		require.NoError(t, cas.GetIndex().SetMapping("BLI-3713-3", strings.Repeat("f", 64)))

		keeper := SelectKeeperCASPath([]string{mergedComplete, staleIndexed}, "BLI-3713-3", cas, repo)
		assert.Equal(t, mergedComplete, keeper)
	})

	t.Run("missing_candidate_never_wins_even_if_first", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		missing := filepath.Join(dir, strings.Repeat("1", 64)+".yaml")
		existing := filepath.Join(dir, strings.Repeat("2", 64)+".yaml")
		require.NoError(t, fileutil.WriteStandardFile(existing, []byte("id: BLI-3713-4\nstatus: planned\n")))

		keeper := SelectKeeperCASPath([]string{missing, existing}, "BLI-3713-4", nil, dir)
		assert.Equal(t, existing, keeper)
	})
}
