package agentclaim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckoutLease_AcquireConflictReleaseAndExpiry(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))

	// 1. Seat alpha acquires checkout lease.
	lease, err := AcquireCheckoutLease(root, "seat-alpha", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	assert.Equal(t, "seat-alpha", lease.SeatID)

	// Same seat renewing is allowed.
	lease2, err := AcquireCheckoutLease(root, "seat-alpha", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, lease.AcquiredAt, lease2.AcquiredAt)

	// 2. Seat beta sees occupancy conflict and fails closed.
	holder, conflict := CheckCheckoutOccupancy(root, "seat-beta")
	assert.True(t, conflict)
	assert.Equal(t, "seat-alpha", holder)

	_, err = AcquireCheckoutLease(root, "seat-beta", time.Minute)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "git worktree add")
	assert.Contains(t, err.Error(), "ZQK_PROJECT_ROOT")

	// 3. Wrong seat cannot release alpha's lease.
	require.NoError(t, ReleaseCheckoutLease(root, "seat-beta"))
	_, conflict = CheckCheckoutOccupancy(root, "seat-beta")
	assert.True(t, conflict)

	// 4. Alpha releases lease; beta can now acquire.
	require.NoError(t, ReleaseCheckoutLease(root, "seat-alpha"))
	_, conflict = CheckCheckoutOccupancy(root, "seat-beta")
	assert.False(t, conflict)

	leaseBeta, err := AcquireCheckoutLease(root, "seat-beta", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, "seat-beta", leaseBeta.SeatID)

	// 5. Expired lease does not block another seat.
	expired := &CheckoutLease{
		SeatID:       "seat-stale",
		CheckoutRoot: root,
		PID:          os.Getpid(),
		AcquiredAt:   time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		HeartbeatAt:  time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		TTLSeconds:   60,
	}
	assert.False(t, expired.isActive(time.Now().UTC()))
}

func TestMultiSeat_LinkedWorktreeKernelIsolationAndMerge(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	base := t.TempDir()
	mainRepo := filepath.Join(base, "main")
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v in %s: %s", args, dir, string(out))
		return strings.TrimSpace(string(out))
	}

	require.NoError(t, fileutil.MkdirAll(mainRepo, paths.DirPerm755))
	runGit(mainRepo, "init", "-q", "-b", "main")
	runGit(mainRepo, "config", "user.email", "test@zqk.dev")
	runGit(mainRepo, "config", "user.name", "ZQK Test")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(mainRepo, paths.ProjectDataDir, "process", "backlog_item"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(mainRepo, paths.ProjectDataDir, "process", "seed.yaml"), []byte("seed: true\n"), paths.FilePerm644))
	runGit(mainRepo, "add", ".")
	runGit(mainRepo, "commit", "-q", "-m", "init kernel")

	// Create linked worktree for seat-beta.
	wtBeta := filepath.Join(base, "wt-seat-beta")
	runGit(mainRepo, "worktree", "add", "-q", "-b", "seat/beta", wtBeta)

	// Each seat resolves its own checkout root (GH #3694) and holds an isolated lease (GH #3703).
	rootAlpha := paths.ResolveProjectRoot(mainRepo)
	rootBeta := paths.ResolveProjectRoot(wtBeta)
	evalMain, err := filepath.EvalSymlinks(mainRepo)
	require.NoError(t, err)
	evalBeta, err := filepath.EvalSymlinks(wtBeta)
	require.NoError(t, err)
	evalRootAlpha, err := filepath.EvalSymlinks(rootAlpha)
	require.NoError(t, err)
	evalRootBeta, err := filepath.EvalSymlinks(rootBeta)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(evalMain), filepath.Clean(evalRootAlpha))
	assert.Equal(t, filepath.Clean(evalBeta), filepath.Clean(evalRootBeta))

	_, err = AcquireCheckoutLease(rootAlpha, "seat-alpha", time.Minute)
	require.NoError(t, err)
	_, err = AcquireCheckoutLease(rootBeta, "seat-beta", time.Minute)
	require.NoError(t, err)

	// Seat alpha and seat beta write distinct kernel objects without clobbering each other.
	alphaObj := filepath.Join(rootAlpha, paths.ProjectDataDir, "process", "backlog_item", "BLI-ALPHA.yaml")
	betaObj := filepath.Join(rootBeta, paths.ProjectDataDir, "process", "backlog_item", "BLI-BETA.yaml")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(alphaObj), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(betaObj), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(alphaObj, []byte("id: BLI-ALPHA\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(betaObj, []byte("id: BLI-BETA\n"), paths.FilePerm644))

	// Alpha's checkout does not see Beta's uncommitted write yet.
	_, statErr := os.Stat(filepath.Join(rootAlpha, paths.ProjectDataDir, "process", "backlog_item", "BLI-BETA.yaml"))
	assert.True(t, os.IsNotExist(statErr))

	// Commit in both worktrees and merge seat/beta into main.
	runGit(mainRepo, "add", ".zqk/process/backlog_item/BLI-ALPHA.yaml")
	runGit(mainRepo, "commit", "-q", "-m", "seat-alpha: add BLI-ALPHA")
	runGit(wtBeta, "add", ".zqk/process/backlog_item/BLI-BETA.yaml")
	runGit(wtBeta, "commit", "-q", "-m", "seat-beta: add BLI-BETA")
	runGit(mainRepo, "merge", "--no-ff", "-q", "-m", "merge seat/beta", "seat/beta")

	// Both kernel objects coexist in main after merge.
	_, err = os.Stat(filepath.Join(mainRepo, paths.ProjectDataDir, "process", "backlog_item", "BLI-ALPHA.yaml"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(mainRepo, paths.ProjectDataDir, "process", "backlog_item", "BLI-BETA.yaml"))
	require.NoError(t, err)
}
