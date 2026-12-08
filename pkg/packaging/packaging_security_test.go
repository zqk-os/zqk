package packaging

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateHomebrewFormula_RejectsRubyInjection(t *testing.T) {
	t.Parallel()

	base := FormulaConfig{
		Version:      "1.2.3",
		DarwinArmSHA: "0589ee71ef9a17e4a3adc3e10611386f87157273700a51034dd24e75cd2cf236",
		DarwinAmdSHA: "648689d3e85e3e0e4eb359e8d5daa5f99dd3984e4d794ab069ab7c2bea5bae6f",
		LinuxArmSHA:  "bb26f20a9862df6ea817d98ac6229c930e4dc0177f2012e78df140f2ae0b0082",
		LinuxAmdSHA:  "850912f19c500e27ba3ea03fc2a967dfd77db84bd31750e4774ac72fdb487bea",
	}

	cases := []struct {
		name   string
		mutate func(*FormulaConfig)
	}{
		{"version_quote", func(c *FormulaConfig) { c.Version = `1.0"; system("id"); "` }},
		{"version_newline", func(c *FormulaConfig) { c.Version = "1.0\nsystem('id')" }},
		{"version_interpolation", func(c *FormulaConfig) { c.Version = "1.0#{`id`}" }},
		{"version_backslash", func(c *FormulaConfig) { c.Version = `1.0\` }},
		{"version_nul", func(c *FormulaConfig) { c.Version = "1.0\x00" }},
		{"darwin_arm_quote", func(c *FormulaConfig) { c.DarwinArmSHA = `abc"def` }},
		{"darwin_amd_hash", func(c *FormulaConfig) { c.DarwinAmdSHA = `abc#{system("id")}` }},
		{"linux_arm_cr", func(c *FormulaConfig) { c.LinuxArmSHA = "abc\rdef" }},
		{"linux_amd_newline", func(c *FormulaConfig) { c.LinuxAmdSHA = "abc\ndef" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if _, err := GenerateHomebrewFormula(cfg); err == nil {
				t.Fatalf("expected error for %s injection payload", tc.name)
			}
		})
	}
}

func TestVerifyChecksum_ConstantTimeRejectsBlankAndLengthMismatch(t *testing.T) {
	t.Parallel()

	sample := filepath.Join(t.TempDir(), "artifact.bin")
	if err := fileutil.WriteFile(sample, []byte("zqk checksum payload"), paths.FilePerm600); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	sha, err := ComputeSHA256(sample)
	if err != nil {
		t.Fatalf("ComputeSHA256: %v", err)
	}

	if err := VerifyChecksum(sample, ""); err == nil {
		t.Fatal("expected error for empty expected SHA")
	}
	if err := VerifyChecksum(sample, sha[:16]); err == nil {
		t.Fatal("expected error for truncated expected SHA")
	}
}
