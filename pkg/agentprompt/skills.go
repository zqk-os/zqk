package agentprompt

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SyncASKTwins scans the .zqk/skills/ directory and creates missing kernel agent_skill objects.
func SyncASKTwins(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string) error {
	if sp == nil {
		return fmt.Errorf("agentprompt: storage provider is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return fmt.Errorf("agentprompt: project root is required")
	}
	skillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	entries, err := fileutil.ReadDir(skillsDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}

	filter := storage.ListFilter{Kind: objects.KindAgentSkill}
	result, err := sp.List(ctx, secCtx, &pkgctx.StorageContext{}, filter)
	if err != nil {
		return err
	}

	existingByTitle := make(map[string]map[string]any)
	for _, obj := range result.Objects {
		title, _ := obj[objects.FieldKeyTitle].(string)
		if title != "" {
			existingByTitle[title] = obj
		}
	}

	for _, entry := range entries {
		name := entry.Name()
		if name == "SKILL.md" || strings.HasPrefix(name, ".") {
			continue
		}

		title := strings.TrimSuffix(name, ".skill")

		if _, exists := existingByTitle[title]; !exists {
			newObj := map[string]any{
				objects.FieldKeyKind:     objects.KindAgentSkill,
				objects.FieldKeyTitle:    title,
				objects.FieldKeyFilePath: filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, name),
			}
			err := sp.Create(ctx, secCtx, newObj)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// SkillLoadOptions controls which agent_skill objects are selected for a prompt.
type SkillLoadOptions struct {
	// TaskDescription is free text used for keyword matching (task + plan titles, etc.).
	TaskDescription string
	// PersonaID optionally loads ASK-* ids from persona.related_object_refs.
	PersonaID string
	// ExtraQuery adds role/capability/agent tokens to matching (e.g. TargetAgent, Capability).
	ExtraQuery string
	// MaxInstructionRunes caps embedded instructions per skill (0 = default 6000).
	MaxInstructionRunes int
	// ProjectRoot resolves relative agent_skill file_path values for seal verification.
	ProjectRoot string
}

// SkillEnforcement represents the compiled relevant skills for an agent.
type SkillEnforcement struct {
	RelevantSkills []map[string]any
	LinkedSkillIDs map[string]bool
}

const (
	orchestrationBootMarker = "[orchestration-boot]"
	defaultMaxInstrRunes    = 6000
	defaultLinkedSkillRunes = 4000
)

// LoadRelevantSkills fetches agent_skill objects relevant to the given task description.
// Prefer LoadRelevantSkillsOpts when persona / capability context is available.
func LoadRelevantSkills(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, taskDescription string) (*SkillEnforcement, error) {
	return LoadRelevantSkillsOpts(ctx, sp, secCtx, SkillLoadOptions{TaskDescription: taskDescription})
}

// LoadRelevantSkillsOpts selects skills via persona-linked ASK refs, orchestration-boot
// markers, and keyword matching against title/summary/description tokens.
func LoadRelevantSkillsOpts(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, opt SkillLoadOptions) (*SkillEnforcement, error) {
	if sp == nil {
		return &SkillEnforcement{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	storageCtx := &pkgctx.StorageContext{}

	filter := storage.ListFilter{
		Kind:  objects.KindAgentSkill,
		Limit: 0,
	}
	result, err := sp.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, errfmt.Newf("failed to list agent skills from kernel").Wrap(err)
	}

	wantIDs := collectPersonaWantSkillIDs(ctx, sp, secCtx, opt.PersonaID)
	query := strings.ToLower(strings.TrimSpace(opt.TaskDescription + " " + opt.ExtraQuery))
	linkedSkills, bootSkills, matchedSkills, linkedIDs, bootASKs, err := classifyRelevantSkills(result.Objects, opt.ProjectRoot, wantIDs, query)
	if err != nil {
		return nil, err
	}

	// Persona-linked skills ALWAYS appear first, followed by boot and task-matched skills (#2757).
	var relevant []map[string]any
	relevant = append(relevant, linkedSkills...)
	relevant = append(relevant, bootSkills...)
	relevant = append(relevant, matchedSkills...)

	persistBootASKRefsToPersona(ctx, sp, secCtx, opt.PersonaID, bootASKs)

	return &SkillEnforcement{
		RelevantSkills: relevant,
		LinkedSkillIDs: linkedIDs,
	}, nil
}

func collectPersonaWantSkillIDs(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID string) map[string]struct{} {
	wantIDs := map[string]struct{}{}
	pid := strings.TrimSpace(personaID)
	if pid == "" || !strings.HasPrefix(strings.ToUpper(pid), "PER-") {
		return wantIDs
	}
	persona, err := sp.Read(ctx, secCtx, pid)
	if err != nil || persona == nil {
		return wantIDs
	}
	for _, id := range relatedASKRefs(persona) {
		wantIDs[id] = struct{}{}
	}
	return wantIDs
}

func verifySkillForPrompt(skillObj map[string]any, projectRoot string, seen map[string]struct{}) (bool, error) {
	id, _ := skillObj[objects.FieldKeyID].(string)
	if id == "" {
		return false, nil
	}
	if _, ok := seen[id]; ok {
		return false, nil
	}
	st, _ := skillObj[objects.FieldKeyStatus].(string)
	st = strings.ToLower(strings.TrimSpace(st))
	if st == "archived" || st == "error" {
		return false, nil
	}

	path, _ := skillObj[objects.FieldKeyFilePath].(string)
	if path != "" {
		skillMdPath, err := resolveSkillMarkdownPathSafe(projectRoot, path)
		if err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			logger.Error("Skill path failed containment check", err, logging.String("skill", id), logging.String("path", path))
			return false, fmt.Errorf("skill %s failed seal verification: %w", id, err)
		}
		content, err := fileutil.ReadFile(skillMdPath)
		if err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			logger.Error("Failed to read skill file for verification", err, logging.String("skill", id), logging.String("path", skillMdPath))
			// TRACK: fail-closed when file_path is set.
			return false, fmt.Errorf("skill %s failed seal verification: cannot read %s: %w", id, skillMdPath, err)
		}
		verifyRes := skill.VerifySeal(string(content))
		if !verifyRes.Valid {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			logger.Error("Skill seal verification failed", fmt.Errorf("%s", verifyRes.Error), logging.String("skill", id), logging.String("path", skillMdPath))
			return false, fmt.Errorf("skill %s failed seal verification: %s", id, verifyRes.Error)
		}
	}

	seen[id] = struct{}{}
	return true, nil
}

func classifyRelevantSkills(
	skillObjs []map[string]any,
	projectRoot string,
	wantIDs map[string]struct{},
	query string,
) (linkedSkills, bootSkills, matchedSkills []map[string]any, linkedIDs map[string]bool, bootASKs []string, err error) {
	linkedIDs = map[string]bool{}
	seen := map[string]struct{}{}

	for _, skillObj := range skillObjs {
		id, _ := skillObj[objects.FieldKeyID].(string)
		summary, _ := skillObj[objects.FieldKeyInstructionsSummary].(string)
		title, _ := skillObj[objects.FieldKeyTitle].(string)
		desc, _ := skillObj[objects.FieldKeyDescription].(string)

		if _, ok := wantIDs[id]; ok {
			okAdd, vErr := verifySkillForPrompt(skillObj, projectRoot, seen)
			if vErr != nil {
				return nil, nil, nil, nil, nil, vErr
			}
			if okAdd {
				linkedSkills = append(linkedSkills, skillObj)
				linkedIDs[id] = true
			}
			continue
		}
		if strings.Contains(strings.ToLower(summary), orchestrationBootMarker) {
			okAdd, vErr := verifySkillForPrompt(skillObj, projectRoot, seen)
			if vErr != nil {
				return nil, nil, nil, nil, nil, vErr
			}
			if okAdd {
				bootSkills = append(bootSkills, skillObj)
				if id != "" {
					bootASKs = append(bootASKs, id)
				}
			}
			continue
		}
		if query != "" && skillMatchesQuery(query, title, desc, summary) {
			okAdd, vErr := verifySkillForPrompt(skillObj, projectRoot, seen)
			if vErr != nil {
				return nil, nil, nil, nil, nil, vErr
			}
			if okAdd {
				matchedSkills = append(matchedSkills, skillObj)
			}
		}
	}
	return linkedSkills, bootSkills, matchedSkills, linkedIDs, bootASKs, nil
}

func persistBootASKRefsToPersona(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID string, bootASKs []string) {
	pid := strings.TrimSpace(personaID)
	if pid == "" || len(bootASKs) == 0 {
		return
	}
	persona, err := sp.Read(ctx, secCtx, pid)
	if err != nil || persona == nil {
		return
	}
	changed := false
	existingMap := make(map[string]bool)
	for _, ref := range relatedASKRefs(persona) {
		existingMap[ref] = true
	}

	var newRefs []any
	if raw, ok := persona[objects.FieldKeyRelatedObjectRefs].([]any); ok {
		newRefs = raw
	} else if rawStr, ok := persona[objects.FieldKeyRelatedObjectRefs].([]string); ok {
		for _, s := range rawStr {
			newRefs = append(newRefs, s)
		}
	}

	for _, bootASK := range bootASKs {
		if !existingMap[bootASK] {
			newRefs = append(newRefs, bootASK)
			changed = true
		}
	}

	if changed {
		persona[objects.FieldKeyRelatedObjectRefs] = newRefs
		if updateErr := sp.Update(ctx, secCtx, pid, persona); updateErr != nil {
			logging.LogSwallowedError(updateErr)
		}
	}
}

func relatedASKRefs(persona map[string]any) []string {
	return objects.CollectPersonaASKRefs(persona)
}

// resolveSkillMarkdownPath joins projectRoot for relative paths and maps skill
// directories to SKILL.md. Paths that already end in .md are used as-is.
// Returns empty string if a relative path escapes projectRoot.
func resolveSkillMarkdownPath(projectRoot, path string) string {
	resolved, err := resolveSkillMarkdownPathSafe(projectRoot, path)
	if err != nil {
		return ""
	}
	return resolved
}

// resolveSkillMarkdownPathSafe joins projectRoot for relative paths and maps skill
// directories to SKILL.md, rejecting relative paths that escape projectRoot.
func resolveSkillMarkdownPathSafe(projectRoot, path string) (string, error) {
	rawPath := strings.TrimSpace(path)
	if rawPath == "" {
		return rawPath, nil
	}
	skillMdPath := rawPath
	cleanRoot := strings.TrimSpace(projectRoot)
	if !filepath.IsAbs(rawPath) && cleanRoot != "" {
		cleanRoot = filepath.Clean(cleanRoot)
		skillMdPath = filepath.Join(cleanRoot, rawPath)
		rel, err := filepath.Rel(cleanRoot, skillMdPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("skill path %q escapes project root", rawPath)
		}
	}
	lower := strings.ToLower(skillMdPath)
	if strings.HasSuffix(lower, ".md") {
		return skillMdPath, nil
	}
	if st, err := fileutil.Stat(skillMdPath); err == nil && !st.IsDir() {
		return skillMdPath, nil
	}
	return filepath.Join(skillMdPath, "SKILL.md"), nil
}

func skillMatchesQuery(query, title, desc, summary string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	desc = strings.ToLower(strings.TrimSpace(desc))
	summary = strings.ToLower(strings.TrimSpace(summary))
	if title != "" && strings.Contains(query, title) {
		return true
	}
	if desc != "" && strings.Contains(query, desc) {
		return true
	}
	if summary != "" && strings.Contains(query, summary) {
		return true
	}
	// Token overlap: any title word ≥4 chars appears in the query.
	for _, tok := range strings.FieldsFunc(title, func(r rune) bool {
		return r == ' ' || r == '-' || r == '/' || r == '_' || r == ':' || r == ','
	}) {
		tok = strings.TrimSpace(tok)
		if len(tok) < 4 {
			continue
		}
		if strings.Contains(query, tok) {
			return true
		}
	}
	return false
}

// FilterForWorkClass scopes skills to the task's work class.
// For read-only / audit tasks, mutation-oriented skills (e.g. object-steward,
// code-craftsman, or skills instructing mint/update/promote/edit/write mutations)
// are excluded so the prompt stays aligned with read-only execution.
// For process-admin (TPM) tasks, source-code editing skills (code-craftsman,
// functional-craftsman) are excluded while object-steward and orchestration skills
// are preserved so the TPM can mint and promote kernel objects via CLI.
func (s *SkillEnforcement) FilterForWorkClass(workClass WorkClass) *SkillEnforcement {
	if s == nil {
		return s
	}
	if workClass.IsReadOnly() {
		filtered := make([]map[string]any, 0, len(s.RelevantSkills))
		for _, skillObj := range s.RelevantSkills {
			if isMutationOrientedSkill(skillObj) {
				continue
			}
			filtered = append(filtered, skillObj)
		}
		return &SkillEnforcement{RelevantSkills: filtered, LinkedSkillIDs: s.LinkedSkillIDs}
	}
	if workClass.IsProcessAdmin() || workClass.IsDocsEval() || workClass.IsPlanning() {
		filtered := make([]map[string]any, 0, len(s.RelevantSkills))
		for _, skillObj := range s.RelevantSkills {
			id := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyID))
			if !s.LinkedSkillIDs[id] && isCodeEditingSkill(skillObj) {
				continue
			}
			filtered = append(filtered, skillObj)
		}
		return &SkillEnforcement{RelevantSkills: filtered, LinkedSkillIDs: s.LinkedSkillIDs}
	}
	return s
}

