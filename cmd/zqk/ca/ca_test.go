package ca

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func newTestCAProc(t *testing.T, root string) *cli.Processor {
	t.Helper()
	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)
	return proc
}

func TestCAInitAndStatusLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "ca_cmd_test",
	})
	root := proj.Root
	proc := newTestCAProc(t, root)

	store := secretstore.NewMemoryStore()
	openStore := func(_ context.Context) (secretstore.Store, error) {
		return store, nil
	}

	// 1. Status before init reports initialized=false
	{
		cmd := newStatusCmdWithStore(openStore)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCAStatus(cmd, proc, openStore))

		var payload caStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.False(t, payload.Initialized)
		assert.False(t, payload.KeychainPresent)
		assert.Equal(t, pki.ProjectCACertPath(root), payload.CertPath)
	}

	// 2. Init creates .zqk/pki/ca.crt and stores private key in SecretStore
	{
		cmd := newInitCmdWithStore(openStore)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("project", "PRJ-CA-TEST"))
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCAInit(cmd, proc, openStore))

		var payload caInitPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, "PRJ-CA-TEST", payload.ProjectID)
		assert.Equal(t, pki.ProjectCACertPath(root), payload.CertPath)
		assert.NotEmpty(t, payload.Serial)
		assert.NotEmpty(t, payload.Fingerprint)
		assert.True(t, payload.KeyStored)

		// Only ca.crt should exist under .zqk/pki
		entries, err := os.ReadDir(filepath.Dir(payload.CertPath))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "ca.crt", entries[0].Name())

		// Key must be stored in SecretStore
		secretKey, err := secretstore.FormatKey("PRJ-CA-TEST", pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
		require.NoError(t, err)
		keyPEM, err := store.Get(context.Background(), secretKey)
		require.NoError(t, err)
		assert.Contains(t, keyPEM, "EC PRIVATE KEY")
	}

	// 3. Re-init without --force fails closed
	{
		cmd := newInitCmdWithStore(openStore)
		require.NoError(t, cmd.Flags().Set("project", "PRJ-CA-TEST"))
		err := runCAInit(cmd, proc, openStore)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--force")
	}

	// 4. Status after init reports initialized=true and keychain_present=true
	{
		cmd := newStatusCmdWithStore(openStore)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCAStatus(cmd, proc, openStore))

		var payload caStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.True(t, payload.Initialized)
		assert.True(t, payload.KeychainPresent)
		assert.Equal(t, "PRJ-CA-TEST", payload.ProjectID)
		assert.False(t, payload.Expired)
		assert.NotEmpty(t, payload.Fingerprint)
	}

	// 5. Re-init with --force succeeds and rotates serial
	{
		cmd := newInitCmdWithStore(openStore)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("force", "true"))
		require.NoError(t, cmd.Flags().Set("format", "text"))
		require.NoError(t, runCAInit(cmd, proc, openStore))
		assert.Contains(t, out.String(), "Project CA initialized")
		assert.NotEmpty(t, authcred.ReadProjectID(root))
	}

	// 6. Status with empty store reports keychain_present=false
	{
		emptyOpen := func(_ context.Context) (secretstore.Store, error) {
			return secretstore.NewMemoryStore(), nil
		}
		cmd := newStatusCmdWithStore(emptyOpen)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCAStatus(cmd, proc, emptyOpen))

		var payload caStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.True(t, payload.Initialized)
		assert.False(t, payload.KeychainPresent)
	}
}

func TestCACommand_BuilderAndErrors(t *testing.T) {
	cmd := NewCACmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "ca", cmd.Name())
	subNames := make([]string, 0, len(cmd.Commands()))
	for _, sub := range cmd.Commands() {
		subNames = append(subNames, sub.Name())
	}
	assert.ElementsMatch(t, []string{"init", "status"}, subNames)

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "ca_err_test",
	})
	proc := newTestCAProc(t, proj.Root)
	store := secretstore.NewMemoryStore()
	openStore := func(_ context.Context) (secretstore.Store, error) {
		return store, nil
	}

	badInit := newInitCmdWithStore(openStore)
	require.NoError(t, badInit.Flags().Set("format", "xml"))
	require.ErrorContains(t, runCAInit(badInit, proc, openStore), "unsupported format")

	badStatus := newStatusCmdWithStore(openStore)
	require.NoError(t, badStatus.Flags().Set("format", "xml"))
	require.ErrorContains(t, runCAStatus(badStatus, proc, openStore), "unsupported format")
}
