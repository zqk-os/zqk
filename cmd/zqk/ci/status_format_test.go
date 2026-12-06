package ci

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/localci"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestCICmd_Status_StructuredJSONAndYAML(t *testing.T) {
	repo, headSHA := setupTestGitRepo(t)
	t.Setenv("ZQK_PROJECT_ROOT", repo)

	runStatusWithFormat := func(t *testing.T, format string) []byte {
		t.Helper()
		cmd := NewCICmd()
		cmd.PersistentFlags().StringP("format", "f", "", "Output format")
		cmd.SetArgs([]string{"status", "-f", format})
		out := bytes.NewBuffer(nil)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), out))
		cmd.SetOut(out)
		cmd.SetErr(out)
		require.NoError(t, cmd.Execute())
		return out.Bytes()
	}

	t.Run("unset_json", func(t *testing.T) {
		raw := runStatusWithFormat(t, "json")
		var got localCIStatusOutput
		require.NoError(t, json.Unmarshal(raw, &got))
		assert.Empty(t, got.SourceSHA)
		assert.False(t, got.WorkdirReady)
		assert.NotEmpty(t, got.Workdir)
	})

	t.Run("unset_yaml", func(t *testing.T) {
		raw := runStatusWithFormat(t, "yaml")
		var got localCIStatusOutput
		require.NoError(t, yaml.Unmarshal(raw, &got))
		assert.Empty(t, got.SourceSHA)
		assert.False(t, got.WorkdirReady)
		assert.NotEmpty(t, got.Workdir)
	})

	// Seed SOURCE_SHA and workdir/go.mod to verify ready state
	base := localci.BaseDir(repo, "")
	workdir := filepath.Join(base, paths.LocalCIWorkdirName)
	require.NoError(t, fileutil.MkdirAll(workdir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(base, paths.LocalCISourceSHAFile), []byte(headSHA+"\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(workdir, "go.mod"), []byte("module example.com/ci\n"), paths.FilePerm644))

	t.Run("ready_json", func(t *testing.T) {
		raw := runStatusWithFormat(t, "json")
		var got localCIStatusOutput
		require.NoError(t, json.Unmarshal(raw, &got))
		assert.Equal(t, headSHA, got.SourceSHA)
		assert.True(t, got.WorkdirReady)
		assert.Equal(t, workdir, got.Workdir)
	})

	t.Run("ready_yaml", func(t *testing.T) {
		raw := runStatusWithFormat(t, "yaml")
		var got localCIStatusOutput
		require.NoError(t, yaml.Unmarshal(raw, &got))
		assert.Equal(t, headSHA, got.SourceSHA)
		assert.True(t, got.WorkdirReady)
		assert.Equal(t, workdir, got.Workdir)
	})
}
