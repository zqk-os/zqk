package secret

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestOptions(mem *secretstore.MemoryStore, projectID string) Options {
	return Options{
		ResolveProject: func(_ *cobra.Command) (string, string, error) {
			return "/tmp/test-project", projectID, nil
		},
		OpenStore: func(_, pid string) (secretstore.Store, error) {
			return secretstore.WithProjectScope(mem, pid)
		},
		Stdin:        strings.NewReader(""),
		IsStdinTTY:   func() bool { return false },
		ReadPassword: func() (string, error) { return "", nil },
	}
}

func execSecretCmd(t *testing.T, opts Options, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewSecretCmdWithOptions(opts)
	var stdout, stderr bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stdout))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestSecretCLI_SetInputModesAndNeverEchoes(t *testing.T) {
	const projectID = "zqkproj-0123456789abcdef0123456789abcdef"

	t.Run("flag value", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		secretVal := "super-secret-value-1234"

		out, errOut, err := execSecretCmd(t, opts, "set", "llm/openai_key", "--value", secretVal, "--format", "json")
		require.NoError(t, err)
		assert.NotContains(t, out, secretVal)
		assert.NotContains(t, errOut, secretVal)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, "ok", payload["status"])
		assert.Equal(t, "llm/openai_key", payload["key"])
		assert.Equal(t, projectID, payload["project_id"])

		got, getErr := mem.Get(context.Background(), "zqk/"+projectID+"/llm/openai_key")
		require.NoError(t, getErr)
		assert.Equal(t, secretVal, got)
	})

	t.Run("value-file", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		secretVal := "file-secret-value-9876"
		valFile := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, fileutil.WriteFile(valFile, []byte(secretVal+"\n"), 0o600))

		out, errOut, err := execSecretCmd(t, opts, "set", "github/token", "--value-file", valFile, "--format", "json")
		require.NoError(t, err)
		assert.NotContains(t, out, secretVal)
		assert.NotContains(t, errOut, secretVal)

		got, getErr := mem.Get(context.Background(), "zqk/"+projectID+"/github/token")
		require.NoError(t, getErr)
		assert.Equal(t, secretVal, got)
	})

	t.Run("piped stdin", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		secretVal := "stdin-secret-value-abcd"
		opts.Stdin = strings.NewReader(secretVal + "\r\n")
		opts.IsStdinTTY = func() bool { return false }

		out, errOut, err := execSecretCmd(t, opts, "set", "stripe/api_key", "--format", "json")
		require.NoError(t, err)
		assert.NotContains(t, out, secretVal)
		assert.NotContains(t, errOut, secretVal)

		got, getErr := mem.Get(context.Background(), "zqk/"+projectID+"/stripe/api_key")
		require.NoError(t, getErr)
		assert.Equal(t, secretVal, got)
	})

	t.Run("interactive tty prompt", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		secretVal := "tty-secret-value-xyz"
		opts.IsStdinTTY = func() bool { return true }
		opts.ReadPassword = func() (string, error) { return secretVal, nil }

		out, errOut, err := execSecretCmd(t, opts, "set", "db/password", "--format", "json")
		require.NoError(t, err)
		assert.Contains(t, errOut, "Enter secret value for db/password:")
		assert.NotContains(t, out, secretVal)
		assert.NotContains(t, errOut, secretVal)

		got, getErr := mem.Get(context.Background(), "zqk/"+projectID+"/db/password")
		require.NoError(t, getErr)
		assert.Equal(t, secretVal, got)
	})

	t.Run("rejects both --value and --value-file", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		_, _, err := execSecretCmd(t, opts, "set", "a/b", "--value", "x", "--value-file", "/tmp/y")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot specify both --value and --value-file")
	})

	t.Run("rejects empty secret value", func(t *testing.T) {
		mem := secretstore.NewMemoryStore()
		opts := newTestOptions(mem, projectID)
		_, _, err := execSecretCmd(t, opts, "set", "a/b", "--value", "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not be empty")
	})
}

