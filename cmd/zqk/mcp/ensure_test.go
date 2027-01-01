package mcp

import (
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestEnsureCommandWiresTCPFlag ensures mcp ensure exposes the expected flags.
func TestEnsureCommandWiresTCPFlag(t *testing.T) {
	cmd := NewEnsureCmd()
	f := cmd.Flags().Lookup("tcp")
	if f == nil {
		t.Fatal("expected --tcp flag on mcp ensure")
	}
	if f.DefValue != DefaultMCPDaemonTCP {
		t.Fatalf("expected --tcp default %s, got %q", DefaultMCPDaemonTCP, f.DefValue)
	}
	help := cmd.Long
	if !strings.Contains(help, "stable") {
		t.Fatalf("mcp ensure help should mention stable binary preference, got: %q", help)
	}
}

// TestResolveMCPDaemonBinPathPrefersZQKBinOverStable ensures mcp ensure honors ZQK_BIN
// over workshop stable when an explicit binary is set.
func TestResolveMCPDaemonBinPathPrefersZQKBinOverStable(t *testing.T) {
	tempRoot := t.TempDir()

	stablePath := paths.StableBinaryPath(tempRoot)
	if err := fileutil.EnsureDir(filepath.Dir(stablePath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteExecutableFile(stablePath, []byte("stable")); err != nil {
		t.Fatal(err)
	}
	repoBin := paths.RepoBinPath(tempRoot)
	if err := fileutil.EnsureDir(filepath.Dir(repoBin)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteExecutableFile(repoBin, []byte("repo")); err != nil {
		t.Fatal(err)
	}

	t.Setenv(zqkenv.Bin().Name(), repoBin)
	bin := resolveMCPDaemonBinPath(tempRoot)
	if bin != repoBin {
		t.Fatalf("ZQK_BIN override: got %q want %q", bin, repoBin)
	}

	if !strings.HasSuffix(stablePath, brand.ZqkStableName) {
		t.Fatalf("stable path suffix: %q", stablePath)
	}
}

// TestResolveMCPDaemonBinPathPrefersStableOverTip ensures workshop stable wins over tip bin/zqk.
func TestResolveMCPDaemonBinPathPrefersStableOverTip(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv(zqkenv.Bin().Name(), "")

	stablePath := paths.StableBinaryPath(tempRoot)
	if err := fileutil.EnsureDir(filepath.Dir(stablePath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteExecutableFile(stablePath, []byte("stable")); err != nil {
		t.Fatal(err)
	}
	repoBin := paths.RepoBinPath(tempRoot)
	if err := fileutil.EnsureDir(filepath.Dir(repoBin)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteExecutableFile(repoBin, []byte("tip")); err != nil {
		t.Fatal(err)
	}

	bin := resolveMCPDaemonBinPath(tempRoot)
	if bin != stablePath {
		t.Fatalf("stable preference: got %q want %q", bin, stablePath)
	}
}

// TestEnsureDoesNotMutateGlobalIDEConfigs verifies that `zqk mcp ensure` only
// refreshes project-local MCP configs and never writes user-global IDE configs (#1339).
func TestEnsureDoesNotMutateGlobalIDEConfigs(t *testing.T) {
	projectRoot := t.TempDir()
	testutil.RegisterMCPDaemonCleanup(t, projectRoot)
	fakeHome := testutil.IsolateHome(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	// Minimal .zqk directory so project root resolution succeeds.
	if err := fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}

	// Seed global IDE configs with sentinel content.
	sentinel := `{"mcpServers":{"other":{"command":"keep-me"}}}`
	globalFiles := []string{
		filepath.Join(fakeHome, ".cursor", "mcp.json"),
		filepath.Join(fakeHome, ".claude.json"),
		filepath.Join(fakeHome, ".gemini", "antigravity", "mcp_config.json"),
		filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json"),
	}
	for _, gf := range globalFiles {
		if err := fileutil.EnsureDir(filepath.Dir(gf)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteStandardFile(gf, []byte(sentinel)); err != nil {
			t.Fatal(err)
		}
	}

	// Start a dummy TCP listener so `mcp ensure` sees the daemon port as already listening
	// immediately after running AutoInstallProjectOnly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", ln.Addr().String()})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("mcp ensure failed: %v", err)
	}

	for _, gf := range globalFiles {
		got, readErr := fileutil.ReadFile(gf)
		if readErr != nil {
			t.Fatalf("read global config %s: %v", gf, readErr)
		}
		if string(got) != sentinel {
			t.Fatalf("mcp ensure mutated global IDE config %s:\ngot:  %s\nwant: %s", gf, string(got), sentinel)
		}
	}

	// Verify `mcp ensure` created .zqk/mcp/stdio.token (0600) and gitignored it.
	tok := mcppkg.ReadStdioToken(projectRoot)
	if len(tok) != 64 {
		t.Fatalf("expected mcp ensure to provision 64-char .zqk/mcp/stdio.token, got %q", tok)
	}
	if runtime.GOOS != "windows" {
		tokPath := filepath.Join(filepath.Dir(paths.MCPConfigPath(projectRoot)), "stdio.token")
		st, statErr := fileutil.Stat(tokPath)
		if statErr != nil {
			t.Fatalf("stat stdio.token: %v", statErr)
		}
		if st.Mode().Perm() != paths.FilePerm600 {
			t.Fatalf("stdio.token mode = %o, want %o", st.Mode().Perm(), paths.FilePerm600)
		}
	}
	gitignoreBytes, giErr := fileutil.ReadFile(filepath.Join(projectRoot, ".gitignore"))
	if giErr != nil {
		t.Fatalf("read .gitignore: %v", giErr)
	}
	if !strings.Contains(string(gitignoreBytes), ".zqk/mcp/stdio.token") {
		t.Fatalf("expected .zqk/mcp/stdio.token in .gitignore, got:\n%s", string(gitignoreBytes))
	}
}

func TestResolveMCPDaemonBinPath_SkipsForeignOSAndResolvesMultiHopSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix symlink test")
	}
	t.Run("skips foreign-OS repo bin and falls back to native executable", func(t *testing.T) {
		tempRoot := t.TempDir()
		t.Setenv(zqkenv.Bin().Name(), "")

		repoBin := paths.RepoBinPath(tempRoot)
		if err := fileutil.EnsureDir(filepath.Dir(repoBin)); err != nil {
			t.Fatal(err)
		}
		var foreignBytes []byte
		if runtime.GOOS == "darwin" {
			foreignBytes = []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}
		} else {
			foreignBytes = []byte{0xcf, 0xfa, 0xed, 0xfe, 7, 0, 0, 1}
		}
		if err := fileutil.WriteExecutableFile(repoBin, foreignBytes); err != nil {
			t.Fatal(err)
		}

		got := resolveMCPDaemonBinPath(tempRoot)
		if got == repoBin {
			t.Fatalf("resolveMCPDaemonBinPath must skip foreign-OS %q", repoBin)
		}
	})

	t.Run("resolves project bin symlink through ~/.zqk/bin -> ~/.zqk/<os>-<arch>/bin", func(t *testing.T) {
		tempRoot := t.TempDir()
		homeDir := t.TempDir()
		t.Setenv(zqkenv.Bin().Name(), "")

		osArchBinDir := filepath.Join(homeDir, ".zqk", runtime.GOOS+"-"+runtime.GOARCH, "bin")
		if err := fileutil.EnsureDir(osArchBinDir); err != nil {
			t.Fatal(err)
		}
		realBin := filepath.Join(osArchBinDir, brand.ExecutableName())
		if err := fileutil.WriteExecutableFile(realBin, []byte("#!/bin/sh\nexit 0\n")); err != nil {
			t.Fatal(err)
		}
		userBinLink := filepath.Join(homeDir, ".zqk", "bin")
		if err := fileutil.Symlink(osArchBinDir, userBinLink); err != nil {
			t.Fatal(err)
		}
		repoBin := paths.RepoBinPath(tempRoot)
		if err := fileutil.EnsureDir(filepath.Dir(repoBin)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Symlink(filepath.Join(userBinLink, brand.ExecutableName()), repoBin); err != nil {
			t.Fatal(err)
		}

		got := resolveMCPDaemonBinPath(tempRoot)
		if got != repoBin {
			t.Fatalf("resolveMCPDaemonBinPath = %q, want %q", got, repoBin)
		}
		if err := mcppkg.EnsureMCPIDERoleSymlinks(tempRoot, got); err != nil {
			t.Fatalf("EnsureMCPIDERoleSymlinks: %v", err)
		}
		resolvedRole, err := filepath.EvalSymlinks(mcppkg.MCPRoleBinPath(tempRoot, mcppkg.MCPRoleDaemon))
		if err != nil {
			t.Fatal(err)
		}
		wantReal, err := filepath.EvalSymlinks(realBin)
		if err != nil {
			t.Fatal(err)
		}
		if resolvedRole != wantReal {
			t.Fatalf("role symlink resolved to %q, want %q", resolvedRole, wantReal)
		}
	})
}
