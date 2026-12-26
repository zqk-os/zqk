package swarm

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageClaudeCodeProjectPath(t *testing.T) {
	if got := encodeClaudeCodeProjectPath("/Users/dev/my_project.v2"); got != "-Users-dev-my-project-v2" {
		t.Errorf("encoded path = %q", got)
	}
	if got := encodeClaudeCodeProjectPath("abc-123/XYZ"); got != "abc-123-XYZ" {
		t.Errorf("encoded alphanumeric path = %q", got)
	}

	if _, err := ResolveClaudeCodeProjectTranscriptDir("  "); err == nil || !strings.Contains(err.Error(), "project root is required") {
		t.Fatalf("empty project root error = %v", err)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(t.TempDir(), "release_project")
	if err := fileutil.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := ResolveClaudeCodeProjectTranscriptDir(project)
	if err == nil || !strings.Contains(err.Error(), "transcript directory not found") {
		t.Fatalf("missing transcript directory error = %v", err)
	}

	abs, err := filepath.Abs(project)
	if err != nil {
		t.Fatal(err)
	}
	transcriptDir := filepath.Join(home, ".claude", "projects", encodeClaudeCodeProjectPath(abs))
	if err := fileutil.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveClaudeCodeProjectTranscriptDir(project)
	if err != nil {
		t.Fatalf("resolve transcript directory: %v", err)
	}
	if got != transcriptDir {
		t.Errorf("transcript directory = %q, want %q", got, transcriptDir)
	}
}

func TestReleaseCoverageExtractRawTextFromContent(t *testing.T) {
	if got := extractRawTextFromContent(json.RawMessage(`"plain text"`)); got != "plain text" {
		t.Errorf("string content = %q", got)
	}
	blocks := json.RawMessage(`[{"type":"text","text":"first"},{"type":"tool_use"},{"type":"text","text":"second"}]`)
	if got := extractRawTextFromContent(blocks); got != "first\nsecond\n" {
		t.Errorf("block content = %q", got)
	}
	if got := extractRawTextFromContent(json.RawMessage(`42`)); got != "" {
		t.Errorf("numeric content = %q", got)
	}

	if hasAttribution(SubagentAttributionRecord{}) {
		t.Error("empty attribution should be absent")
	}
	if !hasAttribution(SubagentAttributionRecord{Persona: "implementer"}) {
		t.Error("persona attribution should be present")
	}
}

func TestReleaseCoverageNormalizeUsageVendor(t *testing.T) {
	got, err := NormalizeUsageVendor(UsageVendorClaudeCode)
	if err != nil || got != UsageVendorClaudeCode {
		t.Errorf("supported vendor = %q, err %v", got, err)
	}
	if _, err := NormalizeUsageVendor(""); err == nil || !strings.Contains(err.Error(), "--vendor is required") {
		t.Errorf("empty vendor error = %v", err)
	}
	if _, err := NormalizeUsageVendor("other"); err == nil || !strings.Contains(err.Error(), "unsupported --vendor") {
		t.Errorf("unsupported vendor error = %v", err)
	}
}
