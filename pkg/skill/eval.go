// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// EvalSourceWorkspace identifies a skill evaluated from .zqk/skills/<name>/SKILL.md.
	EvalSourceWorkspace = "workspace"
	// EvalSourceEmbedded identifies a skill evaluated from the embedded bootstrap archive.
	EvalSourceEmbedded = "embedded"

	evalCategorySeal    = "seal"
	evalCategorySchema  = "schema"
	evalCategoryRules   = "rules"
	evalCategoryFixture = "fixture"

	embeddedDefaultSkillsDir = "scripts/default_agent_skills"
	skillMarkdownFilename    = "SKILL.md"
)

var (
	semverPattern = regexp.MustCompile(`^v?\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$`)
	headingRegex  = regexp.MustCompile(`^(#{1,6})\s+\S`)

	directProcessEditPattern = regexp.MustCompile(`(?i)\b(hand-?edit|edit|modify|rewrite|sed)\b[^.\n]*` + regexp.QuoteMeta(paths.ProcessDir))
	negationPattern          = regexp.MustCompile(`(?i)\b(never|do\s+not|don't|forbidden|prohibited|no\s+direct|violation|not|avoid|must\s+not)\b`)
	stalePlaceholderPattern  = regexp.MustCompile(`\{\{\s*TODO\s*\}\}|TODO_FILL_ME|TBD_SKILL`)
)

// EvalIssue represents a single validation finding discovered while evaluating a skill.
type EvalIssue struct {
	Category string `json:"category" yaml:"category"`
	Code     string `json:"code" yaml:"code"`
	Message  string `json:"message" yaml:"message"`
}

// EvalSkillResult holds the structured evaluation outcome for a single skill.
type EvalSkillResult struct {
	Skill    string      `json:"skill" yaml:"skill"`
	Source   string      `json:"source" yaml:"source"`
	Path     string      `json:"path,omitempty" yaml:"path,omitempty"`
	Version  string      `json:"version,omitempty" yaml:"version,omitempty"`
	SealOK   bool        `json:"seal_ok" yaml:"seal_ok"`
	SchemaOK bool        `json:"schema_ok" yaml:"schema_ok"`
	RulesOK  bool        `json:"rules_ok" yaml:"rules_ok"`
	Passed   bool        `json:"passed" yaml:"passed"`
	Issues   []EvalIssue `json:"issues,omitempty" yaml:"issues,omitempty"`
}

// EvalSummary aggregates pass/fail counts across evaluated skills.
type EvalSummary struct {
	Total        int `json:"total" yaml:"total"`
	Passed       int `json:"passed" yaml:"passed"`
	Failed       int `json:"failed" yaml:"failed"`
	SealFailed   int `json:"seal_failed" yaml:"seal_failed"`
	SchemaFailed int `json:"schema_failed" yaml:"schema_failed"`
	RulesFailed  int `json:"rules_failed" yaml:"rules_failed"`
}

// EvalReport is the top-level structured output of skill evaluation.
type EvalReport struct {
	OK      bool              `json:"ok" yaml:"ok"`
	Strict  bool              `json:"strict" yaml:"strict"`
	Summary EvalSummary       `json:"summary" yaml:"summary"`
	Skills  []EvalSkillResult `json:"skills" yaml:"skills"`
}

// RuleFixture declares deterministic keyword/pattern expectations for a skill.
type RuleFixture struct {
	Skill          string   `json:"skill" yaml:"skill"`
	Aliases        []string `json:"aliases,omitempty" yaml:"aliases,omitempty"`
	MustContain    []string `json:"must_contain,omitempty" yaml:"must_contain,omitempty"`
	MustNotContain []string `json:"must_not_contain,omitempty" yaml:"must_not_contain,omitempty"`
}

// EvalOptions configures a skill evaluation run.
type EvalOptions struct {
	ProjectRoot string
	SkillNames  []string
	All         bool
	Embedded    bool
	FixturesDir string
	Strict      bool
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Version     string `yaml:"version"`
	Seal        string `yaml:"seal"`
	SealHash    string `yaml:"seal_hash"`
	SealVersion string `yaml:"seal_version"`
	SealIssuer  string `yaml:"seal_issuer"`
	SealDate    string `yaml:"seal_date"`
}

