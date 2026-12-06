package bootstrap

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRestoreState_TraversalAndNilGuards(t *testing.T) {
	t.Parallel()

	if err := RestoreState(nil, t.TempDir(), true); err == nil {
		t.Fatal("expected error for nil BootstrapCapture")
	}
	if err := RestoreState(&BootstrapCapture{}, "   ", true); err == nil {
		t.Fatal("expected error for blank targetDir")
	}

	root := t.TempDir()
	target := filepath.Join(root, "restore")

	// Path traversal in ObjectSpecs must fail closed and leave outside untouched.
	evilSpec := &BootstrapCapture{
		ObjectSpecs: map[string][]byte{
			"../../escaped.yaml": []byte("evil"),
		},
	}
	if err := RestoreState(evilSpec, target, true); err == nil {
		t.Fatal("expected path traversal error in ObjectSpecs")
	}
	if _, err := fileutil.Stat(filepath.Join(root, "escaped.yaml")); !fileutil.IsNotExist(err) {
		t.Fatal("escaped.yaml should not exist outside targetDir")
	}

	// Path traversal in Configs must also fail closed.
	evilConfig := &BootstrapCapture{
		Configs: map[string][]byte{
			"../escaped_cfg.yaml": []byte("evil"),
		},
	}
	if err := RestoreState(evilConfig, target, true); err == nil {
		t.Fatal("expected path traversal error in Configs")
	}
	if _, err := fileutil.Stat(filepath.Join(root, "escaped_cfg.yaml")); !fileutil.IsNotExist(err) {
		t.Fatal("escaped_cfg.yaml should not exist outside targetDir")
	}
}
