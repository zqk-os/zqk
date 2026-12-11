package app_test

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAuthCommands_Structure(t *testing.T) {
	authCmd := app.NewAuthCmd()
	require.NotNil(t, authCmd)
	assert.Equal(t, "auth", authCmd.Use)
	assert.NotEmpty(t, authCmd.Commands())

	loginCmd := app.NewLoginCmd()
	require.NotNil(t, loginCmd)
	assert.Equal(t, "login", loginCmd.Use)

	logoutCmd := app.NewLogoutCmd()
	require.NotNil(t, logoutCmd)
	assert.Equal(t, "logout", logoutCmd.Use)
}

func TestAuthCommands_LoginAndLogoutLifecycle(t *testing.T) {
	testRoot, _ := setupIntegrationTestWithSpecsApp(t, "auth-lifecycle")
	sp, err := storage.NewFileObjectStorageForTest(testRoot)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, testRoot, sp)
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, sp))
	})

	t.Setenv("ZQK_PROJECT_ROOT", testRoot)

	// 1. Initial Login
	loginCmd := app.NewLoginCmd()
	buf := new(bytes.Buffer)
	loginCmd.SetOut(buf)
	loginCmd.SetErr(buf)
	err = loginCmd.Execute()
	require.NoError(t, err)

	// Flush CAS index
	if q := caspkg.GetListingIndexWriteQueueForProjectRoot(testRoot); q != nil {
		_ = q.FlushAllWithDeadline(time.Now().Add(3 * time.Second))
	}

	// 2. Second Login (reusing session)
	loginCmd2 := app.NewLoginCmd()
	buf2 := new(bytes.Buffer)
	loginCmd2.SetOut(buf2)
	loginCmd2.SetErr(buf2)
	err = loginCmd2.Execute()
	require.NoError(t, err)

	// 3. Logout
	logoutCmd := app.NewLogoutCmd()
	buf3 := new(bytes.Buffer)
	logoutCmd.SetOut(buf3)
	logoutCmd.SetErr(buf3)
	err = logoutCmd.Execute()
	require.NoError(t, err)

	// 4. Logout again when no session is active
	logoutCmd2 := app.NewLogoutCmd()
	buf4 := new(bytes.Buffer)
	logoutCmd2.SetOut(buf4)
	logoutCmd2.SetErr(buf4)
	err = logoutCmd2.Execute()
	require.NoError(t, err)
}

func TestAuthCommands_LoginUpgradesLegacyProjectCredentials_Issue2699(t *testing.T) {
	// Clean HOME with no signing key yet (exact #2699 repro).
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)

	testRoot, _ := setupIntegrationTestWithSpecsApp(t, "auth-upgrade-2699")
	sp, err := storage.NewFileObjectStorageForTest(testRoot)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, testRoot, sp)
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, sp))
	})
	t.Setenv("ZQK_PROJECT_ROOT", testRoot)

	// Seed a v0.11.11-style bare ACC-SYSTEM project credential file.
	credPath := paths.CredentialsPath(testRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(credPath)))
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")))
	require.False(t, authcred.HasCredentialSigningKey(), "signing key must not exist before login")

	// Execute `zqk auth login` — creates out-of-tree signing key AND upgrades project .zqk/credentials.
	loginCmd := app.NewLoginCmd()
	buf := new(bytes.Buffer)
	loginCmd.SetOut(buf)
	loginCmd.SetErr(buf)
	require.NoError(t, loginCmd.Execute())

	require.True(t, authcred.HasCredentialSigningKey(), "auth login must initialize signing key")

	tok, verified, resolveErr := authcred.ResolveFileCredential(credPath, testRoot)
	require.NoError(t, resolveErr, "project credentials must not be bricked after first auth login")
	assert.True(t, verified, "project credentials must be upgraded to a signed v1 envelope")
	assert.Equal(t, "ACC-SYSTEM", tok)

	// Second scenario: an already-bricked workspace (bare token while signing key is active) is repaired by `auth login`.
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")))
	_, _, failErr := authcred.ResolveFileCredential(credPath, testRoot)
	require.Error(t, failErr, "bare token must fail closed while signing key is active")

	loginCmd2 := app.NewLoginCmd()
	buf2 := new(bytes.Buffer)
	loginCmd2.SetOut(buf2)
	loginCmd2.SetErr(buf2)
	require.NoError(t, loginCmd2.Execute())

	tok2, verified2, resolveErr2 := authcred.ResolveFileCredential(credPath, testRoot)
	require.NoError(t, resolveErr2, "auth login must repair bricked bare project credentials")
	assert.True(t, verified2)
	assert.Equal(t, "ACC-SYSTEM", tok2)
}
