// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// ReleaseNotesCategory classifies a commit into a deterministic release-notes section.
type ReleaseNotesCategory string

const (
	// CategoryFeatures groups user-facing feature additions (feat).
	CategoryFeatures ReleaseNotesCategory = "features"
	// CategoryFixes groups bug fixes and reverts (fix, revert).
	CategoryFixes ReleaseNotesCategory = "fixes"
	// CategoryPerfCI groups performance, CI, build, and test improvements (perf, ci, build, test).
	CategoryPerfCI ReleaseNotesCategory = "perf_ci"
	// CategoryDocsMaint groups documentation, refactoring, chores, and uncategorized maintenance.
	CategoryDocsMaint ReleaseNotesCategory = "docs_maintenance"

	titleFeatures  = "Features"
	titleFixes     = "Fixes"
	titlePerfCI    = "Performance & CI"
	titleDocsMaint = "Docs & Maintenance"

	defaultToRef          = "HEAD"
	gitLogTimeout         = 30 * time.Second
	gitRecordSeparator    = "\x1e"
	gitFieldSeparator     = "\x1f"
	gitLogFormatArg       = "--format=%H%x1f%s%x1f%b%x1e"
	releaseDateLayout     = "January 2, 2006"
	shortHashLength       = 9
	breakingChangeMarker  = "BREAKING CHANGE:"
	breakingChangeMarker2 = "BREAKING-CHANGE:"
)

var (
	orderedCategories = []ReleaseNotesCategory{
		CategoryFeatures,
		CategoryFixes,
		CategoryPerfCI,
		CategoryDocsMaint,
	}

	categoryTitles = map[ReleaseNotesCategory]string{
		CategoryFeatures:  titleFeatures,
		CategoryFixes:     titleFixes,
		CategoryPerfCI:    titlePerfCI,
		CategoryDocsMaint: titleDocsMaint,
	}

	leadingBracketTagRe        = regexp.MustCompile(`^(?:\[[^\]]+\]\s*)+`)
	conventionalCommitRe       = regexp.MustCompile(`^([a-zA-Z]+)(?:\(([^)]+)\))?(!)?:\s*(.+)$`)
	prNumberRe                 = regexp.MustCompile(`(?:^|[\s(\[,/;])#(\d+)\b`)
	bliIDRe                    = regexp.MustCompile(`\bBLI-[A-Za-z0-9][A-Za-z0-9_-]*\b`)
	trailingPRParensRe         = regexp.MustCompile(`\s*\((?:PR\s*)?#\d+(?:\s*,\s*(?:PR\s*)?#\d+)*\)\s*$`)
	bracketedBLIRe             = regexp.MustCompile(`\s*[\[(]BLI-[A-Za-z0-9][A-Za-z0-9_-]*[\])]\s*`)
	parenthesizedInternalIDsRe = regexp.MustCompile(`\s*\(\s*` + internalKernelIDPatternRaw + `(?:\s*[,;/]\s*` + internalKernelIDPatternRaw + `)*\s*\)`)
	bracketedInternalIDsRe     = regexp.MustCompile(`\s*\[\s*` + internalKernelIDPatternRaw + `(?:\s*[,;/]\s*` + internalKernelIDPatternRaw + `)*\s*\]`)
	leadingGroupSepRe          = regexp.MustCompile(`([(\[])\s*[,;/]+\s*`)
	trailingGroupSepRe         = regexp.MustCompile(`\s*[,;/]+\s*([)\]])`)
	emptyParensRe              = regexp.MustCompile(`\s*\(\s*\)`)
	emptyBracketsRe            = regexp.MustCompile(`\s*\[\s*\]`)
	spaceBeforeCloseGroupRe    = regexp.MustCompile(`\s+([)\]])`)
	spaceAfterOpenGroupRe      = regexp.MustCompile(`([(\[])\s+`)
	multiSpaceRe               = regexp.MustCompile(`\s{2,}`)
)