func isCodeEditingSkill(skillObj map[string]any) bool {
	if skillObj == nil {
		return false
	}
	id := strings.ToUpper(strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyID)))
	for _, marker := range []string{
		"CODE-CRAFTSMAN",
		"FUNCTIONAL-CRAFTSMAN",
	} {
		if strings.Contains(id, marker) {
			return true
		}
	}
	text := strings.ToLower(strings.Join([]string{
		objects.GetString(skillObj, objects.FieldKeyTitle),
		objects.GetString(skillObj, objects.FieldKeyDescription),
		objects.GetString(skillObj, objects.FieldKeyInstructionsSummary),
	}, " "))
	for _, kw := range []string{
		"code craftsman",
		"tdd, idiomatic implementation",
	} {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func isMutationOrientedSkill(skillObj map[string]any) bool {
	if skillObj == nil {
		return false
	}
	id := strings.ToUpper(strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyID)))
	for _, marker := range []string{
		"OBJECT-STEWARD",
		"CODE-CRAFTSMAN",
		"FUNCTIONAL-CRAFTSMAN",
	} {
		if strings.Contains(id, marker) {
			return true
		}
	}

	text := strings.ToLower(strings.Join([]string{
		objects.GetString(skillObj, objects.FieldKeyTitle),
		objects.GetString(skillObj, objects.FieldKeyDescription),
		objects.GetString(skillObj, objects.FieldKeyInstructionsSummary),
	}, " "))
	for _, kw := range []string{
		"mint, update, promote",
		"mint/update/promote",
		"object steward",
		"object stewardship",
		"code craftsman",
		"clean prs",
		"tdd, idiomatic implementation",
	} {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

// GeneratePromptSection lists skills as ID+title+path refs. Bodies stay on ASK-* / SKILL.md.
func (s *SkillEnforcement) GeneratePromptSection() string {
	return s.GeneratePromptSectionRefs()
}

// GeneratePromptSectionRefs is the default skill section: links, not copied instruction bodies.
func (s *SkillEnforcement) GeneratePromptSectionRefs() string {
	if s == nil || len(s.RelevantSkills) == 0 {
		return "## Relevant Agent Skills\nNo specialized skills discovered for this task.\n"
	}

	var sb strings.Builder
	sb.WriteString("## Relevant Agent Skills\n")
	sb.WriteString("Relevant skills (ID + path refs):\n\n")

	for _, skillObj := range s.RelevantSkills {
		title, _ := skillObj[objects.FieldKeyTitle].(string)
		id, _ := skillObj[objects.FieldKeyID].(string)
		summary, _ := skillObj[objects.FieldKeyInstructionsSummary].(string)
		packPath := resolveSkillPackDisplayPath(skillObj)
		fmt.Fprintf(&sb, "- `%s` — %s\n", id, title)
		if packPath != "" {
			fmt.Fprintf(&sb, "  - path: `%s`\n", packPath)
		}
		if summary != "" {
			fmt.Fprintf(&sb, "  - summary: %s\n", summary)
		}
	}
	sb.WriteString("\n")
	return sb.String()
}

// GeneratePromptSectionWithLinkedBodies delivers persona-linked skill instructions in full
// (within maxLinkedRunes per skill) while keeping non-linked skills as concise ID + path refs
// (Issues #2723, #2757).
func (s *SkillEnforcement) GeneratePromptSectionWithLinkedBodies(maxLinkedRunes int) string {
	if s == nil || len(s.RelevantSkills) == 0 {
		return "## Relevant Agent Skills\nNo specialized skills discovered for this task.\n"
	}
	if maxLinkedRunes <= 0 {
		maxLinkedRunes = defaultLinkedSkillRunes
	}

	var sb strings.Builder
	sb.WriteString("## Relevant Agent Skills\n")
	sb.WriteString("Persona-linked skills include their instructions (budgeted per skill); additional task-matched skills are listed by reference:\n\n")

	for _, skillObj := range s.RelevantSkills {
		title, _ := skillObj[objects.FieldKeyTitle].(string)
		id, _ := skillObj[objects.FieldKeyID].(string)
		summary, _ := skillObj[objects.FieldKeyInstructionsSummary].(string)
		instr, _ := skillObj[objects.FieldKeyInstructions].(string)
		packPath := resolveSkillPackDisplayPath(skillObj)

		if s.LinkedSkillIDs[id] {
			fmt.Fprintf(&sb, "### %s (`%s`) [Linked Skill]\n", title, id)
			if packPath != "" {
				fmt.Fprintf(&sb, "- **Pack Path**: `%s`\n", packPath)
			}
			if summary != "" {
				fmt.Fprintf(&sb, "- **Summary**: %s\n", summary)
			}
			if trimmed := strings.TrimSpace(instr); trimmed != "" {
				sb.WriteString("\n")
				sb.WriteString(promptBudgetTruncation.Apply(paths.RewriteCanonicalCLIInvocations(trimmed), maxLinkedRunes))
				sb.WriteString("\n\n")
			} else {
				sb.WriteString("\n")
			}
			continue
		}

		fmt.Fprintf(&sb, "- `%s` — %s\n", id, title)
		if packPath != "" {
			fmt.Fprintf(&sb, "  - path: `%s`\n", packPath)
		}
		if summary != "" {
			fmt.Fprintf(&sb, "  - summary: %s\n", summary)
		}
	}
	sb.WriteString("\n")
	return sb.String()
}

func resolveSkillPackDisplayPath(skillObj map[string]any) string {
	if skillObj == nil {
		return ""
	}
	if fp := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyFilePath)); fp != "" {
		return filepath.ToSlash(filepath.Clean(fp))
	}
	slug := derivePromptSkillSlug(skillObj)
	if slug == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, slug, "SKILL.md"))
}

