package ambient

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSuspendAndWakeContext(t *testing.T) {
	projectRoot := t.TempDir()
	agentID := "test-agent-123"
	logger := logging.GetLoggerFromProfile("test")

	state := map[string]any{
		objects.FieldKeyIntent: "analyze codebase",
		"progress":             42,
		"active_file":          "main.go",
	}

	filePath, err := SuspendContext(projectRoot, agentID, state, logger)
	if err != nil {
		t.Fatalf("SuspendContext failed: %v", err)
	}

	if filepath.Base(filePath) != "test-agent-123.csnap" {
		t.Errorf("unexpected filename: %s", filepath.Base(filePath))
	}

	if _, err := fileutil.Stat(filePath); fileutil.IsNotExist(err) {
		t.Errorf("snapshot file was not created: %s", filePath)
	}

	awokenState, err := WakeContext(projectRoot, agentID, logger)
	if err != nil {
		t.Fatalf("WakeContext failed: %v", err)
	}

	if intent, ok := awokenState[objects.FieldKeyIntent].(string); !ok || intent != "analyze codebase" {
		t.Errorf("unexpected intent: %v", awokenState[objects.FieldKeyIntent])
	}

	progressAny, ok := awokenState["progress"]
	if !ok {
		t.Errorf("progress field missing")
	} else {
		switch v := progressAny.(type) {
		case int:
			if v != 42 {
				t.Errorf("unexpected progress: %v", v)
			}
		case float64:
			if v != 42.0 {
				t.Errorf("unexpected progress: %v", v)
			}
		case int64:
			if v != 42 {
				t.Errorf("unexpected progress: %v", v)
			}
		default:
			t.Errorf("unexpected progress type: %T", v)
		}
	}

	if file, ok := awokenState["active_file"].(string); !ok || file != "main.go" {
		t.Errorf("unexpected active_file: %v", awokenState["active_file"])
	}
}

func TestSuspendContext_EmptyInputs(t *testing.T) {
	logger := logging.GetLoggerFromProfile("test")

	_, err := SuspendContext("", "agent-1", map[string]any{}, logger)
	if err == nil {
		t.Errorf("expected error for empty project root")
	}

	_, err = SuspendContext("root", "", map[string]any{}, logger)
	if err == nil {
		t.Errorf("expected error for empty agent ID")
	}

	_, err = SuspendContext("root", "agent-1", nil, logger)
	if err == nil {
		t.Errorf("expected error for nil state")
	}
}

func TestWakeContext_EmptyInputs(t *testing.T) {
	logger := logging.GetLoggerFromProfile("test")

	_, err := WakeContext("", "agent-1", logger)
	if err == nil {
		t.Errorf("expected error for empty project root")
	}

	_, err = WakeContext("root", "", logger)
	if err == nil {
		t.Errorf("expected error for empty agent ID")
	}
}

func TestWakeContext_NonExistentFile(t *testing.T) {
	logger := logging.GetLoggerFromProfile("test")
	_, err := WakeContext(t.TempDir(), "missing-agent", logger)
	if err == nil {
		t.Error("expected error for non-existent snapshot file")
	}
}

func TestSuspendContext_CreateAndExpandErrors(t *testing.T) {
	logger := logging.GetLoggerFromProfile("test")
	createErr := errors.New("compress failed")
	ops := defaultSnapshotOps
	ops.create = func([]map[string]any, time.Time, logging.Logger) (*storage.CompressedSnapshot, error) {
		return nil, createErr
	}
	if _, err := suspendContextWithOps(t.TempDir(), "agent-err", map[string]any{"k": "v"}, logger, ops); !errors.Is(err, createErr) {
		t.Fatalf("expected %v, got %v", createErr, err)
	}

	expandErr := errors.New("expand failed")
	wakeOps := defaultSnapshotOps
	wakeOps.read = func(string) (*storage.CompressedSnapshot, error) { return &storage.CompressedSnapshot{}, nil }
	wakeOps.expand = func(*storage.CompressedSnapshot) ([]map[string]any, error) { return nil, expandErr }
	if _, err := wakeContextWithOps(t.TempDir(), "agent-err", logger, wakeOps); !errors.Is(err, expandErr) {
		t.Fatalf("expected %v, got %v", expandErr, err)
	}
}