// ReleaseNotesCommit represents a raw git commit record supplied to the synthesizer.
type ReleaseNotesCommit struct {
	Hash    string `json:"hash" yaml:"hash"`
	Subject string `json:"subject" yaml:"subject"`
	Body    string `json:"body,omitempty" yaml:"body,omitempty"`
}

// ReleaseNotesEntry represents a parsed, categorized commit entry.
type ReleaseNotesEntry struct {
	Hash        string               `json:"hash" yaml:"hash"`
	ShortHash   string               `json:"short_hash" yaml:"short_hash"`
	Type        string               `json:"type,omitempty" yaml:"type,omitempty"`
	Scope       string               `json:"scope,omitempty" yaml:"scope,omitempty"`
	Breaking    bool                 `json:"breaking,omitempty" yaml:"breaking,omitempty"`
	Category    ReleaseNotesCategory `json:"category" yaml:"category"`
	Description string               `json:"description" yaml:"description"`
	RawSubject  string               `json:"raw_subject" yaml:"raw_subject"`
	PRNumbers   []string             `json:"pr_numbers,omitempty" yaml:"pr_numbers,omitempty"`
	BLIIDs      []string             `json:"bli_ids,omitempty" yaml:"bli_ids,omitempty"`
}

// ReleaseNotesSection groups categorized entries under a deterministic heading.
type ReleaseNotesSection struct {
	Category ReleaseNotesCategory `json:"category" yaml:"category"`
	Title    string               `json:"title" yaml:"title"`
	Entries  []ReleaseNotesEntry  `json:"entries" yaml:"entries"`
}

// ReleaseNotesSynthOptions configures deterministic release-notes synthesis.
type ReleaseNotesSynthOptions struct {
	RepoRoot         string
	Version          string
	FromRef          string
	ToRef            string
	Date             string
	StripInternalIDs bool
	// Commits allows callers and unit tests to inject commits directly without invoking git.
	Commits []ReleaseNotesCommit
}

// ReleaseNotesDraft holds the structured and rendered output of release-notes synthesis.
type ReleaseNotesDraft struct {
	Version          string                `json:"version" yaml:"version"`
	TargetDate       string                `json:"target_date" yaml:"target_date"`
	FromRef          string                `json:"from_ref,omitempty" yaml:"from_ref,omitempty"`
	ToRef            string                `json:"to_ref" yaml:"to_ref"`
	CommitRange      string                `json:"commit_range" yaml:"commit_range"`
	CommitCount      int                   `json:"commit_count" yaml:"commit_count"`
	Sections         []ReleaseNotesSection `json:"sections" yaml:"sections"`
	PRNumbers        []string              `json:"pr_numbers,omitempty" yaml:"pr_numbers,omitempty"`
	BLIIDs           []string              `json:"bli_ids,omitempty" yaml:"bli_ids,omitempty"`
	StripInternalIDs bool                  `json:"strip_internal_ids" yaml:"strip_internal_ids"`
	Markdown         string                `json:"markdown" yaml:"markdown"`
}

// CategoryTitle returns the display title for a ReleaseNotesCategory.
func CategoryTitle(cat ReleaseNotesCategory) string {
	if title, ok := categoryTitles[cat]; ok {
		return title
	}
	return titleDocsMaint
}

// ClassifyConventionalCommit maps a conventional commit type to its release-notes category.
func ClassifyConventionalCommit(commitType string) ReleaseNotesCategory {
	switch strings.ToLower(strings.TrimSpace(commitType)) {
	case "feat":
		return CategoryFeatures
	case "fix", "revert":
		return CategoryFixes
	case "perf", "ci", "build", "test":
		return CategoryPerfCI
	default:
		return CategoryDocsMaint
	}
}

// ExtractPRNumbers extracts unique, numerically sorted PR numbers (formatted as "#NNNN")
// from the provided text fragments.
func ExtractPRNumbers(texts ...string) []string {
	seen := make(map[int]struct{})
	var nums []int
	for _, text := range texts {
		matches := prNumberRe.FindAllStringSubmatch(text, -1)
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			n, err := strconv.Atoi(m[1])
			if err != nil || n <= 0 {
				continue
			}
			if _, exists := seen[n]; !exists {
				seen[n] = struct{}{}
				nums = append(nums, n)
			}
		}
	}
	if len(nums) == 0 {
		return nil
	}
	sort.Ints(nums)
	out := make([]string, len(nums))
	for i, n := range nums {
		out[i] = fmt.Sprintf("#%d", n)
	}
	return out
}

