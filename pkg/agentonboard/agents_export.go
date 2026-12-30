package agentonboard

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	claudeAgentsRelDir = ".claude/agents"

	claudeReadOnlyTools = "Read, Grep, Glob, Bash"
	claudeFullEditTools = "Read, Edit, Write, MultiEdit, Grep, Glob, Bash"
)

// ExportAgentsOptions configures host-native subagent export from kernel personas.
type ExportAgentsOptions struct {
	ProjectRoot     string
	Vendor          VendorID
	Storage         storage.ObjectStorageProvider // optional; falls back to storage factory + .zqk/process YAML scan
	SecurityContext *pkgctx.SecurityContext       // optional; defaults to system security context
	DryRun          bool
	Force           bool
}

// ExportAgentsResult summarizes a host-native subagent export pass.
type ExportAgentsResult struct {
	Vendor       VendorID `json:"vendor"`
	PersonaCount int      `json:"persona_count"`
	Written      []string `json:"written,omitempty"`
	Overwritten  []string `json:"overwritten,omitempty"`
	Backups      []string `json:"backups,omitempty"`
	Skipped      []string `json:"skipped,omitempty"`
	Pruned       []string `json:"pruned,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	// SkillPacksWritten lists .zqk/skills/<slug>/SKILL.md packs written so every rendered
	// Pack: line resolves; in dry-run mode it lists the packs that would be written.
	SkillPacksWritten []string `json:"skill_packs_written,omitempty"`
	// UnexportedSkills lists skills bound to an exported persona that are not approved and
	// therefore get no pack.
	UnexportedSkills []string `json:"unexported_skills,omitempty"`
	// Failed lists every blocked write/ensure target encountered during the pass (GH-2989).
	// Export keeps going past the first denial so operators see the full blast radius.
	Failed []string `json:"failed,omitempty"`
}

// ExportHostAgents renders approved kernel personas into host-native subagent definition files.
// Currently supports VendorClaudeCode (.claude/agents/<slug>.md).
// Previously generated files (carrying the zqk-generated marker) whose kernel persona is no
// longer approved are pruned; hand-edited or manually authored files are preserved with a warning.
func ExportHostAgents(ctx context.Context, opts ExportAgentsOptions) (*ExportAgentsResult, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	vendor := normalizeExportVendor(opts.Vendor)
	if vendor != VendorClaudeCode {
		return nil, errfmt.Errorf("unsupported roster export vendor %q: currently supported: %s", opts.Vendor, VendorClaudeCode)
	}
	res := &ExportAgentsResult{
		Vendor: vendor,
	}
	personas, readyPersonas, skillsByID, err := loadReadyExportPersonas(ctx, opts.ProjectRoot, opts.Storage, opts.SecurityContext, res)
	if err != nil {
		return nil, err
	}
	res.PersonaCount = len(readyPersonas)
	warnPlaceholderSkills(skillsByID, personas, res)
	packPaths := ensureBoundSkillPacks(opts, readyPersonas, skillsByID, res)
	activeRelFiles := exportPersonaAgents(opts, readyPersonas, skillsByID, packPaths, res)
	pruneStaleGeneratedAgents(opts, activeRelFiles, res)

	if len(res.Failed) > 0 {
		return res, errfmt.Errorf("%s", strings.Join(res.Failed, "; "))
	}
	return res, nil
}

func loadReadyExportPersonas(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	secIn *pkgctx.SecurityContext,
	res *ExportAgentsResult,
) ([]map[string]any, []map[string]any, map[string]map[string]any, error) {
	ctx, sec := ensureExportContext(ctx, secIn)
	personas, skillsByID, err := loadApprovedPersonasAndSkills(ctx, projectRoot, sp, sec)
	if err != nil {
		return nil, nil, nil, err
	}
	if res == nil {
		res = &ExportAgentsResult{}
	}
	return personas, personasReadyForExport(personas, skillsByID, res), skillsByID, nil
}

func exportPersonaAgents(
	opts ExportAgentsOptions,
	personas []map[string]any,
	skillsByID map[string]map[string]any,
	packPaths map[string]string,
	res *ExportAgentsResult,
) map[string]bool {
	activeRelFiles := make(map[string]bool, len(personas))
	usedSlugs := make(map[string]int, len(personas))
	for _, persona := range personas {
		baseSlug := derivePersonaAgentSlug(persona)
		slug := baseSlug
		if n := usedSlugs[baseSlug]; n > 0 {
			slug = fmt.Sprintf("%s-%d", baseSlug, n+1)
		}
		usedSlugs[baseSlug]++

		relSlash := filepath.ToSlash(filepath.Join(claudeAgentsRelDir, slug+".md"))
		activeRelFiles[relSlash] = true
		canonicalBody := renderClaudeCodeAgentMarkdown(persona, slug, skillsByID, packPaths)
		exportSinglePersonaAgent(opts, canonicalBody, relSlash, res)
	}
	return activeRelFiles
}

func exportSinglePersonaAgent(opts ExportAgentsOptions, canonicalBody, relSlash string, res *ExportAgentsResult) {
	stamped := []byte(StampGeneratedDirective(canonicalBody))
	desiredHash := directiveBodyHash(canonicalBody)
	abs := filepath.Join(opts.ProjectRoot, filepath.FromSlash(relSlash))

	if pathExists(abs) && !opts.Force && !shouldAutoRefreshGeneratedAgent(abs, relSlash, desiredHash, res) {
		return
	}

	if opts.DryRun {
		res.Written = append(res.Written, relSlash)
		return
	}
	if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
		res.Failed = append(res.Failed, errfmt.Newf("ensure dir for %s", relSlash).Wrap(err).Error())
		return
	}
	if opts.Force && pathExists(abs) {
		backupChangedFile(abs, relSlash, stamped, res)
	}
	if err := fileutil.WriteSecureFile(abs, stamped); err != nil {
		// Keep exporting remaining personas so init/onboard reports every blocked
		// host-agent target instead of stopping at the first EPERM (GH-2989).
		res.Failed = append(res.Failed, errfmt.Newf("write agent file %s", relSlash).Wrap(err).Error())
		return
	}
	res.Written = append(res.Written, relSlash)
}

func shouldAutoRefreshGeneratedAgent(abs, relSlash, desiredHash string, res *ExportAgentsResult) bool {
	existingBytes, readErr := fileutil.ReadFile(abs)
	if readErr != nil {
		res.Skipped = append(res.Skipped, relSlash)
		res.Warnings = append(res.Warnings, fmt.Sprintf("could not read existing %s: %v", relSlash, readErr))
		return false
	}
	recordedHash, existingBody, hasMarker := parseGeneratedDirective(string(existingBytes))
	if !hasMarker {
		res.Skipped = append(res.Skipped, relSlash)
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s was manually authored (no generated marker); skipping — re-run with --force to overwrite", relSlash))
		return false
	}
	actualHash := directiveBodyHash(existingBody)
	if actualHash != recordedHash {
		res.Skipped = append(res.Skipped, relSlash)
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s has local edits and differs from the latest generated persona agent; re-run with --force to refresh", relSlash))
		return false
	}
	if actualHash == desiredHash {
		res.Skipped = append(res.Skipped, relSlash)
		return false
	}
	return true
}

func backupChangedFile(abs, relSlash string, stamped []byte, res *ExportAgentsResult) {
	prevBytes, rerr := fileutil.ReadFile(abs)
	if rerr != nil || string(prevBytes) == string(stamped) {
		return
	}
	bakAbs := abs + ".bak"
	if berr := fileutil.WriteSecureFile(bakAbs, prevBytes); berr == nil {
		res.Overwritten = append(res.Overwritten, relSlash)
		res.Backups = append(res.Backups, relSlash+".bak")
	}
}

func pruneStaleGeneratedAgents(opts ExportAgentsOptions, activeRelFiles map[string]bool, res *ExportAgentsResult) {
	// Prune stale generated agent files whose kernel persona is no longer approved (#2721).
	agentsDirAbs := filepath.Join(opts.ProjectRoot, filepath.FromSlash(claudeAgentsRelDir))
	if !pathExists(agentsDirAbs) {
		return
	}
	entries, readErr := fileutil.ReadDir(agentsDirAbs)
	if readErr != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
			continue
		}
		names = append(names, ent.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		relSlash := filepath.ToSlash(filepath.Join(claudeAgentsRelDir, name))
		if activeRelFiles[relSlash] {
			continue
		}
		abs := filepath.Join(agentsDirAbs, name)
		rawBytes, rerr := fileutil.ReadFile(abs)
		if rerr != nil {
			continue
		}
		recordedHash, existingBody, hasMarker := parseGeneratedDirective(string(rawBytes))
		if !hasMarker {
			// Hand-authored agent file; leave untouched.
			continue
		}
		if !opts.Force && directiveBodyHash(existingBody) != recordedHash {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s has local edits and its kernel persona is no longer approved; leaving untouched — re-run with --force to remove", relSlash))
			continue
		}
		res.Pruned = append(res.Pruned, relSlash)
		if opts.DryRun {
			continue
		}
		if err := paths.MustNotDestroyProjectRoot(opts.ProjectRoot, abs); err != nil {
			res.Failed = append(res.Failed, err.Error())
			continue
		}
		if err := fileutil.Remove(abs); err != nil {
			res.Failed = append(res.Failed, errfmt.Newf("prune stale agent file %s", relSlash).Wrap(err).Error())
			continue
		}
	}
}

func normalizeExportVendor(v VendorID) VendorID {
	switch strings.ToLower(strings.TrimSpace(string(v))) {
	case "", "claude_code", "claude-code", "claude":
		return VendorClaudeCode
	default:
		return VendorID(strings.ToLower(strings.TrimSpace(string(v))))
	}
}

// RenderClaudeCodeAgentMarkdown renders the canonical (un-stamped) markdown document
// for a Claude Code subagent definition in .claude/agents/<slug>.md. Pack lines are rendered
// only for approved skills, at their conventional path; this function does not touch disk.
func RenderClaudeCodeAgentMarkdown(persona map[string]any, slug string, skillsByID map[string]map[string]any) string {
	return renderClaudeCodeAgentMarkdown(persona, slug, skillsByID, derivedSkillPackPaths(skillsByID))
}

func renderClaudeCodeAgentMarkdown(persona map[string]any, slug string, skillsByID map[string]map[string]any, packPaths map[string]string) string {
	exe := brand.ExecutableName()
	id := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyID))
	title := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyTitle))
	if title == "" {
		title = id
	}
	role := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyRole))
	desc := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyDescription))
	tools := ClaudeCodeToolsForPersona(persona)
	model := ClaudeCodeModelForPersona(persona)

	whenToUse := conciseSummaryLine(desc)
	frontmatterDesc := fmt.Sprintf("%s (%s)", title, id)
	if whenToUse != "" {
		frontmatterDesc = fmt.Sprintf("%s (%s): %s", title, id, whenToUse)
	}

	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "name: %s\n", slug)
	fmt.Fprintf(&sb, "description: %s\n", strconv.Quote(frontmatterDesc))
	fmt.Fprintf(&sb, "tools: %s\n", tools)
	fmt.Fprintf(&sb, "model: %s\n", model)
	sb.WriteString("---\n\n")

	fmt.Fprintf(&sb, "# %s (`%s`)\n\n", title, id)
	if role != "" {
		fmt.Fprintf(&sb, "**Role:** `%s`\n\n", role)
	}
	if desc != "" {
		sb.WriteString("## Profile\n\n")
		sb.WriteString(paths.RewriteCanonicalCLIInvocations(desc))
		sb.WriteString("\n\n")
	}

	needs := extractStringSlice(persona[objects.FieldKeyNeeds])
	if len(needs) > 0 {
		sb.WriteString("## Responsibilities & Needs\n\n")
		for _, item := range needs {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			sb.WriteString("- ")
			sb.WriteString(paths.RewriteCanonicalCLIInvocations(item))
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	skillRefs := objects.CollectPersonaASKRefs(persona)
	if len(skillRefs) > 0 {
		sb.WriteString("## Linked Skills\n\n")
		fmt.Fprintf(&sb, "Load each linked skill in full before starting work by reading its `SKILL.md` pack or running `%s object get <SKILL_ID> --format yaml` (read the `instructions` field):\n\n", exe)
		for _, skillID := range skillRefs {
			skillObj := skillsByID[skillID]
			if skillObj != nil {
				sTitle := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyTitle))
				sSummary := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyInstructionsSummary))
				if sSummary == "" {
					sSummary = conciseSummaryLine(objects.GetString(skillObj, objects.FieldKeyDescription))
				}
				switch {
				case sTitle != "" && sSummary != "":
					fmt.Fprintf(&sb, "- **`%s` (%s):** %s\n", skillID, sTitle, paths.RewriteCanonicalCLIInvocations(sSummary))
				case sTitle != "":
					fmt.Fprintf(&sb, "- **`%s`:** %s\n", skillID, sTitle)
				case sSummary != "":
					fmt.Fprintf(&sb, "- **`%s`:** %s\n", skillID, paths.RewriteCanonicalCLIInvocations(sSummary))
				default:
					fmt.Fprintf(&sb, "- `%s`\n", skillID)
				}
				if packPath := packPaths[skillID]; packPath != "" {
					fmt.Fprintf(&sb, "  - Pack: `%s`\n", packPath)
				}
				fmt.Fprintf(&sb, "  - Fetch: `%s object get %s --format yaml`\n", exe, skillID)
			} else {
				fmt.Fprintf(&sb, "- `%s`\n", skillID)
				fmt.Fprintf(&sb, "  - Fetch: `%s object get %s --format yaml`\n", exe, skillID)
			}
		}
		sb.WriteString("\n")
	}

	sb.WriteString("## Boot Step\n\n")
	sb.WriteString("Before starting work on an assigned task, hydrate your scoped kernel briefing:\n\n")
	sb.WriteString("```bash\n")
	fmt.Fprintf(&sb, "./bin/%s agent prepare-context <TASK_ID> --persona-ref %s --host claude_code\n", exe, id)
	sb.WriteString("```\n\n")

	sb.WriteString("## Host Execution Contract (Human-in-the-Loop)\n\n")
	sb.WriteString("- Finish the scoped task assigned by the parent/operator, verify your work, and return a concise completion summary.\n")
	sb.WriteString("- Do not self-continue into unrelated tasks, merge pull requests, push tags, or promote kernel objects without explicit operator approval.\n")
	sb.WriteString("- Use your host's native file-edit, search, and shell tools as permitted by the `tools` list in this agent's frontmatter.\n")

	return sb.String()
}

