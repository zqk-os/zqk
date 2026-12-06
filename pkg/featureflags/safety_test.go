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

func TestFeatureFlags_GetFlagCloneConcurrentSaveAndNilGuards(t *testing.T) {
	root := t.TempDir()
	ff := NewFeatureFlags(root)
	if err := ff.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if err := ff.SetEnabled("beta_flag", false); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	// Mutating returned flag from GetFlag must not mutate internal state.
	got, ok := ff.GetFlag("beta_flag")
	if !ok || got == nil {
		t.Fatal("expected beta_flag to exist")
	}
	got.Enabled = true
	if ff.IsEnabled("beta_flag") {
		t.Fatal("external mutation of GetFlag result leaked into internal state")
	}

	// Concurrent GetFlag + SetEnabled + Save must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		enabled := i%2 == 0
		goroutinelabels.NewGoroutine("test", "concurrent featureflags stress").StartSimple(func() {
			defer wg.Done()
			_ = ff.SetEnabled("beta_flag", enabled)
			if f, exists := ff.GetFlag("beta_flag"); exists {
				_ = f.Enabled
			}
			_ = ff.Save()
		})
	}
	wg.Wait()

	// Saved JSON must be deterministically sorted by Name.
	raw, err := fileutil.ReadFile(datacell.FeatureFlagsPath(root))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var parsed struct {
		Flags []*FeatureFlag `json:"flags"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("Unmarshal saved flags: %v", err)
	}
	for i := 1; i < len(parsed.Flags); i++ {
		if parsed.Flags[i-1].Name > parsed.Flags[i].Name {
			t.Fatalf("saved flags not sorted: %q before %q", parsed.Flags[i-1].Name, parsed.Flags[i].Name)
		}
	}

	// Nil entries and blank-named entries in JSON must be skipped without panic.
	root2 := t.TempDir()
	path2 := datacell.FeatureFlagsPath(root2)
	if err := fileutil.MkdirAll(filepath.Dir(path2), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(path2, []byte(`{"flags":[null,{"name":"  ","enabled":true},{"name":"valid_flag","enabled":true}]}`), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ff2 := NewFeatureFlags(root2)
	if err := ff2.Load(); err != nil {
		t.Fatalf("Load with null/blank entries: %v", err)
	}
	if !ff2.IsEnabled("valid_flag") {
		t.Fatal("expected valid_flag to be enabled")
	}

	// Nil receiver guards must not panic.
	var nilFF *FeatureFlags
	if err := nilFF.Load(); err == nil {
		t.Fatal("expected error from nil Load")
	}
	if err := nilFF.Save(); err == nil {
		t.Fatal("expected error from nil Save")
	}
	if err := nilFF.SetEnabled("x", true); err == nil {
		t.Fatal("expected error from nil SetEnabled")
	}
	if nilFF.IsEnabled("x") {
		t.Fatal("expected false from nil IsEnabled")
	}
	if f, exists := nilFF.GetFlag("x"); exists || f != nil {
		t.Fatal("expected nil,false from nil GetFlag")
	}
	if len(nilFF.GetAllFlags()) != 0 {
		t.Fatal("expected empty map from nil GetAllFlags")
	}
}
