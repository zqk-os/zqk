package ci

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func validDevcontainerConfig() DevcontainerConfig {
	return DevcontainerConfig{
		Image:      "mcr.microsoft.com/devcontainers/go:1.26-bookworm",
		RemoteUser: ExpectedRemoteUser,
		Features: map[string]any{
			"ghcr.io/devcontainers/features/github-cli:1": map[string]any{},
		},
		PostCreateCommand: "go build -o bin/zqk ./cmd/zqk && ./bin/zqk mcp ensure && ./bin/zqk system agent-onboard",
		ContainerEnv: map[string]string{
			"ZQK_CONTEXT": "ai-agent",
		},
		RunArgs: []string{"--cap-drop=ALL"},
	}
}

type devcontainerBoundaryCase struct {
	name    string
	mutate  func(*DevcontainerConfig)
	wantErr string
}

func devcontainerBoundaryCases() []devcontainerBoundaryCase {
	return []devcontainerBoundaryCase{
		{
			name:    "unpinned go image",
			mutate:  func(c *DevcontainerConfig) { c.Image = "golang:latest" },
			wantErr: "must pin Go 1.26+",
		},
		{
			name:    "root remoteUser",
			mutate:  func(c *DevcontainerConfig) { c.RemoteUser = "root" },
			wantErr: "remoteUser must be",
		},
		{
			name:    "missing github-cli feature",
			mutate:  func(c *DevcontainerConfig) { c.Features = nil },
			wantErr: "github-cli feature",
		},
		{
			name:    "missing go build in postCreateCommand",
			mutate:  func(c *DevcontainerConfig) { c.PostCreateCommand = "echo ok" },
			wantErr: "must compile the CLI binary",
		},
		{
			name:    "missing mcp ensure",
			mutate:  func(c *DevcontainerConfig) { c.PostCreateCommand = "go build ./cmd/zqk" },
			wantErr: "mcp ensure",
		},
		{
			name:    "missing agent-onboard",
			mutate:  func(c *DevcontainerConfig) { c.PostCreateCommand = "go build ./cmd/zqk && zqk mcp ensure" },
			wantErr: "agent-onboard",
		},
		{
			name:    "missing ZQK_CONTEXT containerEnv",
			mutate:  func(c *DevcontainerConfig) { c.ContainerEnv = map[string]string{} },
			wantErr: "ZQK_CONTEXT=ai-agent",
		},
		{
			name:    "privileged mode rejected",
			mutate:  func(c *DevcontainerConfig) { c.RunArgs = []string{"--cap-drop=ALL", "--privileged"} },
			wantErr: "--privileged",
		},
		{
			name:    "missing cap-drop=ALL",
			mutate:  func(c *DevcontainerConfig) { c.RunArgs = []string{"--init"} },
			wantErr: "--cap-drop=ALL",
		},
		{
			name: "secret signature leakage rejected",
			mutate: func(c *DevcontainerConfig) {
				c.ContainerEnv["LEAK"] = "gh" + "p_synthetic_fixture"
			},
			wantErr: "hardcoded credential",
		},
	}
}

func TestValidateDevcontainerFile_BoundaryMatrix(t *testing.T) {
	t.Parallel()

	t.Run("missing file and unreadable directory", func(t *testing.T) {
		root := t.TempDir()
		_, err := ValidateDevcontainerFile(filepath.Join(root, "missing.json"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = ValidateDevcontainerFile(root)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read")
	})

	t.Run("invalid json", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "devcontainer.json")
		require.NoError(t, fileutil.WriteFile(p, []byte("{bad-json"), paths.FilePerm644))
		_, err := ValidateDevcontainerFile(p)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid json")
	})

	for _, tc := range devcontainerBoundaryCases() {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validDevcontainerConfig()
			tc.mutate(&cfg)
			raw, err := json.Marshal(cfg)
			require.NoError(t, err)

			p := filepath.Join(t.TempDir(), "devcontainer.json")
			require.NoError(t, fileutil.WriteFile(p, raw, paths.FilePerm644))
			_, err = ValidateDevcontainerFile(p)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("ValidateRepoDevcontainer valid and blank root fallback", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := filepath.Join(root, DefaultDevcontainerRelPath)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
		raw, err := json.Marshal(validDevcontainerConfig())
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(cfgPath, raw, paths.FilePerm644))

		res, err := ValidateRepoDevcontainer(root)
		require.NoError(t, err)
		assert.True(t, res.Valid)
		assert.NotEmpty(t, res.ChecksPassed)

		// Blank repoRoot falls back to "." (which does not have .devcontainer inside pkg/ci).
		_, err = ValidateRepoDevcontainer("   ")
		require.Error(t, err)
	})
}
