package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func cov85InitExecute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewInitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestCov85Init_ConfigureInitFlags_FreshCommand(t *testing.T) {
	cmd := &cobra.Command{Use: "init"}
	configureInitFlags(cmd)
	for _, name := range []string{"lite", "rules-only", cli.FlagDryRun, "seed", "on-conflict"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("configureInitFlags did not register --%s", name)
		}
	}
	if got := cmd.Flags().Lookup("on-conflict").DefValue; got != string(storage.ConflictPolicyOverwrite) {
		t.Errorf("--on-conflict default = %q, want overwrite", got)
	}
}

func TestCov85Init_InitCommand_RejectsInvalidInputs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		nested  bool
		wantErr string
	}{
		{name: "nested cwd root", args: []string{}, nested: true, wantErr: "cannot initialize project"},
		{name: "dry-run nested cwd root", args: []string{"--dry-run"}, nested: true, wantErr: "cannot initialize project"},
		{name: "bad conflict policy", args: []string{"--dry-run", "--seed", "house.csnap", "--on-conflict", "cov85-bogus"}, wantErr: "invalid conflict policy"},
		{name: "missing seed", args: []string{"--dry-run", "--seed", "missing.csnap"}, wantErr: "does not exist"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := cov85InitUnboundRoots(t)
			if tc.nested {
				cov85InitMkdir(t, filepath.Join(cwd, "child", paths.ProjectDataDir))
			}
			out, err := cov85InitExecute(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("init %v = %v, want %q\n%s", tc.args, err, tc.wantErr, out)
			}
			if fileutil.Exists(filepath.Join(cwd, paths.ConfigDir, paths.ZqkConfigFileName)) {
				t.Fatal("rejected init wrote project config")
			}
		})
	}
}

func TestCov85Init_RulesOnly_SecondRunSkipsExistingRules(t *testing.T) {
	cwd := cov85InitUnboundRoots(t)
	cov85InitMkdir(t, filepath.Join(cwd, paths.ProjectDataDir))
	if out, err := cov85InitExecute(t, "--rules-only"); err != nil || !strings.Contains(out, "Wrote") {
		t.Fatalf("first --rules-only = %v, want rules written\n%s", err, out)
	}
	out, err := cov85InitExecute(t, "--rules-only")
	if err != nil || !strings.Contains(out, "Skipped") {
		t.Fatalf("second --rules-only = %v, want existing rules skipped\n%s", err, out)
	}
}

func TestCov85Init_UpdateGitignore_ReadErrorAndMissingNewline(t *testing.T) {
	root := t.TempDir()
	dirPath := filepath.Join(root, "ignore-dir")
	cov85InitMkdir(t, dirPath)
	if err := updateGitignore(dirPath); err == nil {
		t.Fatal("updateGitignore on a directory succeeded, want read error")
	}

	path := filepath.Join(root, ".gitignore")
	cov85InitWriteFile(t, path, "node_modules/")
	if err := updateGitignore(path); err != nil {
		t.Fatalf("updateGitignore: %v", err)
	}
	if got := cov85InitReadFile(t, path); !strings.HasPrefix(got, "node_modules/\n\n# ZQK Runtime") {
		t.Fatalf(".gitignore = %q, want user entry terminated before the ZQK block", got)
	}
}

func TestCov85Init_ProjectScaffoldWriters_Errors(t *testing.T) {
	root := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName), "project: {}\n")
	err := writeProjectConfigFiles(filepath.Join(root, paths.ProjectDataDir), "cov85", "standard", false)
	if err == nil || !strings.Contains(err.Error(), "config file already exists") {
		t.Fatalf("writeProjectConfigFiles over existing config = %v, want exists error", err)
	}

	fileBase := filepath.Join(root, "file-base")
	cov85InitWriteFile(t, fileBase, "not a directory")
	if err := createDirectoryWithSubdirs(fileBase, nil); err == nil {
		t.Error("createDirectoryWithSubdirs on a file succeeded, want error")
	}
	if err := createProjectDataDir(fileBase, false); err == nil {
		t.Error("createProjectDataDir on a file succeeded, want error")
	}

	okBase := filepath.Join(root, "ok-base")
	cov85InitWriteFile(t, filepath.Join(okBase, "blocked"), "not a directory")
	if err := createDirectoryWithSubdirs(okBase, []string{filepath.Join(okBase, "blocked", "child")}); err == nil {
		t.Error("createDirectoryWithSubdirs under a file subdir succeeded, want error")
	}

	mcpData := filepath.Join(root, "mcp-data")
	cov85InitWriteFile(t, filepath.Join(mcpData, paths.MCPDir), "not a directory")
	if err := writeMCPConfigFile(mcpData, false); err == nil {
		t.Error("writeMCPConfigFile under a file mcp dir succeeded, want error")
	}
}
