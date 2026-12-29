package agentclaim

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	claimRaceHelperEnv     = "ZQK_CLAIM_RACE_HELPER"
	claimRaceRootEnv       = "ZQK_CLAIM_RACE_ROOT"
	claimRaceTaskEnv       = "ZQK_CLAIM_RACE_TASK"
	claimRaceByEnv         = "ZQK_CLAIM_RACE_BY"
	claimRaceResultEnv     = "ZQK_CLAIM_RACE_RESULT"
	claimRaceReadyEnv      = "ZQK_CLAIM_RACE_READY"
	claimRaceStartLockEnv  = "ZQK_CLAIM_RACE_START_LOCK"
	claimRaceWorkers       = 10
	claimRaceTaskID        = "ATK-CLAIM-RACE-3688"
	claimRaceStartTimeout  = 30 * time.Second
	claimRaceReadyDeadline = 20 * time.Second
)

func TestTryClaimConcurrentClaimHelperProcess(t *testing.T) {
	if os.Getenv(claimRaceHelperEnv) != "1" {
		return
	}
	root := os.Getenv(claimRaceRootEnv)
	taskID := os.Getenv(claimRaceTaskEnv)
	claimant := os.Getenv(claimRaceByEnv)
	resultPath := os.Getenv(claimRaceResultEnv)
	readyPath := os.Getenv(claimRaceReadyEnv)
	startLockPath := os.Getenv(claimRaceStartLockEnv)
	if root == "" || taskID == "" || claimant == "" || resultPath == "" || readyPath == "" || startLockPath == "" {
		t.Fatal("claim race helper missing required environment")
	}

	store, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() {
		if shutErr := store.Shutdown(context.Background()); shutErr != nil {
			t.Errorf("shutdown storage: %v", shutErr)
		}
	})

	if writeErr := fileutil.WriteFile(readyPath, []byte(claimant), paths.FilePerm644); writeErr != nil {
		t.Fatalf("write ready marker: %v", writeErr)
	}
	if waitErr := waitForClaimRaceStart(startLockPath); waitErr != nil {
		t.Fatalf("wait for start gate: %v", waitErr)
	}

	ctx := context.Background()
	if readyErr := objects.GetGlobalLifecycleLoader().EnsureReady(ctx); readyErr != nil {
		t.Fatalf("lifecycle loader: %v", readyErr)
	}
	res, claimErr := TryClaim(ctx, store, pkgctx.NewSystemSecurityContext(), taskID, claimant, ClaimOptions{ProjectRoot: root})
	payload := formatClaimRaceHelperResult(res, claimErr)
	if writeErr := fileutil.WriteFile(resultPath, []byte(payload), paths.FilePerm644); writeErr != nil {
		t.Fatalf("write result: %v", writeErr)
	}
}

func waitForClaimRaceStart(startLockPath string) error {
	fl, err := file.NewFileLock(startLockPath)
	if err != nil {
		return fmt.Errorf("open start lock: %w", err)
	}
	if lockErr := fl.LockWithTimeout(claimRaceStartTimeout); lockErr != nil {
		if closeErr := fl.Close(); closeErr != nil {
			return fmt.Errorf("lock start gate: %w (close: %v)", lockErr, closeErr)
		}
		return fmt.Errorf("lock start gate: %w", lockErr)
	}
	if unlockErr := fl.Unlock(); unlockErr != nil {
		if closeErr := fl.Close(); closeErr != nil {
			return fmt.Errorf("unlock start gate: %w (close: %v)", unlockErr, closeErr)
		}
		return fmt.Errorf("unlock start gate: %w", unlockErr)
	}
	if closeErr := fl.Close(); closeErr != nil {
		return fmt.Errorf("close start gate: %w", closeErr)
	}
	return nil
}

func formatClaimRaceHelperResult(res Result, claimErr error) string {
	if claimErr != nil {
		return fmt.Sprintf("fail\t%s\t%s\n", res.Reason, claimErr.Error())
	}
	if res.Claimed {
		return fmt.Sprintf("ok\t%s\t%s\n", res.Reason, res.ClaimedBy)
	}
	return fmt.Sprintf("fail\t%s\t%s\n", res.Reason, res.ClaimedBy)
}

func TestTryClaim_ConcurrentProcessesExactlyOneWinner(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Name(), "1")
	root := t.TempDir()
	storage.MustEnsureProcessSpecsLayoutForTest(t, root)

	store, err := storage.NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		if tearErr := storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, store)); tearErr != nil {
			t.Errorf("teardown: %v", tearErr)
		}
	})

	ctx := context.Background()
	if readyErr := objects.GetGlobalLifecycleLoader().EnsureReady(ctx); readyErr != nil {
		t.Fatalf("lifecycle loader: %v", readyErr)
	}
	sec := pkgctx.NewSystemSecurityContext()
	createClaimRacePersona(t, store, ctx, sec)
	createClaimRaceTask(t, store, ctx, sec)

	startLockPath := filepath.Join(root, "claim-race-start.lock")
	startLock, err := file.NewFileLock(startLockPath)
	if err != nil {
		t.Fatalf("start lock: %v", err)
	}
	if lockErr := startLock.LockWithTimeout(claimRaceStartTimeout); lockErr != nil {
		t.Fatalf("hold start gate: %v", lockErr)
	}

	resultDir := filepath.Join(root, "claim-race-results")
	if mkErr := fileutil.MkdirAll(resultDir, paths.DirPerm755); mkErr != nil {
		t.Fatalf("mkdir results: %v", mkErr)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, claimRaceWorkers)
	for i := range claimRaceWorkers {
		workerID := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("agentclaim_claim_race_test", "spawn concurrent claim worker").StartSimple(func() {
			defer wg.Done()
			if spawnErr := spawnClaimRaceWorker(t, root, resultDir, startLockPath, workerID); spawnErr != nil {
				errCh <- spawnErr
			}
		})
	}

	if waitErr := waitForClaimRaceReady(resultDir, claimRaceWorkers); waitErr != nil {
		t.Fatalf("ready barrier: %v", waitErr)
	}
	if unlockErr := startLock.Unlock(); unlockErr != nil {
		t.Fatalf("release start gate: %v", unlockErr)
	}
	if closeErr := startLock.Close(); closeErr != nil {
		t.Fatalf("close start gate: %v", closeErr)
	}

	wg.Wait()
	close(errCh)
	for spawnErr := range errCh {
		t.Fatalf("claim worker: %v", spawnErr)
	}

	assertExactlyOneClaimWinner(t, store, ctx, sec, resultDir)
}

