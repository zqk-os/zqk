package bootstrap

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCaptureCurrentState_SubdirConfigAndWalkErrorBoundaries(t *testing.T) {
	t.Parallel()

	subdirCases := []struct {
		name    string
		subdir  string
		wantErr string
	}{
		{name: "object_specs_read_error", subdir: "object_specs", wantErr: "failed to capture object specs"},
		{name: "lifecycles_read_error", subdir: "lifecycles", wantErr: "failed to capture lifecycles"},
		{name: "profile_specs_read_error", subdir: "profile_specs", wantErr: "failed to capture profiles"},
		{name: "traits_read_error", subdir: "traits", wantErr: "failed to capture traits"},
	}

	for _, tc := range subdirCases {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			targetSubdir := filepath.Join(src, tc.subdir)
			if err := fileutil.MkdirAll(targetSubdir, paths.DirPerm755); err != nil {
				t.Fatalf("mkdir %s: %v", tc.subdir, err)
			}
			brokenLink := filepath.Join(targetSubdir, "broken.yaml")
			if err := fileutil.Symlink(filepath.Join(src, "does-not-exist.yaml"), brokenLink); err != nil {
				t.Fatalf("create broken symlink: %v", err)
			}

			_, err := CaptureCurrentState(src)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("CaptureCurrentState(%s) error = %v, want substring %q", tc.subdir, err, tc.wantErr)
			}
		})
	}

	t.Run("config_read_error_via_broken_symlink", func(t *testing.T) {
		src := t.TempDir()
		brokenCfg := filepath.Join(src, "broken_config.yaml")
		if err := fileutil.Symlink(filepath.Join(src, "missing_target.yaml"), brokenCfg); err != nil {
			t.Fatalf("create broken config symlink: %v", err)
		}

		_, err := CaptureCurrentState(src)
		if err == nil || !strings.Contains(err.Error(), "failed to capture configs") {
			t.Fatalf("expected failed to capture configs error, got %v", err)
		}
	})

	t.Run("captureConfigFiles_skips_appledouble_entries", func(t *testing.T) {
		src := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(src, "._metadata.yaml"), []byte("junk"), paths.FilePerm644); err != nil {
			t.Fatalf("write appledouble config: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(src, "real.yaml"), []byte("k: v\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write real config: %v", err)
		}

		configs := make(map[string][]byte)
		if err := captureConfigFiles(src, configs); err != nil {
			t.Fatalf("captureConfigFiles unexpected error: %v", err)
		}
		if len(configs) != 1 || string(configs["real.yaml"]) != "k: v\n" {
			t.Fatalf("unexpected captured configs: %v", configs)
		}
	})

	t.Run("captureDirectory_walk_callback_error", func(t *testing.T) {
		dir := t.TempDir()
		unreadableSub := filepath.Join(dir, "unreadable")
		if err := fileutil.MkdirAll(unreadableSub, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir unreadableSub: %v", err)
		}
		if err := fileutil.Chmod(unreadableSub, 0o000); err != nil {
			t.Fatalf("chmod unreadableSub 0000: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(unreadableSub, paths.DirPerm755); err != nil && !fileutil.IsNotExist(err) {
				t.Errorf("restore unreadableSub permissions: %v", err)
			}
		})

		target := make(map[string][]byte)
		if err := captureDirectory(dir, target, "object_specs"); err == nil {
			t.Fatal("expected captureDirectory error when subdirectory is unreadable")
		}
	})
}

func TestSaveAndLoadFromFile_NilBlankAndMalformedYAMLBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("nil_capture_receiver_fails_closed", func(t *testing.T) {
		var nilCapture *BootstrapCapture
		err := nilCapture.SaveToFile(filepath.Join(t.TempDir(), "boot.yaml"))
		if err == nil || !strings.Contains(err.Error(), "cannot be nil") {
			t.Fatalf("expected nil capture error, got %v", err)
		}
	})

	t.Run("blank_file_path_fails_closed", func(t *testing.T) {
		bc := &BootstrapCapture{Version: BootstrapCaptureFormatVersion}
		err := bc.SaveToFile("   \t ")
		if err == nil || !strings.Contains(err.Error(), "bootstrap file path is required") {
			t.Fatalf("expected blank file path error, got %v", err)
		}
	})

	t.Run("malformed_yaml_in_LoadFromFile_fails_closed", func(t *testing.T) {
		badFile := filepath.Join(t.TempDir(), "malformed.yaml")
		if err := fileutil.WriteFile(badFile, []byte(":\t:[unterminated\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write malformed yaml: %v", err)
		}
		_, err := LoadFromFile(badFile)
		if err == nil || !strings.Contains(err.Error(), "failed to unmarshal bootstrap file") {
			t.Fatalf("expected unmarshal error, got %v", err)
		}
	})
}

func TestRestoreDirectoryAndConfigFiles_FilesystemErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("restoreDirectory_subdir_mkdir_error", func(t *testing.T) {
		targetDir := t.TempDir()
		blocker := filepath.Join(targetDir, "nested")
		if err := fileutil.WriteFile(blocker, []byte("file-blocker"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		err := restoreDirectory(map[string][]byte{
			"nested/item.yaml": []byte("ontology: item\n"),
		}, targetDir, true)
		if err == nil || !strings.Contains(err.Error(), "failed to create directory for") {
			t.Fatalf("expected subdir mkdir error, got %v", err)
		}
	})

	t.Run("restoreDirectory_write_atomic_fails_when_target_is_directory", func(t *testing.T) {
		targetDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(targetDir, "item.yaml"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir target file blocker: %v", err)
		}

		err := restoreDirectory(map[string][]byte{
			"item.yaml": []byte("ontology: item\n"),
		}, targetDir, true)
		if err == nil || !strings.Contains(err.Error(), "failed to write file") {
			t.Fatalf("expected write file error, got %v", err)
		}
	})

	t.Run("restoreConfigFiles_mkdir_fails_when_target_is_regular_file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "target-file")
		if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		err := restoreConfigFiles(map[string][]byte{
			"cfg.yaml": []byte("k: v\n"),
		}, blocker, true)
		if err == nil || !strings.Contains(err.Error(), "failed to create directory") {
			t.Fatalf("expected restoreConfigFiles mkdir error, got %v", err)
		}
	})

	t.Run("restoreConfigFiles_write_atomic_fails_when_target_is_directory", func(t *testing.T) {
		targetDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(targetDir, "cfg.yaml"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir config blocker: %v", err)
		}

		err := restoreConfigFiles(map[string][]byte{
			"cfg.yaml": []byte("k: v\n"),
		}, targetDir, true)
		if err == nil || !strings.Contains(err.Error(), "failed to write config file") {
			t.Fatalf("expected restoreConfigFiles write error, got %v", err)
		}
	})
}
