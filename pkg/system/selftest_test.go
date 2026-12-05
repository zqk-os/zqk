// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	selfTestAgentDirName = ".agent"
	selfTestSkillDocName = "SKILL.md"
)

func buildSyntheticHealthyWorkspace(t *testing.T, withMCP bool) string {
	t.Helper()
	root := t.TempDir()

	if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)); err != nil {
		t.Fatalf("create process dir: %v", err)
	}

	skillBody := "\n# Sample Skill\n\nDeterministic offline verification skill body.\n"
	sealHash := skill.ComputeBodyHash(skillBody)
	skillContent := fmt.Sprintf(
		"---\nname: sample-skill\ndescription: Synthetic sealed skill\nseal_hash: %s\nseal_version: 1.0.0\nseal_issuer: test:harness\nseal_date: %s\n---%s",
		sealHash,
		time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		skillBody,
	)

	skillDir := filepath.Join(root, ".agent", paths.SkillsSubdir, "sample-skill")
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatalf("create skill dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent)); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	if withMCP {
		writeSyntheticMCPConfig(t, root, root)
	}
	return root
}

func writeSyntheticMCPConfig(t *testing.T, root, scopedRoot string) {
	t.Helper()
	doc := selfTestMCPDocument{
		MCPServers: map[string]selfTestMCPServer{
			brand.NamespacePrefix(): {
				Type:    selfTestMCPTransport,
				Command: filepath.Join(root, paths.RepoBinDir, brand.ExecutableName()),
				Args:    paths.MCPServeArgs,
				Env: map[string]string{
					zqkenv.ProjectRoot().Name(): scopedRoot,
				},
			},
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal .mcp.json: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, selfTestMCPConfigName), raw); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
}

func findSelfTestCheck(t *testing.T, report *SelfTestReport, name string) SelfTestCheck {
	t.Helper()
	for _, c := range report.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in report", name)
	return SelfTestCheck{}
}

func TestRunSelfTest_HealthyWorkspace(t *testing.T) {
	root := buildSyntheticHealthyWorkspace(t, true)

	report := RunSelfTest(context.Background(), SelfTestOptions{
		ProjectRoot: root,
		Timeout:     DefaultSelfTestTimeout,
	})

	if !report.Passed {
		t.Fatalf("expected healthy workspace self-test to pass, got:\n%s", FormatSelfTestText(report))
	}
	if report.Total != 4 || report.PassedCount != 4 || report.FailedCount != 0 || report.SkippedCount != 0 {
		t.Fatalf("unexpected counts: total=%d passed=%d failed=%d skipped=%d",
			report.Total, report.PassedCount, report.FailedCount, report.SkippedCount)
	}
	if report.TotalDurationMs >= 500 {
		t.Fatalf("expected bounded offline self-test to complete in <500ms, took %dms", report.TotalDurationMs)
	}

	for _, name := range []string{
		SelfTestCheckWorkspaceLayout,
		SelfTestCheckPolyglotSearch,
		SelfTestCheckSkillSeals,
		SelfTestCheckMCPConfig,
	} {
		chk := findSelfTestCheck(t, report, name)
		if chk.Status != SelfTestStatusPass {
			t.Errorf("check %s: got status %q (detail=%q), want %q", name, chk.Status, chk.Detail, SelfTestStatusPass)
		}
	}
}

