package whatsnext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCapCycle_BlankRootAndSymlinkGuards(t *testing.T) {
	t.Parallel()

	// Blank root must not panic or touch CWD.
	assert.Equal(t, CapStages[0], PeekCAPStage(""))
	assert.Equal(t, CapStages[0], PeekCAPStage("   "))
	EnsureCAPStage("", "cap_stage_review")
	EnsureCAPStage("   ", "cap_stage_review")
	_, ok := LastCapAdvanceJournalEntry("")
	assert.False(t, ok)
	assert.Error(t, AppendCapAdvanceJournal("", CapAdvanceJournalEntry{NextStage: "cap_stage_design"}))

	tmpDir := t.TempDir()
	stateDir := paths.StateDirPath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))

	outsideStage := filepath.Join(tmpDir, "outside_stage")
	require.NoError(t, fileutil.WriteFile(outsideStage, []byte("cap_stage_review"), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideStage, capCyclePath(tmpDir)))

	// Symlink cap_cycle is ignored on Peek and refused on Ensure.
	assert.Equal(t, CapStages[0], PeekCAPStage(tmpDir))
	EnsureCAPStage(tmpDir, "cap_stage_metrics")
	rawOutside, err := fileutil.ReadFile(outsideStage)
	require.NoError(t, err)
	assert.Equal(t, "cap_stage_review", string(rawOutside), "symlink target must not be overwritten")

	// Symlink journal is ignored on read and rejected on append.
	outsideJournal := filepath.Join(tmpDir, "outside_journal.jsonl")
	require.NoError(t, fileutil.WriteFile(outsideJournal, []byte(`{"next_stage":"cap_stage_metrics"}`+"\n"), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideJournal, capAdvanceJournalPath(tmpDir)))

	_, ok = LastCapAdvanceJournalEntry(tmpDir)
	assert.False(t, ok)
	assert.Error(t, AppendCapAdvanceJournal(tmpDir, CapAdvanceJournalEntry{NextStage: "cap_stage_sentinel"}))
}

func TestEnsureCAPStage_Atomic0600(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	EnsureCAPStage(tmpDir, "  cap_stage_review  ")

	assert.Equal(t, "cap_stage_review", PeekCAPStage(tmpDir))
	info, err := fileutil.Lstat(capCyclePath(tmpDir))
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())
}
