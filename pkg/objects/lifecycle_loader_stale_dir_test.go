package objects

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestLifecycleLoader_RefindsDirAfterCachedRootDisappears(t *testing.T) {
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore cwd: %v", chErr)
		}
	})

	root := t.TempDir()
	lcDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	if err := fileutil.MkdirAll(lcDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	base := "object_type: base_object\nstatuses:\n  - value: originated\n    origin: true\n"
	account := "object_type: account\nstatuses:\n  - value: originated\n    origin: true\n  - value: active\n"
	if err := fileutil.WriteFile(filepath.Join(lcDir, "base_object_lifecycle.yaml"), []byte(base), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(lcDir, "account_lifecycle.yaml"), []byte(account), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), "")
	if err := fileutil.Chdir(root); err != nil {
		t.Fatal(err)
	}

	loader := NewLifecycleLoader("")
	ok, err := loader.IsValidStatus(KindAccount, "active")
	if err != nil {
		t.Fatalf("account active before root removal: %v", err)
	}
	if !ok {
		t.Fatal("account active should be valid in the temporary lifecycle root")
	}

	if err := fileutil.Chdir(origWD); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.TestRoot().Name(), origWD)
	if err := fileutil.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	ok, err = loader.IsValidStatus(KindAccount, "active")
	if err != nil {
		t.Fatalf("account active after cached root disappeared: %v", err)
	}
	if !ok {
		t.Fatal("account active should resolve from the restored project lifecycles")
	}
}
