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
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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
					brand.EnvPrefix() + selfTestProjectRootEnvS: scopedRoot,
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
