package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuthCommands_RunLogin_MissingProjectRoot(t *testing.T) {
	isolateAppTestHostEnv(t)
	// Clean up any stray .zqk in os.TempDir() from prior tests
	tempZqk := filepath.Join(os.TempDir(), paths.ProjectDataDir)
	_ = fileutil.RemoveAll(tempZqk)
	if evalTemp, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		_ = fileutil.RemoveAll(filepath.Join(evalTemp, paths.ProjectDataDir))
	}

	defer brand.SetExecutableName("zqk")
	brand.SetExecutableName("zqk")

	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	origDir, _ := os.Getwd()
	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	defer func() { _ = os.Chdir(origDir) }()

	loginCmd := app.NewLoginCmd()
	err := loginCmd.Execute()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestAuthCommands_RunLogout_MissingProjectRoot(t *testing.T) {
	isolateAppTestHostEnv(t)

	// Match the login missing-root setup. The test runner can set ZQK_TEST_ROOT
	// to this linked worktree, and that root resolves to the main checkout.
	// Clear it so logout sees no project root, and run from a temporary
	// directory outside the checkout so discovery cannot reach the main checkout.
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	origDir, err := os.Getwd()
	require.NoError(t, err)
	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	logoutCmd := app.NewLogoutCmd()
	err = logoutCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestAuthCommands_RunLogin_WithCustomSecurityAccount(t *testing.T) {
	isolateAppTestHostEnv(t)
	testRoot, _ := setupIntegrationTestWithSpecsApp(t, "auth-sec-account")
	sp, err := storage.NewFileObjectStorageForTest(testRoot)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, testRoot, sp)
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, sp))
	})

	t.Setenv("ZQK_PROJECT_ROOT", testRoot)

	customSecCtx := pkgctx.NewSecurityContext("operator-user-123", []string{"developer"}, []string{"read", "write"})
	cmdCtx := pkgctx.WithSecurityContext(context.Background(), customSecCtx)

	loginCmd := app.NewLoginCmd()
	loginCmd.SetContext(cmdCtx)
	err = loginCmd.Execute()
	require.NoError(t, err)

	// Logout with custom security context
	logoutCmd := app.NewLogoutCmd()
	logoutCmd.SetContext(cmdCtx)
	err = logoutCmd.Execute()
	require.NoError(t, err)
}
