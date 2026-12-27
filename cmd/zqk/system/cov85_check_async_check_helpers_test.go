package system

import (
	"bytes"
	stdcontext "context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// cov85BlockedPath returns a path whose parent is a regular file, so creating it always fails.
func cov85BlockedPath(t *testing.T, name string) string {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(blocker, name)
}

// cov85IdleValidator returns a validator whose context is already canceled, so enqueues never spawn workers.
func cov85IdleValidator(t *testing.T, root string) *validation.AsyncValidator {
	t.Helper()
	t.Cleanup(func() { validation.StopSharedValidationCacheForTest(root) })
	canceled, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()
	return validation.NewAsyncValidator(canceled, root, 1, time.Minute)
}

func TestCov85CheckAsyncHelpers_ProcessDirGuardsCallbacksAndSchedulerFactory(t *testing.T) {
	if _, err := resolveProcessDirWithResolver(nil); err == nil {
		t.Fatal("nil resolver must be rejected")
	}
	if _, err := resolveProcessDirForAsyncCheck(nil); err == nil {
		t.Fatal("nil check context must be rejected")
	}
	if _, err := resolveProcessDirForAsyncCheck(&AsyncCheckContext{}); err == nil {
		t.Fatal("check context without root or CLI context must be rejected")
	}

	custom := &concurrency.NoOpOperationCallback{}
	if got := (&AsyncCheckContext{OpCallback: custom}).getOperationCallback(); got != custom {
		t.Fatalf("configured operation callback must be returned, got %T", got)
	}

	noFlag := &cobra.Command{Use: "check"}
	if err := handleClearCache(&AsyncCheckContext{Cmd: noFlag}); err == nil || !strings.Contains(err.Error(), "clear-cache") {
		t.Fatalf("missing clear-cache flag must error, got %v", err)
	}
	if reason, ok := detectAndConsumeSignificantCacheChange(""); ok || reason != "" {
		t.Fatalf("empty root has no significant change, got %q %v", reason, ok)
	}
	sp, cleanup := openAsyncCheckStorageProvider(&AsyncCheckContext{})
	cleanup()
	if sp != nil {
		t.Fatalf("empty root must not open storage, got %T", sp)
	}

	root := t.TempDir()
	var factoryRoot string
	prev := wave3StorageFactoryProvider
	wave3StorageFactoryProvider = func(_ stdcontext.Context, projectRoot string) (*storage.StorageFactory, error) {
		factoryRoot = projectRoot
		return nil, errors.New("cov85 factory unavailable")
	}
	t.Cleanup(func() { wave3StorageFactoryProvider = prev })
	runBackgroundSchedulerDaemon(root, logging.GetLoggerFromProfile(systemProfileSystem))
	if factoryRoot != root {
		t.Fatalf("background scheduler must request storage for %q, got %q", root, factoryRoot)
	}
}

func TestCov85CheckAsyncHelpers_ProfileMetricsAndOutputFileFailures(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	if _, err := setupGoroutineProfiling(&AsyncCheckContext{Cmd: &cobra.Command{Use: "check"}, Logger: logger}); err == nil {
		t.Fatal("missing goroutine-profile flag must error")
	}

	profileCmd := &cobra.Command{Use: "check"}
	profileCmd.Flags().String("goroutine-profile", "", "")
	profile := filepath.Join(t.TempDir(), "goroutines.prof")
	if err := profileCmd.Flags().Set("goroutine-profile", profile); err != nil {
		t.Fatal(err)
	}
	finish, err := setupGoroutineProfiling(&AsyncCheckContext{Cmd: profileCmd, Logger: logger})
	if err != nil {
		t.Fatalf("goroutine profiling setup: %v", err)
	}
	if err := os.Remove(profile); err != nil {
		t.Fatalf("initial goroutine profile must be written: %v", err)
	}
	finish()
	if info, statErr := os.Stat(profile); statErr != nil || info.Size() == 0 {
		t.Fatalf("final goroutine profile must be written: %v", statErr)
	}

	if err := profileCmd.Flags().Set("goroutine-profile", cov85BlockedPath(t, "g.prof")); err != nil {
		t.Fatal(err)
	}
	finish, err = setupGoroutineProfiling(&AsyncCheckContext{Cmd: profileCmd, Logger: logger})
	if err != nil {
		t.Fatalf("unwritable profile path is logged, not returned: %v", err)
	}
	finish()

	metricsCmd := &cobra.Command{Use: "check"}
	metricsCmd.Flags().String("metrics-file", "", "")
	blockedMetrics := cov85BlockedPath(t, "metrics.json")
	if err := metricsCmd.Flags().Set("metrics-file", blockedMetrics); err != nil {
		t.Fatal(err)
	}
	cb := &cov85RecordingOpCallback{}
	setupMetricsAndCleanup(&AsyncCheckContext{Cmd: metricsCmd, Logger: logger, Metrics: validation.NewValidationMetrics(), OpCallback: cb, OperationID: "op-cov85"})
	if cb.started != 1 || cb.completed != 0 || cb.errored != 1 {
		t.Fatalf("failed metrics save must report start+error, got %+v", cb)
	}

	outCmd := &cobra.Command{Use: "check"}
	outCmd.Flags().String(cli.FlagOutput, "", "")
	outCmd.SetContext(stdcontext.Background())
	outCmd.SetErr(&bytes.Buffer{})
	if err := outCmd.Flags().Set(cli.FlagOutput, cov85BlockedPath(t, "out.jsonl")); err != nil {
		t.Fatal(err)
	}
	writer := validation.NewOutputWriter(stdcontext.Background(), validation.NewOutputQueue(4), logger)
	if err := registerOutputHandlers(&AsyncCheckContext{Cmd: outCmd, Logger: logger}, writer); err == nil || !strings.Contains(err.Error(), "open output file") {
		t.Fatalf("unwritable output path must fail handler registration, got %v", err)
	}
}

type cov85RecordingOpCallback struct {
	concurrency.NoOpOperationCallback
	started, completed, errored int
}

func (c *cov85RecordingOpCallback) OnStart(string, map[string]any)        { c.started++ }
func (c *cov85RecordingOpCallback) OnComplete(string, any, time.Duration) { c.completed++ }
func (c *cov85RecordingOpCallback) OnError(string, error)                 { c.errored++ }

func TestCov85CheckAsyncHelpers_StartTwiceAndKindDiscoveryBounds(t *testing.T) {
	root := t.TempDir()
	validator := cov85IdleValidator(t, root)
	checkCtx := &AsyncCheckContext{AsyncValidator: validator}
	if err := startAsyncValidator(checkCtx); err != nil || !checkCtx.ValidatorStarted {
		t.Fatalf("first start must succeed: started=%v err=%v", checkCtx.ValidatorStarted, err)
	}
	t.Cleanup(func() {
		if err := validator.Stop(); err != nil {
			t.Errorf("stop validator: %v", err)
		}
	})
	if err := startAsyncValidator(checkCtx); err != nil || checkCtx.ValidatorStarted {
		t.Fatalf("second start must be tolerated as already running: started=%v err=%v", checkCtx.ValidatorStarted, err)
	}

	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	canceled, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()
	if kinds := discoverObjectKindsWithTimeout(canceled, root, time.Second, logger); kinds != nil {
		t.Fatalf("canceled discovery must return nil, got %v", kinds)
	}
	missingProcessDir := filepath.Join(root, "no-process")
	var noCtx stdcontext.Context
	for _, kind := range discoverObjectKindsWithTimeout(noCtx, missingProcessDir, 0, logger) {
		if dir := objects.GetDirectoryFromKind(kind); dir != "" {
			t.Fatalf("kind %q with directory %q must be filtered when its directory is absent", kind, dir)
		}
	}
}

func TestCov85CheckAsyncHelpers_TargetResolutionAndDraftPlaneLookup(t *testing.T) {
	root := t.TempDir()
	idsCmd := &cobra.Command{Use: "check"}
	idsCmd.Flags().String("ids-from-file", filepath.Join(root, "missing-ids.txt"), "")
	if err := determineCheckTarget(&AsyncCheckContext{Cmd: idsCmd}, nil); err == nil || !strings.Contains(err.Error(), "open ids file") {
		t.Fatalf("unreadable ids file must fail target resolution, got %v", err)
	}
	if err := determineCheckTarget(&AsyncCheckContext{Cmd: &cobra.Command{Use: "check"}}, []string{"goal"}); err == nil {
		t.Fatal("target resolution without a project root must fail")
	}

	const draftID = "cov85draft"
	if kind := inferKindFromID(draftID); kind != "" {
		t.Fatalf("precondition: %q must not infer a kind, got %q", draftID, kind)
	}
	kindCmd := &cobra.Command{Use: "check"}
	kindCmd.SetContext(stdcontext.Background())
	missingProcessDir := filepath.Join(root, "no-process")
	for _, useCache := range []bool{false, true} {
		kinds := resolveDiscoveryKinds(&AsyncCheckContext{Cmd: kindCmd, TargetIDs: []string{draftID}}, missingProcessDir, NewObjectIDCache(), useCache)
		if kinds == nil {
			t.Fatalf("useCache=%v: uninferable IDs must fall back to a non-nil discovered kind list", useCache)
		}
	}

	canceled, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()
	canceledCmd := &cobra.Command{Use: "check"}
	canceledCmd.SetContext(canceled)
	if err := validateRequestedTargetIDsFound(&AsyncCheckContext{Cmd: canceledCmd, TargetIDs: []string{"G-1"}}); !errors.Is(err, stdcontext.Canceled) {
		t.Fatalf("canceled check must surface context error, got %v", err)
	}

	if targetIDExistsInDraftPlane("", "", draftID) || targetIDExistsInDraftPlane(root, "", "") {
		t.Fatal("empty root or id must not match the draft plane")
	}
	if targetIDExistsInDraftPlane(root, "", draftID) {
		t.Fatal("missing draft plane root must not match")
	}
	draft := storage.ObjectDraftPlanePath(root, objects.KindGoal, draftID)
	if err := fileutil.MkdirAll(filepath.Dir(draft), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(draft, []byte("id: cov85draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !targetIDExistsInDraftPlane(root, "", draftID) {
		t.Fatal("uninferable id must be found by scanning draft-plane kind directories")
	}
	if targetIDExistsInDraftPlane(root, "", "cov85absent") {
		t.Fatal("absent uninferable id must not match any draft-plane kind directory")
	}
	err := validateRequestedTargetIDsFound(&AsyncCheckContext{ProjectRoot: root, TargetIDs: []string{draftID, "cov85absent"}, EnqueuedObjectIDs: map[string]bool{}})
	if err == nil || !strings.Contains(err.Error(), draftID+" (in draft plane)") || !strings.Contains(err.Error(), "cov85absent") {
		t.Fatalf("missing IDs must be reported with draft-plane hints, got %v", err)
	}
}

func TestCov85CheckAsyncHelpers_EnqueueFilesBatchesAndDefersWrongKind(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd, _ := newSystemWave2CmdOut(t, root, "json", nil)
	checkCtx := &AsyncCheckContext{
		Cmd:                cmd,
		Ctx:                cli.ContextForProjectAndProfile(root, "test"),
		ProjectRoot:        root,
		AsyncValidator:     cov85IdleValidator(t, root),
		Metrics:            validation.NewValidationMetrics(),
		Logger:             logging.GetLoggerFromProfile(systemProfileSystem),
		EnqueuedObjectIDs:  map[string]bool{},
		EnqueuedObjectInfo: map[string]struct{ Kind, FilePath string }{},
		OperationID:        "op-cov85",
	}

	reqID := "REQ-COV85-1"
	reqKind := inferKindFromID(reqID)
	if reqKind == "" || reqKind == objects.KindGoal {
		t.Fatalf("precondition: %q must infer a non-goal kind, got %q", reqID, reqKind)
	}
	bulk := make([]scannedFile, 0, 520)
	for i := range 520 {
		id := fmt.Sprintf("cov85obj%03d", i)
		bulk = append(bulk, scannedFile{ObjectID: id, Kind: objects.KindGoal, Path: filepath.Join(root, id+".yaml")})
	}
	stream := make(chan []scannedFile, 3)
	stream <- []scannedFile{{ObjectID: reqID, Kind: objects.KindGoal, Path: filepath.Join(root, "wrong.yaml")}}
	stream <- bulk
	stream <- []scannedFile{{ObjectID: reqID, Kind: reqKind, Path: filepath.Join(root, "right.yaml")}, bulk[0]}
	close(stream)

	if err := enqueueFilesAsDiscovered(checkCtx, stream); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if checkCtx.TotalTasks != 521 || len(checkCtx.EnqueuedObjectIDs) != 521 {
		t.Fatalf("each object must be enqueued once: total=%d ids=%d", checkCtx.TotalTasks, len(checkCtx.EnqueuedObjectIDs))
	}
	if info := checkCtx.EnqueuedObjectInfo[reqID]; info.Kind != reqKind || info.FilePath != filepath.Join(root, "right.yaml") {
		t.Fatalf("wrong-kind discovery must defer to the ID's kind, got %+v", info)
	}
	if _, _, _, queued := checkCtx.AsyncValidator.GetValidationStats(); queued != 521 {
		t.Fatalf("all tasks must reach the validator queue, got %d", queued)
	}
}