// ClaudeCodeToolsForPersona derives the Claude Code tool permission list from persona role/identity.
// Engineer/craftsman/developer personas receive full edit tools; TPM/Architect/QA/Reviewer/Auditor
// personas receive read-only tools.
func ClaudeCodeToolsForPersona(persona map[string]any) string {
	combined := strings.ToLower(strings.Join([]string{
		objects.GetString(persona, objects.FieldKeyRole),
		objects.GetString(persona, objects.FieldKeyID),
		objects.GetString(persona, objects.FieldKeyTitle),
	}, " "))

	editIndicators := []string{
		"engineer",
		"craftsman",
		"developer",
		"implementer",
		"coder",
		"builder",
	}
	for _, kw := range editIndicators {
		if strings.Contains(combined, kw) {
			return claudeFullEditTools
		}
	}
	return claudeReadOnlyTools
}

// ResolvePersonaModelTier derives the vendor-neutral ModelTier for a persona object.
// Honors an explicit `model_tier` field on the persona when valid, otherwise delegates
// to router.ResolveTier using persona role/id/title hints.
func ResolvePersonaModelTier(persona map[string]any) router.ModelTier {
	if raw := strings.TrimSpace(objects.GetString(persona, "model_tier")); raw != "" {
		if parsed, ok := router.ParseModelTier(raw); ok {
			return parsed
		}
	}
	combined := strings.Join([]string{
		objects.GetString(persona, objects.FieldKeyRole),
		objects.GetString(persona, objects.FieldKeyID),
		objects.GetString(persona, objects.FieldKeyTitle),
	}, " ")
	return router.ResolveTier(combined, "")
}