func TestRunSelfTest_MissingLayoutAndMCP_FailClosed(t *testing.T) {
	emptyRoot := t.TempDir()

	report := RunSelfTest(context.Background(), SelfTestOptions{
		ProjectRoot: emptyRoot,
	})

	if report.Passed {
		t.Fatalf("expected empty workspace self-test to fail closed, got:\n%s", FormatSelfTestText(report))
	}

	layoutChk := findSelfTestCheck(t, report, SelfTestCheckWorkspaceLayout)
	if layoutChk.Status != SelfTestStatusFail || !strings.Contains(layoutChk.Detail, paths.ProjectDataDir) {
		t.Errorf("workspace_layout: got status=%q detail=%q, want fail mentioning %s",
			layoutChk.Status, layoutChk.Detail, paths.ProjectDataDir)
	}

	mcpChk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
	if mcpChk.Status != SelfTestStatusFail || !strings.Contains(mcpChk.Detail, selfTestMCPConfigName) {
		t.Errorf("mcp_config: got status=%q detail=%q, want fail mentioning %s",
			mcpChk.Status, mcpChk.Detail, selfTestMCPConfigName)
	}

	polyChk := findSelfTestCheck(t, report, SelfTestCheckPolyglotSearch)
	if polyChk.Status != SelfTestStatusPass {
		t.Errorf("polyglot_search: expected pass even in empty workspace, got status=%q detail=%q", polyChk.Status, polyChk.Detail)
	}

	skillChk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
	if skillChk.Status != SelfTestStatusSkip {
		t.Errorf("skill_seals: expected skip when no skills dir present, got status=%q detail=%q", skillChk.Status, skillChk.Detail)
	}
}

func TestRunSelfTest_SkipMCP(t *testing.T) {
	root := buildSyntheticHealthyWorkspace(t, false)

	report := RunSelfTest(context.Background(), SelfTestOptions{
		ProjectRoot: root,
		SkipMCP:     true,
	})

	if !report.Passed {
		t.Fatalf("expected self-test with SkipMCP=true to pass, got:\n%s", FormatSelfTestText(report))
	}
	if report.SkippedCount != 1 || report.PassedCount != 3 || report.FailedCount != 0 {
		t.Fatalf("unexpected counts with SkipMCP: passed=%d failed=%d skipped=%d",
			report.PassedCount, report.FailedCount, report.SkippedCount)
	}

	mcpChk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
	if mcpChk.Status != SelfTestStatusSkip {
		t.Fatalf("expected mcp_config skip, got %q (%s)", mcpChk.Status, mcpChk.Detail)
	}
}

func TestRunSelfTest_NegativeBoundaries(t *testing.T) {
	t.Run("tampered_skill_seal_fails_closed", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, true)
		skillPath := filepath.Join(root, ".agent", paths.SkillsSubdir, "sample-skill", "SKILL.md")
		tampered := "---\nname: sample-skill\nseal_hash: 0000000000000000000000000000000000000000000000000000000000000000\nseal_version: 1.0.0\nseal_issuer: test\nseal_date: 2026-12-04T12:00:00Z\n---\n# Tampered\n"
		if err := fileutil.WriteStandardFile(skillPath, []byte(tampered)); err != nil {
			t.Fatalf("overwrite SKILL.md: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{ProjectRoot: root})
		if report.Passed {
			t.Fatalf("expected tampered skill seal to fail closed")
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
		if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, "sample-skill") {
			t.Fatalf("expected skill_seals failure naming sample-skill, got status=%q detail=%q", chk.Status, chk.Detail)
		}
	})

	t.Run("invalid_mcp_json_fails_closed", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, false)
		if err := fileutil.WriteStandardFile(filepath.Join(root, selfTestMCPConfigName), []byte("{not-valid-json")); err != nil {
			t.Fatalf("write invalid .mcp.json: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{ProjectRoot: root})
		if report.Passed {
			t.Fatalf("expected invalid .mcp.json to fail closed")
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
		if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, "invalid JSON") {
			t.Fatalf("expected invalid JSON failure, got status=%q detail=%q", chk.Status, chk.Detail)
		}
	})

	t.Run("mcp_wrong_project_root_fails_closed", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, false)
		otherRoot := t.TempDir()
		writeSyntheticMCPConfig(t, root, otherRoot)

		report := RunSelfTest(context.Background(), SelfTestOptions{ProjectRoot: root})
		if report.Passed {
			t.Fatalf("expected mis-scoped .mcp.json to fail closed")
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
		if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, "scoped to") {
			t.Fatalf("expected project root scoping failure, got status=%q detail=%q", chk.Status, chk.Detail)
		}
	})

	t.Run("canceled_context_aborts_cleanly", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, true)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		report := RunSelfTest(ctx, SelfTestOptions{ProjectRoot: root})
		if report.Passed || report.FailedCount != 4 {
			t.Fatalf("expected all 4 checks to fail on canceled context, got passed=%v failed=%d", report.Passed, report.FailedCount)
		}
	})
}

