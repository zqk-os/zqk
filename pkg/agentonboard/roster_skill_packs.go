package agentonboard

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

// boundSkillPackWriter resolves the SKILL.md pack for skills bound to exported personas,
// writing missing packs with the same materializer agent-onboard uses.
type boundSkillPackWriter struct {
	projectRoot string
	slugOwners  map[string]string
	existingIdx existingSkillDirIndex
	matOpts     MaterializeSkillsOptions
	matRes      *MaterializeSkillsResult
	res         *ExportAgentsResult
}

// ensureBoundSkillPacks returns the pack path for every bound skill whose pack exists (or was
// just written), so each rendered Pack: line resolves. Skills that are not approved, lose a
// pack-slug collision, or whose pack cannot be written get no path and a warning instead.
func ensureBoundSkillPacks(
	opts ExportAgentsOptions,
	personas []map[string]any,
	skillsByID map[string]map[string]any,
	res *ExportAgentsResult,
) map[string]string {
	var w *boundSkillPackWriter
	packPaths := forEachBoundSkillPack(personas, skillsByID, func(id string, skillObj map[string]any, personaIDs []string, slugOwners map[string]string, packPaths map[string]string) {
		if w == nil {
			w = &boundSkillPackWriter{
				projectRoot: opts.ProjectRoot,
				slugOwners:  slugOwners,
				existingIdx: scanExistingKernelSkillDirs(filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, paths.SkillsSubdir)),
				matOpts:     MaterializeSkillsOptions{ProjectRoot: opts.ProjectRoot, DryRun: opts.DryRun},
				matRes:      &MaterializeSkillsResult{},
				res:         res,
			}
		}
		if packPath, ok := w.resolve(id, skillObj, personaIDs); ok {
			packPaths[id] = packPath
		}
	})
	if w != nil {
		res.SkillPacksWritten = append(res.SkillPacksWritten, w.matRes.Written...)
		res.Warnings = append(res.Warnings, w.matRes.Warnings...)
	}
	return packPaths
}

// forEachBoundSkillPack walks each non-nil skill bound to personas in deterministic ID order,
// returning the populated skill-ID-to-pack-path map.
func forEachBoundSkillPack(
	personas []map[string]any,
	skillsByID map[string]map[string]any,
	fn func(id string, skillObj map[string]any, personaIDs []string, slugOwners map[string]string, packPaths map[string]string),
) map[string]string {
	owners, ids := sortedBoundSkillOwners(personas)
	packPaths := make(map[string]string, len(owners))
	if len(owners) == 0 {
		return packPaths
	}
	slugOwners := materializableSlugOwners(skillsByID)
	for _, id := range ids {
		skillObj := skillsByID[id]
		if skillObj == nil {
			continue
		}
		fn(id, skillObj, owners[id], slugOwners, packPaths)
	}
	return packPaths
}

func (w *boundSkillPackWriter) resolve(id string, skillObj map[string]any, personaIDs []string) (string, bool) {
	if objects.IsPlaceholderSkillInstructions(skillObj) {
		w.reportPlaceholder(id, personaIDs)
		return "", false
	}
	if !isActiveExportableSkill(skillObj) {
		w.reportUnapproved(id, skillObj, personaIDs)
		return "", false
	}
	if declared := declaredSkillPackPath(skillObj); declared != "" && pathExists(filepath.Join(w.projectRoot, filepath.FromSlash(declared))) {
		return declared, true
	}
	slug := DeriveSkillSlug(skillObj)
	if owner := w.slugOwners[slug]; slug == "" || owner != id {
		w.res.Warnings = append(w.res.Warnings, fmt.Sprintf(
			"skill %s gets no pack: its pack directory %q is unavailable (claimed by %q); give it a distinct title or slug",
			id, slug, owner))
		return "", false
	}
	targetSlug, err := materializeSingleKernelSkill(w.matOpts, w.existingIdx, namedKernelSkill{slug: slug, obj: skillObj}, w.matRes)
	if err != nil {
		w.res.Warnings = append(w.res.Warnings, fmt.Sprintf(
			"could not write the skill pack for %s (%v); its Pack line was omitted; to materialize skill packs run: %s",
			id, err, paths.CLIUsage("system", "agent-onboard", "--apply")))
		return "", false
	}
	return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, targetSlug, skillFilename)), true
}

func (w *boundSkillPackWriter) reportUnapproved(id string, skillObj map[string]any, personaIDs []string) {
	w.res.UnexportedSkills = append(w.res.UnexportedSkills, id)
	w.res.Warnings = append(w.res.Warnings, fmt.Sprintf("skill %s (bound to %s) %s; then re-run: %s",
		id, strings.Join(personaIDs, ", "),
		UnapprovedSkillPackNote(id, objects.GetString(skillObj, objects.FieldKeyStatus)),
		paths.CLIUsage("agent", "roster", "export")))
}

func (w *boundSkillPackWriter) reportPlaceholder(id string, _ []string) {
	if !slices.Contains(w.res.UnexportedSkills, id) {
		w.res.UnexportedSkills = append(w.res.UnexportedSkills, id)
	}
}

