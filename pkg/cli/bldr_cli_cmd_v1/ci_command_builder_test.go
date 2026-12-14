package bldr_cli_cmd_v1

import "testing"

func TestNewCiCommandBuilder(t *testing.T) {
	t.Parallel()
	cmd := NewCiCommandBuilder()
	if cmd == nil || cmd.Use != "ci" {
		t.Fatalf("NewCiCommandBuilder Use=%v", cmd)
	}
}

func TestNewCiReleasePreflightCommandBuilder(t *testing.T) {
	t.Parallel()
	cmd := NewCiReleasePreflightCommandBuilder()
	if cmd == nil || cmd.Use != "release-preflight" {
		t.Fatalf("NewCiReleasePreflightCommandBuilder Use=%v", cmd)
	}
	for _, flagName := range []string{"version", "repo-root", "skip-git", "allow-untracked-runtime", "check-all", "check-docs-parity", "docs-portal-root", "website-root", "homebrew-formula", "check-eval-parity", "eval-dir", "eval-report", "format"} {
		if cmd.Flags().Lookup(flagName) == nil {
			t.Fatalf("expected flag %q on release-preflight command", flagName)
		}
	}
}

func TestNewCiReleaseNotesCommandBuilder(t *testing.T) {
	t.Parallel()
	cmd := NewCiReleaseNotesCommandBuilder()
	if cmd == nil || cmd.Use != "release-notes" {
		t.Fatalf("NewCiReleaseNotesCommandBuilder Use=%v", cmd)
	}
	for _, flagName := range []string{"version", "from", "to", "date", "output", "dry-run", "force", "strip-internal-ids", "repo-root", "format"} {
		if cmd.Flags().Lookup(flagName) == nil {
			t.Fatalf("expected flag %q on release-notes command", flagName)
		}
	}
}
