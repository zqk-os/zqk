package zqkenv

import (
	"os"
	"testing"
)

func TestPrivilegedWriterDaemonArgv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "stable object daemon", args: []string{"/tmp/zqk-stable", "object", "daemon"}, want: true},
		{name: "flags before group", args: []string{"zqk", "--verbose", "object", "daemon"}, want: true},
		{name: "object get", args: []string{"zqk", "object", "get", "BLI-1"}, want: false},
		{name: "empty", args: nil, want: false},
		{name: "daemon token only", args: []string{"zqk", "daemon"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := PrivilegedWriterDaemonArgv(tc.args); got != tc.want {
				t.Fatalf("PrivilegedWriterDaemonArgv(%v)=%v want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestPrivilegedWriterDaemonRole_ArgvWithoutEnv(t *testing.T) {
	t.Setenv(IsDaemon().Name(), "")
	setCommandArgs(t, []string{"zqk-stable", "object", "daemon"})
	if !PrivilegedWriterDaemonRole() {
		t.Fatal("expected role from argv when IS_DAEMON is unset")
	}
}

func TestPrivilegedWriterDaemonRole_Neither(t *testing.T) {
	t.Setenv(IsDaemon().Name(), "")
	setCommandArgs(t, []string{"zqk", "object", "update", "CRIT-1"})
	if PrivilegedWriterDaemonRole() {
		t.Fatal("expected no role for object update without IS_DAEMON")
	}
}

func TestPrivilegedWriterDaemonRole_EnvAloneDoesNotGrantRole(t *testing.T) {
	t.Setenv(IsDaemon().Name(), "1")
	setCommandArgs(t, []string{"zqk", "object", "update", "CRIT-1"})
	if PrivilegedWriterDaemonRole() {
		t.Fatal("IS_DAEMON=1 alone must NOT grant privileged writer role (F-SEC-002)")
	}
}

func TestPrivilegedWriterRequiredLaunchEnv(t *testing.T) {
	t.Parallel()
	env := PrivilegedWriterRequiredLaunchEnv()
	if env[IsDaemon().Name()] != enabledFlagValue {
		t.Fatalf("launch env must pin %s=1, got %#v", IsDaemon().Name(), env)
	}
}

func setCommandArgs(t *testing.T, args []string) {
	t.Helper()
	orig := os.Args
	os.Args = args
	t.Cleanup(func() { os.Args = orig })
}
