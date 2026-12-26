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

func TestCompanionBytesFromStrings_NilEmptyAndPopulated(t *testing.T) {
	t.Parallel()

	if got := CompanionBytesFromStrings(nil); got != nil {
		t.Fatalf("expected nil for nil input, got %v", got)
	}
	if got := CompanionBytesFromStrings(map[string]string{}); got != nil {
		t.Fatalf("expected nil for empty input, got %v", got)
	}

	input := map[string]string{
		"docs/guide.md":   "# Guide\n",
		"scripts/lint.sh": "#!/bin/sh\necho ok\n",
	}
	got := CompanionBytesFromStrings(input)
	if len(got) != len(input) {
		t.Fatalf("expected %d entries, got %d", len(input), len(got))
	}
	for k, want := range input {
		if string(got[k]) != want {
			t.Errorf("key %q: got %q, want %q", k, string(got[k]), want)
		}
	}
}

func TestSealContentWithCompanions_DefaultVersionAndIssuer(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	raw := "---\nname: defaults-pack\ndescription: Uses default seal metadata\n---\n\n# Defaults Pack\nBody.\n"
	companions := map[string][]byte{
		"refs/spec.md": []byte("spec content\n"),
	}

	sealed, hash, err := SealContentWithCompanions(raw, companions, "", "", now)
	if err != nil {
		t.Fatalf("SealContentWithCompanions failed: %v", err)
	}
	if hash == "" {
		t.Fatal("expected non-empty pack hash")
	}
	if got := ExtractFrontmatterField(sealed, "seal_version"); got != defaultSealVersion {
		t.Errorf("seal_version: got %q, want %q", got, defaultSealVersion)
	}
	if got := ExtractFrontmatterField(sealed, "seal_issuer"); got != defaultSealIssuer {
		t.Errorf("seal_issuer: got %q, want %q", got, defaultSealIssuer)
	}

	res := VerifySealWithCompanions(sealed, companions)
	if !res.Valid {
		t.Fatalf("expected valid verification, got error: %s", res.Error)
	}
}

func TestVerifySealWithCompanions_InvalidCompanionPath(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	raw := "---\nname: bad-companion\ndescription: Companion validation test\n---\n\n# Bad Companion\nBody.\n"
	sealed, hash := SealContent(raw, "1.0.0", "system:cli", now)
	if hash == "" {
		t.Fatal("expected non-empty seal hash")
	}

	res := VerifySealWithCompanions(sealed, map[string][]byte{
		"../escape.txt": []byte("nope"),
	})
	if res.Valid {
		t.Fatal("expected invalid result when companion path escapes root")
	}
	if !strings.Contains(res.Error, "invalid companion files") {
		t.Errorf("expected invalid companion files error, got %q", res.Error)
	}
}

