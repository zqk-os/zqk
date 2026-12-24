package primaryorch

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestLoadBinding_DefaultWhenMissing(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.AgentID().Name(), "")
	b, err := LoadBinding(root)
	if err != nil {
		t.Fatal(err)
	}
	if b.Adapter != AdapterAgentChat || b.AgentID != DefaultAgentIDFallback {
		t.Fatalf("unexpected default: %+v", b)
	}
}

func TestDefaultBinding_UsesEnvAgentID(t *testing.T) {
	t.Setenv(zqkenv.AgentID().Name(), "my-host-tpm")
	b := DefaultBinding()
	if b.AgentID != "my-host-tpm" {
		t.Fatalf("AgentID=%q want my-host-tpm", b.AgentID)
	}
}

func TestWakePrimary_AgentChat(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := WriteBinding(root, Binding{
		SchemaVersion: SchemaVersion,
		AgentID:       "test-orchestrator",
		Adapter:       AdapterAgentChat,
	}); err != nil {
		t.Fatal(err)
	}
	res, err := WakePrimary(context.Background(), root, WakeRequest{
		TaskID:  "ATK-TEST",
		Persona: PersonaTPM,
		Message: "investigate plan error",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Adapter != AdapterAgentChat || res.AgentID != "test-orchestrator" {
		t.Fatalf("result: %+v", res)
	}
	if !strings.Contains(res.DeliveredTo, "agent_chat:") {
		t.Fatalf("delivered_to: %s", res.DeliveredTo)
	}
}

func TestWakePrimary_ScriptAdapter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scripts := filepath.Join(root, "scripts")
	if err := fileutil.MkdirAll(scripts, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "wake.log")
	script := filepath.Join(scripts, "wake-vendor.sh")
	if err := fileutil.WriteFile(script, []byte("#!/bin/bash\necho \"$@\" >> \""+logPath+"\"\n"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := WriteBinding(root, Binding{
		AgentID: "peer-agent-01",
		Adapter: AdapterScript,
		Script:  "scripts/wake-vendor.sh",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := WakePrimary(context.Background(), root, WakeRequest{TaskID: "PLN-1", Message: "hello PLN-1"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "PLN-1") {
		t.Fatalf("log: %s", raw)
	}
}

func TestWakePrimary_UnknownAdapter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	p := ConfigPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]string{objects.FieldKeyAgentID: "x", "adapter": "telepathy"}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(p, raw, paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := WakePrimary(context.Background(), root, WakeRequest{Message: "x"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestRunWithTextFileBusyRetry(t *testing.T) {
	t.Parallel()

	t.Run("recovers after transient text file busy", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		err := runWithTextFileBusyRetry(context.Background(), func() error {
			attempts++
			if attempts < 3 {
				return errors.New("fork/exec /tmp/wake.sh: text file busy")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("expected recovery after transient ETXTBSY, got: %v", err)
		}
		if attempts != 3 {
			t.Fatalf("expected 3 attempts, got %d", attempts)
		}
	})

	t.Run("does not retry non-ETXTBSY error", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		err := runWithTextFileBusyRetry(context.Background(), func() error {
			attempts++
			return errors.New("permission denied")
		})
		if err == nil {
			t.Fatal("expected non-nil error")
		}
		if attempts != 1 {
			t.Fatalf("expected 1 attempt for non-ETXTBSY error, got %d", attempts)
		}
	})

	t.Run("respects context cancellation", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := runWithTextFileBusyRetry(ctx, func() error {
			return errors.New("fork/exec /tmp/wake.sh: text file busy")
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}
	})
}