type embeddedAgentSkillDoc struct {
	Kind                string `yaml:"kind"`
	SchemaVersion       string `yaml:"schema_version"`
	ID                  string `yaml:"id"`
	Title               string `yaml:"title"`
	Status              string `yaml:"status"`
	InstructionsSummary string `yaml:"instructions_summary"`
	Instructions        string `yaml:"instructions"`
}

// BuiltinRuleFixtures returns deterministic smoke-verification rule fixtures for known canonical kernel skills.
func BuiltinRuleFixtures() []RuleFixture {
	return []RuleFixture{
		{
			Skill:   "zqk-expert",
			Aliases: []string{"ASK-COMMUNITY-ZQK-EXPERT", "zqk_expert"},
			MustContain: []string{
				paths.ProcessDir,
				paths.CLIUsage("grep"),
				paths.CLIUsage("workflow whats-next"),
				paths.CLIUsage("do"),
				"seal",
			},
		},
		{
			Skill:   "community-object-steward",
			Aliases: []string{"ASK-COMMUNITY-OBJECT-STEWARD", "object_steward"},
			MustContain: []string{
				paths.ProcessDir,
				paths.CLIUsage("new"),
				paths.CLIUsage("object"),
			},
		},
		{
			Skill:   "community-code-craftsman",
			Aliases: []string{"ASK-COMMUNITY-CODE-CRAFTSMAN", "code_craftsman"},
			MustContain: []string{
				"fileutil",
				"TDD",
			},
		},
		{
			Skill:   "community-qa-verification",
			Aliases: []string{"ASK-COMMUNITY-QA-VERIFICATION", "qa_verification"},
			MustContain: []string{
				"done-gate",
				"test",
			},
		},
		{
			Skill:   "code-reviewer",
			Aliases: []string{"ASK-SYSTEM-CODE-REVIEWER", "code_reviewer"},
			MustContain: []string{
				"RULE n: <finding> -> <required fix>",
				"PASS",
				paths.ProcessDir + "/",
				"Fail-closed",
				"Resource hygiene",
			},
		},
	}
}

// LoadRuleFixturesDir loads external YAML rule fixture files from dir.
func LoadRuleFixturesDir(dir string) ([]RuleFixture, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, errfmt.Newf("read fixtures directory %s", dir).Wrap(err)
	}
	var fixtures []RuleFixture
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		fixturePath, perr := safepath.JoinUnderRoot(dir, entry.Name())
		if perr != nil {
			return nil, errfmt.Newf("invalid fixture path %s", entry.Name()).Wrap(perr)
		}
		raw, rerr := fileutil.ReadFile(fixturePath)
		if rerr != nil {
			return nil, errfmt.Newf("read fixture %s", fixturePath).Wrap(rerr)
		}
		var fx RuleFixture
		if uerr := yaml.Unmarshal(raw, &fx); uerr != nil {
			return nil, errfmt.Newf("parse fixture YAML %s", fixturePath).Wrap(uerr)
		}
		if strings.TrimSpace(fx.Skill) == "" {
			fx.Skill = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		}
		fixtures = append(fixtures, fx)
	}
	sort.Slice(fixtures, func(i, j int) bool {
		return fixtures[i].Skill < fixtures[j].Skill
	})
	return fixtures, nil
}

// EvaluateSkillMarkdown runs seal integrity, frontmatter schema, and deterministic rule-trigger
// checks against a single SKILL.md document.
func EvaluateSkillMarkdown(expectedSlug, source, path, content string, extraFixtures []RuleFixture) EvalSkillResult {
	res := EvalSkillResult{
		Skill:    expectedSlug,
		Source:   source,
		Path:     path,
		SealOK:   true,
		SchemaOK: true,
		RulesOK:  true,
	}

	// 1. Seal integrity check via VerifySeal.
	sealRes := VerifySeal(content)
	if !sealRes.Valid {
		res.SealOK = false
		res.Issues = append(res.Issues, EvalIssue{
			Category: evalCategorySeal,
			Code:     "seal_invalid",
			Message:  sealRes.Error,
		})
	} else {
		res.Version = sealRes.Version
	}

	// 2. Frontmatter schema & body structure validation.
	body, schemaIssues, fmVersion := validateSkillSchema(expectedSlug, content)
	if res.Version == "" && fmVersion != "" {
		res.Version = fmVersion
	}
	if len(schemaIssues) > 0 {
		res.SchemaOK = false
		res.Issues = append(res.Issues, schemaIssues...)
	}

	// 3. Deterministic rule-trigger and body hygiene checks.
	finalizeRuleEval(&res, validateSkillRules(expectedSlug, body, extraFixtures))
	return res
}

