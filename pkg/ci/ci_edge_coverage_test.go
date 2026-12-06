package ci

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func validDevcontainerConfig() DevcontainerConfig {
	return DevcontainerConfig{
		Name:       "zqk-dev",
		Image:      ExpectedGoImage,
		RemoteUser: ExpectedRemoteUser,
		Features: map[string]any{
			"ghcr.io/devcontainers/features/github-cli:1": map[string]any{},
		},
		ContainerEnv: map[string]string{
			"ZQK_CONTEXT": "ai-agent",
		},
		PostCreateCommand: "go build -o bin/zqk ./cmd/zqk && ./bin/zqk mcp ensure && ./bin/zqk system agent-onboard",
		RunArgs:           []string{"--cap-drop=ALL"},
	}
}

func TestCIEdge_DevcontainerValidationErrors(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing file.
	if _, err := ValidateDevcontainerFile(filepath.Join(tmpDir, "missing.json")); err == nil {
		t.Error("expected error for missing devcontainer.json")
	}

	// Directory path triggers ReadFile error.
	dirPath := filepath.Join(tmpDir, "as-dir")
	if err := fileutil.EnsureDir(dirPath); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if _, err := ValidateDevcontainerFile(dirPath); err == nil {
		t.Error("expected ReadFile error when devcontainer path is a directory")
	}

	// Invalid JSON.
	badJSON := filepath.Join(tmpDir, "bad.json")
	if err := fileutil.WriteStandardFile(badJSON, []byte("{not-json")); err != nil {
		t.Fatalf("WriteStandardFile badJSON: %v", err)
	}
	if _, err := ValidateDevcontainerFile(badJSON); err == nil {
		t.Error("expected unmarshal error for invalid JSON")
	}

	cases := []struct {
		name   string
		mutate func(*DevcontainerConfig)
	}{
		{
			name:   "wrong_image",
			mutate: func(c *DevcontainerConfig) { c.Image = "golang:1.22" },
		},
		{
			name:   "root_user",
			mutate: func(c *DevcontainerConfig) { c.RemoteUser = "root" },
		},
		{
			name:   "missing_gh_feature",
			mutate: func(c *DevcontainerConfig) { c.Features = nil },
		},
		{
			name:   "missing_go_build",
			mutate: func(c *DevcontainerConfig) { c.PostCreateCommand = "mcp ensure && agent-onboard" },
		},
		{
			name:   "missing_mcp_ensure",
			mutate: func(c *DevcontainerConfig) { c.PostCreateCommand = "go build ./cmd/zqk && agent-onboard" },
		},
		{
			name:   "missing_agent_onboard",
			mutate: func(c *DevcontainerConfig) { c.PostCreateCommand = "go build ./cmd/zqk && mcp ensure" },
		},
		{
			name:   "wrong_context_env",
			mutate: func(c *DevcontainerConfig) { c.ContainerEnv = map[string]string{"ZQK_CONTEXT": "human"} },
		},
		{
			name:   "privileged_run_arg",
			mutate: func(c *DevcontainerConfig) { c.RunArgs = []string{"--cap-drop=ALL", "--privileged"} },
		},
		{
			name:   "missing_cap_drop",
			mutate: func(c *DevcontainerConfig) { c.RunArgs = []string{"--init"} },
		},
		{
			name:   "hardcoded_secret",
			mutate: func(c *DevcontainerConfig) { c.ContainerEnv["TOKEN"] = "ghp_" + "exampletoken123" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validDevcontainerConfig()
			tc.mutate(&cfg)
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			p := filepath.Join(tmpDir, tc.name+".json")
			if err := fileutil.WriteStandardFile(p, raw); err != nil {
				t.Fatalf("WriteStandardFile: %v", err)
			}
			if _, err := ValidateDevcontainerFile(p); err == nil {
				t.Errorf("expected validation failure for %s", tc.name)
			}
		})
	}

	// Empty repoRoot defaults to "." in ValidateRepoDevcontainer (error or valid depending on CWD).
	_, _ = ValidateRepoDevcontainer("   ")
}

func TestCIEdge_WorkflowTemplateAndSwarmDispatch(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// ValidateTargetSecurity edge cases.
	if _, err := ValidateTargetSecurity("", "a.yml"); err == nil {
		t.Error("expected error for empty repoRoot")
	}
	if _, err := ValidateTargetSecurity(tmpDir, "bad\x00path.yml"); err == nil {
		t.Error("expected error for NUL targetPath")
	}
	absInside := filepath.Join(tmpDir, "nested", "ci.yml")
	if got, err := ValidateTargetSecurity(tmpDir, absInside); err != nil || got == "" {
		t.Errorf("expected valid absolute path inside repoRoot, got %q err=%v", got, err)
	}
	if _, err := ValidateTargetSecurity(tmpDir, "../../escape.yml"); err == nil {
		t.Error("expected traversal error for escaping relative path")
	}

	// Dangling symlink triggers EvalSymlinks error in verifyNoSymlinkEscapes.
	dangling := filepath.Join(tmpDir, "dangling-link")
	if err := fileutil.Symlink(filepath.Join(tmpDir, "does-not-exist"), dangling); err != nil {
		t.Fatalf("Symlink dangling: %v", err)
	}
	if _, err := ValidateTargetSecurity(tmpDir, "dangling-link"); err == nil {
		t.Error("expected error for dangling symlink")
	}

	// InitCI validation and writeScaffoldFile error paths.
	if _, err := InitCI(ctx, InitOptions{}); err == nil {
		t.Error("expected error for empty RepoRoot")
	}
	if _, err := InitCI(ctx, InitOptions{RepoRoot: tmpDir, WorkflowPath: "../escape.yml"}); err == nil {
		t.Error("expected error for escaping WorkflowPath")
	}
	if _, err := InitCI(ctx, InitOptions{RepoRoot: tmpDir, FormulaPath: "../escape.rb"}); err == nil {
		t.Error("expected error for escaping FormulaPath")
	}

	// Parent blocked by regular file triggers MkdirAll error in writeScaffoldFile.
	blocker := filepath.Join(tmpDir, "blocker-file")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile blocker: %v", err)
	}
	if _, err := InitCI(ctx, InitOptions{
		RepoRoot:     tmpDir,
		WorkflowPath: "blocker-file/audit.yml",
	}); err == nil {
		t.Error("expected MkdirAll error when workflow parent is a regular file")
	}

	// Formula target as a directory triggers WriteFile error in writeScaffoldFile (with Force=true).
	dirFormula := filepath.Join(tmpDir, "formula-dir")
	if err := fileutil.EnsureDir(dirFormula); err != nil {
		t.Fatalf("EnsureDir dirFormula: %v", err)
	}
	if _, err := InitCI(ctx, InitOptions{
		RepoRoot:     tmpDir,
		WorkflowPath: "ok/audit.yml",
		FormulaPath:  "formula-dir",
		Force:        true,
	}); err == nil {
		t.Error("expected WriteFile error when formula path is an existing directory")
	}

	// DispatchSwarmRunner with MaxParallel <= 0 falls back to DefaultMaxParallel.
	res, err := DispatchSwarmRunner(ctx, SwarmRunnerOptions{
		RepoRoot:    tmpDir,
		TokenBudget: 9000,
		MaxParallel: 0,
		Entrypoint:  "zqk do",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("DispatchSwarmRunner: %v", err)
	}
	if res.MaxParallel != DefaultMaxParallel || res.AllocatedBudgetPerWorker != 9000/DefaultMaxParallel {
		t.Errorf("unexpected swarm dispatch result: %+v", res)
	}
}