func warnPlaceholderSkills(skillsByID map[string]map[string]any, personas []map[string]any, res *ExportAgentsResult) {
	owners := boundSkillOwners(personas)
	for _, id := range sortedStringMapKeys(skillsByID) {
		if !objects.IsPlaceholderSkillInstructions(skillsByID[id]) {
			continue
		}
		if !slices.Contains(res.UnexportedSkills, id) {
			res.UnexportedSkills = append(res.UnexportedSkills, id)
		}
		res.Warnings = append(res.Warnings, placeholderSkillExportWarning(id, owners[id]))
	}
}

func personasReadyForExport(personas []map[string]any, skillsByID map[string]map[string]any, res *ExportAgentsResult) []map[string]any {
	ready := make([]map[string]any, 0, len(personas))
	for _, persona := range personas {
		if personaUnequippedPlaceholder(persona, skillsByID) {
			personaID := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyID))
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"persona %s is not exported: bound skill instructions are only the TODO placeholder",
				personaID))
			continue
		}
		ready = append(ready, persona)
	}
	return ready
}

func personaUnequippedPlaceholder(persona map[string]any, skillsByID map[string]map[string]any) bool {
	refs := objects.CollectPersonaASKRefs(persona)
	if len(refs) == 0 {
		return false
	}
	sawPlaceholder := false
	for _, id := range refs {
		skillObj := skillsByID[id]
		if skillObj == nil {
			continue
		}
		if objects.IsPlaceholderSkillInstructions(skillObj) {
			sawPlaceholder = true
			continue
		}
		if isActiveExportableSkill(skillObj) {
			return false
		}
	}
	return sawPlaceholder
}

func placeholderSkillExportWarning(id string, personaIDs []string) string {
	bound := strings.Join(personaIDs, ", ")
	if bound == "" {
		bound = "no exported persona"
	}
	return fmt.Sprintf("skill %s (bound to %s) instructions are only the TODO placeholder; write real instructions with: %s; then promote with: %s; then re-run: %s",
		id, bound,
		paths.CLIUsage("object", "update", id, "--field", "instructions=<text>"),
		paths.CLIUsage("object", "promote", id, "--to", objects.ObjectStatusApproved),
		paths.CLIUsage("agent", "roster", "export"))
}

// UnapprovedSkillPackNote explains why an agent_skill at status gets no SKILL.md pack from
// agent roster export or agent-onboard, or returns "" when the status is exported.
func UnapprovedSkillPackNote(id, status string) string {
	status = strings.TrimSpace(status)
	if isActiveExportableSkill(map[string]any{objects.FieldKeyStatus: status}) {
		return ""
	}
	return fmt.Sprintf("is %q, not approved: no pack exported; promote it with: %s",
		status, paths.CLIUsage("object", "promote", id, "--to", objects.ObjectStatusApproved))
}

func sortedBoundSkillOwners(personas []map[string]any) (map[string][]string, []string) {
	owners := boundSkillOwners(personas)
	return owners, sortedStringMapKeys(owners)
}

// boundSkillOwners maps each skill ID bound to an exported persona to the sorted persona IDs binding it.
func boundSkillOwners(personas []map[string]any) map[string][]string {
	owners := map[string][]string{}
	for _, persona := range personas {
		personaID := strings.TrimSpace(objects.GetString(persona, objects.FieldKeyID))
		for _, skillID := range objects.CollectPersonaASKRefs(persona) {
			owners[skillID] = append(owners[skillID], personaID)
		}
	}
	for id := range owners {
		sort.Strings(owners[id])
	}
	return owners
}

// materializableSlugOwners maps each pack slug to the skill ID agent-onboard materializes there.
func materializableSlugOwners(skillsByID map[string]map[string]any) map[string]string {
	selected := selectMaterializableSkills(maps.Clone(skillsByID))
	owners := make(map[string]string, len(selected))
	for _, item := range selected {
		owners[item.slug] = strings.TrimSpace(objects.GetString(item.obj, objects.FieldKeyID))
	}
	return owners
}

// declaredSkillPackPath returns the pack path declared by a skill's file_path field, if any.
func declaredSkillPackPath(skillObj map[string]any) string {
	fp := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyFilePath))
	if fp == "" {
		return ""
	}
	clean := filepath.ToSlash(filepath.Clean(fp))
	if strings.HasSuffix(strings.ToLower(clean), ".md") {
		return clean
	}
	return filepath.ToSlash(filepath.Join(clean, skillFilename))
}

// derivedSkillPackPaths maps approved skills to their conventional pack path without touching disk.
func derivedSkillPackPaths(skillsByID map[string]map[string]any) map[string]string {
	out := make(map[string]string, len(skillsByID))
	for id, skillObj := range skillsByID {
		if !isActiveExportableSkill(skillObj) {
			continue
		}
		if packPath := resolveExportedSkillPackPath(skillObj); packPath != "" {
			out[id] = packPath
		}
	}
	return out
}