// ClaudeCodeModelForPersona returns the Claude Code subagent frontmatter `model:` value.
// Generated `.claude/agents/*.md` files always emit `inherit` so runtime task-complexity
// model routing and explicit caller `model` overrides take effect without editing generated
// files. Persona default tiers remain available via ResolvePersonaModelTier.
func ClaudeCodeModelForPersona(_ map[string]any) string {
	return string(router.TierInherit)
}

func derivePersonaAgentSlug(persona map[string]any) string {
	exe := sanitizeKebabSlug(brand.ExecutableName())
	id := strings.ToUpper(strings.TrimSpace(objects.GetString(persona, objects.FieldKeyID)))

	switch id {
	case "PER-COMMUNITY-TPM":
		return exe + "-tpm"
	case "PER-COMMUNITY-SYSTEM-ARCHITECT":
		return exe + "-architect"
	case "PER-COMMUNITY-SOFTWARE-ENGINEER":
		return exe + "-engineer"
	case "PER-COMMUNITY-QA-AUDITOR":
		return exe + "-qa"
	}

	raw := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyRole))
	if raw == "" {
		raw = id
		for _, prefix := range []string{"PER-COMMUNITY-", "PER-DEFAULT-", "PER-SYSTEM-", "PER-"} {
			if strings.HasPrefix(strings.ToUpper(raw), prefix) {
				raw = raw[len(prefix):]
				break
			}
		}
	}
	if raw == "" {
		raw = strings.TrimSpace(objects.GetString(persona, objects.FieldKeyTitle))
	}
	slug := sanitizeKebabSlug(raw)
	if slug == "" {
		slug = "agent"
	}
	if strings.HasPrefix(slug, exe+"-") {
		return slug
	}
	return exe + "-" + slug
}