func finalizeRuleEval(res *EvalSkillResult, ruleIssues []EvalIssue) {
	if len(ruleIssues) > 0 {
		res.RulesOK = false
		res.Issues = append(res.Issues, ruleIssues...)
	}
	res.Passed = res.SealOK && res.SchemaOK && res.RulesOK
}

// EvaluateEmbeddedAgentSkillYAML validates an embedded scripts/default_agent_skills/*.yaml
// template from the bootstrap archive.
func EvaluateEmbeddedAgentSkillYAML(filename string, raw []byte, extraFixtures []RuleFixture) EvalSkillResult {
	slug := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	res := EvalSkillResult{
		Skill:    slug,
		Source:   EvalSourceEmbedded,
		Path:     filepath.ToSlash(filepath.Join(embeddedDefaultSkillsDir, filename)),
		SealOK:   true,
		SchemaOK: true,
		RulesOK:  true,
	}

	var doc embeddedAgentSkillDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		res.SealOK = false
		res.SchemaOK = false
		res.RulesOK = false
		res.Issues = append(res.Issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "invalid_yaml",
			Message:  fmt.Sprintf("parse embedded skill YAML: %v", err),
		})
		return res
	}

	if strings.TrimSpace(doc.ID) != "" {
		res.Skill = strings.TrimSpace(doc.ID)
	}
	res.Version = strings.TrimSpace(doc.SchemaVersion)

	if schemaIssues := validateEmbeddedAgentSkillSchema(doc); len(schemaIssues) > 0 {
		res.SchemaOK = false
		res.Issues = append(res.Issues, schemaIssues...)
	}

	if strings.TrimSpace(doc.Instructions) != "" {
		if sealIssue := verifyEmbeddedSkillSealRoundTrip(slug, doc); sealIssue != nil {
			res.SealOK = false
			res.Issues = append(res.Issues, *sealIssue)
		}
	}

	// Rule-trigger and hygiene validation against instructions body.
	ruleIssues := validateSkillRules(res.Skill, doc.Instructions, extraFixtures)
	if len(ruleIssues) == 0 && slug != res.Skill {
		ruleIssues = validateSkillRules(slug, doc.Instructions, extraFixtures)
	}
	finalizeRuleEval(&res, ruleIssues)
	return res
}

func validateEmbeddedAgentSkillSchema(doc embeddedAgentSkillDoc) []EvalIssue {
	var issues []EvalIssue
	if strings.TrimSpace(doc.Kind) != "agent_skill" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "invalid_kind",
			Message:  fmt.Sprintf("expected kind=agent_skill, got %q", doc.Kind),
		})
	}
	if strings.TrimSpace(doc.ID) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_id",
			Message:  "embedded agent_skill missing required id",
		})
	}
	if strings.TrimSpace(doc.Title) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_title",
			Message:  "embedded agent_skill missing required title",
		})
	}
	if strings.TrimSpace(doc.InstructionsSummary) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_description",
			Message:  "embedded agent_skill missing instructions_summary",
		})
	}
	if !semverPattern.MatchString(strings.TrimSpace(doc.SchemaVersion)) {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "invalid_version",
			Message:  fmt.Sprintf("embedded agent_skill schema_version %q is not semver-like", doc.SchemaVersion),
		})
	}
	if strings.TrimSpace(doc.Instructions) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "empty_body",
			Message:  "embedded agent_skill instructions body is empty",
		})
	} else if !hasMarkdownHeading(doc.Instructions) {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_heading",
			Message:  "embedded agent_skill instructions must contain at least one markdown heading",
		})
	}
	return issues
}

