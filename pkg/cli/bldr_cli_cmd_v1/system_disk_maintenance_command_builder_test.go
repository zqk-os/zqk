package bldr_cli_cmd_v1

import (
	"bytes"
	"strings"
	"testing"
)

func TestSystemDiskMaintenanceCommandBuilder_FlagsAndArgs(t *testing.T) {
	cmd := NewSystemDiskMaintenanceCommandBuilder()
	var help bytes.Buffer
	cmd.SetOut(&help)
	if err := cmd.Help(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"disk_maintenance step", "system disk-maintenance --dry-run --ignore-threshold", "Exits 2 with an ALERT"} {
		if cmd.Name() != "disk-maintenance" || !strings.Contains(help.String(), want) {
			t.Errorf("help for %q missing %q:\n%s", cmd.Use, want, help.String())
		}
	}
	for name, def := range map[string]string{"dry-run": "false", "ignore-threshold": "false", "verbose-skips": "false", "only": "[]"} {
		f := cmd.Flags().Lookup(name)
		if f == nil || f.DefValue != def {
			t.Errorf("flag --%s: %+v, want default %q", name, f, def)
		}
	}
	if err := cmd.Args(cmd, []string{"extra"}); err == nil {
		t.Error("disk-maintenance takes no arguments")
	}
	if err := cmd.Args(cmd, nil); err != nil {
		t.Errorf("no arguments must be accepted: %v", err)
	}
}

func TestSystemLinkWorktreeCommandBuilder_FlagsAndArgs(t *testing.T) {
	cmd := NewSystemLinkWorktreeCommandBuilder()
	if cmd.Name() != "link-worktree" || !strings.Contains(cmd.Use, "<path>") {
		t.Fatalf("unexpected use %q", cmd.Use)
	}
	if f := cmd.Flags().Lookup("task"); f == nil || f.DefValue != "" {
		t.Fatalf("--task flag: %+v", f)
	}
	for _, args := range [][]string{nil, {"a", "b"}} {
		if err := cmd.Args(cmd, args); err == nil {
			t.Errorf("link-worktree must take exactly one path, accepted %v", args)
		}
	}
	if err := cmd.Args(cmd, []string{"/tmp/wt"}); err != nil {
		t.Errorf("one path must be accepted: %v", err)
	}
}
