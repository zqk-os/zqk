package automation

import "testing"

func TestDetectGitConfig_RejectsBlankAndFlagInjection(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "   ", "--global", "-f", "--file=/etc/passwd"} {
		if _, err := detectGitConfig(bad); err == nil {
			t.Errorf("detectGitConfig(%q) expected error, got nil", bad)
		}
	}
}