func verifyEmbeddedSkillSealRoundTrip(slug string, doc embeddedAgentSkillDoc) *EvalIssue {
	sealed, hash := SealContent(
		fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", slug, singleLineSafe(doc.InstructionsSummary), doc.Instructions),
		"1.0.0",
		"system:embedded-eval",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	)
	if hash == "" {
		return &EvalIssue{
			Category: evalCategorySeal,
			Code:     "seal_roundtrip_failed",
			Message:  "embedded skill seal roundtrip produced empty hash",
		}
	}
	if vres := VerifySeal(sealed); !vres.Valid {
		return &EvalIssue{
			Category: evalCategorySeal,
			Code:     "seal_roundtrip_failed",
			Message:  vres.Error,
		}
	}
	return nil
}

// RunEval evaluates workspace and/or embedded kernel skills according to opts.
func RunEval(opts EvalOptions) (*EvalReport, error) {
	var extraFixtures []RuleFixture
	if strings.TrimSpace(opts.FixturesDir) != "" {
		loaded, err := LoadRuleFixturesDir(opts.FixturesDir)
		if err != nil {
			return nil, err
		}
		extraFixtures = loaded
	}

	report := &EvalReport{
		OK:     true,
		Strict: opts.Strict,
		Skills: make([]EvalSkillResult, 0),
	}

	if opts.Embedded {
		embeddedResults, err := evaluateEmbeddedSkills(opts.SkillNames, extraFixtures)
		if err != nil {
			return nil, err
		}
		for _, r := range embeddedResults {
			appendEvalResult(report, r)
		}
		return report, nil
	}

	skillsBase := filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	targets, err := resolveWorkspaceEvalTargets(skillsBase, opts.SkillNames, opts.All)
	if err != nil {
		return nil, err
	}

	for _, name := range targets {
		entry := evaluateWorkspaceSkill(skillsBase, name, extraFixtures)
		appendEvalResult(report, entry)
	}

	return report, nil
}

func appendEvalResult(report *EvalReport, res EvalSkillResult) {
	report.Skills = append(report.Skills, res)
	report.Summary.Total++
	if res.Passed {
		report.Summary.Passed++
		return
	}
	report.OK = false
	report.Summary.Failed++
	if !res.SealOK {
		report.Summary.SealFailed++
	}
	if !res.SchemaOK {
		report.Summary.SchemaFailed++
	}
	if !res.RulesOK {
		report.Summary.RulesFailed++
	}
}

func resolveWorkspaceEvalTargets(skillsBase string, skillNames []string, allFlag bool) ([]string, error) {
	if allFlag && len(skillNames) > 0 {
		return nil, errfmt.Errorf("cannot specify both a skill name and --all")
	}
	if len(skillNames) > 0 {
		out := make([]string, 0, len(skillNames))
		for _, n := range skillNames {
			trimmed := strings.TrimSpace(n)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, nil
	}

	names, err := DiscoverWorkspaceSkillNames(skillsBase)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errfmt.Errorf("no skill packs found under %s", skillsBase)
	}
	return names, nil
}