func derivePromptSkillSlug(skillObj map[string]any) string {
	for _, key := range []string{"slug", objects.FieldKeyName} {
		if raw := strings.TrimSpace(objects.GetString(skillObj, key)); raw != "" {
			if s := sanitizePromptKebab(raw); s != "" {
				return s
			}
		}
	}
	id := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyID))
	if id != "" {
		raw := id
		upper := strings.ToUpper(raw)
		for _, prefix := range []string{"ASK-COMMUNITY-", "ASK-DEFAULT-", "ASK-SYSTEM-", "ASK-"} {
			if strings.HasPrefix(upper, prefix) {
				raw = raw[len(prefix):]
				break
			}
		}
		if s := sanitizePromptKebab(raw); s != "" {
			return s
		}
	}
	return sanitizePromptKebab(objects.GetString(skillObj, objects.FieldKeyTitle))
}

func sanitizePromptKebab(raw string) string {
	var sb strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevDash = false
		} else if !prevDash && sb.Len() > 0 && (r == '-' || r == '_' || r == ' ' || r == '/') {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(sb.String(), "-")
}

// GeneratePromptSectionOpts inlines instruction bodies. Do not persist this on agent_task.
func (s *SkillEnforcement) GeneratePromptSectionOpts(maxInstrRunes int) string {
	if s == nil || len(s.RelevantSkills) == 0 {
		return "## Relevant Agent Skills\nNo specialized skills discovered for this task.\n"
	}
	if maxInstrRunes <= 0 {
		maxInstrRunes = defaultMaxInstrRunes
	}

	var sb strings.Builder
	sb.WriteString("## Relevant Agent Skills\n")
	sb.WriteString(paths.RewriteCanonicalCLIInvocations("The following specialized project skills are binding for this task. Follow their mandates; narrative claims are not a substitute for evidence gates (VDS / zqk test run).\n\n"))

	for _, skill := range s.RelevantSkills {
		title, _ := skill[objects.FieldKeyTitle].(string)
		desc, _ := skill[objects.FieldKeyDescription].(string)
		id, _ := skill[objects.FieldKeyID].(string)
		summary, _ := skill[objects.FieldKeyInstructionsSummary].(string)
		instr, _ := skill[objects.FieldKeyInstructions].(string)
		path, _ := skill[objects.FieldKeyFilePath].(string)

		fmt.Fprintf(&sb, "### %s (%s)\n", title, id)
		if path != "" {
			fmt.Fprintf(&sb, "- **Location**: `%s`\n", path)
		}
		if summary != "" {
			fmt.Fprintf(&sb, "- **Summary**: %s\n", summary)
		}
		if desc != "" {
			fmt.Fprintf(&sb, "- **Focus**: %s\n", desc)
		}
		if instr != "" {
			sb.WriteString("\n#### Mandates\n\n")
			sb.WriteString(promptBudgetTruncation.Apply(instr, maxInstrRunes))
			sb.WriteString("\n")
		} else {
			sb.WriteString("\n_No instructions body on this agent_skill — treat as incomplete registration._\n")
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

const promptBudgetTruncatedMarker = "\n\n…(instructions truncated for prompt budget)…"

var promptBudgetTruncation = strutil.Truncation{Marker: promptBudgetTruncatedMarker, KeepWhenUnlimited: true}
