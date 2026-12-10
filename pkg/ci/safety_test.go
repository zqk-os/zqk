package ci

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateTargetSecurity_AllowsInternalSymlinkAndDotDotPrefixFilename(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real-workflows")
	if err := fileutil.MkdirAll(realDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	linkDir := filepath.Join(root, "linked-workflows")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	// Internal symlink within repoRoot must succeed even when repoRoot sits under a symlinked /var -> /private/var.
	if _, err := ValidateTargetSecurity(root, filepath.Join("linked-workflows", "zqk.yml")); err != nil {
		t.Fatalf("expected internal symlink to be allowed, got %v", err)
	}

	// Legitimate filename starting with ".." inside repoRoot must not be falsely rejected.
	if _, err := ValidateTargetSecurity(root, "..workflow.yml"); err != nil {
		t.Fatalf("expected ..workflow.yml inside repoRoot to be allowed, got %v", err)
	}

	// Blank repoRoot and cancelled ctx must fail closed.
	if _, err := ValidateTargetSecurity("   ", "a.yml"); err == nil {
		t.Fatal("expected error for blank repoRoot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := InitCI(ctx, InitOptions{RepoRoot: root}); err == nil {
		t.Fatal("expected error for cancelled ctx in InitCI")
	}
	if _, err := DispatchSwarmRunner(ctx, SwarmRunnerOptions{TokenBudget: 5000}); err == nil {
		t.Fatal("expected error for cancelled ctx in DispatchSwarmRunner")
	}
}

func TestValidateDevcontainer_RejectsCapAddAndFineGrainedPAT(t *testing.T) {
	baseJSON := `{
  "image": "mcr.microsoft.com/devcontainers/go:1.26",
  "remoteUser": "vscode",
  "features": { "ghcr.io/devcontainers/features/github-cli:1": {} },
  "containerEnv": { "ZQK_CONTEXT": "ai-agent" },
  "postCreateCommand": "go build -o bin/zqk ./cmd/zqk && ./bin/zqk mcp ensure && ./bin/zqk system agent-onboard",
  "runArgs": ["--cap-drop=ALL", "--cap-add=SYS_ADMIN"]
}`
	p := filepath.Join(t.TempDir(), "devcontainer.json")
	if err := fileutil.WriteFile(p, []byte(baseJSON), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := ValidateDevcontainerFile(p); err == nil {
		t.Fatal("expected --cap-add=SYS_ADMIN to be rejected")
	}

	patJSON := `{
  "image": "mcr.microsoft.com/devcontainers/go:1.26",
  "remoteUser": "vscode",
  "features": { "ghcr.io/devcontainers/features/github-cli:1": {} },
  "containerEnv": { "ZQK_CONTEXT": "ai-agent", "TOKEN": "github_pat_1234567890" },
  "postCreateCommand": "go build -o bin/zqk ./cmd/zqk && ./bin/zqk mcp ensure && ./bin/zqk system agent-onboard",
  "runArgs": ["--cap-drop=ALL"]
}`
	p2 := filepath.Join(t.TempDir(), "devcontainer-pat.json")
	if err := fileutil.WriteFile(p2, []byte(patJSON), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := ValidateDevcontainerFile(p2); err == nil {
		t.Fatal("expected github_pat_ secret signature to be rejected")
	}
}
