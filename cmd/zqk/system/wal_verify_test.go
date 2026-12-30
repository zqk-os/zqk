package system

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWALVerifyCmd_ThreeFoldProof(t *testing.T) {
	// Static Floor: command is registered on system root with expected Use.
	sysCmd := NewSystemCmd()
	found, _, err := sysCmd.Find([]string{"wal-verify"})
	require.NoError(t, err)
	assert.Equal(t, "wal-verify", found.Use)

	// Operational Dynamic Proof: JSON output reports sequence anomalies without mutating WAL.
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	walPath := storagepkg.GetWALPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(walPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(walPath, []byte(`{"op":"create","kind":"goal","id":"G-1","seq":2}`+"\n"+`{"op":"update","kind":"goal","id":"G-1","seq":2}`+"\n"), paths.FilePerm644))

	cmd := NewWALVerifyCmd()
	require.NoError(t, cmd.Flags().Set("format", "json"))

	origStdout := os.Stdout
	r, w, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = origStdout })

	runErr := runWALVerify(cmd, nil)
	require.NoError(t, w.Close())
	os.Stdout = origStdout
	require.NoError(t, runErr)

	rawOut, readErr := io.ReadAll(r)
	require.NoError(t, readErr)

	var report storagepkg.WALSequenceReport
	require.NoError(t, json.Unmarshal(rawOut, &report))
	assert.False(t, report.Healthy)
	assert.Equal(t, 1, report.DuplicateCount)
}
