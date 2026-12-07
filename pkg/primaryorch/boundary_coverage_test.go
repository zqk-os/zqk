package primaryorch

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadAndWriteBinding_EdgePaths(t *testing.T) {
	t.Run("load_read_error_when_config_is_dir", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.MkdirAll(ConfigPath(root), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadBinding(root); err == nil || !strings.Contains(err.Error(), "read binding") {
			t.Fatalf("expected read binding error, got %v", err)
		}
	})

	t.Run("load_parse_error_and_default_fill", func(t *testing.T) {
		root := t.TempDir()
		p := ConfigPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(p, []byte("{bad-json"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadBinding(root); err == nil || !strings.Contains(err.Error(), "parse binding") {
			t.Fatalf("expected parse binding error, got %v", err)
		}

		// Empty JSON object fills SchemaVersion, AgentID, and Adapter with defaults.
		if err := fileutil.WriteFile(p, []byte("{}\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadBinding(root)
		if err != nil {
			t.Fatalf("LoadBinding empty object failed: %v", err)
		}
		def := DefaultBinding()
		if cfg.SchemaVersion != SchemaVersion || cfg.AgentID != def.AgentID || cfg.Adapter != def.Adapter {
			t.Fatalf("expected default-filled binding, got %#v", cfg)
		}
	})

	t.Run("write_binding_mkdir_error", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("file"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := WriteBinding(root, Binding{Adapter: AdapterNoop}); err == nil {
			t.Fatal("expected WriteBinding error when .zqk is a regular file")
		}
	})
}

func TestWakePrimaryAndHelpers_EdgePaths(t *testing.T) {
	ctx := context.Background()

	// WakePrimary with unknown adapter returns error.
	root := t.TempDir()
	if err := WriteBinding(root, Binding{Adapter: "bogus-adapter"}); err != nil {
		t.Fatal(err)
	}
	if _, err := WakePrimary(ctx, root, WakeRequest{TaskID: "ATK-1"}); err == nil || !strings.Contains(err.Error(), "unknown adapter") {
		t.Fatalf("expected unknown adapter error, got %v", err)
	}

	// defaultWakeMessage includes both TaskID and Persona.
	msg := defaultWakeMessage(WakeRequest{TaskID: "ATK-9", Persona: "PER-TPM"})
	if !strings.Contains(msg, "task=ATK-9") || !strings.Contains(msg, "persona=PER-TPM") {
		t.Fatalf("unexpected defaultWakeMessage: %q", msg)
	}

	// loadPeerSeatsConfig edge cases: empty root, missing file, malformed JSON.
	if loadPeerSeatsConfig("") != nil {
		t.Fatal("expected nil for empty projectRoot")
	}
	if loadPeerSeatsConfig(t.TempDir()) != nil {
		t.Fatal("expected nil for missing peer_seats.json")
	}
	badSeatsRoot := t.TempDir()
	seatsPath := paths.PeerSeatsPath(badSeatsRoot)
	if err := fileutil.EnsureDir(filepath.Dir(seatsPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(seatsPath, []byte("{not-json"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if loadPeerSeatsConfig(badSeatsRoot) != nil {
		t.Fatal("expected nil for malformed peer_seats.json")
	}

	// antigravityWakeArgs variants.
	if got := antigravityWakeArgs("/usr/local/bin/agy", "conv-1", "hi"); !reflect.DeepEqual(got, []string{"--conversation", "conv-1", "--print", "hi"}) {
		t.Fatalf("unexpected agy with convID args: %v", got)
	}
	if got := antigravityWakeArgs("/usr/local/bin/agy", "  ", "hi"); !reflect.DeepEqual(got, []string{"--print", "hi"}) {
		t.Fatalf("unexpected agy without convID args: %v", got)
	}
	if got := antigravityWakeArgs("/usr/local/bin/agentapi", "conv-1", "hi"); !reflect.DeepEqual(got, []string{"send-message", "conv-1", "hi"}) {
		t.Fatalf("unexpected agentapi args: %v", got)
	}

	// findExecutable and resolveAgentAPIBin via env vars.
	if findExecutable("   ") != "" || findExecutable("definitely-nonexistent-binary-xyz-999") != "" {
		t.Fatal("expected empty string for blank or missing executable")
	}
	fakeBin := filepath.Join(t.TempDir(), "fake-agentapi")
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), paths.FilePerm755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTAPI", fakeBin)
	t.Setenv("ANTIGRAVITY_AGENTAPI_EXE", "")
	gotBin, err := resolveAgentAPIBin()
	if err != nil || gotBin != fakeBin {
		t.Fatalf("expected AGENTAPI=%q, got %q err=%v", fakeBin, gotBin, err)
	}

	t.Setenv("AGENTAPI", "")
	t.Setenv("ANTIGRAVITY_AGENTAPI_EXE", fakeBin)
	gotBin, err = resolveAgentAPIBin()
	if err != nil || gotBin != fakeBin {
		t.Fatalf("expected ANTIGRAVITY_AGENTAPI_EXE=%q, got %q err=%v", fakeBin, gotBin, err)
	}
}
