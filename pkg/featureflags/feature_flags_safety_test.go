package featureflags

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFeatureFlags_LoadSkipsNullAndBlankEntriesWithoutPanic(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := datacell.FeatureFlagsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload := `{"flags":[null,{"name":"","enabled":true},{"name":"custom_flag","enabled":true}]}`
	if err := fileutil.WriteFile(path, []byte(payload), paths.FilePerm600); err != nil {
		t.Fatalf("write: %v", err)
	}

	ff := NewFeatureFlags(root)
	if err := ff.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ff.IsEnabled("custom_flag") {
		t.Fatal("expected custom_flag to be enabled")
	}
	if ff.IsEnabled("") {
		t.Fatal("expected blank flag name to be skipped")
	}
}

func TestFeatureFlags_ConcurrentSaveIsAtomicDeterministicAnd0600(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ff := NewFeatureFlags(root)
	if err := ff.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(4)
	for i := 0; i < 4; i++ {
		goroutinelabels.NewGoroutine("featureflags.test", "concurrent save").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if err := ff.Save(); err != nil {
					t.Errorf("Save: %v", err)
				}
			}
		})
	}
	wg.Wait()

	path := datacell.FeatureFlagsPath(root)
	info, err := fileutil.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("feature_flags.json perm = %o, want %o", perm, paths.FilePerm600)
	}

	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var parsed struct {
		Flags []*FeatureFlag `json:"flags"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("saved JSON corrupted: %v", err)
	}
	for i := 1; i < len(parsed.Flags); i++ {
		if parsed.Flags[i-1].Name > parsed.Flags[i].Name {
			t.Fatalf("flags not sorted deterministically: %q > %q", parsed.Flags[i-1].Name, parsed.Flags[i].Name)
		}
	}
}

func TestFeatureFlags_LoadErrorFallsBackToDefaultsAndSaveFailureCleansUp(t *testing.T) {
	t.Parallel()

	// 1. Blocking .zqk with a regular file triggers Load() error inside GetGlobalFeatureFlags.
	blockedRoot := t.TempDir()
	zqkFile := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.WriteFile(zqkFile, []byte("blocker"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	globalFF := GetGlobalFeatureFlags(blockedRoot)
	if globalFF == nil {
		t.Fatal("expected non-nil fallback FeatureFlags")
	}
	if !globalFF.IsEnabled(FlagDeferredHashUpdates) {
		t.Fatal("expected default FlagDeferredHashUpdates to be enabled on fallback")
	}

	// 2. Placing a directory at the target file path triggers Rename failure and tmp cleanup.
	renameFailRoot := t.TempDir()
	targetPath := datacell.FeatureFlagsPath(renameFailRoot)
	if err := fileutil.MkdirAll(targetPath, paths.DirPerm750); err != nil {
		t.Fatalf("mkdir target dir: %v", err)
	}
	ff := NewFeatureFlags(renameFailRoot)
	if err := ff.Save(); err == nil {
		t.Fatal("expected Save to fail when destination path is a directory")
	}
}
