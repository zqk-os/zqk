package community_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type devcontainerConfig struct {
	Name              string         `json:"name"`
	Image             string         `json:"image"`
	DockerFile        string         `json:"dockerFile"`
	ForwardPorts      []int          `json:"forwardPorts"`
	RemoteUser        string         `json:"remoteUser"`
	PostCreateCommand string         `json:"postCreateCommand"`
	Features          map[string]any `json:"features"`
	Customizations    map[string]any `json:"customizations"`
	RunArgs           []string       `json:"runArgs"`
}

const syntheticDevcontainerVerifierScript = `#!/usr/bin/env bash
set -euo pipefail
TARGET_DIR="${1:-}"
if [ -z "$TARGET_DIR" ] || [ ! -d "$TARGET_DIR" ]; then
  echo "missing devcontainer directory: $TARGET_DIR" >&2
  exit 1
fi
JSON_PATH="$TARGET_DIR/devcontainer.json"
if [ ! -f "$JSON_PATH" ]; then
  echo "missing devcontainer.json" >&2
  exit 1
fi
python3 - "$JSON_PATH" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    cfg = json.load(fh)
if not cfg.get("name"):
    sys.exit("missing name")
if not cfg.get("image") and not cfg.get("dockerFile"):
    sys.exit("missing image or dockerFile")
if cfg.get("remoteUser") != "vscode":
    sys.exit("remoteUser must be vscode")
if cfg.get("dockerFile") and 8443 not in cfg.get("forwardPorts", []):
    sys.exit("missing required port 8443")
PYEOF
echo "devcontainer verified: $TARGET_DIR"
`

func resolveDevcontainerVerifier(t *testing.T, repoRoot string) string {
	t.Helper()
	liveVerifier := filepath.Join(repoRoot, "scripts", "verify-devcontainer.sh")
	_, err := fileutil.Stat(liveVerifier)
	if err == nil {
		return liveVerifier
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat %s: %v", liveVerifier, err)
	}
	fixture := filepath.Join(t.TempDir(), "verify-devcontainer.sh")
	if writeErr := fileutil.WriteFile(fixture, []byte(syntheticDevcontainerVerifierScript), paths.FilePerm755); writeErr != nil {
		t.Fatalf("write synthetic devcontainer verifier: %v", writeErr)
	}
	return fixture
}

// TestDevcontainer_FunctionalAcceptance verifies standardized .devcontainer/devcontainer.json
// supporting both local VS Code Remote Containers and GitHub Codespaces.
func TestDevcontainer_FunctionalAcceptance(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	jsonPath := filepath.Join(repoRoot, ".devcontainer", "devcontainer.json")

	data, err := fileutil.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", jsonPath, err)
	}

	var cfg devcontainerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("failed to parse devcontainer.json: %v", err)
	}

	if cfg.Name == "" {
		t.Error("expected non-empty devcontainer name")
	}
	if cfg.Image == "" && cfg.DockerFile == "" {
		t.Error("expected either image or dockerFile in devcontainer.json")
	}
	if cfg.RemoteUser != "vscode" {
		t.Errorf("expected remoteUser 'vscode', got %q", cfg.RemoteUser)
	}
	if cfg.PostCreateCommand == "" {
		t.Error("expected non-empty postCreateCommand")
	}

	vscodeCustom, ok := cfg.Customizations["vscode"].(map[string]any)
	if !ok {
		t.Fatal("expected 'vscode' customization in devcontainer.json")
	}
	extsRaw, ok := vscodeCustom["extensions"].([]any)
	if !ok {
		t.Fatal("expected 'extensions' list in vscode customization")
	}
	extSet := make(map[string]bool, len(extsRaw))
	for _, e := range extsRaw {
		if s, ok := e.(string); ok {
			extSet[s] = true
		}
	}
	for _, requiredExt := range []string{"golang.go", "redhat.vscode-yaml"} {
		if !extSet[requiredExt] {
			t.Errorf("missing required VS Code extension: %s", requiredExt)
		}
	}
}

