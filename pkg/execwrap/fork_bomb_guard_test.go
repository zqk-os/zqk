package execwrap

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsGoTestBinary(t *testing.T) {
	t.Parallel()

	assert.True(t, IsGoTestBinary("/var/folders/x/T/go-build123/b001/daemon.test"))
	assert.True(t, IsGoTestBinary(`C:\Temp\daemon.test.exe`))
	assert.False(t, IsGoTestBinary("/usr/local/bin/zqk"))
	assert.False(t, IsGoTestBinary("git"))
	assert.False(t, IsGoTestBinary(""))
}

func TestApplyTestBinarySpawnGuard_BlocksRecursiveForkBomb(t *testing.T) {
	// Depth 0 -> allowed and increments ZQK_TEST_SPAWN_DEPTH to 1.
	t.Setenv(EnvTestSpawnDepth, "0")
	t.Setenv(EnvTestUnboundedResources, "")
	cmdOK := Command("/tmp/fake/daemon.test", "-test.run=TestHelper")
	assert.NoError(t, cmdOK.Err)
	assert.Contains(t, cmdOK.Env, "ZQK_TEST_SPAWN_DEPTH=1")

	// Depth at limit (2) -> blocked fail-closed before fork/exec.
	t.Setenv(EnvTestSpawnDepth, "2")
	cmdBlocked := CommandContext(context.Background(), "/tmp/fake/daemon.test", "daemon", "run")
	require.Error(t, cmdBlocked.Err)
	assert.True(t, errors.Is(cmdBlocked.Err, ErrTestBinaryForkBombGuard))
	err := cmdBlocked.Run()
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrTestBinaryForkBombGuard))

	// Non-test binary at depth 2 -> completely unaffected.
	cmdNonTest := Command("echo", "hello")
	assert.NoError(t, cmdNonTest.Err)

	// Opt-in ZQK_TEST_UNBOUNDED_RESOURCES=1 bypasses depth guard for intentional stress runs.
	t.Setenv(EnvTestUnboundedResources, "1")
	cmdOptIn := Command("/tmp/fake/daemon.test", "-test.run=TestStress")
	assert.NoError(t, cmdOptIn.Err)
}
