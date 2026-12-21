package validation

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeValidationFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func TestReleaseCoverageExtraAsyncReadValidationInput(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.yaml")
	writeValidationFixture(t, plain, "id: BLI-1\n")
	data, err := readValidationInput(plain)
	if err != nil || string(data) != "id: BLI-1\n" {
		t.Fatalf("plain input = %q, err %v", data, err)
	}

	segment := filepath.Join(dir, "segment.json")
	first := `{"id":"AUD-1"}`
	writeValidationFixture(t, segment, first+"\n"+`{"id":"AUD-2"}`+"\n")
	data, err = readValidationInput(segment + "::" + strconv.Itoa(len(first)+1))
	if err != nil || !strings.Contains(string(data), "AUD-2") {
		t.Fatalf("stream input = %q, err %v", data, err)
	}

	data, err = readValidationInput(plain + "::not-a-number")
	if err == nil && len(data) == 0 {
		t.Fatal("invalid stream offset returned no data and no error")
	}
	if _, err := readValidationInput(filepath.Join(dir, "missing.json") + "::0"); err == nil {
		t.Fatal("missing stream segment was read successfully")
	}
	broken := filepath.Join(dir, "broken.json")
	writeValidationFixture(t, broken, "not json")
	if _, err := readValidationInput(broken + "::0"); err == nil {
		t.Fatal("invalid stream JSON was decoded successfully")
	}

	done := make(chan struct{})
	close(done)
	if awaitNestedValidation(done, make(chan struct{})) {
		t.Fatal("completed validation reported a timeout")
	}
	if validationTimeoutForKind("backlog_item") <= 0 {
		t.Fatal("validation timeout is not positive")
	}
}

func TestReleaseCoverageExtraAsyncValidatorWorker(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "BLI-valid.yaml")
	writeValidationFixture(t, valid, "id: BLI-valid\nkind: backlog_item\ntitle: Valid item\n")
	failing := filepath.Join(root, "BLI-failing.yaml")
	writeValidationFixture(t, failing, "id: BLI-failing\nkind: backlog_item\n")

	segment := filepath.Join(root, "events.json")
	writeValidationFixture(t, segment, `{"id":"AUD-stream","kind":"audit_event"}`+"\n")

	hashName := strings.Repeat("a", 64) + ".yaml"
	missingCAS := filepath.Join(root, "wrong-bucket", hashName)

	var lifecycleMu sync.Mutex
	lifecycleEvents := map[string]int{}
	SetValidationLifecycleEventCallback(func(_ context.Context, _ string, _ any, _ string, operationType string, _ string, _ int, _ int, _ int, _ time.Duration) {
		lifecycleMu.Lock()
		lifecycleEvents[operationType]++
		lifecycleMu.Unlock()
	})
	t.Cleanup(func() { SetValidationLifecycleEventCallback(nil) })

	av := NewAsyncValidator(context.Background(), root, 1, time.Minute)
	av.SetValidationFunc(func(_ context.Context, objectID, objectKind, filePath string, content []byte) (*ValidationState, error) {
		if objectID == "BLI-failing" {
			return nil, errors.New("validation rejected object")
		}
		if len(content) == 0 {
			return nil, errors.New("empty content")
		}
		return &ValidationState{ObjectID: objectID, ObjectKind: objectKind, FilePath: filePath}, nil
	})

	results := make(chan error, 16)
	av.SetResultCallback(func(_ *ValidationState, err error) {
		results <- err
	})
	events := make(chan string, 16)
	av.SetEventCallback(func(eventType, _ string, _ string, _ map[string]any, _ string) {
		events <- eventType
	})
	emptyCalls := make(chan struct{}, 4)
	av.mu.Lock()
	av.queueEmptyCallback = func() {
		select {
		case emptyCalls <- struct{}{}:
		default:
		}
	}
	av.mu.Unlock()

	if err := av.Start(); err != nil {
		t.Fatalf("start validator: %v", err)
	}
	tasks := []struct {
		id, kind, path string
	}{
		{"BLI-valid", "backlog_item", valid},
		{"AUD-stream", "audit_event", segment + "::0"},
		{"BLI-failing", "backlog_item", failing},
		{"BLI-missing", "backlog_item", filepath.Join(root, "missing.yaml")},
		{"BLI-cas", "backlog_item", missingCAS},
	}
	for _, task := range tasks {
		if av.Enqueue(task.id, task.kind, task.path, 1) {
			t.Fatalf("enqueue %s unexpectedly reported a cache hit", task.id)
		}
	}

	seen := 0
	successes, failures := 0, 0
	deadline := time.After(20 * time.Second)
	for seen < len(tasks) {
		select {
		case err := <-results:
			seen++
			if err == nil {
				successes++
			} else {
				failures++
			}
		case <-deadline:
			t.Fatalf("received %d of %d validation results", seen, len(tasks))
		}
	}
	if successes < 2 || failures < 3 {
		t.Fatalf("validation results: %d succeeded, %d failed", successes, failures)
	}

	readErrors := 0
	for len(events) > 0 {
		if <-events == "file_read_error" {
			readErrors++
		}
	}
	if readErrors == 0 {
		t.Fatal("missing files did not emit file_read_error events")
	}

	if err := av.Stop(); err != nil {
		t.Fatalf("stop validator: %v", err)
	}
	lifecycleMu.Lock()
	started := lifecycleEvents["worker_start"]
	stopped := lifecycleEvents["worker_shutdown"]
	lifecycleMu.Unlock()
	if started == 0 || stopped == 0 {
		t.Fatalf("lifecycle events = %v", lifecycleEvents)
	}
	before := av.priorityQueue.Size()
	av.Enqueue("BLI-after-stop", "backlog_item", valid, 1)
	if av.priorityQueue.Size() != before {
		t.Fatal("enqueue added a task after shutdown")
	}
}
