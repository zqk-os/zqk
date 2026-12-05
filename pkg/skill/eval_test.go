// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func makeSealedSkill(t *testing.T, name, desc, version, body string) string {
	t.Helper()
	raw := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n" + body
	sealed, _ := SealContent(raw, version, "system:test", time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC))
	return sealed
}

func TestEvaluateSkillMarkdown_Valid(t *testing.T) {
	t.Parallel()
	content := makeSealedSkill(t, "sample-skill", "A valid sample skill.", "1.2.3", "# Sample Skill\n\n## Objective\nDo good things cleanly.\n")
	res := EvaluateSkillMarkdown("sample-skill", EvalSourceWorkspace, "/tmp/sample-skill/SKILL.md", content, nil)
	if !res.Passed || !res.SealOK || !res.SchemaOK || !res.RulesOK {
		t.Fatalf("expected valid skill to pass all checks, got %+v", res)
	}
	if res.Version != "1.2.3" {
		t.Errorf("expected version 1.2.3, got %q", res.Version)
	}
	if len(res.Issues) != 0 {
		t.Errorf("expected 0 issues, got %+v", res.Issues)
	}
}

func TestEvaluateSkillMarkdown_NegativeSealSchemaAndRules(t *testing.T) {
	t.Parallel()

	t.Run("tampered seal fails seal_ok", func(t *testing.T) {
		t.Parallel()
		content := makeSealedSkill(t, "tampered", "Valid description", "1.0.0", "# Tampered\n\n## Section\nOriginal.\n")
		content += "\nInjected line\n"
		res := EvaluateSkillMarkdown("tampered", EvalSourceWorkspace, "", content, nil)
		if res.Passed || res.SealOK {
			t.Fatalf("expected seal_ok=false and passed=false, got %+v", res)
		}
		if !res.SchemaOK || !res.RulesOK {
			t.Errorf("expected schema_ok=true and rules_ok=true, got %+v", res)
		}
	})

	t.Run("slug mismatch and invalid version fail schema_ok", func(t *testing.T) {
		t.Parallel()
		content := makeSealedSkill(t, "wrong-name", "Valid description", "not-semver", "# Title\n\nBody text.\n")
		res := EvaluateSkillMarkdown("expected-slug", EvalSourceWorkspace, "", content, nil)
		if res.Passed || res.SchemaOK {
			t.Fatalf("expected schema_ok=false, got %+v", res)
		}
		var sawMismatch, sawVersion bool
		for _, iss := range res.Issues {
			if iss.Code == "name_slug_mismatch" {
				sawMismatch = true
			}
			if iss.Code == "invalid_version" {
				sawVersion = true
			}
		}
		if !sawMismatch || !sawVersion {
			t.Errorf("expected name_slug_mismatch and invalid_version issues, got %+v", res.Issues)
		}
	})

	t.Run("missing description and heading fail schema_ok", func(t *testing.T) {
		t.Parallel()
		raw := "---\nname: bare\n---\n\nJust plain text without heading.\n"
		sealed, _ := SealContent(raw, "1.0.0", "system:test", time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC))
		res := EvaluateSkillMarkdown("bare", EvalSourceWorkspace, "", sealed, nil)
		if res.SchemaOK || res.Passed {
			t.Fatalf("expected schema_ok=false, got %+v", res)
		}
		var sawDesc, sawHeading bool
		for _, iss := range res.Issues {
			if iss.Code == "missing_description" {
				sawDesc = true
			}
			if iss.Code == "missing_heading" {
				sawHeading = true
			}
		}
		if !sawDesc || !sawHeading {
			t.Errorf("expected missing_description and missing_heading, got %+v", res.Issues)
		}
	})

	t.Run("empty section and direct process edit without negation fail rules_ok", func(t *testing.T) {
		t.Parallel()
		body := "# Hygiene Test\n\n## Empty Section\n\n## Bad Advice\nYou can edit " + paths.ProcessDir + " YAML files directly.\n"
		content := makeSealedSkill(t, "hygiene", "Hygiene test", "1.0.0", body)
		res := EvaluateSkillMarkdown("hygiene", EvalSourceWorkspace, "", content, nil)
		if res.Passed || res.RulesOK {
			t.Fatalf("expected rules_ok=false, got %+v", res)
		}
		var sawEmpty, sawDirect bool
		for _, iss := range res.Issues {
			if iss.Code == "empty_section" {
				sawEmpty = true
			}
			if iss.Code == "forbidden_direct_process_edit" {
				sawDirect = true
			}
		}
		if !sawEmpty || !sawDirect {
			t.Errorf("expected empty_section and forbidden_direct_process_edit, got %+v", res.Issues)
		}
	})

	t.Run("negated process edit advice passes rules_ok", func(t *testing.T) {
		t.Parallel()
		body := "# Good Advice\n\n## Protocol\nNever edit " + paths.ProcessDir + " YAML files directly.\n"
		content := makeSealedSkill(t, "good-advice", "Good advice", "1.0.0", body)
		res := EvaluateSkillMarkdown("good-advice", EvalSourceWorkspace, "", content, nil)
		if !res.Passed || !res.RulesOK {
			t.Fatalf("expected negated process edit warning to pass, got %+v", res)
		}
	})

	t.Run("builtin zqk-expert rule trigger catches missing directive", func(t *testing.T) {
		t.Parallel()
		body := "# ZQK Expert\n\n## Rules\nUse zqk do and never edit " + paths.ProcessDir + ".\n"
		content := makeSealedSkill(t, "zqk-expert", "ZQK Expert", "1.0.0", body)
		res := EvaluateSkillMarkdown("zqk-expert", EvalSourceWorkspace, "", content, nil)
		if res.RulesOK || res.Passed {
			t.Fatalf("expected zqk-expert missing zqk grep / whats-next to fail rules_ok, got %+v", res)
		}
	})
}

