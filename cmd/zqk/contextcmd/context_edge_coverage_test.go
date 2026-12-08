package contextcmd

import (
	"bytes"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/sessionpaging"
)

type failingContextWriter struct{}

func (failingContextWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("synthetic context write failure")
}

func TestContextCmd_NoteAnnotationAndWriterErrorPaths(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Chdir(root)

	hot, err := sessionpaging.NewStore(root)
	require.NoError(t, err)
	require.NoError(t, hot.Put("sess-edge", "page-1", []byte("episode payload without newline")))

	// Snapshot with --note appends the annotation and prints summary.
	snapCmd := NewContextCmd()
	var snapOut bytes.Buffer
	snapCmd.SetOut(&snapOut)
	snapCmd.SetErr(&snapOut)
	snapCmd.SetArgs([]string{"snapshot", "--session-id", "sess-edge", "--page-id", "page-1", "--note", "important context"})
	require.NoError(t, snapCmd.Execute())
	assert.Contains(t, snapOut.String(), "snapshot ok session=sess-edge episode=page-1")

	// Recall appends trailing newline when payload lacks one and includes note.
	recallCmd := NewContextCmd()
	var recallOut bytes.Buffer
	recallCmd.SetOut(&recallOut)
	recallCmd.SetErr(&recallOut)
	recallCmd.SetArgs([]string{"recall", "--session-id", "sess-edge", "--episode-id", "page-1"})
	require.NoError(t, recallCmd.Execute())
	assert.Contains(t, recallOut.String(), "episode payload without newline")
	assert.Contains(t, recallOut.String(), "# note: important context")
	assert.True(t, bytes.HasSuffix(recallOut.Bytes(), []byte("\n")))

	// Writer error propagation on runRecall.
	failCmd := &cobra.Command{Use: "recall"}
	failCmd.SetOut(failingContextWriter{})
	err = runRecall(failCmd, "sess-edge", "page-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "synthetic context write failure")

	// Missing episode error path on runRecall.
	okCmd := &cobra.Command{Use: "recall"}
	okCmd.SetOut(&bytes.Buffer{})
	require.Error(t, runRecall(okCmd, "sess-edge", "missing-episode"))

	// Missing hot page error path on runSnapshot.
	require.Error(t, runSnapshot(okCmd, "sess-edge", "missing-page", ""))

	// Bare command triggers FlagBag errors on snapshot and recall RunE.
	bare := &cobra.Command{Use: "bare"}
	require.Error(t, newSnapshotCmd().RunE(bare, nil))
	require.Error(t, newRecallCmd().RunE(bare, nil))
}
