package zqkdev

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type listStorageCtx = *storage.StorageContext

type stubLifecycleStorage struct {
	storage.ObjectStorageProvider
	listRes *storage.QueryResult
	listErr error
}

func (s *stubLifecycleStorage) List(
	_ context.Context,
	_ *storage.SecurityContext,
	_ listStorageCtx,
	_ storage.ListFilter,
) (*storage.QueryResult, error) {
	return s.listRes, s.listErr
}

func bindIsolatedProjectRoot(t *testing.T, root string) {
	t.Helper()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)
	t.Chdir(root)
}

func TestCmdLogger_UsesContextProfile(t *testing.T) {
	cmd := &cobra.Command{Use: "profile-logger-test"}
	cli.SetContext(cmd, &cli.Context{
		Context: &clicontext.Context{Profile: "agent"},
	})
	logger := cmdLogger(cmd)
	assert.NotNil(t, logger)
}

func TestGenerateCommandBuilderForYAML_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	logger := logging.GetLoggerFromProfile(SystemProfileHuman)
	dir := t.TempDir()

	// filepath.Rel failure: relative base vs absolute target
	outRel := generateCommandBuilderForYAML(logger, "relative/specs", filepath.Join(dir, "cmd.yaml"), dir, true, false)
	assert.Equal(t, commandBuilderError, outRel)

	// fileutil.ReadFile failure: missing file
	outRead := generateCommandBuilderForYAML(logger, dir, filepath.Join(dir, "missing.yaml"), dir, true, false)
	assert.Equal(t, commandBuilderError, outRead)

	// clipkg.GenerateCommandBuilderFromYAML failure: output subdir blocked by a regular file
	specPath := filepath.Join(dir, "sample.yaml")
	validSpec := "name: sample\nuse: sample\nshort: Sample\noperation_type: read\n"
	require.NoError(t, fileutil.WriteFile(specPath, []byte(validSpec), paths.FilePerm644))

	blockedOut := filepath.Join(dir, "out")
	require.NoError(t, fileutil.MkdirAll(blockedOut, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedOut, "bldr_cli_cmd_v1"), []byte("block"), paths.FilePerm644))

	outGen := generateCommandBuilderForYAML(logger, dir, specPath, blockedOut, true, false)
	assert.Equal(t, commandBuilderError, outGen)
}

func TestBuilderCommands_DefaultDirectoriesInIsolatedTempRoot(t *testing.T) {
	tmp := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalConfigsDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalObjectSpecsDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalLifecyclesDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalProfileSpecsDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalDir, "routing_rules"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, paths.ProcessInternalTraitsDir), paths.DirPerm755))

	bindIsolatedProjectRoot(t, tmp)

	ctx := context.Background()

	assert.NoError(t, NewGenerateConfigBuildersCmd().ExecuteContext(ctx))
	assert.NoError(t, NewGenerateInstanceBuildersCmd().ExecuteContext(ctx))
	assert.NoError(t, NewGenerateLifecycleBuildersCmd().ExecuteContext(ctx))
	assert.NoError(t, NewGenerateProfileBuildersCmd().ExecuteContext(ctx))
	assert.NoError(t, NewGenerateRoutingBuildersCmd().ExecuteContext(ctx))
	assert.NoError(t, NewGenerateTraitBuildersCmd().ExecuteContext(ctx))
}

func TestBuilderCommands_V1DirAndProfileReadDirFaults(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()

	// Lifecycle builder: bldr_lifecycle_v1 blocked by regular file
	lcDir := filepath.Join(tmp, "lifecycles")
	require.NoError(t, fileutil.MkdirAll(lcDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmp, "bldr_lifecycle_v1"), []byte("block"), paths.FilePerm644))

	lcCmd := NewGenerateLifecycleBuildersCmd()
	lcCmd.SetArgs([]string{"--lifecycles-dir", lcDir, "--output-dir", filepath.Join(tmp, "lifecycle_builders")})
	assert.Error(t, lcCmd.ExecuteContext(ctx))

	// Profile builder: regular file passed as --profiles-dir triggers non-IsNotExist ReadDir error
	notADir := filepath.Join(tmp, "not_a_dir.txt")
	require.NoError(t, fileutil.WriteFile(notADir, []byte("file"), paths.FilePerm644))

	profCmd := NewGenerateProfileBuildersCmd()
	profCmd.SetArgs([]string{"--profiles-dir", notADir, "--output-dir", filepath.Join(tmp, "prof_out")})
	assert.Error(t, profCmd.ExecuteContext(ctx))
}

