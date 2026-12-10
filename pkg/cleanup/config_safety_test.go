package cleanup

import (
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadFromPath_NormalizesCacheKeyAndTrimsWhitespace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfgPath := filepath.Join(root, "cleanup.yaml")
	raw := []byte("working_directory: .\nsteps:\n  - type: delete_files\n    target: a.tmp\n")
	if err := fileutil.WriteSecureFile(cfgPath, raw); err != nil {
		t.Fatal(err)
	}

	first, err := LoadFromPath("  "+root+"  ", "  ./cleanup.yaml  ")
	if err != nil {
		t.Fatalf("first LoadFromPath: %v", err)
	}
	second, err := LoadFromPath(root, "cleanup.yaml")
	if err != nil {
		t.Fatalf("second LoadFromPath: %v", err)
	}
	if first != second {
		t.Fatalf("expected cleaned/trimmed equivalent paths to share memoized entry (%p vs %p)", first, second)
	}
}

func TestStepUnmarshalYAML_ResetsTypeAndGuardsNil(t *testing.T) {
	t.Parallel()

	var nilStep *Step
	if err := nilStep.UnmarshalYAML(&yaml.Node{}); err == nil {
		t.Fatalf("expected error on nil *Step UnmarshalYAML")
	}

	s := Step{Type: "stale_type", Params: map[string]any{"old": 1}}
	if err := yaml.Unmarshal([]byte("target: foo\n"), &s); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	if s.Type != "" {
		t.Fatalf("expected stale Type to be cleared on reuse, got %q", s.Type)
	}
	if _, hasOld := s.Params["old"]; hasOld {
		t.Fatalf("expected stale Params to be cleared on reuse, got %+v", s.Params)
	}
}
