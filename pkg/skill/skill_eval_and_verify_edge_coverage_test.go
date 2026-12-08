package skill

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSkillEdge_SchemaFrontmatterFixturesAndHeading(t *testing.T) {
	t.Parallel()

	// 1. Missing frontmatter.
	_, issues, _ := validateSkillSchema("demo", "# Just a heading\nNo frontmatter")
	if len(issues) == 0 || issues[0].Code != "missing_frontmatter" {
		t.Fatalf("expected missing_frontmatter, got %+v", issues)
	}

	// 2. Frontmatter invalid YAML that also fails fallback.
	_, issues, _ = validateSkillSchema("demo", "---\njust plain text without colons\n---\n# Heading\n")
	if len(issues) == 0 || issues[0].Code != "frontmatter_yaml_invalid" {
		t.Fatalf("expected frontmatter_yaml_invalid, got %+v", issues)
	}

	// 3. Missing required fields + empty body.
	_, issues, _ = validateSkillSchema("demo", "---\nname: \"\"\ndescription: \"\"\n---\n   \n")
	codes := make(map[string]bool)
	for _, iss := range issues {
		codes[iss.Code] = true
	}
	for _, want := range []string{"missing_name", "missing_description", "missing_version", "missing_seal", "empty_body"} {
		if !codes[want] {
			t.Errorf("expected issue code %q in %+v", want, issues)
		}
	}

	// 4. Name slug mismatch, invalid semver, and heading only inside code fence -> missing_heading.
	fencedOnly := "---\nname: other-slug\ndescription: desc\nversion: not-semver\nseal_hash: abc123\n---\n```markdown\n# Fenced Heading\n```\nPlain text only.\n"
	_, issues, _ = validateSkillSchema("expected-slug", fencedOnly)
	codes = make(map[string]bool)
	for _, iss := range issues {
		codes[iss.Code] = true
	}
	for _, want := range []string{"name_slug_mismatch", "invalid_version", "missing_heading"} {
		if !codes[want] {
			t.Errorf("expected issue code %q in %+v", want, issues)
		}
	}

	// 5. Fallback frontmatter parser with unquoted colon (forces yaml.Unmarshal error) and block scalar multiline.
	rawFallback := strings.Join([]string{
		"# comment line",
		"name: my-skill",
		"description: CLI-only CAS: mint/update",
		"version: 1.2.3",
		"seal: legacy-seal",
		"seal_hash: deadbeef",
		"seal_version: 1.2.3",
		"seal_issuer: >",
		"  zqk-core",
		"seal_date: 2026-01-01",
	}, "\n")
	fm, err := parseSkillFrontmatter(rawFallback)
	if err != nil {
		t.Fatalf("parseSkillFrontmatter fallback: %v", err)
	}
	if fm.Name != "my-skill" || fm.SealIssuer != "zqk-core" || fm.SealDate != "2026-01-01" || fm.Seal != "legacy-seal" {
		t.Errorf("unexpected fallback frontmatter: %+v", fm)
	}

	// 6. evaluateFixture and fixtureMatchesSkill edge cases.
	fx := RuleFixture{
		Skill:          "primary-skill",
		Aliases:        []string{"alias-skill"},
		MustContain:    []string{"", "required-token"},
		MustNotContain: []string{"", "forbidden-token"},
	}
	if fixtureMatchesSkill(fx, "") {
		t.Error("expected fixtureMatchesSkill empty name == false")
	}
	if !fixtureMatchesSkill(fx, "ALIAS-SKILL") {
		t.Error("expected fixtureMatchesSkill alias match == true")
	}
	fxIssues := evaluateFixture(fx, "contains forbidden-token only", "rule")
	if len(fxIssues) != 2 {
		t.Errorf("expected 2 fixture issues (missing required + forbidden present), got %+v", fxIssues)
	}

	// 7. ExtractFrontmatterField on malformed frontmatter.
	if got := ExtractFrontmatterField("no frontmatter at all", "name"); got != "" {
		t.Errorf("expected empty ExtractFrontmatterField without frontmatter, got %q", got)
	}
}