func buildSyntheticSealedSkillDoc(name string) string {
	skillBody := fmt.Sprintf("\n# %s\n\nDeterministic offline verification skill body.\n", name)
	sealHash := skill.ComputeBodyHash(skillBody)
	return fmt.Sprintf(
		"---\nname: %s\ndescription: Synthetic sealed skill\nseal_hash: %s\nseal_version: 1.0.0\nseal_issuer: test:harness\nseal_date: %s\n---%s",
		name,
		sealHash,
		time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		skillBody,
	)
}

func TestCheckSelfTestSkillSeals_PrefersCanonicalProjectDataSkills(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)); err != nil {
		t.Fatalf("create process dir: %v", err)
	}

	canonicalDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "canonical-skill")
	if err := fileutil.EnsureDir(canonicalDir); err != nil {
		t.Fatalf("create canonical skill dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(canonicalDir, selfTestSkillDocName), []byte(buildSyntheticSealedSkillDoc("canonical-skill"))); err != nil {
		t.Fatalf("write canonical SKILL.md: %v", err)
	}

	// Place an unsealed skill under .agent/skills; canonical .zqk/skills must win.
	agentSkillDir := filepath.Join(root, selfTestAgentDirName, paths.SkillsSubdir, "ide-only-unsealed")
	if err := fileutil.EnsureDir(agentSkillDir); err != nil {
		t.Fatalf("create agent skill dir: %v", err)
	}
	unsealed := "---\nname: ide-only-unsealed\ndescription: Unsealed IDE skill\n---\n# Unsealed\n"
	if err := fileutil.WriteStandardFile(filepath.Join(agentSkillDir, selfTestSkillDocName), []byte(unsealed)); err != nil {
		t.Fatalf("write unsealed SKILL.md: %v", err)
	}

	report := RunSelfTest(context.Background(), SelfTestOptions{
		ProjectRoot: root,
		SkipMCP:     true,
	})
	if !report.Passed {
		t.Fatalf("expected self-test to prefer canonical %s/%s and pass, got:\n%s",
			paths.ProjectDataDir, paths.SkillsSubdir, FormatSelfTestText(report))
	}
	chk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
	if chk.Status != SelfTestStatusPass || !strings.Contains(chk.Detail, "verified 1 sealed") {
		t.Fatalf("expected skill_seals pass for 1 canonical pack, got status=%q detail=%q", chk.Status, chk.Detail)
	}
}