func TestRunEval_RepoWorkspaceSkills_AllPass(t *testing.T) {
	t.Parallel()
	repoRoot := findRepoRootForSkillTests(t)
	report, err := RunEval(EvalOptions{
		ProjectRoot: repoRoot,
		All:         true,
		Strict:      true,
	})
	if err != nil {
		t.Fatalf("RunEval workspace failed: %v", err)
	}
	if report.Summary.Total == 0 {
		t.Fatal("expected at least one workspace skill in repo")
	}
	if !report.OK || report.Summary.Failed != 0 {
		for _, s := range report.Skills {
			if !s.Passed {
				t.Errorf("workspace skill %s failed: %+v", s.Skill, s.Issues)
			}
		}
		t.Fatalf("expected all repo workspace skills to pass eval, summary=%+v", report.Summary)
	}
}

func TestRunEval_EmbeddedSkills_AllPass(t *testing.T) {
	t.Parallel()
	report, err := RunEval(EvalOptions{
		Embedded: true,
		Strict:   true,
	})
	if err != nil {
		t.Fatalf("RunEval embedded failed: %v", err)
	}
	if report.Summary.Total == 0 {
		t.Fatal("expected embedded skills in bootstrap archive")
	}
	if !report.OK || report.Summary.Failed != 0 {
		for _, s := range report.Skills {
			if !s.Passed {
				t.Errorf("embedded skill %s failed: %+v", s.Skill, s.Issues)
			}
		}
		t.Fatalf("expected all embedded skills to pass eval, summary=%+v", report.Summary)
	}
}

func TestRunEval_ExternalFixturesAndPathTraversal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "custom-skill")
	if err := fileutil.MkdirAll(skillDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	content := makeSealedSkill(t, "custom-skill", "Custom skill", "1.0.0", "# Custom\n\n## Rules\nAlways run smoke checks.\n")
	if err := fileutil.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	fixturesDir := filepath.Join(root, "fixtures")
	if err := fileutil.MkdirAll(fixturesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir fixtures: %v", err)
	}
	fixtureYAML := "skill: custom-skill\nmust_contain:\n  - smoke checks\n  - missing-required-token\nmust_not_contain:\n  - forbidden-token\n"
	if err := fileutil.WriteFile(filepath.Join(fixturesDir, "custom.yaml"), []byte(fixtureYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	report, err := RunEval(EvalOptions{
		ProjectRoot: root,
		SkillNames:  []string{"custom-skill"},
		FixturesDir: fixturesDir,
		Strict:      true,
	})
	if err != nil {
		t.Fatalf("RunEval with fixtures returned unexpected error: %v", err)
	}
	if report.OK || report.Summary.RulesFailed != 1 {
		t.Fatalf("expected fixture failure (rules_failed=1), got %+v", report)
	}
	if len(report.Skills[0].Issues) == 0 || !strings.Contains(report.Skills[0].Issues[0].Message, "missing-required-token") {
		t.Errorf("expected missing-required-token issue, got %+v", report.Skills[0].Issues)
	}

	// Path traversal must fail closed.
	travReport, err := RunEval(EvalOptions{
		ProjectRoot: root,
		SkillNames:  []string{"../escape"},
		Strict:      true,
	})
	if err != nil {
		t.Fatalf("unexpected top-level error for path traversal: %v", err)
	}
	if travReport.OK || travReport.Summary.Failed != 1 {
		t.Fatalf("expected path traversal to fail closed in report, got %+v", travReport)
	}
}