func sanitizeKebabSlug(s string) string {
	var sb strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevDash = false
		} else if !prevDash && sb.Len() > 0 && (r == '-' || r == '_' || unicode.IsSpace(r) || r == '/') {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(sb.String(), "-")
}

func conciseSummaryLine(raw string) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if cleaned == "" {
		return ""
	}
	const maxRunes = 180
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	prefix := string(runes[:maxRunes])
	cut := strings.LastIndex(prefix, " ")
	if cut <= 40 {
		return strings.TrimRight(prefix, ".,;:") + "..."
	}
	return strings.TrimRight(prefix[:cut], ".,;:") + "..."
}

func resolveExportedSkillPackPath(skillObj map[string]any) string {
	if skillObj == nil {
		return ""
	}
	if declared := declaredSkillPackPath(skillObj); declared != "" {
		return declared
	}
	if slug := DeriveSkillSlug(skillObj); slug != "" {
		return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, slug, skillFilename))
	}
	return ""
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func ensureExportContext(ctx context.Context, sec *pkgctx.SecurityContext) (context.Context, *pkgctx.SecurityContext) {
	if ctx == nil {
		ctx = context.Background()
	}
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}
	return ctx, sec
}

func openProjectStorage(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) (storage.ObjectStorageProvider, func()) {
	if sp != nil || !pathExists(filepath.Join(projectRoot, paths.ProjectDataDir)) {
		return sp, func() {}
	}
	fs, err := storage.GetFileObjectStorage(projectRoot, &storage.FileObjectStorageOptions{InitContext: ctx})
	if err != nil || fs == nil {
		return nil, func() {}
	}
	return fs, func() {
		// Always drain and release WAL/write-behind workers for storage providers we own
		// so background goroutines do not outlive ExportHostAgents / MaterializeKernelSkills / Run.
		if shutErr := fs.Shutdown(context.Background()); shutErr != nil {
			logging.LogSwallowedError(shutErr)
		}
	}
}

