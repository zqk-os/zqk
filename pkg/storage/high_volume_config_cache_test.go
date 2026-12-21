package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHighVolumeKindsConfigPathFollowsWorkingDirectory(t *testing.T) {
	original, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
		paths.ResetCwdDiscovery()
	})

	project := t.TempDir()
	config := filepath.Join(project, highVolumeKindsConfigRelPath())
	if err := fileutil.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(config, []byte("kinds:\n  - kind: audit_event\n    storage: stream\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := fileutil.Chdir(project); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	paths.ResetCwdDiscovery()
	found := findHighVolumeKindsConfig()
	if found == "" {
		t.Fatalf("high_volume_kinds.yaml was not found in %s", project)
	}
	if again := findHighVolumeKindsConfig(); again != found {
		t.Fatalf("cached config path = %q; want %q", again, found)
	}

	empty := t.TempDir()
	if err := fileutil.Chdir(empty); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	paths.ResetCwdDiscovery()
	if moved := findHighVolumeKindsConfig(); moved == found {
		resolvedEmpty, _ := filepath.EvalSymlinks(empty)
		resolvedMoved, _ := filepath.EvalSymlinks(moved)
		if moved != "" && filepath.Dir(resolvedMoved) != "" && !hasPrefix(resolvedMoved, resolvedEmpty) {
			t.Fatalf("config path %q still points at the previous project after changing directory", moved)
		}
	}
}

func hasPrefix(path, prefix string) bool {
	rel, err := filepath.Rel(prefix, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && (len(rel) < 2 || rel[:2] != "..")
}
