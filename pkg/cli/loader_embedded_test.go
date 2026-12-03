package cli

import (
	"os"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestProfileLoader_EmbeddedFallbackOutsideSourceTree(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("Chdir(%s): %v", tmpDir, err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	loader := NewProfileLoader("")
	tests := []struct {
		name       string
		wantFormat string
	}{
		{name: "mcp", wantFormat: "json"},
		{name: "ai-agent", wantFormat: "jsonl"},
		{name: "human", wantFormat: "table"},
		{name: "debug", wantFormat: "yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prof, err := loader.LoadProfile(tt.name)
			if err != nil {
				t.Fatalf("LoadProfile(%q) outside source tree failed: %v", tt.name, err)
			}
			got, _ := prof.ResolvedSpec[objects.FieldKeyFormat].(string)
			if got != tt.wantFormat {
				t.Errorf("LoadProfile(%q) format = %q, want %q", tt.name, got, tt.wantFormat)
			}
		})
	}
}

func TestProfileLoader_ExplicitDirDoesNotFallbackToEmbedded(t *testing.T) {
	t.Parallel()
	loader := NewProfileLoader(t.TempDir())
	if _, err := loader.LoadProfile("mcp"); err == nil {
		t.Fatal("expected error when loading profile from empty explicit profilesDir")
	}
}
