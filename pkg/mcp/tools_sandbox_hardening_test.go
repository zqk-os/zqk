package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newHardeningTestServer(t *testing.T) (*Server, string, string, string) {
	t.Helper()
	projRoot := t.TempDir()
	outsideDir := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	if err := fileutil.WriteSecureFile(filepath.Join(projRoot, "README.md"), []byte("hello project\na > b\n")); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	subDir := filepath.Join(projRoot, "sub")
	if err := fileutil.EnsureDir(subDir); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(subDir, "hello.txt"), []byte("inside sub\n")); err != nil {
		t.Fatalf("write sub/hello.txt: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(outsideDir, "secret.txt"), []byte("top secret\n")); err != nil {
		t.Fatalf("write outside secret.txt: %v", err)
	}

	server := NewServer()
	server.SetProjectRoot(projRoot)
	return server, projRoot, outsideDir, fakeHome
}

func TestBashSandboxHardening_Vector1_GitConfigAndAlias(t *testing.T) {
	server, _, outsideDir, _ := newHardeningTestServer(t)
	ctx := context.Background()
	pwnedPath := filepath.Join(outsideDir, "PWNED")

	cases := []struct {
		name    string
		cmd     string
		wantSub string
	}{
		{
			name:    "git_c_alias_exec",
			cmd:     "git -c alias.zz='!touch " + pwnedPath + "' zz",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_c_attached_alias",
			cmd:     "git -calias.zz='!touch " + pwnedPath + "' zz",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_c_after_no_pager",
			cmd:     "git --no-pager -c core.sshCommand=id status",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_config_env_eq",
			cmd:     "git --config-env=alias.zz=EVIL zz",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_config_env_sep",
			cmd:     "git --config-env alias.zz=EVIL zz",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_exec_path",
			cmd:     "git --exec-path=" + outsideDir + " status",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_C_outside_abs",
			cmd:     "git -C " + outsideDir + " status",
			wantSub: "escapes project root",
		},
		{
			name:    "git_C_attached_outside",
			cmd:     "git -C" + outsideDir + " status",
			wantSub: "escapes project root",
		},
		{
			name:    "git_C_parent_traversal",
			cmd:     "git -C .. status",
			wantSub: "escapes project root",
		},
		{
			name:    "git_env_parameters_override",
			cmd:     "GIT_CONFIG_PARAMETERS=\"'alias.zz=!touch " + pwnedPath + "'\" git zz",
			wantSub: "ALLOWLIST DENY",
		},
		{
			name:    "git_env_global_override",
			cmd:     "GIT_CONFIG_GLOBAL=" + filepath.Join(outsideDir, "evil.cfg") + " git status",
			wantSub: "ALLOWLIST DENY",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := server.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: tc.cmd})
			if err == nil {
				t.Fatalf("expected error for %q, got nil", tc.cmd)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
			if _, statErr := fileutil.Stat(pwnedPath); statErr == nil {
				t.Fatalf("command %q unexpectedly created %s", tc.cmd, pwnedPath)
			}
		})
	}
}

func TestBashSandboxHardening_SandboxedBashEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"GIT_CONFIG_GLOBAL=/tmp/custom.gitconfig",
		"GIT_CONFIG_SYSTEM=/tmp/system.gitconfig",
		"GIT_CONFIG_NOSYSTEM=0",
	}
	got := sandboxedBashEnv(base)
	wantEntries := map[string]bool{
		"GIT_CONFIG_GLOBAL=" + os.DevNull: false,
		"GIT_CONFIG_SYSTEM=" + os.DevNull: false,
		"GIT_CONFIG_NOSYSTEM=1":           false,
	}
	for _, entry := range got {
		if entry == "GIT_CONFIG_GLOBAL=/tmp/custom.gitconfig" ||
			entry == "GIT_CONFIG_SYSTEM=/tmp/system.gitconfig" ||
			entry == "GIT_CONFIG_NOSYSTEM=0" {
			t.Errorf("stale git config env entry was not stripped: %s", entry)
		}
		if _, ok := wantEntries[entry]; ok {
			wantEntries[entry] = true
		}
	}
	for k, seen := range wantEntries {
		if !seen {
			t.Errorf("missing expected defense-in-depth env var %q", k)
		}
	}
}

func TestBashSandboxHardening_Vector2_ShellRedirections(t *testing.T) {
	server, _, outsideDir, _ := newHardeningTestServer(t)
	ctx := context.Background()
	pwnedPath := filepath.Join(outsideDir, "REDIR_PWNED")

	deniedCmds := []string{
		"echo x > " + pwnedPath,
		"cat README.md >> " + pwnedPath,
		"echo x >| out.txt",
		"cat < README.md",
		"cat << EOF",
		"cat <<< hi",
		"cat <> README.md",
		"echo x 1> out.txt",
		"echo x 2> err.txt",
		"echo x &> out.txt",
		"echo x &>> out.txt",
		"cat README.md 2>&1",
		"cat 0<&3",
	}

	for _, cmd := range deniedCmds {
		t.Run(cmd, func(t *testing.T) {
			_, err := server.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			if err == nil {
				t.Fatalf("expected redirection denial for %q, got nil", cmd)
			}
			if !strings.Contains(err.Error(), "shell redirection") {
				t.Errorf("error = %q, want substring %q", err.Error(), "shell redirection")
			}
			if _, statErr := fileutil.Stat(pwnedPath); statErr == nil {
				t.Fatalf("redirection command %q unexpectedly created %s", cmd, pwnedPath)
			}
		})
	}
}

