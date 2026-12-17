package observer

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewObserverCmd_Hierarchy(t *testing.T) {
	t.Parallel()

	cmd := NewObserverCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "observer", cmd.Name())

	subcommands := cmd.Commands()
	subNames := make(map[string]bool)
	for _, sub := range subcommands {
		subNames[sub.Name()] = true
	}

	assert.True(t, subNames["extract"], "observer must have extract subcommand")
	assert.True(t, subNames["populate"], "observer must have populate subcommand")
	assert.True(t, subNames["interpret"], "observer must have interpret subcommand")
}

func TestObserverInterpretCmd_ScanAcceptAndPromote(t *testing.T) {
	root := t.TempDir()
	eventsPath := observerpkg.StreamObserverEventsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))
	lines := `{"seq":1,"command":"zqk object promote BLI-21"}` + "\n" +
		`{"seq":2,"command":"zqk object promote BLI-21"}` + "\n"
	require.NoError(t, fileutil.WriteFile(eventsPath, []byte(lines), paths.FilePerm600))

	t.Setenv("ZQK_PROJECT_ROOT", root)

	// 1. Scan stream via `zqk observer interpret --format json`
	outStr, err := executeObserverCmd(NewObserverCmd(), []string{"interpret", "--max-events", "10", "--format", "json"})
	require.NoError(t, err)

	var res observerpkg.StreamInterpretResult
	require.NoError(t, json.Unmarshal([]byte(outStr), &res))
	assert.Equal(t, 2, res.EventsScanned)
	require.Len(t, res.ActiveRecommendations, 1)
	assert.Equal(t, observerpkg.PatternBarePromoteLoop, res.ActiveRecommendations[0].PatternID)

	// 2. Accept & promote via flags
	acceptOut, err := executeObserverCmd(NewObserverCmd(), []string{"interpret", "--accept", observerpkg.PatternBarePromoteLoop, "--format", "json"})
	require.NoError(t, err)
	assert.Contains(t, acceptOut, `"accepted": true`)

	promoteOut, err := executeObserverCmd(NewObserverCmd(), []string{"interpret", "--promote", observerpkg.PatternBarePromoteLoop, "--policy-id", "POL-TEST-001", "--format", "json"})
	require.NoError(t, err)
	assert.Contains(t, promoteOut, `"policy_id": "POL-TEST-001"`)
}
