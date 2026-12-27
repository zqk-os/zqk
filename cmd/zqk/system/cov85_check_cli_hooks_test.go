package system

import (
	"bytes"
	stdcontext "context"
	"path/filepath"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/clihooks"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCov85CheckCliHooks_SetTrayBindsDefaultEntryAndPrintsIt(t *testing.T) {
	root := t.TempDir()
	cmd, out := newSystemWave2CmdOut(t, root, "json", nil)
	ctx := cli.ContextForProjectRoot(root)

	if err := runCliHooks(cmd, ctx, []string{"set-tray", clihooks.HookPostCommitScanTests, "scheduler-activity"}); err != nil {
		t.Fatalf("set-tray scheduler-activity: %v", err)
	}
	if !strings.Contains(out.String(), "scheduler-activity") {
		t.Fatalf("set-tray output missing tray entry: %q", out.String())
	}

	prof := clihooks.NewProfile(root)
	if err := prof.Load(); err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if got := prof.Get(clihooks.HookPostCommitScanTests).TrayEntry; got != "scheduler-activity" {
		t.Fatalf("persisted tray entry = %q, want scheduler-activity", got)
	}

	out.Reset()
	if err := runCliHooks(cmd, ctx, []string{"print-tray-entry", clihooks.HookPostCommitScanTests}); err != nil {
		t.Fatalf("print-tray-entry: %v", err)
	}
	if strings.TrimSpace(out.String()) != "scheduler-activity" {
		t.Fatalf("print-tray-entry output = %q", out.String())
	}
}

func TestCov85CheckCliHooks_MutationsRequireWritePermission(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.MCPAccountID().Key, "ACC-COV85-VIEWER")
	t.Setenv(zqkenv.MCPPermissions().Key, "read:*")
	cmd := newSystemWave2CmdOnly(t, root, "json", nil)
	ctx := cli.ContextForProjectRoot(root)

	for _, args := range [][]string{
		{"enable", clihooks.HookPostCommitScanTests},
		{"disable", clihooks.HookPostCommitScanTests},
		{"set-tray", clihooks.HookPostCommitScanTests, "--clear"},
	} {
		err := runCliHooks(cmd, ctx, args)
		if err == nil || !strings.Contains(err.Error(), "insufficient permissions") {
			t.Fatalf("cli-hooks %v: want insufficient permissions, got %v", args, err)
		}
	}
	if fileutil.Exists(datacell.CLIHookProfilePath(root)) {
		t.Fatal("denied mutation must not write the hook profile")
	}
}

func TestCov85CheckCliHooks_UnknownHookMutationAndCorruptProfile(t *testing.T) {
	root := t.TempDir()
	cmd := newSystemWave2CmdOnly(t, root, "json", nil)
	ctx := cli.ContextForProjectRoot(root)

	if err := runCliHooks(cmd, ctx, []string{"enable", "no_such_hook"}); err == nil {
		t.Fatal("enable of unknown hook should fail")
	}
	if err := runCliHooks(cmd, ctx, []string{"set-tray", "no_such_hook", "--clear"}); err == nil {
		t.Fatal("set-tray of unknown hook should fail")
	}

	profilePath := datacell.CLIHookProfilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(profilePath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir profile dir: %v", err)
	}
	if err := fileutil.WriteFile(profilePath, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write corrupt profile: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"list"}); err == nil || !strings.Contains(err.Error(), "parse cli hook profile") {
		t.Fatalf("corrupt profile: want parse error, got %v", err)
	}
}

func TestCov85CheckCliHooks_CommandRunsMachineSubcommandsSynchronously(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir project data dir: %v", err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

	cmd := NewCliHooksCmd()
	var out bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(stdcontext.Background(), &out))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"print-tray-entry", clihooks.HookAgentSearchInterceptor})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("cli-hooks print-tray-entry: %v (out=%q)", err, out.String())
	}
	if out.String() != "\n" {
		t.Fatalf("print-tray-entry for an unbound hook should print one newline, got %q", out.String())
	}

	cmd = NewCliHooksCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"is-enabled", "no_such_hook"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown cli hook") {
		t.Fatalf("is-enabled unknown hook: want unknown cli hook error, got %v", err)
	}
}
