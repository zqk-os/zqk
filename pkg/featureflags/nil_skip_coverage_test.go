// BLI-1797207355113662000-79a83850 coverage elevation past 90%.
package featureflags

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFeatureFlags_LoadSkipsNilAndEmptyNames(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "pkg.featureflags.nilskip"})
	root := proj.Root
	path := datacell.FeatureFlagsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"flags":[null,{"name":"","enabled":true},{"name":"kept","enabled":true}]}`)
	if err := fileutil.WriteFile(path, payload, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	ff := NewFeatureFlags(root)
	if err := ff.Load(); err != nil {
		t.Fatal(err)
	}
	if !ff.IsEnabled("kept") {
		t.Fatal("kept flag")
	}
	if ff.IsEnabled("") {
		t.Fatal("empty name should be skipped")
	}
	globals := GetGlobalFeatureFlags(root)
	if globals == nil || !globals.IsEnabled("kept") {
		t.Fatal("global cache")
	}
	if err := ff.Save(); err != nil {
		t.Fatal(err)
	}

	// Cover saveUnlocked's nil-flag skip while still persisting named flags.
	ff.mu.Lock()
	ff.flags["ghost"] = nil
	err := ff.saveUnlocked()
	ff.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}
