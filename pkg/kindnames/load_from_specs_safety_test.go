package kindnames_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/kindnames"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadKindNamesFromSpecsDir_DefensiveCloneAndNoRace(t *testing.T) {
	t.Parallel()

	if _, err := kindnames.LoadKindNamesFromSpecsDir("   \t "); err == nil {
		t.Fatalf("expected error for whitespace-only specsDir")
	}

	dir := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "foo.yaml"), []byte("ontology: \" foo_kind \"\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "blank.yaml"), []byte("ontology: \"   \"\n")); err != nil {
		t.Fatal(err)
	}

	first, err := kindnames.LoadKindNamesFromSpecsDir(dir)
	if err != nil {
		t.Fatalf("first LoadKindNamesFromSpecsDir: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("expected 1 trimmed kind, got %v", first)
	}
	if _, ok := first["foo_kind"]; !ok {
		t.Fatalf("expected trimmed foo_kind, got %v", first)
	}

	// Mutating returned map must not poison the shared cache.
	delete(first, "foo_kind")
	first["poisoned"] = struct{}{}

	second, err := kindnames.LoadKindNamesFromSpecsDir(dir)
	if err != nil {
		t.Fatalf("second LoadKindNamesFromSpecsDir: %v", err)
	}
	if _, ok := second["foo_kind"]; !ok {
		t.Fatalf("cache was poisoned by caller delete: %v", second)
	}
	if _, ok := second["poisoned"]; ok {
		t.Fatalf("cache was poisoned by caller insert: %v", second)
	}

	// Concurrent load + caller mutation under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test", fmt.Sprintf("kindnames-race-%d", idx)).StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				m, loadErr := kindnames.LoadKindNamesFromSpecsDir(dir)
				if loadErr == nil {
					m["scratch"] = struct{}{}
					delete(m, "foo_kind")
				}
			}
		})
	}
	wg.Wait()
}
