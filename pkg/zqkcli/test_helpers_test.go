package internal

import (
	"os/exec"
	"testing"

	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// envForIsolatedCLIProject returns the environment for spawning zqk against tmpRoot
// with an ephemeral keystore-backed harness API key. Prefer [wireIsolatedCLI] when wiring *exec.Cmd.
func envForIsolatedCLIProject(tmpRoot string) []string {
	return testkit.SubprocessEnvWithHarnessKey(tmpRoot, "GRAPH_ENABLED=", "ZQK_GRAPH_ENABLED=")
}

// wireIsolatedCLI wires a child zqk process to tmpRoot and gives it an ephemeral
// keystore-backed harness API key so it never falls back to $HOME/.zqk/credentials.
func wireIsolatedCLI(cmd *exec.Cmd, tmpRoot string) {
	if cmd == nil {
		return
	}
	cmd.Dir = tmpRoot
	cmd.Env = testkit.SubprocessEnvWithHarnessKey(tmpRoot, "GRAPH_ENABLED=", "ZQK_GRAPH_ENABLED=")
}

// getStorageProviderForTest returns a storage provider and registers cleanup
// to prevent HashRegistry worker goroutine leaks in tests.
// Use this instead of getStorageProvider() in tests.
func getStorageProviderForTest(t *testing.T, projectRoot string) (storage.ObjectStorageProvider, error) {
	t.Helper()
	provider, err := getStorageProvider(projectRoot)
	if err != nil {
		return nil, err
	}
	if fs, ok := provider.(*storage.FileObjectStorage); ok {
		testkit.RegisterTempProjectTeardown(t, projectRoot, fs)
	}
	return provider, nil
}
