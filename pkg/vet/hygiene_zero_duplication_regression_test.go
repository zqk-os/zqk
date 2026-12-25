package vet

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var plan227RefactoredPairFiles = []string{
	"pkg/scheduler/handlers_retention_tolerance.go",
	"pkg/scheduler/handlers_retention_cleanup.go",
	"pkg/scheduler/handlers_retention_max_count.go",
	"pkg/scheduler/job_execution.go",
	"pkg/scheduler/job_admission.go",
	"pkg/storage/file/file_lock_strategy.go",
	"pkg/storage/cas/cas_pending_visibility_cache.go",
	"pkg/storage/test_object_builder.go",
	"pkg/objects/lifecycle_loader.go",
	"pkg/objects/map_extract.go",
	"pkg/workflow/whatsnext/whatsnext.go",
	"pkg/zqkcli/list_output.go",
	"pkg/cliapp/shared_command_setup.go",
	"cmd/zqk/grant/grant.go",
	"cmd/zqk/attest/attest.go",
	"cmd/zqk/system/metrics_llm.go",
	"cmd/zqk/state/journal.go",
	"cmd/zqk/utility/scenario_builder_copy.go",
	"cmd/zqk/utility/fix_registration.go",
	"cmd/zqk/utility/scenario_builder_data_loader_prepare.go",
	"cmd/zqk/workflow/whats_next.go",
}

type hygieneAdversarialFixture struct {
	name          string
	files         map[string]string
	wantSubstring string
}

var plan227AdversarialFixtures = []hygieneAdversarialFixture{
	{
		name: "duplicate_function_body_across_files",
		files: map[string]string{
			"pkg/dupcheck/first.go": `package dupcheck

func collectAlpha(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
`,
			"pkg/dupcheck/second.go": `package dupcheck

func collectBeta(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
`,
		},
		wantSubstring: "duplicative function body",
	},
	{
		name: "duplicate_statement_sequence_across_files",
		files: map[string]string{
			"pkg/seqcheck/first.go": `package seqcheck

func runFirst(flag bool, values []string) int {
	count := 0
	for _, v := range values {
		if v != "" {
			count++
		}
	}
	if flag {
		count *= 2
	}
	return count + 1
}
`,
			"pkg/seqcheck/second.go": `package seqcheck

func runSecond(flag bool, values []string) int {
	count := 0
	for _, v := range values {
		if v != "" {
			count++
		}
	}
	if flag {
		count *= 2
	}
	return count + 99
}
`,
		},
		wantSubstring: "duplicative statement sequence",
	},
}

func loadRepoHygieneConfig(t *testing.T) (string, *GatesConfig) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	cfg, err := LoadConfig(repoRoot, "")
	require.NoError(t, err)
	return repoRoot, cfg
}

func TestRepoHygieneZeroDuplication_StaticFloorInvariant(t *testing.T) {
	repoRoot, cfg := loadRepoHygieneConfig(t)

	retiredExemptions := []string{
		"cmd/zqk/validate/*",
		"cmd/zqk/system/verify_completion.go",
		"pkg/testing/*",
	}
	for _, retired := range retiredExemptions {
		assert.NotContains(t, cfg.Hygiene.DupExemptions, retired, "legacy dup_exemption %q must remain retired from config/gates.yaml", retired)
	}

	findings, err := CheckDuplication(repoRoot, nil, cfg)
	require.NoError(t, err)
	assert.Empty(t, findings, "expected zero repo-wide hygiene/duplication warnings")
}

func TestRepoHygieneZeroDuplication_OperationalDynamicProof(t *testing.T) {
	repoRoot, cfg := loadRepoHygieneConfig(t)

	dupCfg := &GatesConfig{
		Version: cfg.Version,
		Hygiene: HygieneConfig{
			CheckDups:        true,
			CheckFormatting:  true,
			DupMinStatements: cfg.Hygiene.DupMinStatements,
			DupMinLines:      cfg.Hygiene.DupMinLines,
			Exemptions:       cfg.Hygiene.Exemptions,
			DupExemptions:    cfg.Hygiene.DupExemptions,
		},
	}

	runner := NewRunner(repoRoot, dupCfg)
	report, err := runner.Run(RunOptions{
		Suites: []string{"hygiene"},
		Files:  plan227RefactoredPairFiles,
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	assert.True(t, report.Passed, "expected hygiene suite to pass across all 10 refactored duplication pairs")
	assert.Zero(t, report.TotalErrors, "expected zero hygiene errors across refactored pair files")
	assert.Zero(t, report.TotalWarns, "expected zero hygiene warnings across refactored pair files")

	selfFindings, err := CheckQAAST(repoRoot, []string{"pkg/vet/hygiene_zero_duplication_regression_test.go"})
	require.NoError(t, err)
	assert.Empty(t, selfFindings, "expected regression test file itself to pass qa_ast with zero findings")
}

func TestRepoHygieneZeroDuplication_NegativeAdversarialBoundary(t *testing.T) {
	for _, tc := range plan227AdversarialFixtures {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			relPaths := make([]string, 0, len(tc.files))
			for relPath, src := range tc.files {
				writeTempGoFile(t, root, relPath, src)
				relPaths = append(relPaths, relPath)
			}

			cfg := DefaultConfig()
			cfg.Hygiene.GoScanDirs = []string{"pkg/"}
			cfg.Hygiene.CheckDups = true
			cfg.Hygiene.DupMinStatements = 3
			cfg.Hygiene.DupMinLines = 5

			findings, err := CheckDuplication(root, relPaths, cfg)
			require.NoError(t, err)
			require.NotEmpty(t, findings, "expected CheckDuplication to flag adversarial fixture %s", tc.name)
			assert.Equal(t, "hygiene/duplication", findings[0].CheckID)
			assert.Equal(t, SeverityWarn, findings[0].Severity)
			assert.Contains(t, findings[0].Message, tc.wantSubstring)
		})
	}

	t.Run("retired_exemptions_detected_by_repo_config", func(t *testing.T) {
		_, repoCfg := loadRepoHygieneConfig(t)
		dupBody := `
func dupCheck(flag bool, items []string) []string {
	out := make([]string, 0, len(items))
	count := 0
	for _, item := range items {
		if item != "" {
			out = append(out, item)
			count++
		}
	}
	if flag && count > 0 {
		out = append(out, "extra")
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
`
		fixtureFiles := map[string]string{
			"cmd/zqk/validate/dup_a.go":           "package validate\n" + dupBody,
			"cmd/zqk/system/verify_completion.go": "package system\n" + dupBody,
			"pkg/testing/dup_a.go":                "package testing\n" + dupBody,
			"pkg/testing/dup_b.go":                "package testing\n" + dupBody,
		}
		root := t.TempDir()
		relPaths := make([]string, 0, len(fixtureFiles))
		for relPath, src := range fixtureFiles {
			writeTempGoFile(t, root, relPath, src)
			relPaths = append(relPaths, relPath)
		}

		findings, err := CheckDuplication(root, relPaths, repoCfg)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(findings), 2, "expected repo config to detect duplication across retired exemption paths")
		for _, f := range findings {
			assert.Equal(t, "hygiene/duplication", f.CheckID)
			assert.Equal(t, SeverityWarn, f.Severity)
		}
	})
}