// ExtractBLIIDs extracts unique, lexicographically sorted BLI-* identifiers
// from the provided text fragments.
func ExtractBLIIDs(texts ...string) []string {
	seen := make(map[string]struct{})
	var ids []string
	for _, text := range texts {
		matches := bliIDRe.FindAllString(text, -1)
		for _, id := range matches {
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return ids
}

// ParseReleaseNotesCommit parses a raw commit into a structured ReleaseNotesEntry.
func ParseReleaseNotesCommit(c ReleaseNotesCommit) ReleaseNotesEntry {
	hash := strings.TrimSpace(c.Hash)
	shortHash := hash
	if len(shortHash) > shortHashLength {
		shortHash = shortHash[:shortHashLength]
	}

	rawSubject := strings.TrimSpace(c.Subject)
	body := strings.TrimSpace(c.Body)

	prs := ExtractPRNumbers(rawSubject, body)
	blis := ExtractBLIIDs(rawSubject, body)

	normalized := strings.TrimSpace(leadingBracketTagRe.ReplaceAllString(rawSubject, ""))
	commitType := ""
	scope := ""
	breaking := false
	desc := normalized

	if m := conventionalCommitRe.FindStringSubmatch(normalized); len(m) == 5 {
		commitType = strings.ToLower(strings.TrimSpace(m[1]))
		scope = strings.TrimSpace(m[2])
		breaking = m[3] == "!"
		desc = strings.TrimSpace(m[4])
	}

	if !breaking && (strings.Contains(body, breakingChangeMarker) || strings.Contains(body, breakingChangeMarker2)) {
		breaking = true
	}

	desc = cleanCommitDescription(desc)
	if desc == "" {
		desc = rawSubject
	}

	return ReleaseNotesEntry{
		Hash:        hash,
		ShortHash:   shortHash,
		Type:        commitType,
		Scope:       scope,
		Breaking:    breaking,
		Category:    ClassifyConventionalCommit(commitType),
		Description: desc,
		RawSubject:  rawSubject,
		PRNumbers:   prs,
		BLIIDs:      blis,
	}
}

func cleanCommitDescription(desc string) string {
	cleaned := trailingPRParensRe.ReplaceAllString(desc, "")
	cleaned = bracketedBLIRe.ReplaceAllString(cleaned, " ")
	cleaned = multiSpaceRe.ReplaceAllString(cleaned, " ")
	return strings.TrimSpace(cleaned)
}

func scrubInternalIDs(text string) string {
	if !internalKernelIDPattern.MatchString(text) {
		return strings.TrimSpace(multiSpaceRe.ReplaceAllString(text, " "))
	}
	scrubbed := parenthesizedInternalIDsRe.ReplaceAllString(text, "")
	scrubbed = bracketedInternalIDsRe.ReplaceAllString(scrubbed, "")
	if internalKernelIDPattern.MatchString(scrubbed) {
		scrubbed = internalKernelIDPattern.ReplaceAllString(scrubbed, "")
		scrubbed = leadingGroupSepRe.ReplaceAllString(scrubbed, "$1")
		scrubbed = trailingGroupSepRe.ReplaceAllString(scrubbed, "$1")
		scrubbed = spaceAfterOpenGroupRe.ReplaceAllString(scrubbed, "$1")
		scrubbed = spaceBeforeCloseGroupRe.ReplaceAllString(scrubbed, "$1")
		scrubbed = emptyParensRe.ReplaceAllString(scrubbed, "")
		scrubbed = emptyBracketsRe.ReplaceAllString(scrubbed, "")
	}
	scrubbed = multiSpaceRe.ReplaceAllString(scrubbed, " ")
	return strings.TrimSpace(scrubbed)
}

// SynthesizeReleaseNotes builds a deterministic ReleaseNotesDraft from git history
// (or injected opts.Commits) and renders Markdown matching docs/releases/vX.Y.Z.md conventions.
func SynthesizeReleaseNotes(opts ReleaseNotesSynthOptions) (*ReleaseNotesDraft, error) {
	version := strings.TrimSpace(opts.Version)
	if !preflightVersionPattern.MatchString(version) {
		return nil, fmt.Errorf("invalid release version %q: must match vMAJOR.MINOR.PATCH", version)
	}

	toRef := strings.TrimSpace(opts.ToRef)
	if toRef == "" {
		toRef = defaultToRef
	}
	fromRef := strings.TrimSpace(opts.FromRef)

	targetDate := strings.TrimSpace(opts.Date)
	if targetDate == "" {
		targetDate = time.Now().UTC().Format(releaseDateLayout)
	}

	commits := opts.Commits
	if commits == nil {
		if err := strutil.ErrorOnBlank(opts.RepoRoot, "repository root cannot be blank"); err != nil {
			return nil, err
		}
		if fromRef == "" {
			resolvedTag, err := resolvePreviousSemVerTag(opts.RepoRoot, version, toRef)
			if err != nil {
				return nil, err
			}
			fromRef = resolvedTag
		}
		commitRange := formatCommitRange(fromRef, toRef)
		loaded, err := loadGitCommits(opts.RepoRoot, commitRange)
		if err != nil {
			return nil, err
		}
		commits = loaded
	}

	commitRange := formatCommitRange(fromRef, toRef)

	byCategory := make(map[ReleaseNotesCategory][]ReleaseNotesEntry, len(orderedCategories))
	allPRTexts := make([]string, 0, len(commits))
	allBLITexts := make([]string, 0, len(commits))

	for _, c := range commits {
		if strings.TrimSpace(c.Subject) == "" && strings.TrimSpace(c.Hash) == "" {
			continue
		}
		entry := ParseReleaseNotesCommit(c)
		byCategory[entry.Category] = append(byCategory[entry.Category], entry)
		allPRTexts = append(allPRTexts, entry.PRNumbers...)
		allBLITexts = append(allBLITexts, entry.BLIIDs...)
	}

	sections := make([]ReleaseNotesSection, 0, len(orderedCategories))
	totalEntries := 0
	for _, cat := range orderedCategories {
		entries := byCategory[cat]
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].Scope != entries[j].Scope {
				return strings.ToLower(entries[i].Scope) < strings.ToLower(entries[j].Scope)
			}
			di := strings.ToLower(entries[i].Description)
			dj := strings.ToLower(entries[j].Description)
			if di != dj {
				return di < dj
			}
			return entries[i].Hash < entries[j].Hash
		})
		totalEntries += len(entries)
		sections = append(sections, ReleaseNotesSection{
			Category: cat,
			Title:    CategoryTitle(cat),
			Entries:  entries,
		})
	}

	draft := &ReleaseNotesDraft{
		Version:          version,
		TargetDate:       targetDate,
		FromRef:          fromRef,
		ToRef:            toRef,
		CommitRange:      commitRange,
		CommitCount:      totalEntries,
		Sections:         sections,
		PRNumbers:        ExtractPRNumbers(allPRTexts...),
		BLIIDs:           ExtractBLIIDs(allBLITexts...),
		StripInternalIDs: opts.StripInternalIDs,
	}
	draft.Markdown = RenderReleaseNotesMarkdown(draft)
	return draft, nil
}

