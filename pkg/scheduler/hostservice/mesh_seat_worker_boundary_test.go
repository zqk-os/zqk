package hostservice

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMeshSeatWorker_LabelAndBinaryGuards(t *testing.T) {
	// sanitizeMeshSeatID
	if got := sanitizeMeshSeatID("   "); got != "seat" {
		t.Fatalf("expected 'seat' for empty seat id, got %q", got)
	}
	if got := sanitizeMeshSeatID("worker/1:alpha"); got != "worker_1_alpha" {
		t.Fatalf("expected sanitized seat id, got %q", got)
	}

	// IsLegacyMeshSeatWorkerLabel
	legacyLabel := LegacyMeshSeatWorkerUnitLabel("peer-1")
	if !IsLegacyMeshSeatWorkerLabel(legacyLabel) {
		t.Fatalf("expected %q to be legacy", legacyLabel)
	}
	rootScopedLabel := "com." + brand.ExecutableName() + ".mesh.seat-worker.0123456789abcdef.peer-1"
	if IsLegacyMeshSeatWorkerLabel(rootScopedLabel) {
		t.Fatalf("expected %q not to be legacy", rootScopedLabel)
	}
	if IsLegacyMeshSeatWorkerLabel("com.unrelated.unit") {
		t.Fatal("expected unrelated label not to be legacy")
	}

	// RefuseMeshSeatWorkerBinary
	if err := RefuseMeshSeatWorkerBinary("/opt/zqk", "bin/zqk"); err == nil {
		t.Fatal("expected error for relative binary path")
	}
	if err := RefuseMeshSeatWorkerBinary("/opt/zqk", "/usr/local/bin/zqk"); err == nil {
		t.Fatal("expected error for binary outside seated root")
	}
	if err := RefuseMeshSeatWorkerBinary("/opt/zqk", "/opt/zqk/bin/zqk"); err != nil {
		t.Fatalf("expected valid binary under seated root, got: %v", err)
	}

	// RefuseMeshSeatWorkerRoot
	for _, bad := range []string{"", ".", "/tmp/ATK-12345", filepath.Join(t.TempDir(), "nonexistent")} {
		if err := RefuseMeshSeatWorkerRoot(bad); err == nil {
			t.Errorf("expected RefuseMeshSeatWorkerRoot(%q) to fail", bad)
		}
	}
}

func TestPlistWorkingDirectory_Boundaries(t *testing.T) {
	dir := t.TempDir()
	// Missing file.
	if got := PlistWorkingDirectory(filepath.Join(dir, "missing.plist")); got != "" {
		t.Fatalf("expected empty string for missing plist, got %q", got)
	}

	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"no_key", `<plist><dict></dict></plist>`, ""},
		{"no_open_tag", `<key>WorkingDirectory</key>`, ""},
		{"no_close_tag", `<key>WorkingDirectory</key><string>/opt/zqk`, ""},
		{"valid", `<key>WorkingDirectory</key><string> /opt/zqk </string>`, "/opt/zqk"},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name+".plist")
		if err := fileutil.WriteFile(p, []byte(tc.content), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if got := PlistWorkingDirectory(p); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestShouldCleanupLegacyMeshLabel_Cases(t *testing.T) {
	legacy := LegacyMeshSeatWorkerUnitLabel("worker-1")
	if !ShouldCleanupLegacyMeshLabel(legacy, "") {
		t.Fatal("expected legacy seat-worker label to be cleanable")
	}

	rootScoped := "com." + brand.ExecutableName() + ".mesh.seat-worker.0123456789abcdef.worker-1"
	if ShouldCleanupLegacyMeshLabel(rootScoped, "") {
		t.Fatal("expected root-scoped label with empty hint not to be cleaned up")
	}
	if !ShouldCleanupLegacyMeshLabel(rootScoped, "/tmp/ATK-999") {
		t.Fatal("expected root-scoped label pointing to ATK temp dir to be cleanable")
	}

	nonWorkerMesh := "com." + brand.ExecutableName() + ".mesh.watchdog"
	if !ShouldCleanupLegacyMeshLabel(nonWorkerMesh, "") {
		t.Fatal("expected non-worker mesh label to be cleanable")
	}
	if ShouldCleanupLegacyMeshLabel("com.other.service", "") {
		t.Fatal("expected unrelated label not to be cleanable")
	}
}

func TestNewAdapterAndLiveSupervisorPID(t *testing.T) {
	if a := NewAdapter(); a == nil {
		t.Fatal("expected NewAdapter() to return non-nil adapter")
	}
	if got := liveSupervisorPID("   "); got != 0 {
		t.Fatalf("expected 0 for blank root, got %d", got)
	}
	root := t.TempDir()
	if got := liveSupervisorPID(root); got != 0 {
		t.Fatalf("expected 0 when PID file missing, got %d", got)
	}

	pidPath := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerPIDFile)
	if err := fileutil.MkdirAll(filepath.Dir(pidPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(pidPath, []byte("not-a-pid"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := liveSupervisorPID(root); got != 0 {
		t.Fatalf("expected 0 for invalid PID content, got %d", got)
	}
	if err := fileutil.WriteFile(pidPath, []byte("12345\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := liveSupervisorPID(root); got != 12345 {
		t.Fatalf("expected 12345, got %d", got)
	}
}

func TestEnsureAllServiceRoleSymlinks_ExternalAndRelink(t *testing.T) {
	if err := EnsureAllServiceRoleSymlinks(""); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	root := t.TempDir()
	extDir := t.TempDir()
	bin1 := filepath.Join(extDir, "bin1")
	bin2 := filepath.Join(extDir, "bin2")
	for _, p := range []string{bin1, bin2} {
		if err := fileutil.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	// External binary creates bin/<brand> symlink and all role symlinks.
	if err := EnsureAllServiceRoleSymlinks(root, bin1); err != nil {
		t.Fatalf("EnsureAllServiceRoleSymlinks(bin1) error: %v", err)
	}
	// Relinking to a different external binary updates the existing symlink.
	if err := EnsureAllServiceRoleSymlinks(root, bin2); err != nil {
		t.Fatalf("EnsureAllServiceRoleSymlinks(bin2) error: %v", err)
	}
	// Omitting targetBin uses existing bin/<brand>.
	if err := EnsureAllServiceRoleSymlinks(root); err != nil {
		t.Fatalf("EnsureAllServiceRoleSymlinks(auto) error: %v", err)
	}

	// Fresh root with no bin/<brand> falls back to running executable.
	freshRoot := t.TempDir()
	if err := EnsureAllServiceRoleSymlinks(freshRoot); err != nil {
		t.Fatalf("EnsureAllServiceRoleSymlinks(fresh fallback) error: %v", err)
	}
}
