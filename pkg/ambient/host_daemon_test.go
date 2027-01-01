package ambient

import "testing"

func TestHostDaemonEnabled_falseInGoTest(t *testing.T) {
	if HostDaemonEnabled(t.TempDir()) {
		t.Fatal("ambient host daemon must stay disabled inside go test")
	}
	if HostDaemonEnabled("") {
		t.Fatal("empty root must be disabled")
	}
}

func TestHostDaemonEnabled_HelperBranches(t *testing.T) {
	root := t.TempDir()
	if hostDaemonEnabled("", false, "/usr/local/bin/zqk") {
		t.Fatal("expected empty root to return false")
	}
	if hostDaemonEnabled(root, true, "/usr/local/bin/zqk") {
		t.Fatal("expected inTest=true to return false")
	}
	if hostDaemonEnabled(root, false, "/tmp/go-build/ambient.test") {
		t.Fatal("expected go test binary path to return false")
	}
	if !hostDaemonEnabled(root, false, "/usr/local/bin/zqk") {
		t.Fatal("expected non-test binary with valid root to return true")
	}
	if !hostDaemonEnabled(root, false, "") {
		t.Fatal("expected empty executable path with non-test env to return true")
	}
}
