package scenario

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestScenarioSafety_LoadBundleNilReader(t *testing.T) {
	if _, err := LoadBundle(nil); err == nil {
		t.Fatal("expected error for nil bundle reader")
	}
}

func TestScenarioSafety_EmitAndLoadSummaryGuards(t *testing.T) {
	root := t.TempDir()

	if err := EmitScenarioSummary(root, nil); err == nil {
		t.Fatal("expected error for nil summary")
	}
	if err := EmitScenarioSummary("   ", &BundleSummary{BundleName: "ok"}); err == nil {
		t.Fatal("expected error for blank projectRoot")
	}

	for _, bad := range []string{"..", ".", " .. ", "bad\x00name"} {
		if err := EmitScenarioSummary(root, &BundleSummary{BundleName: bad}); err == nil {
			t.Fatalf("expected EmitScenarioSummary to reject bundle name %q", bad)
		}
		if _, err := LoadScenarioSummary(root, bad); err == nil {
			t.Fatalf("expected LoadScenarioSummary to reject bundle name %q", bad)
		}
	}

	escaped := filepath.Join(root, paths.ProjectDataDir, "scenario-summary.json")
	if _, err := fileutil.Stat(escaped); err == nil {
		t.Fatalf("expected no escaped summary file at %s", escaped)
	}

	want := &BundleSummary{
		ProjectRoot: root,
		BundleName:  "safe-bundle",
	}
	if err := EmitScenarioSummary(root, want); err != nil {
		t.Fatalf("EmitScenarioSummary valid: %v", err)
	}
	got, err := LoadScenarioSummary(root, "safe-bundle")
	if err != nil {
		t.Fatalf("LoadScenarioSummary valid: %v", err)
	}
	if got.BundleName != want.BundleName {
		t.Fatalf("got BundleName %q, want %q", got.BundleName, want.BundleName)
	}
}
