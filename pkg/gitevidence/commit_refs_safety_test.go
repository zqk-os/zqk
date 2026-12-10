package gitevidence

import (
	"testing"
)

func TestGitEvidence_RejectsGitFlagInjectionTokens(t *testing.T) {
	t.Setenv("ZQK_TEST_BYPASS_GITEVIDENCE", "")

	tmp := t.TempDir()
	for _, bad := range []string{"--all", "-n", "--default=HEAD", "main\n--all", "bad ref"} {
		if err := ValidateBacklogCommitHashes(tmp, "BLI-1", "main", []string{bad}); err == nil {
			t.Errorf("expected error for unsafe commit hash %q", bad)
		}
		if err := ValidateBacklogCommitHashes(tmp, "BLI-1", bad, []string{"deadbeef"}); err == nil {
			t.Errorf("expected error for unsafe branchRef %q", bad)
		}
		if err := ValidateBranchAncestorOfTrunk(tmp, bad); err == nil {
			t.Errorf("expected error for unsafe branchName %q", bad)
		}
	}
}