func loadApprovedPersonasAndSkills(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	sec *pkgctx.SecurityContext,
) ([]map[string]any, map[string]map[string]any, error) {
	personasByID := map[string]map[string]any{}
	skillsByID := map[string]map[string]any{}

	activeStorage, closeStorage := openProjectStorage(ctx, projectRoot, sp)
	defer closeStorage()

	if activeStorage != nil {
		storageCtx := pkgctx.GetStorageContext()
		if pRes, err := activeStorage.List(ctx, sec, storageCtx, storage.ListFilter{
			Kind:  objects.KindPersona,
			Limit: 0,
		}); err == nil && pRes != nil {
			for _, obj := range pRes.Objects {
				id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
				if id == "" || !isApprovedPersona(obj) {
					continue
				}
				personasByID[id] = obj
			}
		}
		if sRes, err := activeStorage.List(ctx, sec, storageCtx, storage.ListFilter{
			Kind:  objects.KindAgentSkill,
			Limit: 0,
		}); err == nil && sRes != nil {
			for _, obj := range sRes.Objects {
				id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
				if id != "" {
					skillsByID[id] = obj
				}
			}
		}
	}

	// Fallback / supplement: scan .zqk/process YAML files when present (supports lightweight workspaces).
	if err := scanProcessYAMLObjects(projectRoot, personasByID, skillsByID); err != nil {
		return nil, nil, err
	}

	ids := make([]string, 0, len(personasByID))
	for id := range personasByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	personas := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		personas = append(personas, personasByID[id])
	}
	return personas, skillsByID, nil
}

