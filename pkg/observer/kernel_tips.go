package observer

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	unwrittenSkillPlaceholder = "TODO: Add instructions here."
	kernelTipIDCap            = 8
)

// KernelConditionInput is a deterministic snapshot of kernel objects and the
// project root used to detect stalled or unequipped workflow conditions.
type KernelConditionInput struct {
	ProjectRoot  string
	Skills       []map[string]any
	Goals        []map[string]any
	Milestones   []map[string]any
	Requirements []map[string]any
	Plans        []map[string]any
	BacklogItems []map[string]any
}

// CollectKernelConditionTips returns observer tips for stalled or unequipped
// kernel state. These conditions do not depend on an LLM or the tips cache.
func CollectKernelConditionTips(in KernelConditionInput) []string {
	var tips []string
	tips = appendTip(tips, unwrittenSkillTip(in.Skills))
	tips = appendTip(tips, missingHostExportTip(in.ProjectRoot, in.Skills))
	tips = appendTip(tips, plansWithoutReadyWorkTip(in.Plans, in.BacklogItems))
	tips = appendTip(tips, interimStateTip(in))
	tips = appendTip(tips, milestonesWithoutDateTip(in.Milestones))
	tips = appendTip(tips, requirementsWithoutCriteriaTip(in.Requirements))
	return tips
}

// MergeCoachTips concatenates kernel-condition tips with cached observer tips,
// dropping duplicates while preserving kernel-first order.
func MergeCoachTips(kernelTips, cachedTips []string) []string {
	if len(kernelTips) == 0 && len(cachedTips) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	for _, tip := range append(append([]string{}, kernelTips...), cachedTips...) {
		tip = strings.TrimSpace(tip)
		if tip == "" {
			continue
		}
		if _, ok := seen[tip]; ok {
			continue
		}
		seen[tip] = struct{}{}
		out = append(out, tip)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func appendTip(tips []string, tip string) []string {
	if strings.TrimSpace(tip) == "" {
		return tips
	}
	return append(tips, tip)
}

func unwrittenSkillTip(skills []map[string]any) string {
	ids := collectMatchingIDs(skills, func(obj map[string]any) bool {
		if isTerminalStatus(objects.GetString(obj, objects.FieldKeyStatus)) {
			return false
		}
		instr := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyInstructions))
		return instr == "" || strings.Contains(instr, unwrittenSkillPlaceholder)
	})
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Unwritten skills: %s. Replace placeholder instructions with: %s",
		joinCappedIDs(ids), paths.CLIUsage("object", "update", "<ASK-ID>", "--field", "instructions=..."))
}

func missingHostExportTip(projectRoot string, skills []map[string]any) string {
	if strings.TrimSpace(projectRoot) == "" {
		return ""
	}
	exported := exportedSkillPacks(projectRoot)
	ids := collectMatchingIDs(skills, func(obj map[string]any) bool {
		if !isExportableSkillStatus(objects.GetString(obj, objects.FieldKeyStatus)) {
			return false
		}
		return !skillPackExported(obj, exported)
	})
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Approved skills missing from host export: %s. Materialize packs with: %s",
		joinCappedIDs(ids), paths.CLIUsage("agent", "roster", "export"))
}

func plansWithoutReadyWorkTip(plans, items []map[string]any) string {
	readyByPlan := map[string]int{}
	for _, item := range items {
		if !isReadyWorkStatus(objects.GetString(item, objects.FieldKeyStatus)) {
			continue
		}
		planID := strings.TrimSpace(objects.GetString(item, objects.FieldKeyPriorityPlanRef))
		if planID != "" {
			readyByPlan[planID]++
		}
	}
	ids := collectMatchingIDs(plans, func(obj map[string]any) bool {
		if !isActivePlanStatus(objects.GetString(obj, objects.FieldKeyStatus)) {
			return false
		}
		id := objects.GetString(obj, objects.FieldKeyID)
		return id != "" && readyByPlan[id] == 0
	})
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Plans with no ready work: %s. Groom planned backlog items with: %s",
		joinCappedIDs(ids), paths.CLIUsage("workflow", "whats-next"))
}

func interimStateTip(in KernelConditionInput) string {
	var ids []string
	ids = append(ids, collectMatchingIDs(in.Goals, isInterimObject)...)
	ids = append(ids, collectMatchingIDs(in.Milestones, isInterimObject)...)
	ids = append(ids, collectMatchingIDs(in.Requirements, isInterimObject)...)
	ids = append(ids, collectMatchingIDs(in.Plans, isInterimObject)...)
	ids = append(ids, collectMatchingIDs(in.BacklogItems, isInterimObject)...)
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Objects left in interim states: %s. Promote ready objects with: %s",
		joinCappedIDs(ids), paths.CLIUsage("object", "promote", "<ID>"))
}

func milestonesWithoutDateTip(milestones []map[string]any) string {
	ids := collectMatchingIDs(milestones, func(obj map[string]any) bool {
		if isTerminalStatus(objects.GetString(obj, objects.FieldKeyStatus)) {
			return false
		}
		target := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTargetDate))
		deadline := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDeadline))
		return target == "" && deadline == ""
	})
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Milestones with no date: %s. Set target_date or deadline with: %s",
		joinCappedIDs(ids), paths.CLIUsage("object", "update", "<MIL-ID>", "--field", "target_date=YYYY-MM-DD"))
}

