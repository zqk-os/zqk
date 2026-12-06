package instance_builders

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVersionedInstanceBuilderRegistry_ConcurrentSemverAndNilGuards(t *testing.T) {
	t.Parallel()

	var nilReg *VersionedInstanceBuilderRegistry
	nilReg.Register(NewBaseInstanceBuilder("k", "1.0.0", nil, nil))
	if _, err := nilReg.GetBuilder("k", "1.0.0"); err == nil {
		t.Fatal("expected error on nil registry GetBuilder")
	}
	if _, err := nilReg.GetLatestVersion("k"); err == nil {
		t.Fatal("expected error on nil registry GetLatestVersion")
	}
	if got := nilReg.GetAllKinds(); len(got) != 0 {
		t.Fatalf("expected empty kinds on nil registry, got %v", got)
	}

	var reg VersionedInstanceBuilderRegistry
	reg.Register(nil)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "concurrent instance builder registration").StartSimple(func() {
			defer wg.Done()
			kind := fmt.Sprintf("kind_%02d", idx)
			reg.Register(NewBaseInstanceBuilder(kind, "1.2.0", nil, nil))
			reg.Register(NewBaseInstanceBuilder(kind, "1.10.0", nil, nil))
			_, _ = reg.GetBuilder(kind, "1.10.0")
			_, _ = reg.GetLatestVersion(kind)
			_ = reg.GetAllKinds()
		})
	}
	wg.Wait()

	if latest, err := reg.GetLatestVersion("kind_00"); err != nil || latest != "1.10.0" {
		t.Fatalf("expected numeric semver 1.10.0 > 1.2.0, got %q err=%v", latest, err)
	}
	if kinds := reg.GetAllKinds(); !slices.IsSorted(kinds) {
		t.Fatalf("expected sorted kinds, got %v", kinds)
	}

	// Empty YAML file returns non-nil map; blank paths rejected.
	b := NewBaseInstanceBuilder("k", "1.0.0", []string{"id"}, nil)
	if _, err := b.LoadFromYAML("   "); err == nil {
		t.Fatal("expected error on blank yamlPath")
	}
	if err := b.WriteToYAML(map[string]any{"id": "1"}, "   "); err == nil {
		t.Fatal("expected error on blank WriteToYAML path")
	}
	if err := b.WriteToSequence(map[string]any{"id": "1"}, "   "); err == nil {
		t.Fatal("expected error on blank WriteToSequence path")
	}
	emptyYAML := filepath.Join(t.TempDir(), "empty.yaml")
	if err := fileutil.WriteFile(emptyYAML, []byte(""), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	loaded, err := b.LoadFromYAML(emptyYAML)
	if err != nil || loaded == nil {
		t.Fatalf("expected non-nil map for empty YAML, got map=%v err=%v", loaded, err)
	}
}