func TestSkillEdge_LoadFixturesEmbeddedAndWorkspaceVerify(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// LoadRuleFixturesDir: missing dir, corrupt YAML, and non-YAML skip.
	if _, err := LoadRuleFixturesDir(filepath.Join(tmpDir, "missing-dir")); err == nil {
		t.Error("expected error for missing fixtures dir")
	}
	fxDir := filepath.Join(tmpDir, "fixtures")
	if err := fileutil.EnsureDir(fxDir); err != nil {
		t.Fatalf("EnsureDir fxDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(fxDir, "notes.txt"), []byte("ignored")); err != nil {
		t.Fatalf("WriteStandardFile notes.txt: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(fxDir, "bad.yaml"), []byte(":::invalid: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile bad.yaml: %v", err)
	}
	if _, err := LoadRuleFixturesDir(fxDir); err == nil {
		t.Error("expected error for corrupt fixture YAML")
	}

	// evaluateEmbeddedSkills: filter with no matches returns error; unfiltered succeeds.
	if _, err := evaluateEmbeddedSkills([]string{"nonexistent-embedded-skill-xyz"}, nil); err == nil {
		t.Error("expected error when no embedded skills match filter")
	}
	embeddedRes, err := evaluateEmbeddedSkills(nil, nil)
	if err != nil || len(embeddedRes) == 0 {
		t.Errorf("expected embedded skills results, got len=%d err=%v", len(embeddedRes), err)
	}

	// VerifyWorkspaceSkillSeals: missing skills dir, unreadable SKILL.md (directory), and invalid seal.
	emptyProj := filepath.Join(tmpDir, "empty-proj")
	if err := fileutil.EnsureDir(emptyProj); err != nil {
		t.Fatalf("EnsureDir emptyProj: %v", err)
	}
	sumEmpty, err := VerifyWorkspaceSkillSeals(emptyProj)
	if err != nil || sumEmpty.DirFound {
		t.Errorf("expected DirFound=false for empty project, got %+v err=%v", sumEmpty, err)
	}

	brokenProj := filepath.Join(tmpDir, "broken-proj")
	dirAsMD := filepath.Join(brokenProj, ".zqk", "skills", "dir-as-md", skillMarkdownFilename)
	badSeal := filepath.Join(brokenProj, ".zqk", "skills", "bad-seal")
	if err := fileutil.EnsureDir(dirAsMD); err != nil {
		t.Fatalf("EnsureDir dirAsMD: %v", err)
	}
	if err := fileutil.EnsureDir(badSeal); err != nil {
		t.Fatalf("EnsureDir badSeal: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(badSeal, skillMarkdownFilename), []byte("---\nname: bad-seal\nseal_hash: wrong\n---\n# Bad\n")); err != nil {
		t.Fatalf("WriteStandardFile badSeal: %v", err)
	}
	sumBroken, err := VerifyWorkspaceSkillSeals(brokenProj)
	if err != nil {
		t.Fatalf("VerifyWorkspaceSkillSeals brokenProj: %v", err)
	}
	if !sumBroken.DirFound || len(sumBroken.Failed) < 2 {
		t.Errorf("expected DirFound=true and >=2 failures (dir-as-SKILL.md + bad seal), got %+v", sumBroken)
	}

	// RunEval on embedded source with filter and on workspace with missing skill.
	if _, err := RunEval(EvalOptions{
		Embedded:   true,
		SkillNames: []string{"nonexistent-embedded-skill-xyz"},
	}); err == nil {
		t.Error("expected RunEval error for unmatched embedded skill")
	}
	if _, err := RunEval(EvalOptions{
		ProjectRoot: brokenProj,
		SkillNames:  []string{"missing-skill"},
	}); err != nil {
		// Workspace eval records missing skill as a failing result rather than returning an error.
		t.Errorf("unexpected RunEval workspace error: %v", err)
	}
}