func TestCheckSelfTestSkillSeals_ResolvesSymlinkedAgentSkills(t *testing.T) {
	t.Run("agent_skills_symlink_to_valid_sealed_dir_passes", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)); err != nil {
			t.Fatalf("create process dir: %v", err)
		}

		targetDir := filepath.Join(t.TempDir(), "linked-skill")
		if err := fileutil.EnsureDir(targetDir); err != nil {
			t.Fatalf("create symlink target dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(targetDir, selfTestSkillDocName), []byte(buildSyntheticSealedSkillDoc("linked-skill"))); err != nil {
			t.Fatalf("write target SKILL.md: %v", err)
		}

		agentSkillsDir := filepath.Join(root, selfTestAgentDirName, paths.SkillsSubdir)
		if err := fileutil.EnsureDir(agentSkillsDir); err != nil {
			t.Fatalf("create agent skills dir: %v", err)
		}
		if err := fileutil.Symlink(targetDir, filepath.Join(agentSkillsDir, "linked-skill")); err != nil {
			t.Fatalf("create skill symlink: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{
			ProjectRoot: root,
			SkipMCP:     true,
		})
		if !report.Passed {
			t.Fatalf("expected symlinked agent skill to pass, got:\n%s", FormatSelfTestText(report))
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
		if chk.Status != SelfTestStatusPass || !strings.Contains(chk.Detail, "verified 1 sealed") {
			t.Fatalf("expected skill_seals pass for 1 symlinked pack, got status=%q detail=%q", chk.Status, chk.Detail)
		}
	})

	t.Run("empty_canonical_skills_dir_falls_back_to_agent_skills_symlink", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)); err != nil {
			t.Fatalf("create process dir: %v", err)
		}
		if err := fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)); err != nil {
			t.Fatalf("create empty canonical skills dir: %v", err)
		}

		targetDir := filepath.Join(t.TempDir(), "fallback-skill")
		if err := fileutil.EnsureDir(targetDir); err != nil {
			t.Fatalf("create fallback target dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(targetDir, selfTestSkillDocName), []byte(buildSyntheticSealedSkillDoc("fallback-skill"))); err != nil {
			t.Fatalf("write fallback SKILL.md: %v", err)
		}

		agentSkillsDir := filepath.Join(root, selfTestAgentDirName, paths.SkillsSubdir)
		if err := fileutil.EnsureDir(agentSkillsDir); err != nil {
			t.Fatalf("create agent skills dir: %v", err)
		}
		if err := fileutil.Symlink(targetDir, filepath.Join(agentSkillsDir, "fallback-skill")); err != nil {
			t.Fatalf("create fallback symlink: %v", err)
		}

		status, detail := checkSelfTestSkillSeals(root)
		if status != SelfTestStatusPass || !strings.Contains(detail, "verified 1 sealed") {
			t.Fatalf("expected fallback to symlinked agent skill to pass, got status=%q detail=%q", status, detail)
		}
	})
}

func TestFormatSelfTestText_Deterministic(t *testing.T) {
	if got := FormatSelfTestText(nil); got != "Self-Test: no report available\n" {
		t.Fatalf("nil report output mismatch: %q", got)
	}

	report := &SelfTestReport{
		Passed:          false,
		Total:           3,
		PassedCount:     1,
		FailedCount:     1,
		SkippedCount:    1,
		TotalDurationMs: 14,
		Checks: []SelfTestCheck{
			{Name: SelfTestCheckWorkspaceLayout, Status: SelfTestStatusPass, DurationMs: 1, Detail: "ok"},
			{Name: SelfTestCheckSkillSeals, Status: SelfTestStatusSkip, DurationMs: 0, Detail: "no skills"},
			{Name: SelfTestCheckMCPConfig, Status: SelfTestStatusFail, DurationMs: 13, Detail: "missing .mcp.json"},
		},
	}

	want := strings.Join([]string{
		"Self-Test: FAIL (1/3 passed, 1 failed, 1 skipped, 14ms)",
		"  [PASS] workspace_layout (1ms): ok",
		"  [SKIP] skill_seals (0ms): no skills",
		"  [FAIL] mcp_config (13ms): missing .mcp.json",
		"",
	}, "\n")

	got1 := FormatSelfTestText(report)
	got2 := FormatSelfTestText(report)
	if got1 != want {
		t.Fatalf("FormatSelfTestText mismatch:\ngot:\n%s\nwant:\n%s", got1, want)
	}
	if got1 != got2 {
		t.Fatalf("FormatSelfTestText is non-deterministic")
	}
}

