package contextcmd

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/sessionpaging"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failOnNthContextWrite struct {
	writes int
	failAt int
}

func (w *failOnNthContextWrite) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, errors.New("simulated nth context write failure")
	}
	return len(p), nil
}

func TestContextCmd_MarkRequiredFlagsErrorPath(t *testing.T) {
	t.Parallel()

	// Missing flag on a bare command exercises MarkFlagRequired swallowed-error logging.
	bare := &cobra.Command{Use: "bare"}
	markRequiredFlags(bare, "nonexistent-flag")
}

func TestContextCmd_UnrootedProjectRootStoreErrors(t *testing.T) {
	// An agent worktree path without settings or parent repo forces ResolveProjectRoot to return "".
	unrooted := filepath.Join(t.TempDir(), paths.ProjectDataDir, "worktrees", "isolated-no-root")
	t.Setenv(zqkenv.ProjectRoot().Name(), unrooted)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	cmd := &cobra.Command{Use: "context"}
	cmd.SetOut(&bytes.Buffer{})

	errSnap := runSnapshot(cmd, "sess-unrooted", "page-1", "")
	require.Error(t, errSnap)
	assert.ErrorIs(t, errSnap, sessionpaging.ErrEmptyProjectRoot)

	errRecall := runRecall(cmd, "sess-unrooted", "page-1")
	require.Error(t, errRecall)
	assert.ErrorIs(t, errRecall, sessionpaging.ErrEmptyProjectRoot)
}

func TestContextCmd_RecallTrailingNewlineWriteErrorAndPreservedNewline(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	cold, err := sessionpaging.NewColdStore(root)
	require.NoError(t, err)
	require.NoError(t, cold.Put("sess-nl", "ep-no-nl", []byte("no trailing newline")))
	require.NoError(t, cold.Put("sess-nl", "ep-with-nl", []byte("already terminated\n")))

	// First write (payload) succeeds; second write (appended "\n") fails.
	failNewlineCmd := &cobra.Command{Use: "recall"}
	failNewlineCmd.SetOut(&failOnNthContextWrite{failAt: 2})
	errWriteNL := runRecall(failNewlineCmd, "sess-nl", "ep-no-nl")
	require.Error(t, errWriteNL)
	assert.Contains(t, errWriteNL.Error(), "simulated nth context write failure")

	// Payload already ending with "\n" does not append a duplicate newline.
	var okOut bytes.Buffer
	okCmd := &cobra.Command{Use: "recall"}
	okCmd.SetOut(&okOut)
	require.NoError(t, runRecall(okCmd, "sess-nl", "ep-with-nl"))
	assert.Equal(t, "already terminated\n", okOut.String())
}
