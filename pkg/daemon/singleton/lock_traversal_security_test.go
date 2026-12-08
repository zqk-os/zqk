package singleton

import (
	"strings"
	"testing"
)

func TestAcquireDaemonLock_RejectsTraversalAndSeparatorDaemonNames(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name       string
		daemonName string
	}{
		{name: "parent traversal", daemonName: "../../../tmp/pwn"},
		{name: "forward slash", daemonName: "sub/daemon"},
		{name: "backslash", daemonName: `sub\daemon`},
		{name: "double dot", daemonName: ".."},
		{name: "single dot", daemonName: "."},
		{name: "embedded nul", daemonName: "daemon\x00evil"},
		{name: "newline control char", daemonName: "daemon\nevil"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lock, err := AcquireDaemonLock(root, tc.daemonName)
			if lock != nil {
				_ = lock.Release()
				t.Fatalf("expected nil lock for %q", tc.daemonName)
			}
			if err == nil || !strings.Contains(err.Error(), "invalid daemon name") {
				t.Fatalf("expected invalid daemon name error for %q, got %v", tc.daemonName, err)
			}
		})
	}
}
