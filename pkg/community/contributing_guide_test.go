package community

import (
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestContributingGuide_FunctionalAcceptance verifies that CONTRIBUTING.md exists and
// covers kernel membrane boundaries, traceability, and verification gates.
func TestContributingGuide_FunctionalAcceptance(t *testing.T) {
	data, err := fileutil.ReadFile("../../CONTRIBUTING.md")
	if err != nil {
		t.Fatalf("failed to read CONTRIBUTING.md: %v", err)
	}
	content := string(data)

	expectedPhrases := []string{
		"Cellular Membrane Boundary",
		"Traceability",
		"Verification & Testing Gates",
		"test-public-release-gates.sh",
	}

	for _, phrase := range expectedPhrases {
		if !strings.Contains(content, phrase) {
			t.Errorf("CONTRIBUTING.md missing required section/phrase %q", phrase)
		}
	}
}

// TestContributingGuide_BoundaryAndErrorHandling verifies non-empty guidelines and prerequisite details.
func TestContributingGuide_BoundaryAndErrorHandling(t *testing.T) {
	data, err := fileutil.ReadFile("../../CONTRIBUTING.md")
	if err != nil {
		t.Fatalf("failed to read CONTRIBUTING.md: %v", err)
	}

	if len(data) < 500 {
		t.Errorf("CONTRIBUTING.md appears suspiciously truncated (%d bytes)", len(data))
	}

	content := string(data)
	for _, req := range []string{"Prerequisites & Environment Setup", "Environment Hygiene", "go test ./..."} {
		if !strings.Contains(content, req) {
			t.Errorf("CONTRIBUTING.md missing required boundary guidance %q", req)
		}
	}
}

// TestContributingGuide_IntegrationAndConformance verifies PR template reference and pull request lifecycle guidance.
func TestContributingGuide_IntegrationAndConformance(t *testing.T) {
	data, err := fileutil.ReadFile("../../CONTRIBUTING.md")
	if err != nil {
		t.Fatalf("failed to read CONTRIBUTING.md: %v", err)
	}

	content := string(data)
	for _, req := range []string{"Pull Request Lifecycle", "PULL_REQUEST_TEMPLATE.md", "Pre-Commit Compliance"} {
		if !strings.Contains(content, req) {
			t.Errorf("CONTRIBUTING.md missing required pull request guidance %q", req)
		}
	}
}