// RenderReleaseNotesMarkdown renders a ReleaseNotesDraft into deterministic Markdown
// aligned with docs/releases/vX.Y.Z.md and ReleaseNotesChecker required sections.
func RenderReleaseNotesMarkdown(draft *ReleaseNotesDraft) string {
	if draft == nil {
		return ""
	}

	var b strings.Builder

	fmt.Fprintf(&b, "# Release Notes: ZQK Knowledge Kernel %s — Draft Release Notes\n\n", draft.Version)
	fmt.Fprintf(&b, "**Release Version**: `%s`  \n", draft.Version)
	fmt.Fprintf(&b, "**Target Date**: %s  \n", draft.TargetDate)
	fmt.Fprintf(&b, "**Commit Range**: `%s` (%d %s)\n\n", draft.CommitRange, draft.CommitCount, strutil.Pluralize("commit", draft.CommitCount))
	b.WriteString("---\n\n")

	b.WriteString("## Highlights & Strategic Capabilities\n\n")
	if draft.CommitCount == 0 {
		fmt.Fprintf(&b, "No commits were found in `%s` for `%s`.\n\n", draft.CommitRange, draft.Version)
	} else {
		fmt.Fprintf(&b, "Draft release notes synthesized deterministically from `%s` (%d %s across %d %s).\n\n",
			draft.CommitRange,
			draft.CommitCount,
			strutil.Pluralize("commit", draft.CommitCount),
			nonEmptySectionCount(draft.Sections),
			strutil.Pluralize("category", nonEmptySectionCount(draft.Sections)),
		)
	}

	for _, sec := range draft.Sections {
		if len(sec.Entries) == 0 {
			continue
		}
		fmt.Fprintf(&b, "### %s\n", sec.Title)
		for _, entry := range sec.Entries {
			b.WriteString(formatEntryBullet(entry, draft.StripInternalIDs))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("---\n\n")
	b.WriteString("## Community Issue Burndown & Bug Fixes\n\n")

	fixes := findSectionEntries(draft.Sections, CategoryFixes)
	if len(fixes) > 0 {
		for _, entry := range fixes {
			b.WriteString(formatEntryBullet(entry, draft.StripInternalIDs))
			b.WriteString("\n")
		}
	} else {
		b.WriteString("- No dedicated bug-fix commits recorded in this range.\n")
	}

	if len(draft.PRNumbers) > 0 {
		quoted := make([]string, len(draft.PRNumbers))
		for i, pr := range draft.PRNumbers {
			quoted[i] = "`" + pr + "`"
		}
		fmt.Fprintf(&b, "- **Linked PRs (%d):** %s\n", len(draft.PRNumbers), strings.Join(quoted, ", "))
	}

	if !draft.StripInternalIDs && len(draft.BLIIDs) > 0 {
		quoted := make([]string, len(draft.BLIIDs))
		for i, bli := range draft.BLIIDs {
			quoted[i] = "`" + bli + "`"
		}
		fmt.Fprintf(&b, "- **Linked BLI Evidence (%d):** %s\n", len(draft.BLIIDs), strings.Join(quoted, ", "))
	}

	b.WriteString("\n---\n\n")
	b.WriteString("## Upgrade Guide\n\n")
	b.WriteString("Upgrade via Homebrew or pre-built GitHub release archives, then recycle daemons and verify your workspace:\n\n")
	b.WriteString("```bash\n")
	b.WriteString("# Homebrew\n")
	b.WriteString("brew update && brew upgrade zqk-os/tap/zqk\n\n")
	ver := strings.TrimPrefix(draft.Version, "v")
	b.WriteString("# Verify release checksums with cosign (tag-pinned OIDC identity)\n")
	b.WriteString("cosign verify-blob \\\n")
	fmt.Fprintf(&b, "  --certificate \"zqk_%s_checksums.txt.pem\" \\\n", ver)
	fmt.Fprintf(&b, "  --signature \"zqk_%s_checksums.txt.sig\" \\\n", ver)
	fmt.Fprintf(&b, "  --certificate-identity \"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/%s\" \\\n", draft.Version)
	b.WriteString("  --certificate-oidc-issuer \"https://token.actions.githubusercontent.com\" \\\n")
	fmt.Fprintf(&b, "  \"zqk_%s_checksums.txt\"\n\n", ver)
	b.WriteString("# Post-upgrade verification\n")
	fmt.Fprintf(&b, "%s\n", paths.CLIUsage("daemon", "recycle"))
	fmt.Fprintf(&b, "%s\n", paths.CLIUsage("daemon", "status", "--strict"))
	fmt.Fprintf(&b, "%s\n", paths.CLIUsage("system", "check"))
	fmt.Fprintf(&b, "%s\n", paths.CLIUsage("system", "doctor"))
	fmt.Fprintf(&b, "%s\n", paths.CLIUsage("version", "-f", "json"))
	b.WriteString("```\n")

	return b.String()
}

func formatEntryBullet(entry ReleaseNotesEntry, stripInternalIDs bool) string {
	desc := entry.Description
	if stripInternalIDs {
		desc = scrubInternalIDs(desc)
	}

	var prefix strings.Builder
	prefix.WriteString("- ")
	if entry.Breaking {
		prefix.WriteString("**BREAKING** ")
	}
	if entry.Scope != "" {
		fmt.Fprintf(&prefix, "**`%s`**: ", entry.Scope)
	}
	prefix.WriteString(desc)

	var meta []string
	if len(entry.PRNumbers) > 0 {
		if len(entry.PRNumbers) == 1 {
			meta = append(meta, "PR "+entry.PRNumbers[0])
		} else {
			meta = append(meta, "PRs "+strings.Join(entry.PRNumbers, ", "))
		}
	}
	if !stripInternalIDs && len(entry.BLIIDs) > 0 {
		meta = append(meta, strings.Join(entry.BLIIDs, ", "))
	}
	if len(meta) == 0 && entry.ShortHash != "" {
		meta = append(meta, "`"+entry.ShortHash+"`")
	}

	if len(meta) > 0 {
		fmt.Fprintf(&prefix, " (%s)", strings.Join(meta, "; "))
	}
	return prefix.String()
}

func findSectionEntries(sections []ReleaseNotesSection, cat ReleaseNotesCategory) []ReleaseNotesEntry {
	for _, s := range sections {
		if s.Category == cat {
			return s.Entries
		}
	}
	return nil
}

func nonEmptySectionCount(sections []ReleaseNotesSection) int {
	n := 0
	for _, s := range sections {
		if len(s.Entries) > 0 {
			n++
		}
	}
	return n
}

func formatCommitRange(fromRef, toRef string) string {
	if strings.TrimSpace(fromRef) == "" {
		return strings.TrimSpace(toRef)
	}
	return strings.TrimSpace(fromRef) + ".." + strings.TrimSpace(toRef)
}

func resolvePreviousSemVerTag(repoRoot, targetVersion, toRef string) (string, error) {
	cmd, cancel := execwrap.CommandWithTimeout(context.Background(), gitLogTimeout, "git", "-C", repoRoot, "tag", "--sort=-v:refname", "--list", "v*.*.*")
	defer cancel()

	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("failed to list git tags: %s", msg)
	}

	for _, rawLine := range strings.Split(stdout, "\n") {
		tag := strings.TrimSpace(rawLine)
		if !preflightVersionPattern.MatchString(tag) {
			continue
		}
		if tag == targetVersion || tag == toRef {
			continue
		}
		return tag, nil
	}
	return "", nil
}

func loadGitCommits(repoRoot, commitRange string) ([]ReleaseNotesCommit, error) {
	cmd, cancel := execwrap.CommandWithTimeout(context.Background(), gitLogTimeout, "git", "-C", repoRoot, "log", "--no-merges", gitLogFormatArg, commitRange)
	defer cancel()

	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("failed to read git commit range %q: %w", commitRange, errors.New(msg))
	}

	return parseGitLogRecords(stdout), nil
}

func parseGitLogRecords(raw string) []ReleaseNotesCommit {
	records := strings.Split(raw, gitRecordSeparator)
	commits := make([]ReleaseNotesCommit, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, gitFieldSeparator)
		hash := strings.TrimSpace(fields[0])
		subject := ""
		body := ""
		if len(fields) > 1 {
			subject = strings.TrimSpace(fields[1])
		}
		if len(fields) > 2 {
			body = strings.TrimSpace(fields[2])
		}
		if hash == "" && subject == "" {
			continue
		}
		commits = append(commits, ReleaseNotesCommit{
			Hash:    hash,
			Subject: subject,
			Body:    body,
		})
	}
	return commits
}