func isApprovedPersona(obj map[string]any) bool {
	status := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus))
	return strings.EqualFold(status, objects.ObjectStatusApproved)
}

func scanProcessYAMLObjects(projectRoot string, personasByID, skillsByID map[string]map[string]any) error {
	processDir := filepath.Join(projectRoot, paths.ProjectDataDir, "process")
	if !pathExists(processDir) {
		return nil
	}

	subdirs := []struct {
		rel  string
		kind string
	}{
		{rel: "persona", kind: objects.KindPersona},
		{rel: "personas", kind: objects.KindPersona},
		{rel: "agent_skill", kind: objects.KindAgentSkill},
		{rel: "agent_skills", kind: objects.KindAgentSkill},
	}

	for _, sd := range subdirs {
		dir := filepath.Join(processDir, sd.rel)
		if !pathExists(dir) {
			continue
		}
		entries, err := fileutil.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if ext != ".yaml" && ext != ".yml" {
				continue
			}
			raw, rerr := fileutil.ReadFile(filepath.Join(dir, entry.Name()))
			if rerr != nil {
				continue
			}
			var obj map[string]any
			if yerr := yaml.Unmarshal(raw, &obj); yerr != nil || obj == nil {
				continue
			}
			kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
			if kind == "" {
				kind = sd.kind
			}
			id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
			if id == "" {
				continue
			}
			switch kind {
			case objects.KindPersona:
				if _, exists := personasByID[id]; !exists && isApprovedPersona(obj) {
					personasByID[id] = obj
				}
			case objects.KindAgentSkill:
				if _, exists := skillsByID[id]; !exists {
					skillsByID[id] = obj
				}
			}
		}
	}
	return nil
}
