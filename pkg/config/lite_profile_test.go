package config

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestZqkConfig_LiteProfileAndCapabilities(t *testing.T) {
	t.Run("default config resolves full profile", func(t *testing.T) {
		var cfg *ZqkConfig
		if cfg.IsLiteProfile() {
			t.Fatal("nil config should not report lite profile")
		}
		if got := cfg.SystemProfile(); got != SystemProfileFull {
			t.Fatalf("expected nil config profile %q, got %q", SystemProfileFull, got)
		}

		empty := &ZqkConfig{}
		if empty.IsLiteProfile() {
			t.Fatal("empty config should not report lite profile")
		}
		caps := empty.Capabilities()
		if caps.Profile != SystemProfileFull || !caps.Zgrep || !caps.Refactor || !caps.Metrics || !caps.ProcessGraph {
			t.Fatalf("unexpected default capabilities: %+v", caps)
		}
	})

	t.Run("lite profile enables zgrep, refactor, metrics without process graph", func(t *testing.T) {
		resetForTesting()
		defer resetForTesting()

		root := t.TempDir()
		cfgDir := filepath.Join(root, paths.ConfigDir)
		if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir config dir: %v", err)
		}
		yamlContent := `system:
  profile: "lite"
features:
  zgrep: true
  refactor: true
  metrics: true
  process_graph: false
`
		cfgPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)
		if err := fileutil.WriteFile(cfgPath, []byte(yamlContent), paths.FilePerm644); err != nil {
			t.Fatalf("write config: %v", err)
		}

		cfg := LoadForRoot(root)
		if !cfg.IsLiteProfile() {
			t.Fatalf("expected IsLiteProfile() == true, got false (profile=%q)", cfg.SystemProfile())
		}
		if !IsLiteProfileForRoot(root) {
			t.Fatal("expected IsLiteProfileForRoot(root) == true")
		}

		caps := CapabilitiesForRoot(root)
		if caps.Profile != SystemProfileLite {
			t.Errorf("expected profile %q, got %q", SystemProfileLite, caps.Profile)
		}
		if !caps.Zgrep || !caps.Refactor || !caps.Metrics {
			t.Errorf("expected zgrep, refactor, and metrics enabled in lite profile: %+v", caps)
		}
		if caps.ProcessGraph {
			t.Errorf("expected process_graph disabled in lite profile: %+v", caps)
		}
	})

	t.Run("lite profile defaults without explicit features block", func(t *testing.T) {
		resetForTesting()
		defer resetForTesting()

		root := t.TempDir()
		cfgDir := filepath.Join(root, paths.ConfigDir)
		if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir config dir: %v", err)
		}
		cfgPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)
		if err := fileutil.WriteFile(cfgPath, []byte("system:\n  profile: \" LITE \"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write config: %v", err)
		}

		caps := CapabilitiesForRoot(root)
		if caps.Profile != SystemProfileLite || !caps.Zgrep || !caps.Refactor || !caps.Metrics || caps.ProcessGraph {
			t.Fatalf("unexpected inferred lite capabilities: %+v", caps)
		}
	})
}
