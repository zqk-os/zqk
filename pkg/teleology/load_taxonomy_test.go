package teleology

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadTaxonomy_DefaultDisabled(t *testing.T) {
	t.Setenv("ZQK_TELEOLOGY_ENABLED", "")
	t.Setenv("ZQK_TELEOLOGY_IN_SCOPE", "")
	t.Setenv("ZQK_TELEOLOGY_PROHIBITED", "")
	t.Setenv("ZQK_TELEOLOGY_MISSION_REF", "")

	cfg, err := LoadTaxonomy(t.TempDir())
	if err != nil {
		t.Fatalf("LoadTaxonomy failed: %v", err)
	}
	if cfg.Enabled {
		t.Fatal("expected teleology disabled by default")
	}
	if cfg.MissionRef != "MIS-*" {
		t.Fatalf("expected default MissionRef MIS-*, got %q", cfg.MissionRef)
	}
}

func TestLoadTaxonomy_FromZqkConfig(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	content := `teleology:
  enabled: true
  mission_ref: "MIS-CORE"
  strict_enforcement: true
  in_scope:
    - kernel
    - cli
  prohibited:
    - crypto-mining
`
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTaxonomy(root)
	if err != nil {
		t.Fatalf("LoadTaxonomy failed: %v", err)
	}
	if !cfg.Enabled || !cfg.StrictEnforcement || cfg.MissionRef != "MIS-CORE" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if len(cfg.InScope) != 2 || len(cfg.Prohibited) != 1 {
		t.Fatalf("unexpected scope lists: in_scope=%v prohibited=%v", cfg.InScope, cfg.Prohibited)
	}
}

func TestLoadTaxonomy_FromStandaloneTeleologyYAML(t *testing.T) {
	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	content := `teleology:
  enabled: true
  in_scope:
    - search
  prohibited:
    - gambling
`
	if err := fileutil.WriteFile(filepath.Join(zqkDir, "teleology.yaml"), []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTaxonomy(root)
	if err != nil {
		t.Fatalf("LoadTaxonomy failed: %v", err)
	}
	if !cfg.Enabled {
		t.Fatal("expected teleology enabled from .zqk/teleology.yaml")
	}
	if cfg.MissionRef != "MIS-*" {
		t.Fatalf("expected default MissionRef MIS-*, got %q", cfg.MissionRef)
	}
	if len(cfg.InScope) != 1 || cfg.InScope[0] != "search" {
		t.Fatalf("unexpected in_scope: %v", cfg.InScope)
	}
}

func TestLoadTaxonomy_EnvFallback(t *testing.T) {
	t.Setenv("ZQK_TELEOLOGY_ENABLED", "true")
	t.Setenv("ZQK_TELEOLOGY_IN_SCOPE", "kernel, cli , ")
	t.Setenv("ZQK_TELEOLOGY_PROHIBITED", "spam, ads")
	t.Setenv("ZQK_TELEOLOGY_MISSION_REF", "MIS-ENV")

	cfg, err := LoadTaxonomy(t.TempDir())
	if err != nil {
		t.Fatalf("LoadTaxonomy failed: %v", err)
	}
	if !cfg.Enabled || cfg.MissionRef != "MIS-ENV" {
		t.Fatalf("unexpected env config: %+v", cfg)
	}
	if len(cfg.InScope) != 2 || cfg.InScope[0] != "kernel" || cfg.InScope[1] != "cli" {
		t.Fatalf("unexpected env in_scope: %v", cfg.InScope)
	}
	if len(cfg.Prohibited) != 2 || cfg.Prohibited[0] != "spam" || cfg.Prohibited[1] != "ads" {
		t.Fatalf("unexpected env prohibited: %v", cfg.Prohibited)
	}
}
