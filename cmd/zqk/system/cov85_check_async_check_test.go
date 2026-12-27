package system

import (
	stdcontext "context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestCov85CheckAsync_VerboseLoggerStuckGuardAndStoppedTimer(t *testing.T) {
	verboseCmd := &cobra.Command{Use: "check"}
	verboseCmd.Flags().Bool("verbose", true, "")
	verboseCmd.SetContext(stdcontext.Background())
	if getLoggerForSystemCheck(verboseCmd, systemProfileSystem) == nil {
		t.Fatal("verbose command must get an info-level logger")
	}

	vpc := &ValidationProgressContext{Logger: logging.GetLoggerFromProfile(systemProfileSystem)}
	if err := forceExitIfValidationStuck(vpc, nil, nil); err != nil {
		t.Fatalf("nil error must pass through, got %v", err)
	}
	finished := &SystemCheckError{ExitCodeVal: 3, Message: "warnings"}
	if err := forceExitIfValidationStuck(vpc, nil, finished); !errors.Is(err, finished) {
		t.Fatalf("completed check error must be returned for exit mapping, got %v", err)
	}

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	wave7StopTimer(timer)
	select {
	case <-timer.C:
		t.Fatal("stopped timer must not deliver a tick")
	default:
	}
}

func TestCov85CheckAsync_DiscoveryWorkerSemaphoreAndAwaitOutcomes(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	filesChan := make(chan []scannedFile, 1)
	busySem := make(chan struct{})

	canceled, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()
	var acquired int32
	wave7RunDiscoveryKindWorker(canceled, t.TempDir(), "op-cov85", "test", objects.KindGoal, nil, logger, nil, busySem, &acquired, filesChan)
	if atomic.LoadInt32(&acquired) != 0 || len(filesChan) != 0 {
		t.Fatalf("canceled worker must not acquire or emit: acquired=%d files=%d", acquired, len(filesChan))
	}

	start := time.Now()
	wave7RunDiscoveryKindWorker(stdcontext.Background(), t.TempDir(), "op-cov85", "test", objects.KindGoal, nil, logger, nil, busySem, &acquired, filesChan)
	if atomic.LoadInt32(&acquired) != 0 || len(filesChan) != 0 {
		t.Fatalf("worker with saturated semaphore must skip: acquired=%d files=%d", acquired, len(filesChan))
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("saturated semaphore must wait for the acquisition timer, returned after %v", elapsed)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	stable := make(chan struct{})
	close(stable)
	var found int64 = 7
	start = time.Now()
	wave7AwaitDiscoveryCompletion(stdcontext.Background(), &wg, stable, &found, logger)
	wg.Done()
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("stabilized discovery must not wait for running kinds, took %v", elapsed)
	}
}

func TestCov85CheckAsync_DiscoveryProgressTickerSignalsStableCount(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	found := int64(4)
	complete := make(chan struct{})
	var once sync.Once

	done := wave7StartDiscoveryProgressTicker(stdcontext.Background(), root, "op-cov85", "test", time.Now(), nil, logger, &found, complete, &once)
	select {
	case <-complete:
	case <-time.After(15 * time.Second):
		t.Fatal("ticker never signalled early completion for a stable non-zero count")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ticker goroutine did not exit after signalling completion")
	}
	reran := false
	once.Do(func() { reran = true })
	if reran {
		t.Fatal("completion must be recorded through the shared once")
	}
}

type cov85OperationProbe struct {
	operationID string
	seen        chan struct{}
}

func (p *cov85OperationProbe) ID() string           { return "cov85-probe-" + p.operationID }
func (p *cov85OperationProbe) EventTypes() []string { return nil }
func (p *cov85OperationProbe) IsActive() bool       { return true }
func (p *cov85OperationProbe) HandleEvent(event *coordination.OperationalEvent) error {
	if event != nil && event.OperationID == p.operationID {
		select {
		case p.seen <- struct{}{}:
		default:
		}
	}
	return nil
}