func createClaimRacePersona(t *testing.T, store storage.ObjectStorageProvider, ctx context.Context, sec *pkgctx.SecurityContext) {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyID:            "PER-CLAIM-RACE-3688",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Claim race persona",
		objects.FieldKeyDescription:   "Persona required by the concurrent claim regression task",
		objects.FieldKeyStatus:        objects.ObjectStatusProposed,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := store.Create(ctx, sec, obj); err != nil {
		t.Fatalf("create persona: %v", err)
	}
}

func createClaimRaceTask(t *testing.T, store storage.ObjectStorageProvider, ctx context.Context, sec *pkgctx.SecurityContext) {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyID:                 claimRaceTaskID,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:             objects.ObjectStatusApproved,
		objects.FieldKeyTitle:              "concurrent claim race",
		objects.FieldKeyDescription:        "GH #3688 concurrent claim regression",
		objects.FieldKeyEstimatedEffort:    "2h",
		objects.FieldKeyAssigneePersonaRef: "PER-CLAIM-RACE-3688",
	}
	if err := store.Create(ctx, sec, obj); err != nil {
		t.Fatalf("create task: %v", err)
	}
}

func spawnClaimRaceWorker(t *testing.T, root, resultDir, startLockPath string, workerID int) error {
	t.Helper()
	claimant := fmt.Sprintf("racer-%d", workerID)
	cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0], "-test.run=^TestTryClaimConcurrentClaimHelperProcess$")
	cmd.Env = append(os.Environ(),
		claimRaceHelperEnv+"=1",
		claimRaceRootEnv+"="+root,
		claimRaceTaskEnv+"="+claimRaceTaskID,
		claimRaceByEnv+"="+claimant,
		claimRaceResultEnv+"="+filepath.Join(resultDir, claimant+".result"),
		claimRaceReadyEnv+"="+filepath.Join(resultDir, claimant+".ready"),
		claimRaceStartLockEnv+"="+startLockPath,
		zqkenv.TestBypassGitevidence().Name()+"=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("worker %s failed: %w\noutput:\n%s", claimant, err, string(out))
	}
	return nil
}

func waitForClaimRaceReady(resultDir string, want int) error {
	deadline := time.Now().Add(claimRaceReadyDeadline)
	for time.Now().Before(deadline) {
		entries, err := fileutil.ReadDir(resultDir)
		if err != nil {
			return fmt.Errorf("read ready dir: %w", err)
		}
		ready := 0
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".ready") {
				ready++
			}
		}
		if ready >= want {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %d ready markers", want)
}

func assertExactlyOneClaimWinner(t *testing.T, store storage.ObjectStorageProvider, ctx context.Context, sec *pkgctx.SecurityContext, resultDir string) {
	t.Helper()
	winners := 0
	losers := 0
	var winner string
	for i := range claimRaceWorkers {
		claimant := fmt.Sprintf("racer-%d", i)
		raw, err := fileutil.ReadFile(filepath.Join(resultDir, claimant+".result"))
		if err != nil {
			t.Fatalf("read result for %s: %v", claimant, err)
		}
		line := strings.TrimSpace(string(raw))
		switch {
		case strings.HasPrefix(line, "ok\t"):
			winners++
			winner = claimant
		case strings.HasPrefix(line, "fail\t"):
			losers++
			if !strings.Contains(line, "already claimed by") {
				t.Errorf("loser %s: want already claimed by, got %q", claimant, line)
			}
		default:
			t.Fatalf("unexpected result for %s: %q", claimant, line)
		}
	}
	if winners != 1 || losers != claimRaceWorkers-1 {
		t.Fatalf("want 1 winner and %d losers, got winners=%d losers=%d", claimRaceWorkers-1, winners, losers)
	}

	held, err := store.Read(ctx, sec, claimRaceTaskID)
	if err != nil {
		t.Fatalf("read claimed task: %v", err)
	}
	got := strings.TrimSpace(objects.StringField(held, objects.FieldKeyClaimedBy))
	if got != winner {
		t.Fatalf("object claimed_by=%q, winner result=%q", got, winner)
	}

	res, reclaimErr := TryClaim(ctx, store, sec, claimRaceTaskID, winner, ClaimOptions{ProjectRoot: storeProjectRoot(store)})
	if reclaimErr != nil || !res.Claimed || res.Reason != "already_held" {
		t.Fatalf("same-holder reclaim: %#v err=%v", res, reclaimErr)
	}
}

func storeProjectRoot(store storage.ObjectStorageProvider) string {
	if rooted, ok := store.(interface{ GetProjectRoot() string }); ok {
		return rooted.GetProjectRoot()
	}
	return ""
}
