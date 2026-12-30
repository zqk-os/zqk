package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/acronyms"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	preparedGlossaryMaxCharsStandard = 1600
	preparedGlossaryMaxCharsNarrow   = 800
)

// buildPreparedGlossarySection extracts kernel terms referenced by the target item and its
// linked requirements/criteria, then formats matching glossary definitions within budget.
func buildPreparedGlossarySection(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
	out PreparedContext,
) string {
	corpus := collectPreparedGlossaryCorpus(in, out)
	if corpus == "" {
		return ""
	}
	terms, err := acronyms.ListAllSensesFromStore(ctx, sec, sp, "all")
	if err != nil || len(terms) == 0 {
		return ""
	}

	exactTokens, lowerTokens, lowerCorpus := tokenizeGlossaryCorpus(corpus)
	matched := make([]acronyms.Acronym, 0)
	for _, term := range terms {
		if glossaryTermMatchesCorpus(term, exactTokens, lowerTokens, lowerCorpus) {
			matched = append(matched, term)
		}
	}
	if len(matched) == 0 {
		return ""
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].Code != matched[j].Code {
			return matched[i].Code < matched[j].Code
		}
		if matched[i].SchemeRef != matched[j].SchemeRef {
			return matched[i].SchemeRef < matched[j].SchemeRef
		}
		return matched[i].ID < matched[j].ID
	})

	maxChars := preparedGlossaryMaxCharsStandard
	if out.Scope == agentprompt.ContextScopeNarrow {
		maxChars = preparedGlossaryMaxCharsNarrow
	}
	if in.MaxTokens > 0 && in.MaxTokens*2 < maxChars {
		maxChars = in.MaxTokens * 2
	}
	return formatPreparedGlossarySection(matched, maxChars)
}

func collectPreparedGlossaryCorpus(in PreparedContextInput, out PreparedContext) string {
	var parts []string
	add := func(s string) {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	add(out.Title)
	add(in.Description)
	add(in.DelegationPrompt)

	appendObjText := func(obj map[string]any) {
		if obj == nil {
			return
		}
		add(objects.GetString(obj, objects.FieldKeyTitle))
		add(objects.GetString(obj, objects.FieldKeyDescription))
		add(objects.GetString(obj, "problem_statement"))
		for _, ac := range compactRefValues(obj[objects.FieldKeyAcceptanceCriteria]) {
			add(ac)
		}
	}
	appendObjText(out.Task)
	for _, dep := range out.Deps {
		appendObjText(dep)
	}
	return strings.Join(parts, "\n")
}

func tokenizeGlossaryCorpus(corpus string) (map[string]bool, map[string]bool, string) {
	exact := make(map[string]bool)
	lower := make(map[string]bool)
	tokens := strings.FieldsFunc(corpus, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	})
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		exact[tok] = true
		lower[strings.ToLower(tok)] = true
	}
	return exact, lower, strings.ToLower(corpus)
}

func glossaryTermMatchesCorpus(term acronyms.Acronym, exactTokens, lowerTokens map[string]bool, lowerCorpus string) bool {
	if term.ID != "" && exactTokens[term.ID] {
		return true
	}
	code := strings.TrimSpace(term.Code)
	if code != "" {
		if len(code) <= 3 && code == strings.ToUpper(code) {
			if exactTokens[code] {
				return true
			}
		} else if lowerTokens[strings.ToLower(code)] {
			return true
		}
	}
	fullName := strings.TrimSpace(term.FullName)
	if len(fullName) >= 6 && strings.Contains(lowerCorpus, strings.ToLower(fullName)) {
		return true
	}
	return false
}

func formatPreparedGlossarySection(terms []acronyms.Acronym, maxChars int) string {
	var sb strings.Builder
	sb.WriteString("## Glossary Definitions\n")
	count := 0
	for _, term := range terms {
		line := formatPreparedGlossaryLine(term)
		if maxChars > 0 && sb.Len()+len(line) > maxChars && count > 0 {
			break
		}
		sb.WriteString(line)
		count++
	}
	if count == 0 {
		return ""
	}
	return strings.TrimSpace(sb.String())
}

func formatPreparedGlossaryLine(term acronyms.Acronym) string {
	var meta []string
	if term.SchemeRef != "" {
		meta = append(meta, "`"+term.SchemeRef+"`")
	}
	if term.ID != "" {
		meta = append(meta, "`"+term.ID+"`")
	}
	metaStr := ""
	if len(meta) > 0 {
		metaStr = " (" + strings.Join(meta, ", ") + ")"
	}
	desc := compactDescription(term.Definition, 160)
	full := strings.TrimSpace(term.FullName)
	switch {
	case full != "" && desc != "":
		return fmt.Sprintf("- **%s**%s: %s — %s\n", term.Code, metaStr, full, desc)
	case full != "":
		return fmt.Sprintf("- **%s**%s: %s\n", term.Code, metaStr, full)
	default:
		return fmt.Sprintf("- **%s**%s: %s\n", term.Code, metaStr, desc)
	}
}