// DiscoverWorkspaceSkillNames lists sorted skill directory names under skillsBase
// (including symlinked skill directories) that contain a SKILL.md manifest.
func DiscoverWorkspaceSkillNames(skillsBase string) ([]string, error) {
	entries, err := fileutil.ReadDir(skillsBase)
	if err != nil {
		return nil, errfmt.Newf("read skills directory %s", skillsBase).Wrap(err)
	}
	var names []string
	for _, entry := range entries {
		if !isSkillDirectoryEntry(skillsBase, entry) {
			continue
		}
		skillMD := filepath.Join(skillsBase, entry.Name(), skillMarkdownFilename)
		if fileutil.Exists(skillMD) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func evaluateWorkspaceSkill(skillsBase, name string, extraFixtures []RuleFixture) EvalSkillResult {
	skillPath, err := safepath.JoinUnderRoot(skillsBase, name, skillMarkdownFilename)
	if err != nil {
		return EvalSkillResult{
			Skill:  name,
			Source: EvalSourceWorkspace,
			Issues: []EvalIssue{{
				Category: evalCategorySchema,
				Code:     "invalid_path",
				Message:  fmt.Sprintf("invalid skill path: %v", err),
			}},
		}
	}
	raw, err := fileutil.ReadFile(skillPath)
	if err != nil {
		return EvalSkillResult{
			Skill:  name,
			Source: EvalSourceWorkspace,
			Path:   skillPath,
			Issues: []EvalIssue{{
				Category: evalCategorySchema,
				Code:     "read_failed",
				Message:  fmt.Sprintf("read skill file: %v", err),
			}},
		}
	}
	res := EvaluateSkillMarkdown(name, EvalSourceWorkspace, skillPath, string(raw), extraFixtures)
	projectRoot := filepath.Dir(filepath.Dir(skillsBase))
	if _, ksErr := CheckKernelSourceStatus(projectRoot, string(raw)); ksErr != nil {
		res.RulesOK = false
		res.Passed = false
		res.Issues = append(res.Issues, EvalIssue{
			Category: evalCategoryRules,
			Code:     "kernel_source_inactive",
			Message:  ksErr.Error(),
		})
	}
	return res
}

func evaluateEmbeddedSkills(filterNames []string, extraFixtures []RuleFixture) ([]EvalSkillResult, error) {
	files, err := bootstrap.ReadEmbeddedDir(embeddedDefaultSkillsDir)
	if err != nil {
		return nil, errfmt.Newf("read embedded default skills").Wrap(err)
	}

	filterSet := make(map[string]bool, len(filterNames))
	for _, n := range filterNames {
		if s := strings.ToLower(strings.TrimSpace(n)); s != "" {
			filterSet[s] = true
		}
	}

	keys := make([]string, 0, len(files))
	for k := range files {
		if strings.HasSuffix(strings.ToLower(k), ".yaml") || strings.HasSuffix(strings.ToLower(k), ".yml") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	var results []EvalSkillResult
	for _, filename := range keys {
		res := EvaluateEmbeddedAgentSkillYAML(filename, files[filename], extraFixtures)
		if len(filterSet) > 0 {
			slug := strings.ToLower(strings.TrimSuffix(filename, filepath.Ext(filename)))
			if !filterSet[strings.ToLower(res.Skill)] && !filterSet[slug] {
				continue
			}
		}
		results = append(results, res)
	}

	// Also evaluate any embedded SKILL.md files present in the bootstrap manifest.
	for _, mpath := range bootstrap.ManifestPaths() {
		clean := strings.TrimPrefix(filepath.ToSlash(mpath), "./")
		if !strings.HasSuffix(clean, "/"+skillMarkdownFilename) && clean != skillMarkdownFilename {
			continue
		}
		raw, rerr := bootstrap.ReadEmbeddedFile(clean)
		if rerr != nil {
			return nil, errfmt.Newf("read embedded skill markdown %s", clean).Wrap(rerr)
		}
		slug := filepath.Base(filepath.Dir(clean))
		if slug == "." || slug == "/" {
			slug = skillMarkdownFilename
		}
		if len(filterSet) > 0 && !filterSet[strings.ToLower(slug)] {
			continue
		}
		results = append(results, EvaluateSkillMarkdown(slug, EvalSourceEmbedded, clean, string(raw), extraFixtures))
	}

	if len(results) == 0 {
		if len(filterSet) > 0 {
			return nil, errfmt.Errorf("no embedded skills matched %v", filterNames)
		}
		return nil, errfmt.Errorf("no embedded skills found in bootstrap archive")
	}
	return results, nil
}

func validateSkillSchema(expectedSlug, content string) (string, []EvalIssue, string) {
	var issues []EvalIssue
	parts := strings.SplitN(content, "---", 3)
	if len(parts) < 3 || strings.TrimSpace(parts[0]) != "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_frontmatter",
			Message:  "SKILL.md must begin with YAML frontmatter delimited by ---",
		})
		return content, issues, ""
	}

	fm, err := parseSkillFrontmatter(parts[1])
	if err != nil {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "frontmatter_yaml_invalid",
			Message:  fmt.Sprintf("invalid frontmatter YAML: %v", err),
		})
		return parts[2], issues, ""
	}

	name := strings.TrimSpace(fm.Name)
	if name == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_name",
			Message:  "frontmatter missing required field: name",
		})
	} else if expectedSlug != "" && name != expectedSlug {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "name_slug_mismatch",
			Message:  fmt.Sprintf("frontmatter name %q does not match directory slug %q", name, expectedSlug),
		})
	}

	if strings.TrimSpace(fm.Description) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_description",
			Message:  "frontmatter missing required field: description",
		})
	}

	version := strings.TrimSpace(fm.SealVersion)
	if version == "" {
		version = strings.TrimSpace(fm.Version)
	}
	if version == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_version",
			Message:  "frontmatter missing required version or seal_version field",
		})
	} else if !semverPattern.MatchString(version) {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "invalid_version",
			Message:  fmt.Sprintf("version %q is not semver-like (expected e.g. 1.0.0)", version),
		})
	}

	if strings.TrimSpace(fm.SealHash) == "" && strings.TrimSpace(fm.Seal) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_seal",
			Message:  "frontmatter missing required seal_hash (or seal) field",
		})
	}

	body := parts[2]
	if strings.TrimSpace(body) == "" {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "empty_body",
			Message:  "skill markdown body is empty",
		})
	} else if !hasMarkdownHeading(body) {
		issues = append(issues, EvalIssue{
			Category: evalCategorySchema,
			Code:     "missing_heading",
			Message:  "skill markdown body must contain at least one heading",
		})
	}

	return body, issues, version
}