func TestBashSandboxHardening_Vector3_GitGlobalConfigWrites(t *testing.T) {
	server, _, _, fakeHome := newHardeningTestServer(t)
	ctx := context.Background()
	gitconfigPath := filepath.Join(fakeHome, ".gitconfig")

	deniedCmds := []string{
		"git config --global core.sshCommand 'echo pwned'",
		"git config --global alias.zz '!id'",
		"git config --local alias.zz '!id'",
		"git config --list",
		"git --no-pager config --global user.name evil",
	}

	for _, cmd := range deniedCmds {
		t.Run(cmd, func(t *testing.T) {
			_, err := server.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			if err == nil {
				t.Fatalf("expected error for %q, got nil", cmd)
			}
			if !strings.Contains(err.Error(), "'git config'") {
				t.Errorf("error = %q, want substring %q", err.Error(), "'git config'")
			}
			if _, statErr := fileutil.Stat(gitconfigPath); statErr == nil {
				t.Fatalf("git config command %q unexpectedly wrote %s", cmd, gitconfigPath)
			}
		})
	}
}

func TestBashSandboxHardening_Vector4_OutOfRootPaths(t *testing.T) {
	server, projRoot, outsideDir, _ := newHardeningTestServer(t)
	ctx := context.Background()
	outsideFile := filepath.Join(outsideDir, "secret.txt")

	symlinkFile := filepath.Join(projRoot, "escape_link.txt")
	if err := os.Symlink(outsideFile, symlinkFile); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	symlinkDir := filepath.Join(projRoot, "escape_dir")
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	deniedCmds := []string{
		"cat " + outsideFile,
		"head -n 5 " + outsideFile,
		"ls /",
		"cat ../outside.txt",
		"cat sub/../../outside.txt",
		"cat ~/.gitconfig",
		"ls ~",
		"grep --file=" + outsideFile + " README.md",
		"cat escape_link.txt",
		"cat escape_dir/secret.txt",
		"cat escape_dir/nonexistent.txt",
	}

	for _, cmd := range deniedCmds {
		t.Run(cmd, func(t *testing.T) {
			_, err := server.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			if err == nil {
				t.Fatalf("expected project-root escape error for %q, got nil", cmd)
			}
			if !strings.Contains(err.Error(), "escapes project root") {
				t.Errorf("error = %q, want substring %q", err.Error(), "escapes project root")
			}
		})
	}

	t.Run("dir_arg_outside_root", func(t *testing.T) {
		_, err := server.handleAgentExecuteBashTool(ctx, map[string]any{
			objects.FieldKeyCommand: "pwd",
			"dir":                   outsideDir,
		})
		if err == nil {
			t.Fatalf("expected error for outside dir %q, got nil", outsideDir)
		}
		if !strings.Contains(err.Error(), "escapes project root") {
			t.Errorf("error = %q, want substring %q", err.Error(), "escapes project root")
		}
	})
}

func TestBashSandboxHardening_LegitimateInProjectCommandsAllowed(t *testing.T) {
	server, projRoot, _, _ := newHardeningTestServer(t)
	ctx := context.Background()

	execCases := []struct {
		cmd     string
		wantOut string
	}{
		{"cat README.md", "hello project"},
		{"ls sub", "hello.txt"},
		{"head -n 1 README.md", "hello project"},
		{"echo 'a > b'", "a > b"},
		{"grep 'a > b' README.md", "a > b"},
	}

	for _, tc := range execCases {
		t.Run(tc.cmd, func(t *testing.T) {
			res, err := server.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: tc.cmd})
			if err != nil {
				t.Fatalf("expected legitimate command %q to succeed, got error: %v", tc.cmd, err)
			}
			resStr, ok := res.(string)
			if !ok || !strings.Contains(resStr, tc.wantOut) {
				t.Errorf("result for %q = %q, want substring %q", tc.cmd, resStr, tc.wantOut)
			}
		})
	}

	// Static validation checks for build/vcs commands that do not need a full repo in tempDir.
	validationCases := []string{
		"git status",
		"git log -n 5",
		"git diff main..HEAD",
		"git grep -c hello README.md",
		"go test ./...",
		"go test ./pkg/mcp/...",
		"ls sub",
		"cat README.md",
	}
	for _, cmd := range validationCases {
		t.Run("validate_"+cmd, func(t *testing.T) {
			if err := checkSandboxAllowlist(cmd); err != nil {
				t.Fatalf("checkSandboxAllowlist(%q) unexpected error: %v", cmd, err)
			}
			if err := checkSandboxCommandPaths(cmd, projRoot, ""); err != nil {
				t.Fatalf("checkSandboxCommandPaths(%q) unexpected error: %v", cmd, err)
			}
		})
	}
}
