package sync

import "testing"

func TestParseSyncHooksOutputCountsTemplateDrift(t *testing.T) {
	for _, output := range []string{
		"⚠️  pre-commit template is older than this zqk version",
		"pre-commit template is missing",
		"pre-commit template differs from built-in template",
	} {
		res := parseSyncHooksOutput(output, true, false)
		if len(res.OutOfSync) != 1 || res.OutOfSync[0] != "pre-commit" {
			t.Errorf("output %q: OutOfSync = %v, want [pre-commit]", output, res.OutOfSync)
		}
		if res.UpToDate {
			t.Errorf("output %q: reported up to date", output)
		}
	}
}