func TestGenerateFieldKeys_DefaultOutputWithContextProjectRoot(t *testing.T) {
	tmp := t.TempDir()
	specsDir := filepath.Join(tmp, "specs")
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, "pkg", "objects"), paths.DirPerm755))

	cmd := NewGenerateFieldKeysCmd()
	cli.SetContext(cmd, &cli.Context{
		Context: &clicontext.Context{ProjectRoot: tmp, Profile: "agent"},
	})
	cmd.SetArgs([]string{"--specs-dir", specsDir})
	require.NoError(t, cmd.ExecuteContext(context.Background()))

	assert.FileExists(t, filepath.Join(tmp, "pkg", "objects", "field_keys.go"))
}

func TestGenerateSpecIndex_DefaultOutputAndHighVolumeMismatch(t *testing.T) {
	tmp := t.TempDir()
	specsDir := filepath.Join(tmp, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))

	specYAML := "ontology: hv_mismatch\nschema_version: \"2.0.0\"\nvisibility: internal\nstorage_profile: cas_entity\nfields:\n  id:\n    type: string\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "hv_mismatch.yaml"), []byte(specYAML), paths.FilePerm644))

	cfgDir := filepath.Join(tmp, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	hvYAML := "kinds:\n  - kind: hv_mismatch\n    storage: stream\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, paths.HighVolumeKindsConfigFile), []byte(hvYAML), paths.FilePerm644))

	bindIsolatedProjectRoot(t, tmp)

	cmd := NewGenerateSpecIndexCmd()
	cli.SetContext(cmd, &cli.Context{
		Context: &clicontext.Context{ProjectRoot: tmp},
	})
	cmd.SetArgs([]string{"--specs-dir", specsDir})
	err := cmd.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "high_volume_kinds")
	assert.FileExists(t, filepath.Join(tmp, paths.ProcessInternalDir, "spec_index.json"))
}

func TestGenerateLifecycleIDList_ContextProviderAndFaultBranches(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmp)
	t.Setenv("ZQK_TEST_ROOT", tmp)

	// 1. Storage List error via context-injected provider
	errStore := &stubLifecycleStorage{listErr: errors.New("list failure")}
	cmdErr := NewGenerateLifecycleIDListCmd()
	cmdErr.SetArgs([]string{"--output", filepath.Join(tmp, "err.yaml")})
	err := cmdErr.ExecuteContext(cli.WithStorageProvider(context.Background(), errStore))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list lifecycle objects")

	// 2. Non-string ID skipped, new format ignored, old format written; MkdirAll & WriteFile errors
	mixedStore := &stubLifecycleStorage{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: 12345},
				{objects.FieldKeyID: "LIFECYCLE-TASK-001"},
				{objects.FieldKeyID: "LIFECYCLE-goal-v1"},
			},
		},
	}
	blocker := filepath.Join(tmp, "blocker_file")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))

	cmdMkdir := NewGenerateLifecycleIDListCmd()
	cmdMkdir.SetArgs([]string{"--output", filepath.Join(blocker, "sub", "ids.yaml")})
	assert.Error(t, cmdMkdir.ExecuteContext(cli.WithStorageProvider(context.Background(), mixedStore)))

	existingDir := filepath.Join(tmp, "dir_as_file")
	require.NoError(t, fileutil.MkdirAll(existingDir, paths.DirPerm755))
	cmdWrite := NewGenerateLifecycleIDListCmd()
	cmdWrite.SetArgs([]string{"--output", existingDir})
	assert.Error(t, cmdWrite.ExecuteContext(cli.WithStorageProvider(context.Background(), mixedStore)))

	// 3. Success with mixed IDs via context-injected provider
	var outBuf bytes.Buffer
	outPath := filepath.Join(tmp, "ok_ids.yaml")
	cmdOK := NewGenerateLifecycleIDListCmd()
	cmdOK.SetOut(&outBuf)
	cmdOK.SetArgs([]string{"--output", outPath})
	require.NoError(t, cmdOK.ExecuteContext(cli.WithStorageProvider(context.Background(), mixedStore)))
	data, readErr := fileutil.ReadFile(outPath)
	require.NoError(t, readErr)
	assert.Contains(t, string(data), "LIFECYCLE-goal-v1")
	assert.NotContains(t, string(data), "LIFECYCLE-TASK-001")
}

func TestResolveLifecycleStorage_NilFactoryStorageProvider(t *testing.T) {
	orig := lifecycleStorageFactoryProvider
	lifecycleStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return &storage.StorageFactory{}, nil
	}
	defer func() {
		lifecycleStorageFactoryProvider = orig
	}()

	cmd := &cobra.Command{Use: "nil-storage-test"}
	_, _, err := resolveLifecycleStorage(cmd, t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage provider is nil")
}
