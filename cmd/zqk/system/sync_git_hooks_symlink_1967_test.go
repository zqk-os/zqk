package system

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSyncGitHooks_ReplacesSymlinkWithoutOverwritingTarget_Issue1967(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)

	templatesDir := filepath.Join(projectRoot, "tools", "git-hooks")
	hooksDir := filepath.Join(projectRoot, ".git", "hooks")
	if err := fileutil.MkdirAll(templatesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir templates: %v", err)
	}
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}

	templateBody := "#!/bin/sh\necho synced-pre-push\n"
	if err := fileutil.WriteFile(filepath.Join(templatesDir, "pre-push"), []byte(templateBody), paths.DirPerm755); err != nil {
		t.Fatalf("write template: %v", err)
	}

	// Exact #1967 repro: .git/hooks/pre-push is a symlink to a sensitive outside file.
	outsideFile := filepath.Join(outsideDir, "sensitive.txt")
	outsideOriginal := "DO NOT OVERWRITE OUTSIDE FILE\n"
	if err := fileutil.WriteFile(outsideFile, []byte(outsideOriginal), paths.FilePerm600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	installedHook := filepath.Join(hooksDir, "pre-push")
	if err := fileutil.Symlink(outsideFile, installedHook); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Dry-run must flag the symlink as out of sync without touching the outside file.
	dryCmd := NewSyncGitHooksCmd()
	var dryOut bytes.Buffer
	dryCmd.SetOut(&dryOut)
	dryCmd.SetErr(&dryOut)
	_ = dryCmd.Flags().Set("dry-run", "true")
	_ = dryCmd.Flags().Set("source", templatesDir)
	_ = dryCmd.Flags().Set("target", hooksDir)
	if err := dryCmd.RunE(dryCmd, nil); err == nil {
		t.Fatalf("expected dry-run error for symlinked hook, got nil (out=%s)", dryOut.String())
	}
	if !strings.Contains(dryOut.String(), "symlink") {
		t.Fatalf("expected dry-run output to mention symlink, got: %s", dryOut.String())
	}

	// Apply sync: must replace the symlink itself with a regular executable file and leave outsideFile untouched.
	cmd := NewSyncGitHooksCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	_ = cmd.Flags().Set("source", templatesDir)
	_ = cmd.Flags().Set("target", hooksDir)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("sync-git-hooks failed: %v (out=%s)", err, out.String())
	}

	// 1. Outside file content and permissions must be 100% unchanged.
	gotOutside, err := fileutil.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("read outside file: %v", err)
	}
	if string(gotOutside) != outsideOriginal {
		t.Fatalf("outside file was overwritten! got=%q want=%q", string(gotOutside), outsideOriginal)
	}
	outsideInfo, err := fileutil.Lstat(outsideFile)
	if err != nil {
		t.Fatalf("lstat outside file: %v", err)
	}
	if outsideInfo.Mode().Perm()&ownerExecuteBit != 0 {
		t.Fatalf("outside file mode was modified to executable: %v", outsideInfo.Mode())
	}

	// 2. Installed hook must be a regular executable file, NOT a symlink.
	hookInfo, err := fileutil.Lstat(installedHook)
	if err != nil {
		t.Fatalf("lstat installed hook: %v", err)
	}
	if hookInfo.Mode()&fs.ModeSymlink != 0 {
		t.Fatal("expected installed hook to be a regular file, still a symlink")
	}
	if hookInfo.Mode().Perm()&ownerExecuteBit == 0 {
		t.Fatalf("expected installed hook to be executable, got mode %v", hookInfo.Mode())
	}
	gotHook, err := fileutil.ReadFile(installedHook)
	if err != nil {
		t.Fatalf("read installed hook: %v", err)
	}
	if string(gotHook) != templateBody {
		t.Fatalf("unexpected installed hook content: got=%q want=%q", string(gotHook), templateBody)
	}
}

func TestSyncGitHooks_ReplacesDanglingAndMatchingSymlinks_Issue1967(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)

	templatesDir := filepath.Join(projectRoot, "tools", "git-hooks")
	hooksDir := filepath.Join(projectRoot, ".git", "hooks")
	if err := fileutil.MkdirAll(templatesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir templates: %v", err)
	}
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}

	body := "#!/bin/sh\necho hook\n"
	if err := fileutil.WriteFile(filepath.Join(templatesDir, "pre-push"), []byte(body), paths.DirPerm755); err != nil {
		t.Fatalf("write pre-push template: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(templatesDir, "commit-msg"), []byte(body), paths.DirPerm755); err != nil {
		t.Fatalf("write commit-msg template: %v", err)
	}

	// Case A: dangling symlink must not create the outside target file.
	danglingTarget := filepath.Join(outsideDir, "must-not-be-created.txt")
	if err := fileutil.Symlink(danglingTarget, filepath.Join(hooksDir, "pre-push")); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}

	// Case B: symlink whose target has identical content but non-executable mode must not chmod outside target.
	matchingOutside := filepath.Join(outsideDir, "matching.txt")
	if err := fileutil.WriteFile(matchingOutside, []byte(body), paths.FilePerm600); err != nil {
		t.Fatalf("write matching outside: %v", err)
	}
	if err := fileutil.Symlink(matchingOutside, filepath.Join(hooksDir, "commit-msg")); err != nil {
		t.Fatalf("symlink matching: %v", err)
	}

	cmd := NewSyncGitHooksCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	_ = cmd.Flags().Set("source", templatesDir)
	_ = cmd.Flags().Set("target", hooksDir)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("sync-git-hooks failed: %v (out=%s)", err, out.String())
	}

	if _, err := fileutil.Lstat(danglingTarget); !fileutil.IsNotExist(err) {
		t.Fatalf("dangling symlink target should not have been created, lstat err=%v", err)
	}
	matchInfo, err := fileutil.Lstat(matchingOutside)
	if err != nil {
		t.Fatalf("lstat matchingOutside: %v", err)
	}
	if matchInfo.Mode().Perm()&ownerExecuteBit != 0 {
		t.Fatalf("matching outside file should not have been chmodded executable: %v", matchInfo.Mode())
	}
	for _, name := range []string{"pre-push", "commit-msg"} {
		info, err := fileutil.Lstat(filepath.Join(hooksDir, name))
		if err != nil {
			t.Fatalf("lstat %s: %v", name, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			t.Fatalf("%s is still a symlink", name)
		}
	}
}

func TestEnsureGitHooks_ReplacesSymlinkWithoutOverwritingTarget_Issue1967(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()

	hooksDir := filepath.Join(projectRoot, ".git", "hooks")
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}

	outsideFile := filepath.Join(outsideDir, "protected.txt")
	outsideOriginal := "KEEP ME INTACT\n"
	if err := fileutil.WriteFile(outsideFile, []byte(outsideOriginal), paths.FilePerm600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	installedHook := filepath.Join(hooksDir, "pre-push")
	if err := fileutil.Symlink(outsideFile, installedHook); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if err := EnsureGitHooks(projectRoot, nil); err != nil {
		t.Fatalf("EnsureGitHooks failed: %v", err)
	}

	gotOutside, err := fileutil.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("read outside file: %v", err)
	}
	if string(gotOutside) != outsideOriginal {
		t.Fatalf("EnsureGitHooks overwrote outside file! got=%q want=%q", string(gotOutside), outsideOriginal)
	}
	info, err := fileutil.Lstat(installedHook)
	if err != nil {
		t.Fatalf("lstat installed hook: %v", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		t.Fatal("EnsureGitHooks left installed hook as a symlink")
	}
}
