package community

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func resolveReleaseWorkflowPath(t *testing.T, root string) (string, bool) {
	t.Helper()
	studioWorkflow := filepath.Join(root, ".github", "workflows", "release-community.yml")
	if fileutil.Exists(studioWorkflow) {
		return studioWorkflow, true
	}
	openCoreWorkflow := filepath.Join(root, ".github", "workflows", "publish-containers.yml")
	if !fileutil.Exists(openCoreWorkflow) {
		t.Fatalf("neither release-community.yml nor publish-containers.yml found under %s/.github/workflows", root)
	}
	return openCoreWorkflow, false
}

// TestReleaseDispatcher_FunctionalAcceptance verifies that the container/release workflow
// defines automated GitHub Actions release dispatching triggered on tag push and manual workflow_dispatch,
// including multi-arch container image packaging and GHCR publishing.
func TestReleaseDispatcher_FunctionalAcceptance(t *testing.T) {
	root := communityCheckoutRoot(t)
	workflowPath, isStudio := resolveReleaseWorkflowPath(t, root)

	contentBytes, err := fileutil.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("failed reading workflow file %s: %v", workflowPath, err)
	}
	content := string(contentBytes)

	if !strings.Contains(content, "workflow_dispatch:") {
		t.Errorf("expected workflow_dispatch trigger in %s", workflowPath)
	}
	if isStudio {
		if !strings.Contains(content, "community-v*") {
			t.Errorf("expected tag push trigger 'community-v*' in workflow")
		}
	} else {
		if !strings.Contains(content, `"v*"`) && !strings.Contains(content, "'v*'") {
			t.Errorf("expected semver tag trigger 'v*' in %s", workflowPath)
		}
	}

	expectedKeywords := []string{
		"setup-qemu-action",
		"setup-buildx-action",
		"build-push-action",
		"ghcr.io",
	}
	if isStudio {
		expectedKeywords = append(expectedKeywords, "package-community.sh", "linux/amd64,linux/arm64")
	}
	for _, kw := range expectedKeywords {
		if !strings.Contains(content, kw) {
			t.Errorf("expected keyword %q in %s", kw, workflowPath)
		}
	}
}

// TestReleaseDispatcher_BoundaryAndErrorHandling verifies security boundaries,
// least-privilege permissions, and safe tag/dispatch handling.
func TestReleaseDispatcher_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)
	workflowPath, isStudio := resolveReleaseWorkflowPath(t, root)

	contentBytes, err := fileutil.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("failed reading workflow file %s: %v", workflowPath, err)
	}
	content := string(contentBytes)

	if isStudio {
		if !strings.Contains(content, "dry_run") {
			t.Errorf("expected dry_run parameter handling in workflow")
		}
		if !strings.Contains(content, "inputs.dry_run != true") {
			t.Errorf("expected conditional push guard based on dry_run")
		}
	} else {
		if !strings.Contains(content, "persist-credentials: false") {
			t.Errorf("expected persist-credentials: false hardening in %s", workflowPath)
		}
	}

	if !strings.Contains(content, "permissions:") || !strings.Contains(content, "packages: write") {
		t.Errorf("expected explicit least-privilege permissions in %s", workflowPath)
	}
}

// TestReleaseDispatcher_IntegrationAndConformance verifies Dockerfile.community
// exists, enforces non-root execution, and aligns with package-community.sh.
func TestReleaseDispatcher_IntegrationAndConformance(t *testing.T) {
	root := communityCheckoutRoot(t)
	dockerfilePath := filepath.Join(root, "Dockerfile.community")
	if !fileutil.Exists(dockerfilePath) {
		t.Fatalf("Dockerfile.community not found at %s", dockerfilePath)
	}

	dockerContentBytes, err := fileutil.ReadFile(dockerfilePath)
	if err != nil {
		t.Fatalf("failed reading Dockerfile.community: %v", err)
	}
	dockerContent := string(dockerContentBytes)

	if !strings.Contains(dockerContent, "AS builder") {
		t.Errorf("expected multi-stage builder in Dockerfile.community")
	}
	if !strings.Contains(dockerContent, "USER 10001:10001") && !strings.Contains(dockerContent, "USER zqk") {
		t.Errorf("expected non-root user directive in Dockerfile.community")
	}
	if !strings.Contains(dockerContent, "ENTRYPOINT") {
		t.Errorf("expected ENTRYPOINT in Dockerfile.community")
	}

	scriptPath := filepath.Join(root, "scripts", "package-community.sh")
	if !fileutil.Exists(scriptPath) {
		t.Fatalf("expected package-community.sh script at %s", scriptPath)
	}
}