func TestSecretCLI_GetListDelete(t *testing.T) {
	const projectID = "zqkproj-fedcba9876543210fedcba9876543210"
	mem := secretstore.NewMemoryStore()
	opts := newTestOptions(mem, projectID)

	secretVal := "sk-prod-1234567890abcdef"
	_, _, err := execSecretCmd(t, opts, "set", "llm/openai", "--value", secretVal, "--format", "json")
	require.NoError(t, err)
	_, _, err = execSecretCmd(t, opts, "set", "llm/anthropic", "--value", "ant-secret-9999", "--format", "json")
	require.NoError(t, err)
	_, _, err = execSecretCmd(t, opts, "set", "github/pat", "--value", "ghp_123456", "--format", "json")
	require.NoError(t, err)

	t.Run("get masked by default", func(t *testing.T) {
		out, _, err := execSecretCmd(t, opts, "get", "llm/openai", "--format", "json")
		require.NoError(t, err)
		assert.NotContains(t, out, secretVal)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, true, payload["masked"])
		assert.Equal(t, "sk****ef", payload["value"])
	})

	t.Run("get --reveal", func(t *testing.T) {
		out, _, err := execSecretCmd(t, opts, "get", "llm/openai", "--reveal", "--format", "json")
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, false, payload["masked"])
		assert.Equal(t, secretVal, payload["value"])
	})

	t.Run("get --raw", func(t *testing.T) {
		out, _, err := execSecretCmd(t, opts, "get", "llm/openai", "--raw")
		require.NoError(t, err)
		assert.Equal(t, secretVal+"\n", out)
	})

	t.Run("list all and with prefix", func(t *testing.T) {
		out, _, err := execSecretCmd(t, opts, "list", "--format", "json")
		require.NoError(t, err)
		assert.NotContains(t, out, secretVal)

		var payload struct {
			Count int      `json:"count"`
			Keys  []string `json:"keys"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, 3, payload.Count)
		assert.Len(t, payload.Keys, 3)

		prefOut, _, err := execSecretCmd(t, opts, "list", "llm/", "--format", "json")
		require.NoError(t, err)
		var prefPayload struct {
			Count int      `json:"count"`
			Keys  []string `json:"keys"`
		}
		require.NoError(t, json.Unmarshal([]byte(prefOut), &prefPayload))
		assert.Equal(t, 2, prefPayload.Count)
		assert.Equal(t, []string{
			"zqk/" + projectID + "/llm/anthropic",
			"zqk/" + projectID + "/llm/openai",
		}, prefPayload.Keys)
	})

	t.Run("delete removes secret", func(t *testing.T) {
		out, _, err := execSecretCmd(t, opts, "delete", "github/pat", "--format", "json")
		require.NoError(t, err)
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, "deleted", payload["status"])

		_, _, getErr := execSecretCmd(t, opts, "get", "github/pat", "--raw")
		require.Error(t, getErr)
		assert.ErrorIs(t, getErr, secretstore.ErrSecretNotFound)

		_, _, delErr := execSecretCmd(t, opts, "delete", "github/pat")
		require.Error(t, delErr)
		assert.ErrorIs(t, delErr, secretstore.ErrSecretNotFound)
	})
}

func TestSecretCLI_TempVaultRoundtripAndProjectResolution(t *testing.T) {
	projectRoot := t.TempDir()
	vaultPath := filepath.Join(t.TempDir(), "vault.enc")

	opts := Options{
		ResolveProject: func(_ *cobra.Command) (string, string, error) {
			pid, err := authcred.EnsureProjectID(projectRoot)
			return projectRoot, pid, err
		},
		OpenStore: func(_, projectID string) (secretstore.Store, error) {
			return secretstore.ResolveBackend(secretstore.BackendConfig{
				GOOS:       "linux",
				LookupEnv:  func(string) (string, bool) { return "", false },
				VaultPath:  vaultPath,
				Passphrase: "test-vault-passphrase",
				ProjectID:  projectID,
			})
		},
		Stdin:      strings.NewReader(""),
		IsStdinTTY: func() bool { return false },
	}

	_, _, err := execSecretCmd(t, opts, "set", "ci/deploy_key", "--value", "vault-secret-1234", "--format", "json")
	require.NoError(t, err)

	pid := authcred.ReadProjectID(projectRoot)
	require.True(t, authcred.IsValidProjectID(pid))

	rawOut, _, err := execSecretCmd(t, opts, "get", "ci/deploy_key", "--raw")
	require.NoError(t, err)
	assert.Equal(t, "vault-secret-1234\n", rawOut)

	listOut, _, err := execSecretCmd(t, opts, "list", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, listOut, "zqk/"+pid+"/ci/deploy_key")

	_, _, err = execSecretCmd(t, opts, "delete", "ci/deploy_key", "--format", "json")
	require.NoError(t, err)

	_, _, err = execSecretCmd(t, opts, "get", "ci/deploy_key", "--raw")
	require.Error(t, err)
}