func TestCov85CheckAsync_CacheHeartbeatEmitsProgressUntilDone(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	coordinator := coordination.GetCoordinator()
	if coordinator == nil {
		t.Fatal("global coordinator must be available")
	}
	probe := &cov85OperationProbe{operationID: "op-cov85-heartbeat", seen: make(chan struct{}, 1)}
	coordinator.Subscribe(probe)
	t.Cleanup(func() { coordinator.Unsubscribe(probe.ID()) })

	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	t.Cleanup(cancel)
	progressDone := make(chan struct{})
	discovered := int64(3)
	wave7StartCacheProgressHeartbeat(ctx, root, probe.operationID, "test", time.Now(), nil, &discovered, progressDone)
	select {
	case <-probe.seen:
	case <-time.After(10 * time.Second):
		t.Fatal("heartbeat must emit progress once the discovered count changes")
	}
	close(progressDone)
}

func TestCov85CheckAsync_CollectCachedFilesFiltersEntries(t *testing.T) {
	root := t.TempDir()
	live := filepath.Join(root, "G-LIVE.yaml")
	if err := fileutil.WriteFile(live, []byte("id: G-LIVE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	draft := storage.ObjectDraftPlanePath(root, objects.KindGoal, "G-DRAFT")

	if files := wave7CollectCachedFilesForKind(root, objects.KindGoal, nil, nil); files != nil {
		t.Fatalf("no entries must yield nil, got %v", files)
	}
	entries := []*ObjectIDCacheEntry{
		nil,
		{ID: "G-NOPATH", Kind: objects.KindGoal},
		{ID: "G-OTHER", Kind: objects.KindGoal, FilePath: live},
		{ID: "G-DRAFT", Kind: objects.KindGoal, FilePath: draft},
		{ID: "G-LIVE", Kind: objects.KindGoal, FilePath: live},
	}
	targets := map[string]bool{"G-DRAFT": true, "G-LIVE": true}
	files := wave7CollectCachedFilesForKind(root, objects.KindGoal, entries, targets)
	if len(files) != 1 || files[0].ObjectID != "G-LIVE" || files[0].Path != live || files[0].Kind != objects.KindGoal {
		t.Fatalf("only the live targeted CAS entry should be collected, got %+v", files)
	}
}

func TestCov85CheckAsync_ResultCallbackStreamsSuccessAndFailure(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Cleanup(func() { validation.StopSharedValidationCacheForTest(root) })
	cmd, _ := newSystemWave2CmdOut(t, root, string(cli.FormatJSONL), nil)

	validator := validation.NewAsyncValidator(stdcontext.Background(), root, 1, time.Minute)
	validator.SetValidationFunc(func(_ stdcontext.Context, id, kind, path string, _ []byte) (*validation.ValidationState, error) {
		return &validation.ValidationState{
			ObjectID: id, ObjectKind: kind, FilePath: path, LastValidated: time.Now(),
			Issues:   []validation.ValidationIssue{{Tier: 2, Category: "schema", Message: "cov85 schema drift"}},
			Metadata: map[string]string{objects.FieldKeyStatus: "active"},
		}, nil
	})
	queue := validation.NewOutputQueue(16)
	setupResultCallback(validator, cmd, cli.ContextForProjectAndProfile(root, "test"), queue)
	if err := validator.Start(); err != nil {
		t.Fatalf("start validator: %v", err)
	}
	t.Cleanup(func() {
		if err := validator.Stop(); err != nil {
			t.Errorf("stop validator: %v", err)
		}
	})

	ok := filepath.Join(root, "G-COV85-OK.yaml")
	if err := fileutil.WriteFile(ok, []byte("id: G-COV85-OK\nkind: goal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	validator.Enqueue("G-COV85-OK", objects.KindGoal, ok, 1)
	packet := queue.Dequeue()
	data := cov85PacketText(t, packet)
	if packet.ChannelID != outputChannelStdout || !strings.Contains(data, "G-COV85-OK") || !strings.Contains(data, "cov85 schema drift") {
		t.Fatalf("validated result must stream to stdout queue, got channel=%q data=%q", packet.ChannelID, data)
	}

	validator.Enqueue("G-COV85-GONE", objects.KindGoal, filepath.Join(root, "missing.yaml"), 1)
	if data := cov85PacketText(t, queue.Dequeue()); !strings.Contains(data, "Validation processing failed") {
		t.Fatalf("read failure must stream a synthetic integrity issue, got %q", data)
	}
}

func cov85PacketText(t *testing.T, packet validation.OutputPacket) string {
	t.Helper()
	data, ok := packet.Data.([]byte)
	if !ok {
		t.Fatalf("queue writer packets carry []byte, got %T", packet.Data)
	}
	return string(data)
}
