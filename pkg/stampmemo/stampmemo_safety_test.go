package stampmemo

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStampmemo_NilReceiversAndNilCallbacks(t *testing.T) {
	t.Parallel()

	// Table nil receiver & nil loader
	var nilTab *Table[string]
	if _, err := nilTab.Load("k", 1, nil); !errors.Is(err, ErrNilLoader) {
		t.Fatalf("expected ErrNilLoader for nil loadFn, got %v", err)
	}
	got, err := nilTab.Load("k", 1, func() (string, error) { return "direct", nil })
	if err != nil || got != "direct" {
		t.Fatalf("expected nil Table.Load to call loadFn directly, got (%q, %v)", got, err)
	}
	if _, ok := nilTab.Peek("k", 1); ok {
		t.Fatal("expected nil Table.Peek to return false")
	}
	nilTab.Delete("k")
	nilTab.Reset()

	var tab Table[string]
	if _, err := tab.Load("k", 1, nil); !errors.Is(err, ErrNilLoader) {
		t.Fatalf("expected ErrNilLoader on non-nil Table with nil loadFn, got %v", err)
	}

	// View nil receiver & nil parser
	var nilView *View[string]
	if _, err := nilView.Get("k", []byte("x"), nil); !errors.Is(err, ErrNilParser) {
		t.Fatalf("expected ErrNilParser for nil parse, got %v", err)
	}
	vGot, err := nilView.Get("k", []byte("hi"), func(b []byte) (string, error) { return string(b), nil })
	if err != nil || vGot != "hi" {
		t.Fatalf("expected nil View.Get to call parse directly, got (%q, %v)", vGot, err)
	}

	// Fingerprints nil receiver
	var nilFP *Fingerprints
	if nilFP.Unchanged("k", "fp") {
		t.Fatal("expected nil Fingerprints.Unchanged to return false")
	}
	nilFP.Remember("k", "fp")

	// WalkYAML nil callback
	dir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "sample.yaml"), []byte("id: 1\n")); err != nil {
		t.Fatal(err)
	}
	if err := WalkYAML(dir, nil); err != nil {
		t.Fatalf("expected WalkYAML with nil fn on valid dir to return nil, got %v", err)
	}
}
