package bootstrap

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSyncBuiltinSpecs_StaleV093RefreshAndIdempotency(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	// First extract the full embedded archive so the project looks like an initialized workspace.
	require.NoError(t, ExtractTo(projectRoot, nil, true))

	// Downgrade scheduler_job.yaml to simulate a stale v0.9.3 project missing `cap_heartbeat`.
	schedSpecRel := filepath.ToSlash(filepath.Join(paths.ProcessInternalDir, "objects", "kernel", "scheduler_job.yaml"))
	schedSpecPath := filepath.Join(projectRoot, filepath.FromSlash(schedSpecRel))

	origBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	require.Contains(t, string(origBytes), "cap_heartbeat", "embedded bootstrap scheduler_job.yaml must include cap_heartbeat")

	staleContent := strings.ReplaceAll(string(origBytes), "        - cap_heartbeat\n", "")
	staleContent = strings.ReplaceAll(staleContent, "cap_heartbeat", "")
	require.NotContains(t, staleContent, "cap_heartbeat")
	require.NoError(t, fileutil.WriteFile(schedSpecPath, []byte(staleContent), paths.FilePerm600))

	// 1. Dry-run must detect the stale file in Outdated without modifying disk.
	dryRes, err := SyncBuiltinSpecs(projectRoot, SyncSpecsOptions{DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, dryRes.Updated)
	assert.Contains(t, dryRes.Outdated, schedSpecRel)
	assert.NotEmpty(t, dryRes.UpToDate)

	afterDryBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	assert.NotContains(t, string(afterDryBytes), "cap_heartbeat", "dry-run must not modify disk")

	// 2. Live sync must update the stale file and restore cap_heartbeat.
	liveRes, err := SyncBuiltinSpecs(projectRoot, SyncSpecsOptions{DryRun: false})
	require.NoError(t, err)
	assert.Empty(t, liveRes.Outdated)
	assert.Contains(t, liveRes.Updated, schedSpecRel)

	refreshedBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	assert.Contains(t, string(refreshedBytes), "cap_heartbeat", "live sync must restore cap_heartbeat")

	// 3. Subsequent dry-run must report zero Outdated and include scheduler_job.yaml in UpToDate.
	finalDryRes, err := SyncBuiltinSpecs(projectRoot, SyncSpecsOptions{DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, finalDryRes.Outdated)
	assert.Empty(t, finalDryRes.Updated)
	assert.Contains(t, finalDryRes.UpToDate, schedSpecRel)
}

func TestSyncBuiltinSpecs_CRLFNormalizationAndScopeIsolation(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	// Sync into an empty projectRoot: must populate .zqk/specs and .zqk/cli/specs,
	// and must NOT create scripts/ or .zqk/cleanup/.
	res, err := SyncBuiltinSpecs(projectRoot, SyncSpecsOptions{})
	require.NoError(t, err)
	assert.NotEmpty(t, res.Updated)

	_, scriptsErr := fileutil.Stat(filepath.Join(projectRoot, scriptsSubdir))
	assert.True(t, fileutil.IsNotExist(scriptsErr), "SyncBuiltinSpecs must not touch scripts/")
	_, cleanupErr := fileutil.Stat(filepath.Join(projectRoot, cleanupConfigSubdir))
	assert.True(t, fileutil.IsNotExist(cleanupErr), "SyncBuiltinSpecs must not touch .zqk/cleanup/")

	// Rewrite spec_index.json with CRLF line endings; dry-run must still treat it as up to date.
	specIndexRel := filepath.ToSlash(filepath.Join(paths.ProcessInternalDir, "spec_index.json"))
	specIndexPath := filepath.Join(projectRoot, filepath.FromSlash(specIndexRel))
	orig, err := fileutil.ReadFile(specIndexPath)
	require.NoError(t, err)
	crlf := bytes.ReplaceAll(orig, []byte("\n"), []byte("\r\n"))
	require.NoError(t, fileutil.WriteFile(specIndexPath, crlf, paths.FilePerm600))

	dryRes, err := SyncBuiltinSpecs(projectRoot, SyncSpecsOptions{DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, dryRes.Outdated, "CRLF-only differences must be treated as up to date")
	assert.Contains(t, dryRes.UpToDate, specIndexRel)
}

func TestSyncBuiltinSpecs_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	_, err := SyncBuiltinSpecs("", SyncSpecsOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	_, err = SyncBuiltinSpecsFromGzipTar(nil, t.TempDir(), SyncSpecsOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bootstrap archive is empty")
}
