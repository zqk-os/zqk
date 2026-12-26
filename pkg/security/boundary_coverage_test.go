package security

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsPathUnderRoot_InvalidRelBoundary(t *testing.T) {
	t.Parallel()

	if isPathUnderRoot("/abs/base", "relative/candidate") {
		t.Fatal("expected mixed absolute/relative paths to return false")
	}
	if isPathUnderRoot("relative/base", "/abs/candidate") {
		t.Fatal("expected mixed relative/absolute paths to return false")
	}
	if !isPathUnderRoot("/abs/base", "/abs/base/child") {
		t.Fatal("expected child under base to return true")
	}
}

func TestSandbox_DanglingSymlinkContainmentBoundaries(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := fileutil.MkdirAll(realDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir realDir: %v", err)
	}
	realResolved, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatalf("eval symlinks realDir: %v", err)
	}

	// Alias symlink pointing to realDir ensures aliasRoot != realResolved on both darwin and linux.
	aliasRoot := filepath.Join(base, "alias")
	if err := fileutil.Symlink(realDir, aliasRoot); err != nil {
		t.Fatalf("symlink aliasRoot: %v", err)
	}

	sb := NewSandbox(aliasRoot)

	// 1. Dangling relative symlink pointing inside the sandbox root -> allowed.
	relInside := filepath.Join(aliasRoot, "dangling_rel_inside")
	if err := fileutil.Symlink("future_local.txt", relInside); err != nil {
		t.Fatalf("symlink relInside: %v", err)
	}
	if _, err := sb.ValidatePath(relInside); err != nil {
		t.Fatalf("expected internal dangling relative symlink to be allowed, got: %v", err)
	}

	// 2. Dangling symlink pointing directly to realResolved child -> hits matchesAnyRealRoot branch.
	realInside := filepath.Join(aliasRoot, "dangling_real_inside")
	if err := fileutil.Symlink(filepath.Join(realResolved, "future_real.txt"), realInside); err != nil {
		t.Fatalf("symlink realInside: %v", err)
	}
	if _, err := sb.ValidatePath(realInside); err != nil {
		t.Fatalf("expected dangling symlink targeting resolved root to be allowed, got: %v", err)
	}

	// 3. Dangling relative symlink escaping the sandbox root -> denied.
	relEscape := filepath.Join(aliasRoot, "dangling_rel_escape")
	if err := fileutil.Symlink("../../outside_missing.txt", relEscape); err != nil {
		t.Fatalf("symlink relEscape: %v", err)
	}
	if _, err := sb.ValidatePath(relEscape); !errors.Is(err, ErrSandboxPathDenied) {
		t.Fatalf("expected ErrSandboxPathDenied for escaping relative symlink, got: %v", err)
	}
}

func TestAuditPayload_IgnoredDirDanglingSymlinkAndRelFallback(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Ignored directory (.git) with a secret that must be skipped via filepath.SkipDir.
	gitDir := filepath.Join(root, ".git")
	if err := fileutil.MkdirAll(gitDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	secret := "AK" + "IA" + "1234567890ABCDEF"
	if err := fileutil.WriteFile(filepath.Join(gitDir, "config"), []byte(secret), paths.FilePerm644); err != nil {
		t.Fatalf("write .git/config: %v", err)
	}

	// Dangling symlink triggers fileutil.ReadFile error branch inside auditPayloadEntry without chmod.
	dangling := filepath.Join(root, "broken_link.go")
	if err := fileutil.Symlink(filepath.Join(root, "missing_target.go"), dangling); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}

	// Non-directory "scripts" file triggers !sInfo.IsDir() early return in checkScriptBudget.
	if err := fileutil.WriteFile(filepath.Join(root, "scripts"), []byte("not a dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write scripts file: %v", err)
	}

	rep, err := AuditPayload(root, DefaultAuditOptions())
	if err != nil {
		t.Fatalf("AuditPayload failed: %v", err)
	}
	if !rep.Passed {
		t.Fatalf("expected clean payload with ignored .git and dangling link to pass, got violations: %+v", rep.Violations)
	}

	// Exercise filepath.Rel error fallback in auditPayloadEntry directly.
	sampleDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(sampleDir, "sample.txt"), []byte("clean"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample.txt: %v", err)
	}
	entries, err := fileutil.ReadDir(sampleDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ReadDir sampleDir: entries=%d err=%v", len(entries), err)
	}
	directRep := &AuditReport{}
	if err := auditPayloadEntry("/abs/root", "rel/sample.txt", entries[0], DefaultAuditOptions(), directRep); err != nil {
		t.Fatalf("auditPayloadEntry rel fallback failed: %v", err)
	}
	if directRep.ScannedFiles != 1 {
		t.Fatalf("expected 1 scanned file, got %d", directRep.ScannedFiles)
	}
}

func TestAuditStaticVulnerabilities_NilContextAndStatFallback(t *testing.T) {
	// Scenario 1: nil context defaults to context.Background() and returns Executed=false when binary missing.
	isolatedHome := t.TempDir()
	t.Setenv("HOME", isolatedHome)
	t.Setenv("PATH", isolatedHome)

	var nilCtx context.Context
	res, err := AuditStaticVulnerabilities(nilCtx, isolatedHome, "./...")
	if err != nil {
		t.Fatalf("expected nil error with nil ctx and missing binary, got: %v", err)
	}
	if res == nil || res.Executed {
		t.Fatalf("expected Executed=false when binary missing, got: %+v", res)
	}

	// Scenario 2: non-executable ~/go/bin/govulncheck misses exec.LookPath and hits fileutil.Stat fallback.
	goBinDir := filepath.Join(isolatedHome, "go", "bin")
	if err := fileutil.MkdirAll(goBinDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir go/bin: %v", err)
	}
	nonExecBin := filepath.Join(goBinDir, "govulncheck")
	if err := fileutil.WriteFile(nonExecBin, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write non-exec govulncheck: %v", err)
	}

	resStat, errStat := AuditStaticVulnerabilities(context.Background(), isolatedHome, "./...")
	if errStat == nil || !strings.Contains(errStat.Error(), "govulncheck failed") {
		t.Fatalf("expected govulncheck execution failure for non-executable binary, got res=%+v err=%v", resStat, errStat)
	}
	if resStat == nil || !resStat.Executed {
		t.Fatalf("expected Executed=true via fileutil.Stat fallback, got: %+v", resStat)
	}
}