func TestReadCompanionFiles_AndDirSealVerifyErrors(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	missingDir := filepath.Join(tmp, "does-not-exist")

	if _, err := ReadCompanionFiles(missingDir); err == nil || !strings.Contains(err.Error(), "resolve skill dir") {
		t.Fatalf("expected resolve skill dir error for missing dir, got %v", err)
	}

	notADir := filepath.Join(tmp, "regular-file.txt")
	if err := fileutil.WriteSecureFile(notADir, []byte("plain file")); err != nil {
		t.Fatalf("write regular file: %v", err)
	}
	if _, err := ReadCompanionFiles(notADir); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("expected not-a-directory error, got %v", err)
	}

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if _, _, _, err := SealSkillDir(missingDir, "1.0.0", "system:cli", now); err == nil || !strings.Contains(err.Error(), "resolve skill dir") {
		t.Fatalf("expected SealSkillDir resolve error, got %v", err)
	}

	emptySkillDir := filepath.Join(tmp, "empty-skill")
	if err := fileutil.EnsureDir(emptySkillDir); err != nil {
		t.Fatalf("ensure empty skill dir: %v", err)
	}
	if _, _, _, err := SealSkillDir(emptySkillDir, "1.0.0", "system:cli", now); err == nil || !strings.Contains(err.Error(), "read ") {
		t.Fatalf("expected SealSkillDir missing SKILL.md read error, got %v", err)
	}

	if res := VerifySkillDir(missingDir); res.Valid || !strings.Contains(res.Error, "resolve skill dir") {
		t.Fatalf("expected VerifySkillDir resolve error, got %+v", res)
	}

	// Internal boundary tests for collectCompanionFilesRecursive error paths.
	out := make(map[string][]byte)
	if err := collectCompanionFilesRecursive(tmp, "../outside", out); err == nil || !strings.Contains(err.Error(), "escapes skill root") {
		t.Fatalf("expected escapes skill root error, got %v", err)
	}
	if err := collectCompanionFilesRecursive(missingDir, "", out); err == nil || !strings.Contains(err.Error(), "read skill dir") {
		t.Fatalf("expected read skill dir error, got %v", err)
	}

	// Companion file with drive-prefix colon fails ValidateCompanionFilePath on POSIX.
	badCompDir := filepath.Join(tmp, "bad-comp-skill")
	if err := fileutil.EnsureDir(badCompDir); err != nil {
		t.Fatalf("ensure bad-comp-skill dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(badCompDir, "SKILL.md"), []byte("---\nname: bad-comp-skill\ndescription: test\n---\n\n# Heading\nBody.\n")); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(badCompDir, "c:bad.txt"), []byte("drive prefix")); err != nil {
		t.Fatalf("write invalid companion filename: %v", err)
	}
	if _, err := ReadCompanionFiles(badCompDir); err == nil || !strings.Contains(err.Error(), "drive prefix") {
		t.Fatalf("expected drive prefix validation error, got %v", err)
	}
	if _, _, _, err := SealSkillDir(badCompDir, "1.0.0", "system:cli", now); err == nil {
		t.Fatal("expected SealSkillDir to fail when companion file path is invalid")
	}
}

