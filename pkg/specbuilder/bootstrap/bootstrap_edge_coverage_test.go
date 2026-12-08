package bootstrap

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCaptureCurrentState_AppleDoubleNonYAMLAndSubdirs(t *testing.T) {
	src := t.TempDir()
	subDir := filepath.Join(src, "object_specs", "nested")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(subDir, "item.yaml"), []byte("kind: item\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write nested yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(subDir, "._item.yaml"), []byte("junk"), paths.FilePerm644); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(subDir, "notes.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(src, "top.yaml"), []byte("version: 1\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write top config: %v", err)
	}

	capState, err := CaptureCurrentState(src)
	if err != nil {
		t.Fatalf("CaptureCurrentState: %v", err)
	}
	if _, ok := capState.ObjectSpecs[filepath.Join("nested", "item.yaml")]; !ok {
		t.Fatalf("expected nested/item.yaml in ObjectSpecs, got %v", capState.ObjectSpecs)
	}
	if len(capState.ObjectSpecs) != 1 {
		t.Fatalf("expected 1 object spec (skipping AppleDouble and .txt), got %d", len(capState.ObjectSpecs))
	}
}

func TestRestoreState_ErrorAndForceGuards(t *testing.T) {
	capState := &BootstrapCapture{
		Version:     BootstrapCaptureFormatVersion,
		ObjectSpecs: map[string][]byte{"a.yaml": []byte("kind: a\n")},
		Lifecycles:  map[string][]byte{"b.yaml": []byte("kind: b\n")},
		Profiles:    map[string][]byte{"c.yaml": []byte("kind: c\n")},
		Configs:     map[string][]byte{"cfg.yaml": []byte("k: v\n")},
		Traits:      map[string][]byte{"t.yaml": []byte("trait: t\n")},
	}

	// Blocked directories trigger error branches in RestoreState for each subdir.
	for _, dirName := range []string{"object_specs", "lifecycles", "profile_specs", "traits"} {
		t.Run("blocked_"+dirName, func(t *testing.T) {
			dst := t.TempDir()
			if err := fileutil.WriteFile(filepath.Join(dst, dirName), []byte("file"), paths.FilePerm644); err != nil {
				t.Fatalf("write blocker: %v", err)
			}
			if err := RestoreState(capState, dst, true); err == nil {
				t.Fatalf("expected error when %s is a regular file", dirName)
			}
		})
	}

	// Existing config file with force=false fails; force=true succeeds.
	dst := t.TempDir()
	if err := RestoreState(capState, dst, false); err != nil {
		t.Fatalf("initial RestoreState: %v", err)
	}
	if err := RestoreState(capState, dst, false); err == nil {
		t.Fatal("expected RestoreState error on existing files when force=false")
	}
	if err := restoreConfigFiles(capState.Configs, dst, false); err == nil {
		t.Fatal("expected restoreConfigFiles error on existing config when force=false")
	}
	if err := RestoreState(capState, dst, true); err != nil {
		t.Fatalf("RestoreState(force=true): %v", err)
	}

	// InitializeFromBootstrap missing file & restore failure.
	if err := InitializeFromBootstrap(filepath.Join(t.TempDir(), "missing.yaml"), t.TempDir(), false); err == nil {
		t.Fatal("expected InitializeFromBootstrap error for missing file")
	}
	// SaveToFile error paths (blocked parent dir, directory target) and happy path.
	blockerFile := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := capState.SaveToFile(filepath.Join(blockerFile, "boot.yaml")); err == nil {
		t.Fatal("expected SaveToFile MkdirAll error")
	}
	if err := capState.SaveToFile(t.TempDir()); err == nil {
		t.Fatal("expected SaveToFile WriteFile error on directory path")
	}
	bootFile := filepath.Join(t.TempDir(), "boot.yaml")
	if err := capState.SaveToFile(bootFile); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}
	if err := InitializeFromBootstrap(bootFile, dst, false); err == nil {
		t.Fatal("expected InitializeFromBootstrap error when target files exist and force=false")
	}
}