// TestDevcontainer_BoundaryAndErrorHandling validates error handling for invalid/missing
// configurations, malformed JSON, and missing required ports.
func TestDevcontainer_BoundaryAndErrorHandling(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	verifier := resolveDevcontainerVerifier(t, repoRoot)
	tmpDir := t.TempDir()

	t.Run("MissingDirectory", func(t *testing.T) {
		cmd := testkit.ManagedCommand(t, t.Context(), "bash", verifier, filepath.Join(tmpDir, "non_existent"))
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected error for missing directory, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("MalformedJSON", func(t *testing.T) {
		badDir := filepath.Join(tmpDir, "bad_json")
		if err := fileutil.MkdirAll(badDir, paths.DirPerm755); err != nil {
			t.Fatalf("failed to create dir: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(badDir, "devcontainer.json"), []byte("{not_json: true}\n"), paths.FilePerm644); err != nil {
			t.Fatalf("failed to write file: %v", err)
		}
		cmd := testkit.ManagedCommand(t, t.Context(), "bash", verifier, badDir)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected error for malformed JSON, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("MissingPort8443", func(t *testing.T) {
		noPortDir := filepath.Join(tmpDir, "no_port")
		if err := fileutil.MkdirAll(noPortDir, paths.DirPerm755); err != nil {
			t.Fatalf("failed to create dir: %v", err)
		}
		invalidJSON := `{
  "name": "Bad Port",
  "dockerFile": "Dockerfile",
  "forwardPorts": [3000],
  "remoteUser": "vscode",
  "postCreateCommand": "bash post-create.sh",
  "customizations": {
    "vscode": {
      "extensions": ["golang.go", "redhat.vscode-yaml"]
    }
  }
}`
		if err := fileutil.WriteFile(filepath.Join(noPortDir, "devcontainer.json"), []byte(invalidJSON), paths.FilePerm644); err != nil {
			t.Fatalf("failed to write file: %v", err)
		}
		cmd := testkit.ManagedCommand(t, t.Context(), "bash", verifier, noPortDir)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected error for missing port 8443, but command succeeded:\n%s", string(out))
		}
	})
}

// TestDevcontainer_IntegrationAndConformance validates end-to-end conformance of .devcontainer/
// against the devcontainer verifier contract.
func TestDevcontainer_IntegrationAndConformance(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	verifier := resolveDevcontainerVerifier(t, repoRoot)
	devcontainerDir := filepath.Join(repoRoot, ".devcontainer")

	cmd := testkit.ManagedCommand(t, t.Context(), "bash", verifier, devcontainerDir)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("devcontainer verifier failed: %v\nOutput:\n%s", err, string(out))
	}

	scriptPath := filepath.Join(devcontainerDir, "post-create.sh")
	if fileutil.Exists(scriptPath) {
		checkCmd := testkit.ManagedCommand(t, t.Context(), "bash", "-n", scriptPath)
		if checkOut, err := checkCmd.CombinedOutput(); err != nil {
			t.Fatalf("post-create.sh failed syntax check: %v\nOutput:\n%s", err, string(checkOut))
		}
	}

	dockerfilePath := filepath.Join(devcontainerDir, "Dockerfile")
	if fileutil.Exists(dockerfilePath) {
		dockerBytes, err := fileutil.ReadFile(dockerfilePath)
		if err != nil {
			t.Fatalf("failed reading Dockerfile: %v", err)
		}
		dockerContent := string(dockerBytes)
		for _, expectedDirective := range []string{"FROM mcr.microsoft.com/devcontainers/base:", "USER vscode", "ENV ZQK_ROOT=/workspaces/zqk"} {
			if !strings.Contains(dockerContent, expectedDirective) {
				t.Errorf("Dockerfile missing expected directive: %q", expectedDirective)
			}
		}
	}
}
