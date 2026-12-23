package community

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunExportGate_CleanDir(t *testing.T) {
	tmp := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmp, "README.md"), []byte("# Community"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	res, err := RunExportGate(tmp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Passed {
		t.Errorf("expected clean pass, got violations: %+v", res.Violations)
	}
	if res.FilesAudited != 1 {
		t.Errorf("expected 1 file audited, got %d", res.FilesAudited)
	}
}

func TestRunExportGate_DetectsProhibitedPattern(t *testing.T) {
	tmp := t.TempDir()
	internalDir := filepath.Join(tmp, "scripts", "zqk-internal")
	if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(internalDir, "daemon.sh"), []byte("echo internal"), paths.DirPerm755); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	res, err := RunExportGate(tmp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatal("expected export gate to fail due to prohibited pattern")
	}
	if len(res.Violations) == 0 {
		t.Fatal("expected at least 1 violation")
	}
	found := false
	for _, v := range res.Violations {
		if v.Rule == "POL-OPENCORE-PROHIBITED-PATH" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected POL-OPENCORE-PROHIBITED-PATH violation, got: %+v", res.Violations)
	}
}

func TestRunExportGate_DetectsProhibitedExtension(t *testing.T) {
	tmp := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmp, "server.key"), []byte("SECRET"), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write key file: %v", err)
	}

	res, err := RunExportGate(tmp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatal("expected export gate to fail due to .key file")
	}
	if len(res.Violations) != 1 || res.Violations[0].Rule != "POL-OPENCORE-PROHIBITED-EXTENSION" {
		t.Fatalf("unexpected violations: %+v", res.Violations)
	}
}

func TestRunExportGate_IgnoresGitIgnoredDirectories(t *testing.T) {
	// Untracked gitignored paths do not trip prohibited patterns
	tmp := t.TempDir()

	// Initialize git repo in tmp
	cmd := testkit.ManagedCommand(t, t.Context(), "git", "init", tmp)
	if err := cmd.Run(); err != nil {
		t.Fatalf("git init failed: %v", err)
	}

	// Create .gitignore ignoring .cursor/
	if err := fileutil.WriteFile(filepath.Join(tmp, ".gitignore"), []byte(".cursor/\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write .gitignore: %v", err)
	}

	// Create ignored .cursor directory with a file
	cursorDir := filepath.Join(tmp, ".cursor")
	if err := fileutil.MkdirAll(cursorDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to mkdir .cursor: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cursorDir, "rules.json"), []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write .cursor/rules.json: %v", err)
	}

	// Also write a tracked normal file
	if err := fileutil.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write main.go: %v", err)
	}

	res, err := RunExportGate(tmp, nil)
	if err != nil {
		t.Fatalf("unexpected export gate error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected export gate to pass for gitignored .cursor, got violations: %+v", res.Violations)
	}
}

func TestLegacyDecommissionQuarantine(t *testing.T) {
	root := communityCheckoutRoot(t)
	legacyDir := filepath.Join(root, "scripts", "legacy-decommission")
	if !fileutil.Exists(legacyDir) {
		// Open-core community distribution intentionally quarantines scripts/legacy-decommission
		// outside the checkout. Verify that none of the legacy subdirectories leaked into scripts/.
		for _, sub := range []string{"maintenance", "migrators", "process-realignment"} {
			leaked := filepath.Join(root, "scripts", sub)
			if fileutil.Exists(leaked) {
				t.Errorf("quarantined legacy decommission directory leaked into open-core: %s", leaked)
			}
		}
		return
	}
	for _, sub := range []string{"maintenance", "migrators", "process-realignment", "README.md"} {
		p := filepath.Join(legacyDir, sub)
		if !fileutil.Exists(p) {
			t.Errorf("missing expected decommission path: %s", sub)
		}
	}
}