func TestCheckKernelSourceStatus_CASIndexVariantsAndFallbacks(t *testing.T) {
	t.Parallel()

	makeSkillContent := func(kernelID string) string {
		return "---\nname: ks-test\ndescription: kernel source test\nkernel_source: " + kernelID + "\n---\n\n# KS Test\nBody.\n"
	}

	// 1. Standalone workspace without .zqk/process returns ("", nil).
	standaloneRoot := t.TempDir()
	status, err := CheckKernelSourceStatus(standaloneRoot, makeSkillContent("ASK-STANDALONE-1"))
	if err != nil || status != "" {
		t.Fatalf("expected standalone workspace to return empty status and nil error, got (%q, %v)", status, err)
	}

	// 2. Flat CAS index in agent_skill/.agent_skill.index.
	flatRoot := t.TempDir()
	flatDir := filepath.Join(flatRoot, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(flatDir); err != nil {
		t.Fatalf("ensure flatDir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(flatDir, ".agent_skill.index"), []byte(`{"ASK-FLAT-1":"hashflat1"}`)); err != nil {
		t.Fatalf("write flat index: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(flatDir, "hashflat1.yaml"), []byte("id: ASK-FLAT-1\nstatus: active\n")); err != nil {
		t.Fatalf("write flat yaml: %v", err)
	}
	if got, gerr := CheckKernelSourceStatus(flatRoot, makeSkillContent("ASK-FLAT-1")); gerr != nil || got != "active" {
		t.Fatalf("flat CAS index: got (%q, %v), want (active, nil)", got, gerr)
	}

	// 3. Wrapped id_to_hash CAS index resolving .yml, plus fallback to agent_skills when ID absent from agent_skill index.
	wrappedRoot := t.TempDir()
	wrappedDir1 := filepath.Join(wrappedRoot, paths.ProjectDataDir, "process", "agent_skill")
	wrappedDir2 := filepath.Join(wrappedRoot, paths.ProjectDataDir, "process", "agent_skills")
	if err := fileutil.EnsureDir(wrappedDir1); err != nil {
		t.Fatalf("ensure wrappedDir1: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(wrappedDir2, "sharded")); err != nil {
		t.Fatalf("ensure wrappedDir2/sharded: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(wrappedDir1, ".agent_skill.index"), []byte(`{"id_to_hash":{"ASK-WRAP-1":"hashwrap1"}}`)); err != nil {
		t.Fatalf("write wrappedDir1 index: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(wrappedDir1, "hashwrap1.yml"), []byte("id: ASK-WRAP-1\nstatus: in_progress\n")); err != nil {
		t.Fatalf("write hashwrap1.yml: %v", err)
	}
	// Secondary dir uses "mappings" format and places object inside a subdirectory.
	if err := fileutil.WriteSecureFile(filepath.Join(wrappedDir2, ".agent_skills.index"), []byte(`{"mappings":{"ASK-MAP-1":"hashmap1","ASK-BROKEN-1":"hashmissing"}}`)); err != nil {
		t.Fatalf("write wrappedDir2 index: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(wrappedDir2, "sharded", "hashmap1.yaml"), []byte("id: ASK-MAP-1\nstatus: implemented\n")); err != nil {
		t.Fatalf("write sharded hashmap1.yaml: %v", err)
	}

	if got, gerr := CheckKernelSourceStatus(wrappedRoot, makeSkillContent("ASK-WRAP-1")); gerr != nil || got != "in_progress" {
		t.Fatalf("wrapped id_to_hash: got (%q, %v), want (in_progress, nil)", got, gerr)
	}
	if got, gerr := CheckKernelSourceStatus(wrappedRoot, makeSkillContent("ASK-MAP-1")); gerr != nil || got != "implemented" {
		t.Fatalf("wrapped mappings subdir: got (%q, %v), want (implemented, nil)", got, gerr)
	}
	if _, gerr := CheckKernelSourceStatus(wrappedRoot, makeSkillContent("ASK-BROKEN-1")); gerr == nil || !strings.Contains(gerr.Error(), "not found") {
		t.Fatalf("broken hash target: expected not found error, got %v", gerr)
	}
	if _, gerr := CheckKernelSourceStatus(wrappedRoot, makeSkillContent("ASK-ABSENT-1")); gerr == nil || !strings.Contains(gerr.Error(), "not found") {
		t.Fatalf("absent ID in indexed dirs: expected not found error, got %v", gerr)
	}

	// 4. Fallback directory scan skips subdirectories and non-YAML files.
	scanRoot := t.TempDir()
	scanDir := filepath.Join(scanRoot, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(filepath.Join(scanDir, "nested-dir")); err != nil {
		t.Fatalf("ensure nested-dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(scanDir, "ignore.txt"), []byte("id: ASK-SCAN-1\nstatus: approved\n")); err != nil {
		t.Fatalf("write ignore.txt: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(scanDir, "real.yml"), []byte("id: ASK-SCAN-1\nstatus: approved\n")); err != nil {
		t.Fatalf("write real.yml: %v", err)
	}
	if got, gerr := CheckKernelSourceStatus(scanRoot, makeSkillContent("ASK-SCAN-1")); gerr != nil || got != "approved" {
		t.Fatalf("fallback scan: got (%q, %v), want (approved, nil)", got, gerr)
	}
}

func TestLoadRuleFixturesDir_FiltersDefaultsAndSorting(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(dir, "subdir")); err != nil {
		t.Fatalf("ensure subdir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, ".hidden.yaml"), []byte("skill: hidden\n")); err != nil {
		t.Fatalf("write hidden file: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "notes.txt"), []byte("ignored\n")); err != nil {
		t.Fatalf("write txt file: %v", err)
	}
	// Fixture without explicit skill field defaults to filename stem.
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "zeta-skill.yml"), []byte("must_contain:\n  - alpha\n")); err != nil {
		t.Fatalf("write zeta-skill.yml: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "alpha-skill.yaml"), []byte("skill: alpha-skill\nmust_contain:\n  - beta\n")); err != nil {
		t.Fatalf("write alpha-skill.yaml: %v", err)
	}

	fixtures, err := LoadRuleFixturesDir(dir)
	if err != nil {
		t.Fatalf("LoadRuleFixturesDir failed: %v", err)
	}
	if len(fixtures) != 2 {
		t.Fatalf("expected 2 fixtures, got %d: %+v", len(fixtures), fixtures)
	}
	if fixtures[0].Skill != "alpha-skill" || fixtures[1].Skill != "zeta-skill" {
		t.Fatalf("expected sorted skills [alpha-skill, zeta-skill], got [%s, %s]", fixtures[0].Skill, fixtures[1].Skill)
	}
}

func TestRunEval_AndRuleValidationEdgeBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Missing FixturesDir returns error.
	if _, err := RunEval(EvalOptions{
		ProjectRoot: root,
		FixturesDir: filepath.Join(root, "missing-fixtures"),
	}); err == nil {
		t.Fatal("expected error for non-existent FixturesDir")
	}

	// Both All and SkillNames returns error.
	if _, err := RunEval(EvalOptions{
		ProjectRoot: root,
		All:         true,
		SkillNames:  []string{"some-skill"},
	}); err == nil || !strings.Contains(err.Error(), "cannot specify both") {
		t.Fatalf("expected mutual exclusion error for All + SkillNames, got %v", err)
	}

	// Missing .zqk/skills directory returns error.
	if _, err := RunEval(EvalOptions{
		ProjectRoot: root,
		All:         true,
	}); err == nil || !strings.Contains(err.Error(), "read skills directory") {
		t.Fatalf("expected read skills directory error, got %v", err)
	}

	// Empty .zqk/skills directory (with a stray non-dir regular file) returns "no skill packs found".
	skillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	if err := fileutil.EnsureDir(skillsDir); err != nil {
		t.Fatalf("ensure skillsDir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillsDir, "README.md"), []byte("# Not a skill dir\n")); err != nil {
		t.Fatalf("write stray README.md: %v", err)
	}
	if _, err := RunEval(EvalOptions{
		ProjectRoot: root,
		All:         true,
	}); err == nil || !strings.Contains(err.Error(), "no skill packs found") {
		t.Fatalf("expected no skill packs found error, got %v", err)
	}

	// VerifyWorkspaceSkillSeals also exercises isSkillDirectoryEntry regular-file return false path.
	summary, verr := VerifyWorkspaceSkillSeals(root)
	if verr != nil {
		t.Fatalf("VerifyWorkspaceSkillSeals failed: %v", verr)
	}
	if !summary.DirFound || len(summary.SkillNames) != 0 {
		t.Fatalf("expected DirFound=true and 0 skill names, got %+v", summary)
	}

	// Stale placeholder, trailing empty heading, and non-matching extra fixture.
	staleToken := "TBD" + "_SKILL"
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	raw := "---\nname: edge-rules\ndescription: Edge rules skill\n---\n\n# Main Section\nContains " + staleToken + " marker.\n\n## Trailing Empty Section\n"
	sealed, hash := SealContent(raw, "1.0.0", "system:cli", now)
	if hash == "" {
		t.Fatal("expected non-empty seal hash")
	}
	res := EvaluateSkillMarkdown("edge-rules", EvalSourceWorkspace, "edge-rules/SKILL.md", sealed, []RuleFixture{
		{Skill: "unrelated-skill", MustContain: []string{"never-checked"}},
	})
	if res.RulesOK || res.Passed {
		t.Fatalf("expected rule failures for stale placeholder and trailing empty heading, got %+v", res)
	}
	foundStale := false
	foundTrailing := false
	for _, iss := range res.Issues {
		if iss.Code == "stale_placeholder" {
			foundStale = true
		}
		if iss.Code == "empty_section" && strings.Contains(iss.Message, "trailing markdown section") {
			foundTrailing = true
		}
	}
	if !foundStale {
		t.Errorf("expected stale_placeholder issue, got %+v", res.Issues)
	}
	if !foundTrailing {
		t.Errorf("expected trailing empty_section issue, got %+v", res.Issues)
	}
}

func TestDriftAuditor_EmptyDirsReturnNoIssues(t *testing.T) {
	t.Parallel()

	auditor := &Auditor{
		PrimaryDir:   "   ",
		SecondaryDir: "",
	}
	issues, err := auditor.Audit()
	if err != nil {
		t.Fatalf("Audit with empty dirs failed: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("expected 0 issues for empty dirs, got %+v", issues)
	}
}