func TestRunSelfTest_PortableMCPAndProjectDataSkillsParity_Issue1617(t *testing.T) {
	t.Run("portable_sh_c_mcp_json_and_zqk_skills_pass", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)); err != nil {
			t.Fatalf("create process dir: %v", err)
		}

		// Write sealed skill under canonical .zqk/skills/<slug>/SKILL.md.
		skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "canonical-skill")
		if err := fileutil.EnsureDir(skillDir); err != nil {
			t.Fatalf("create canonical skill dir: %v", err)
		}
		rawSkill := "---\nname: canonical-skill\ndescription: Canonical skill\n---\n# Canonical Skill\n\nBody.\n"
		sealed, _ := skill.SealContent(rawSkill, "1.0.0", "test:1617", time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
		if err := fileutil.WriteStandardFile(filepath.Join(skillDir, "SKILL.md"), []byte(sealed)); err != nil {
			t.Fatalf("write canonical SKILL.md: %v", err)
		}

		// Create an empty .agent/skills dir as well to prove .zqk/skills is preferred
		// and skill_seals does NOT falsely SKIP.
		if err := fileutil.EnsureDir(filepath.Join(root, ".agent", paths.SkillsSubdir)); err != nil {
			t.Fatalf("create empty .agent/skills dir: %v", err)
		}

		// Generate the exact portable .mcp.json produced by `agent-onboard --vendors claude_code`.
		logger := logging.GetLoggerFromProfile("")
		if err := mcp.AutoInstallProjectOnlyForVendors(root, []string{"claude_code"}, logger); err != nil {
			t.Fatalf("AutoInstallProjectOnlyForVendors: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{
			ProjectRoot: root,
			Timeout:     DefaultSelfTestTimeout,
		})
		if !report.Passed {
			t.Fatalf("expected self-test to pass on portable .mcp.json + .zqk/skills, got:\n%s", FormatSelfTestText(report))
		}
		if report.SkippedCount != 0 || report.FailedCount != 0 || report.PassedCount != 4 {
			t.Fatalf("expected 4/4 pass and 0 skip/fail, got:\n%s", FormatSelfTestText(report))
		}

		mcpChk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
		if mcpChk.Status != SelfTestStatusPass || !strings.Contains(mcpChk.Detail, "portable") {
			t.Errorf("mcp_config: got status=%q detail=%q, want pass mentioning portable", mcpChk.Status, mcpChk.Detail)
		}

		skillChk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
		if skillChk.Status != SelfTestStatusPass || !strings.Contains(skillChk.Detail, "1 sealed workspace skill pack") {
			t.Errorf("skill_seals: got status=%q detail=%q, want pass for 1 skill", skillChk.Status, skillChk.Detail)
		}
	})

	t.Run("non_scoped_mcp_json_still_fails_closed", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, false)
		doc := selfTestMCPDocument{
			MCPServers: map[string]selfTestMCPServer{
				brand.NamespacePrefix(): {
					Type:    selfTestMCPTransport,
					Command: brand.ExecutableName(),
					Args:    paths.MCPServeArgs,
				},
			},
		}
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatalf("marshal .mcp.json: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(root, selfTestMCPConfigName), raw); err != nil {
			t.Fatalf("write .mcp.json: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{ProjectRoot: root})
		if report.Passed {
			t.Fatalf("expected non-scoped .mcp.json to fail closed")
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckMCPConfig)
		if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, zqkenv.ProjectRoot().Name()) {
			t.Fatalf("expected mcp_config failure mentioning %s, got status=%q detail=%q",
				zqkenv.ProjectRoot().Name(), chk.Status, chk.Detail)
		}
	})

	t.Run("unsealed_and_tampered_zqk_skills_fail_closed", func(t *testing.T) {
		root := buildSyntheticHealthyWorkspace(t, true)
		unsealedDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "unsealed-skill")
		if err := fileutil.EnsureDir(unsealedDir); err != nil {
			t.Fatalf("create unsealed skill dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(unsealedDir, "SKILL.md"), []byte("---\nname: unsealed-skill\n---\n# Unsealed\n")); err != nil {
			t.Fatalf("write unsealed SKILL.md: %v", err)
		}

		report := RunSelfTest(context.Background(), SelfTestOptions{ProjectRoot: root})
		if report.Passed {
			t.Fatalf("expected unsealed .zqk/skills skill to fail closed")
		}
		chk := findSelfTestCheck(t, report, SelfTestCheckSkillSeals)
		if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, "unsealed-skill") {
			t.Fatalf("expected skill_seals failure naming unsealed-skill, got status=%q detail=%q", chk.Status, chk.Detail)
		}
	})
}
