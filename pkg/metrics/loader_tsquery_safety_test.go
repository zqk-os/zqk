package metrics

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfileLoader_BlocksTraversalAndNilReceiver(t *testing.T) {
	var nilLoader *ProfileLoader
	if _, err := nilLoader.LoadProfile("base"); err == nil {
		t.Fatal("expected error for nil ProfileLoader")
	}
	nilLoader.ClearCache()

	tmpDir := t.TempDir()
	profilesDir := filepath.Join(tmpDir, "profiles")
	if err := fileutil.MkdirAll(profilesDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	// Write a secret YAML outside profilesDir
	secretYAML := "namespace_id: \"zqk:kernel:metrics\"\nname: secret\nspec:\n  enabled: true\n"
	if err := fileutil.WriteFile(filepath.Join(tmpDir, "secret.yaml"), []byte(secretYAML), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	// Write a child profile inside profilesDir that attempts extends traversal
	childYAML := "namespace_id: \"zqk:kernel:metrics\"\nname: child\nextends: \"../secret\"\nspec:\n  enabled: true\n"
	if err := fileutil.WriteFile(filepath.Join(profilesDir, "child.yaml"), []byte(childYAML), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	loader := NewProfileLoader(profilesDir)
	for _, bad := range []string{"", "   ", ".", "..", "../secret", "a/b", "a\\b", "bad\x00name"} {
		if _, err := loader.LoadProfile(bad); err == nil {
			t.Errorf("expected traversal/invalid name error for %q", bad)
		}
	}
	if _, err := loader.LoadProfile("child"); err == nil {
		t.Fatal("expected error when profile.Extends attempts directory traversal")
	}
}

func TestTimeSeriesQueryAndAmbientFeed_NilGuards(t *testing.T) {
	cfg := TimeSeriesConfig{Dir: t.TempDir(), Series: "test_series"}

	if err := QueryRangePoints(nil, cfg, time.Time{}, time.Time{}, nil); err == nil { //nolint:staticcheck // testing nil ctx + nil callback guard
		t.Fatal("expected error for nil callback")
	}
	if err := QueryRangePoints(nil, cfg, time.Time{}, time.Time{}, func(TimeSeriesPoint) error { return nil }); err != nil { //nolint:staticcheck // testing nil ctx guard
		t.Fatalf("expected nil ctx QueryRangePoints to succeed on empty dir, got %v", err)
	}
	if _, err := Rollup(nil, cfg, time.Time{}, time.Time{}, time.Minute); err != nil { //nolint:staticcheck // testing nil ctx guard
		t.Fatalf("expected nil ctx Rollup to succeed on empty dir, got %v", err)
	}

	var nilFeed *AmbientFeed
	if _, err := nilFeed.Next(); err == nil {
		t.Fatal("expected error for nil AmbientFeed.Next()")
	}

	feed, err := NewAmbientFeed(nil, cfg, 10, time.Minute) //nolint:staticcheck // testing nil ctx guard
	if err != nil {
		t.Fatalf("NewAmbientFeed(nil) failed: %v", err)
	}
	if _, err := feed.Next(); err != nil {
		t.Fatalf("AmbientFeed.Next() with nil ctx failed: %v", err)
	}
}
