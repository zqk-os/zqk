package system

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func prepareDiskMaintenanceProject(t *testing.T) string {
	t.Helper()
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.disk_maintenance",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		assert.NoError(t, projecttemp.RunIsolatedRootStrip(project.Root))
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	return project.Root
}

func writeDiskMaintenanceLocalConfig(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, paths.ConfigDir)
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, paths.ZqkLocalConfigFileName), []byte(body), paths.FilePerm644))
}

// fakeGoCache builds a Go-style cache in a temp dir with one entry unused for
// 300h and one used just now.
func fakeGoCache(t *testing.T) (dir, stale, fresh string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "go-build")
	stale = filepath.Join(dir, "ab", strings.Repeat("a", 64)+"-a")
	fresh = filepath.Join(dir, "cd", strings.Repeat("c", 64)+"-d")
	for _, p := range []string{stale, fresh} {
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(p, []byte(strings.Repeat("x", 2048)), paths.FilePerm644))
	}
	readme := []byte("This directory holds cached build artifacts from the Go build system.\n")
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "README"), readme, paths.FilePerm644))
	old := time.Now().Add(-300 * time.Hour)
	require.NoError(t, fileutil.Chtimes(stale, old, old))
	return dir, stale, fresh
}

func cacheOnlyConfig(cacheDir string) string {
	return "maintenance:\n  disk:\n    go_build_cache:\n      dir: " + cacheDir +
		"\n    golangci_lint_cache:\n      enabled: false\n    scratch:\n      enabled: false\n    worktrees:\n      enabled: false\n"
}

func TestDiskMaintenanceCmd_DryRunThenRealRunTrimsOnlyStaleEntries(t *testing.T) {
	root := prepareDiskMaintenanceProject(t)
	cacheDir, stale, fresh := fakeGoCache(t)
	writeDiskMaintenanceLocalConfig(t, root, cacheOnlyConfig(cacheDir))

	out, err := runIsolatedSystemCmd(t, root, NewDiskMaintenanceCmd(), "--dry-run", "--ignore-threshold")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Disk maintenance (dry run, nothing removed)")
	assert.Contains(t, out, "go_build_cache "+cacheDir)
	assert.Contains(t, out, "1 removable")
	assert.FileExists(t, stale, "dry run must not remove anything")

	out, err = runIsolatedSystemCmd(t, root, NewDiskMaintenanceCmd(), "--ignore-threshold", "--only", "caches", "--format", "json")
	require.NoError(t, err, out)
	var payload struct {
		Status string           `json:"status"`
		Report diskmaint.Report `json:"report"`
	}
	require.NoError(t, json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &payload), out)
	assert.Equal(t, objects.ObjectStatusSuccess, payload.Status)
	require.Len(t, payload.Report.Categories, 1)
	assert.Equal(t, 1, payload.Report.Categories[0].Entries)
	assert.NoFileExists(t, stale, "stale cache entry is trimmed")
	assert.FileExists(t, fresh, "recently used cache entry stays")
	assert.FileExists(t, filepath.Join(root, diskmaint.DefaultLogPath), "real runs append to the removal log")
}

func TestDiskMaintenanceCmd_AboveThresholdAndBadInputs(t *testing.T) {
	root := prepareDiskMaintenanceProject(t)
	cacheDir, stale, _ := fakeGoCache(t)
	writeDiskMaintenanceLocalConfig(t, root, cacheOnlyConfig(cacheDir)+
		"    levels:\n      - free_below: 1KiB\n        cache_max_age: 1h\n        scratch_max_age: 1h\n")
	out, err := runIsolatedSystemCmd(t, root, NewDiskMaintenanceCmd())
	require.NoError(t, err, out)
	assert.Contains(t, out, "nothing to do", "free space is above a 1KiB threshold")
	assert.FileExists(t, stale)

	_, err = runIsolatedSystemCmd(t, root, NewDiskMaintenanceCmd(), "--only", "everything")
	require.ErrorContains(t, err, "unknown --only value")

	writeDiskMaintenanceLocalConfig(t, root, "maintenance:\n  disk:\n    levels: [oops\n")
	_, err = runIsolatedSystemCmd(t, root, NewDiskMaintenanceCmd(), "--dry-run")
	require.ErrorContains(t, err, "load maintenance.disk config")
}

func gitInDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := managedcmd.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// linkedWorktree creates a temp repo with one linked worktree and returns its path.
func linkedWorktree(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
	require.NoError(t, fileutil.MkdirAll(repo, paths.DirPerm755))
	gitInDir(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "f.txt"), []byte("ok\n"), paths.FilePerm644))
	gitInDir(t, repo, "add", "f.txt")
	gitInDir(t, repo, "commit", "-q", "-m", "init")
	wt := filepath.Join(filepath.Dir(repo), "wt")
	gitInDir(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	return wt
}

func TestLinkWorktreeCmd_LinksExistingTaskAndRejectsBadInput(t *testing.T) {
	root := prepareDiskMaintenanceProject(t)
	store, err := createSystemStorageProvider(t.Context(), root)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, root, store)
	require.NoError(t, store.Create(t.Context(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID: "ATK-LINK-1", objects.FieldKeyKind: objects.KindAgentTask,
		objects.FieldKeyTitle: "link me", objects.FieldKeyDescription: "worktree link target",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}))
	wt := linkedWorktree(t)

	out, err := runIsolatedSystemCmd(t, root, NewLinkWorktreeCmd(), wt, "--task", "ATK-LINK-1")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Linked "+wt+" to ATK-LINK-1")
	link, ok, err := diskmaint.ReadWorktreeTaskLink(t.Context(), wt)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "ATK-LINK-1", link.TaskID)
	assert.Equal(t, paths.CLIUsage("system", "link-worktree"), link.LinkedBy)

	out, err = runIsolatedSystemCmd(t, root, NewLinkWorktreeCmd(), wt, "--task", "ATK-LINK-1", "--format", "json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"link"`)
	assert.Contains(t, out, "ATK-LINK-1")

	_, err = runIsolatedSystemCmd(t, root, NewLinkWorktreeCmd(), wt)
	require.ErrorContains(t, err, "--task is required")
	_, err = runIsolatedSystemCmd(t, root, NewLinkWorktreeCmd(), wt, "--task", "ATK-NO-SUCH-TASK")
	require.ErrorContains(t, err, "not found")
	_, err = runIsolatedSystemCmd(t, root, NewLinkWorktreeCmd(), filepath.Dir(wt), "--task", "ATK-LINK-1")
	require.ErrorContains(t, err, "link worktree")
}