func requirementsWithoutCriteriaTip(reqs []map[string]any) string {
	ids := collectMatchingIDs(reqs, func(obj map[string]any) bool {
		if isTerminalStatus(objects.GetString(obj, objects.FieldKeyStatus)) {
			return false
		}
		return len(koi.GetStringSlice(obj, objects.FieldKeyCriteriaRefs)) == 0
	})
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf("Requirements with no criteria: %s. Add acceptance criteria with: %s",
		joinCappedIDs(ids), paths.CLIUsage("workflow", "gen-trace-pipeline", "<REQ-ID>"))
}

func collectMatchingIDs(objs []map[string]any, match func(map[string]any) bool) []string {
	var ids []string
	for _, obj := range objs {
		if obj == nil || !match(obj) {
			continue
		}
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func joinCappedIDs(ids []string) string {
	if len(ids) <= kernelTipIDCap {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(ids[:kernelTipIDCap], ", "), len(ids)-kernelTipIDCap)
}

func isInterimObject(obj map[string]any) bool {
	switch strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus))) {
	case objects.ObjectStatusOriginated, objects.ObjectStatusProposed, objects.ObjectStatusDraft, objects.ObjectStatusExploring:
		return true
	default:
		return false
	}
}

func isTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusArchived, objects.ObjectStatusComplete, objects.ObjectStatusCompleted,
		objects.ObjectStatusCancelled, objects.ObjectStatusDeleted:
		return true
	default:
		return false
	}
}

func isExportableSkillStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusApproved, objects.ObjectStatusInProgress, objects.ObjectStatusImplemented, objects.ObjectStatusActive:
		return true
	default:
		return false
	}
}

func isActivePlanStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusActive, objects.ObjectStatusInProgress, objects.ObjectStatusGrooming:
		return true
	default:
		return false
	}
}

func isReadyWorkStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusPlanned, objects.ObjectStatusReady, objects.ObjectStatusInProgress:
		return true
	default:
		return false
	}
}

type exportedSkillIndex struct {
	ids   map[string]struct{}
	slugs map[string]struct{}
}

func exportedSkillPacks(projectRoot string) exportedSkillIndex {
	idx := exportedSkillIndex{
		ids:   map[string]struct{}{},
		slugs: map[string]struct{}{},
	}
	for _, root := range skillExportRoots(projectRoot) {
		collectExportedSkillPacks(root, &idx)
	}
	return idx
}

func skillPackExported(obj map[string]any, exported exportedSkillIndex) bool {
	id := objects.GetString(obj, objects.FieldKeyID)
	if id == "" {
		return false
	}
	if _, ok := exported.ids[id]; ok {
		return true
	}
	slug := deriveCoachSkillSlug(obj)
	if slug == "" {
		return false
	}
	_, ok := exported.slugs[slug]
	return ok
}

func skillExportRoots(projectRoot string) []string {
	return []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir),
		filepath.Join(projectRoot, ".agent", paths.SkillsSubdir),
		filepath.Join(projectRoot, ".agents", paths.SkillsSubdir),
		filepath.Join(projectRoot, ".claude", paths.SkillsSubdir),
		filepath.Join(projectRoot, ".cursor", paths.SkillsSubdir),
		filepath.Join(projectRoot, ".ide", paths.SkillsSubdir),
	}
}

func collectExportedSkillPacks(root string, idx *exportedSkillIndex) {
	entries, err := fileutil.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		body, readErr := fileutil.ReadFile(filepath.Join(root, entry.Name(), "SKILL.md"))
		if readErr != nil {
			continue
		}
		idx.slugs[entry.Name()] = struct{}{}
		if id := skillIDFromPack(string(body)); id != "" {
			idx.ids[id] = struct{}{}
		}
	}
}

func skillIDFromPack(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "kernel_source:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "kernel_source:"))
		}
	}
	return ""
}

// generatedCoachSkillIDPattern matches auto-generated agent_skill IDs such as
// ASK-1798492532123814000-ab12. Semantic IDs keep the stripped ID as the slug.
var generatedCoachSkillIDPattern = regexp.MustCompile(`(?i)^ASK-[0-9]{6,}-[0-9a-f]{4,}$`)

// deriveCoachSkillSlug mirrors host skill-pack directory naming without importing
// pkg/agentonboard, which would pull pkg/bootstrap into observer dependents.
func deriveCoachSkillSlug(obj map[string]any) string {
	if raw := strings.TrimSpace(objects.GetString(obj, "slug")); raw != "" {
		if slug := sanitizeCoachKebabSlug(raw); slug != "" {
			return slug
		}
	}
	if raw := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyName)); raw != "" {
		if slug := sanitizeCoachKebabSlug(raw); slug != "" {
			return slug
		}
	}
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	if id != "" && !generatedCoachSkillIDPattern.MatchString(id) {
		raw := id
		upper := strings.ToUpper(raw)
		for _, prefix := range []string{"ASK-COMMUNITY-", "ASK-DEFAULT-", "ASK-SYSTEM-", "ASK-"} {
			if strings.HasPrefix(upper, prefix) {
				raw = raw[len(prefix):]
				break
			}
		}
		if slug := sanitizeCoachKebabSlug(raw); slug != "" {
			return slug
		}
	}
	if slug := sanitizeCoachKebabSlug(objects.GetString(obj, objects.FieldKeyTitle)); slug != "" {
		return slug
	}
	if id != "" {
		raw := id
		upper := strings.ToUpper(raw)
		if strings.HasPrefix(upper, "ASK-") {
			raw = raw[len("ASK-"):]
		}
		return sanitizeCoachKebabSlug(raw)
	}
	return ""
}

func sanitizeCoachKebabSlug(s string) string {
	var sb strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && sb.Len() > 0 && (r == '-' || r == '_' || unicode.IsSpace(r) || r == '/') {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(sb.String(), "-")
}