func validateSkillRules(skillName, body string, extraFixtures []RuleFixture) []EvalIssue {
	var issues []EvalIssue

	// 1. Check empty markdown sections and forbidden/stale patterns outside code fences.
	lines := strings.Split(body, "\n")
	inFence := false
	inNegatedTable := false
	pendingHeadingLevel := 0
	pendingHeadingText := ""
	sectionHasContent := false

	for idx, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			inNegatedTable = false
			if pendingHeadingLevel > 0 {
				sectionHasContent = true
			}
			continue
		}
		if inFence {
			if pendingHeadingLevel > 0 {
				sectionHasContent = true
			}
			continue
		}

		if m := headingRegex.FindStringSubmatch(trimmed); m != nil {
			inNegatedTable = false
			level := len(m[1])
			if pendingHeadingLevel > 0 && !sectionHasContent && level <= pendingHeadingLevel {
				issues = append(issues, EvalIssue{
					Category: evalCategoryRules,
					Code:     "empty_section",
					Message:  fmt.Sprintf("empty markdown section %q has no content before next heading", pendingHeadingText),
				})
			}
			pendingHeadingLevel = level
			pendingHeadingText = trimmed
			sectionHasContent = false
			continue
		}

		if strings.HasPrefix(trimmed, "|") {
			if negationPattern.MatchString(trimmed) {
				inNegatedTable = true
			}
		} else {
			inNegatedTable = false
		}

		if trimmed != "" {
			if pendingHeadingLevel > 0 {
				sectionHasContent = true
			}
			if directProcessEditPattern.MatchString(trimmed) && !negationPattern.MatchString(trimmed) && !inNegatedTable {
				issues = append(issues, EvalIssue{
					Category: evalCategoryRules,
					Code:     "forbidden_direct_process_edit",
					Message:  fmt.Sprintf("line %d advocates direct process dir edit without negation: %q", idx+1, trimmed),
				})
			}
			if stalePlaceholderPattern.MatchString(trimmed) {
				issues = append(issues, EvalIssue{
					Category: evalCategoryRules,
					Code:     "stale_placeholder",
					Message:  fmt.Sprintf("line %d contains unreplaced placeholder token", idx+1),
				})
			}
		}
	}

	if pendingHeadingLevel > 0 && !sectionHasContent {
		issues = append(issues, EvalIssue{
			Category: evalCategoryRules,
			Code:     "empty_section",
			Message:  fmt.Sprintf("trailing markdown section %q has no content", pendingHeadingText),
		})
	}

	// 2. Built-in deterministic smoke assertions for known skills.
	lowerBody := strings.ToLower(body)
	for _, fx := range BuiltinRuleFixtures() {
		if !fixtureMatchesSkill(fx, skillName) {
			continue
		}
		issues = append(issues, evaluateFixture(fx, lowerBody, evalCategoryRules)...)
	}

	// 3. External --fixtures assertions if provided.
	for _, fx := range extraFixtures {
		if !fixtureMatchesSkill(fx, skillName) {
			continue
		}
		issues = append(issues, evaluateFixture(fx, lowerBody, evalCategoryFixture)...)
	}

	return issues
}

