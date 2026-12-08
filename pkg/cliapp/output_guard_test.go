package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateOutputPath_Issue1972_SecurityBoundaries(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)

	// Prepare realistic protected targets and symlinks inside projectRoot.
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, ".git", "hooks"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(projectRoot, ".git", "hooks", "pre-commit"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, "bin"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(projectRoot, "bin", "zqk"), []byte("binary"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process", "goal"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, ".claude"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, "scripts"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	execScript := filepath.Join(projectRoot, "scripts", "run.sh")
	if err := fileutil.WriteFile(execScript, []byte("#!/bin/sh\necho hi\n"), 0755); err != nil {
		t.Fatal(err)
	}

	outsideVictim := filepath.Join(outsideDir, "victim.json")
	if err := fileutil.WriteFile(outsideVictim, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	symlinkFile := filepath.Join(projectRoot, "l.json")
	if err := fileutil.Symlink(outsideVictim, symlinkFile); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(projectRoot, "linkdir")
	if err := fileutil.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		target      string
		force       bool
		wantErr     bool
		errContains string
	}{
		{
			name:        "rejects .git/hooks/pre-commit",
			target:      filepath.Join(projectRoot, ".git", "hooks", "pre-commit"),
			wantErr:     true,
			errContains: "access denied",
		},
		{
			name:        "rejects .git/hooks/pre-commit even with --force",
			target:      filepath.Join(projectRoot, ".git", "hooks", "pre-commit"),
			force:       true,
			wantErr:     true,
			errContains: "protected path",
		},
		{
			name:        "rejects case-variant .GIT/config",
			target:      filepath.Join(projectRoot, ".GIT", "config"),
			wantErr:     true,
			errContains: "protected path",
		},
		{
			name:        "rejects bin/zqk even with --force",
			target:      filepath.Join(projectRoot, "bin", "zqk"),
			force:       true,
			wantErr:     true,
			errContains: "protected path",
		},
		{
			name:        "rejects .zqk/process file",
			target:      filepath.Join(projectRoot, ".zqk", "process", "goal", "foo.yaml"),
			wantErr:     true,
			errContains: "protected path",
		},
		{
			name:        "rejects .claude file",
			target:      filepath.Join(projectRoot, ".claude", "settings.json"),
			wantErr:     true,
			errContains: "protected path",
		},
		{
			name:        "rejects symlink file pointing outside project",
			target:      symlinkFile,
			force:       true,
			wantErr:     true,
			errContains: "symlink",
		},
		{
			name:        "rejects path through symlinked parent directory escaping project",
			target:      filepath.Join(symlinkDir, "escaped.json"),
			wantErr:     true,
			errContains: "escapes project root",
		},
		{
			name:        "rejects parent traversal outside project",
			target:      filepath.Join(projectRoot, "..", "escape.json"),
			wantErr:     true,
			errContains: "escapes project root",
		},
		{
			name:        "rejects absolute outside path",
			target:      filepath.Join(outsideDir, "abs.json"),
			wantErr:     true,
			errContains: "escapes project root",
		},
		{
			name:        "rejects existing executable without --force",
			target:      execScript,
			force:       false,
			wantErr:     true,
			errContains: "executable file",
		},
		{
			name:    "allows existing executable in unprotected dir with --force",
			target:  execScript,
			force:   true,
			wantErr: false,
		},
		{
			name:    "allows normal in-project report path",
			target:  filepath.Join(projectRoot, "reports", "export.json"),
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateOutputPath(tc.target, tc.force)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q (force=%v), got nil", tc.target, tc.force)
				}
				if tc.errContains != "" && !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.errContains)) {
					t.Fatalf("expected error containing %q, got: %v", tc.errContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error for %q (force=%v), got: %v", tc.target, tc.force, err)
			}
		})
	}

	// Verify outside victim was never modified.
	gotVictim, err := fileutil.ReadFile(outsideVictim)
	if err != nil || string(gotVictim) != "original" {
		t.Fatalf("outside victim file was modified: %q, err=%v", string(gotVictim), err)
	}

	// Verify WriteSafeOutputFile honors --force flag on cobra.Command.
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("force", false, "")
	if err := WriteSafeOutputFile(cmd, execScript, []byte("overwritten"), paths.FilePerm600); err == nil {
		t.Fatalf("expected WriteSafeOutputFile without --force to refuse executable overwrite")
	}
	if err := cmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	if err := WriteSafeOutputFile(cmd, execScript, []byte("overwritten"), paths.FilePerm600); err != nil {
		t.Fatalf("expected WriteSafeOutputFile with --force to succeed, got: %v", err)
	}
}