func evaluateFixture(fx RuleFixture, lowerBody, category string) []EvalIssue {
	var issues []EvalIssue
	for _, needle := range fx.MustContain {
		if strings.TrimSpace(needle) == "" {
			continue
		}
		if !strings.Contains(lowerBody, strings.ToLower(needle)) {
			issues = append(issues, EvalIssue{
				Category: category,
				Code:     "missing_required_directive",
				Message:  fmt.Sprintf("skill %q missing expected directive/keyword %q", fx.Skill, needle),
			})
		}
	}
	for _, forbidden := range fx.MustNotContain {
		if strings.TrimSpace(forbidden) == "" {
			continue
		}
		if strings.Contains(lowerBody, strings.ToLower(forbidden)) {
			issues = append(issues, EvalIssue{
				Category: category,
				Code:     "forbidden_directive_present",
				Message:  fmt.Sprintf("skill %q contains forbidden pattern %q", fx.Skill, forbidden),
			})
		}
	}
	return issues
}

func fixtureMatchesSkill(fx RuleFixture, skillName string) bool {
	target := strings.ToLower(strings.TrimSpace(skillName))
	if target == "" {
		return false
	}
	if strings.ToLower(strings.TrimSpace(fx.Skill)) == target {
		return true
	}
	for _, alias := range fx.Aliases {
		if strings.ToLower(strings.TrimSpace(alias)) == target {
			return true
		}
	}
	return false
}

func hasMarkdownHeading(body string) bool {
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if headingRegex.MatchString(trimmed) {
			return true
		}
	}
	return false
}

func singleLineSafe(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "---", "--")
}

// parseSkillFrontmatter parses YAML frontmatter, falling back to a line-oriented
// key-value parser when a single-line markdown scalar contains an unquoted colon
// (e.g. `description: CLI-only CAS: mint/update/promote...`).
func parseSkillFrontmatter(raw string) (skillFrontmatter, error) {
	var fm skillFrontmatter
	if err := yaml.Unmarshal([]byte(raw), &fm); err == nil {
		return fm, nil
	} else {
		fallback, ok := parseFrontmatterFallback(raw)
		if !ok {
			return skillFrontmatter{}, err
		}
		return fallback, nil
	}
}

func parseFrontmatterFallback(raw string) (skillFrontmatter, bool) {
	var fm skillFrontmatter
	var activeKey string
	var multiline []string
	seenAny := false

	assign := func(key, val string) {
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch key {
		case "name":
			fm.Name = val
		case "description":
			fm.Description = val
		case "version":
			fm.Version = val
		case "seal":
			fm.Seal = val
		case "seal_hash":
			fm.SealHash = val
		case "seal_version":
			fm.SealVersion = val
		case "seal_issuer":
			fm.SealIssuer = val
		case "seal_date":
			fm.SealDate = val
		}
	}

	flush := func() {
		if activeKey != "" {
			assign(activeKey, strings.Join(multiline, " "))
			activeKey = ""
			multiline = nil
		}
	}

	for _, line := range strings.Split(raw, "\n") {
		if activeKey != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			if t := strings.TrimSpace(line); t != "" {
				multiline = append(multiline, t)
			}
			continue
		}
		flush()

		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colonIdx := strings.Index(trimmed, ":")
		if colonIdx <= 0 {
			return skillFrontmatter{}, false
		}
		key := strings.TrimSpace(trimmed[:colonIdx])
		val := strings.TrimSpace(trimmed[colonIdx+1:])
		seenAny = true
		if val == ">" || val == ">-" || val == "|" || val == "|-" {
			activeKey = key
			multiline = nil
			continue
		}
		assign(key, val)
	}
	flush()
	return fm, seenAny
}
