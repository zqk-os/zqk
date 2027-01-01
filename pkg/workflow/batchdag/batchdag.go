// Package batchdag partitions a Priority Plan's shovel-ready backlog items into
// deterministic, conflict-free concurrent execution waves.
//
// Each task is assigned an isolated git worktree path via paths.AgentWorktreeDir,
// a dedicated task branch (task/<id>), and its normalized conflict domains so
// any host orchestrator can fan out subagents concurrently without file collisions.
package batchdag

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	// PlanBranchPrefix is the canonical integration branch prefix for a Priority Plan.
	PlanBranchPrefix = "integration/"
	// TaskBranchPrefix is the canonical isolated branch prefix for a single task/BLI.
	TaskBranchPrefix = "task/"
)

// TaskInput describes a single backlog item or task to schedule into the batch DAG.
type TaskInput struct {
	ID              string   `json:"id" yaml:"id"`
	Title           string   `json:"title" yaml:"title"`
	AgentTaskID     string   `json:"agent_task_id,omitempty" yaml:"agent_task_id,omitempty"`
	TargetFiles     []string `json:"target_files,omitempty" yaml:"target_files,omitempty"`
	TargetPackages  []string `json:"target_packages,omitempty" yaml:"target_packages,omitempty"`
	ConflictDomains []string `json:"conflict_domains,omitempty" yaml:"conflict_domains,omitempty"`
	DependsOn       []string `json:"depends_on,omitempty" yaml:"depends_on,omitempty"`
	PersonaRef      string   `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	SubAgent        string   `json:"sub_agent,omitempty" yaml:"sub_agent,omitempty"`
	Capability      string   `json:"capability,omitempty" yaml:"capability,omitempty"`
	ModelTier       string   `json:"model_tier,omitempty" yaml:"model_tier,omitempty"`
}

// BatchTask is a single scheduled task inside a concurrent execution wave.
type BatchTask struct {
	ID              string   `json:"id" yaml:"id"`
	Title           string   `json:"title" yaml:"title"`
	AgentTaskID     string   `json:"agent_task_id,omitempty" yaml:"agent_task_id,omitempty"`
	Wave            int      `json:"wave" yaml:"wave"`
	WorktreePath    string   `json:"worktree_path" yaml:"worktree_path"`
	Branch          string   `json:"branch" yaml:"branch"`
	ConflictDomains []string `json:"conflict_domains,omitempty" yaml:"conflict_domains,omitempty"`
	DependsOn       []string `json:"depends_on,omitempty" yaml:"depends_on,omitempty"`
	PersonaRef      string   `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	SubAgent        string   `json:"sub_agent,omitempty" yaml:"sub_agent,omitempty"`
	Capability      string   `json:"capability,omitempty" yaml:"capability,omitempty"`
	ModelTier       string   `json:"model_tier,omitempty" yaml:"model_tier,omitempty"`
}

// BatchWave groups tasks that are mutually conflict-free and dependency-satisfied
// and can therefore execute concurrently in isolated worktrees.
type BatchWave struct {
	Wave  int         `json:"wave" yaml:"wave"`
	Tasks []BatchTask `json:"tasks" yaml:"tasks"`
}

// Plan is the deterministic, conflict-partitioned parallel batch DAG for a Priority Plan.
type Plan struct {
	PlanID     string      `json:"plan_id" yaml:"plan_id"`
	PlanBranch string      `json:"plan_branch" yaml:"plan_branch"`
	TotalTasks int         `json:"total_tasks" yaml:"total_tasks"`
	TotalWaves int         `json:"total_waves" yaml:"total_waves"`
	Waves      []BatchWave `json:"waves" yaml:"waves"`
	Warnings   []string    `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// Batches returns the wave-partitioned tasks as a 2D slice ([][]BatchTask).
func (p *Plan) Batches() [][]BatchTask {
	if p == nil || len(p.Waves) == 0 {
		return nil
	}
	out := make([][]BatchTask, len(p.Waves))
	for i, w := range p.Waves {
		cp := make([]BatchTask, len(w.Tasks))
		copy(cp, w.Tasks)
		out[i] = cp
	}
	return out
}

// PlanBranchName returns the canonical integration branch name for planID.
func PlanBranchName(planID string) string {
	id := sanitizeBranchSegment(planID)
	if id == "" {
		return ""
	}
	return PlanBranchPrefix + id
}

// TaskBranchName returns the canonical task branch name for taskID.
func TaskBranchName(taskID string) string {
	id := sanitizeBranchSegment(taskID)
	if id == "" {
		id = "unnamed"
	}
	return TaskBranchPrefix + id
}

// Build constructs a deterministic, conflict-partitioned parallel batch DAG.
//
// Partitioning guarantees:
//  1. Every dependency in DependsOn (when present in inputs) is scheduled in a
//     strictly earlier wave.
//  2. Two tasks whose normalized ConflictDomains overlap (exact match or directory
//     prefix containment, e.g. "pkg/paths" and "pkg/paths/agent_worktree.go") are
//     never placed in the same wave.
//  3. Disjoint tasks with satisfied dependencies land in the same concurrent wave.
//  4. Dependency cycles are broken deterministically by picking the lexicographically
//     smallest remaining task ID so Build always terminates.
func Build(projectRoot, planID string, inputs []TaskInput) *Plan {
	plan := &Plan{
		PlanID:     strings.TrimSpace(planID),
		PlanBranch: PlanBranchName(planID),
		Waves:      []BatchWave{},
	}
	if len(inputs) == 0 {
		return plan
	}

	normalized := normalizeInputs(inputs)
	knownIDs := make(map[string]struct{}, len(normalized))
	for _, in := range normalized {
		knownIDs[in.ID] = struct{}{}
	}

	// Filter DependsOn to only intra-plan dependencies so external/already-done refs do not stall scheduling.
	for i := range normalized {
		filtered := make([]string, 0, len(normalized[i].DependsOn))
		for _, dep := range normalized[i].DependsOn {
			if dep == normalized[i].ID {
				continue
			}
			if _, ok := knownIDs[dep]; ok {
				filtered = append(filtered, dep)
			}
		}
		normalized[i].DependsOn = filtered
	}

	assigned := make(map[string]bool, len(normalized))
	completed := make(map[string]bool, len(normalized))
	waveNum := 1

	for len(assigned) < len(normalized) {
		var ready []TaskInput
		for _, in := range normalized {
			if assigned[in.ID] {
				continue
			}
			if allDepsCompleted(in.DependsOn, completed) {
				ready = append(ready, in)
			}
		}
		// Break any dependency cycle deterministically by picking the first unassigned task (already sorted by ID).
		if len(ready) == 0 {
			for _, in := range normalized {
				if !assigned[in.ID] {
					ready = append(ready, in)
					break
				}
			}
		}

		waveTasks := make([]BatchTask, 0, len(ready))
		var waveDomains []string
		for _, in := range ready {
			if overlap := overlappingDomains(in.ConflictDomains, waveDomains); len(overlap) > 0 {
				plan.Warnings = append(plan.Warnings, "path/domain overlap: "+in.ID+" shares ["+strings.Join(overlap, ", ")+"] with an earlier wave-"+itoa(waveNum)+" task")
				continue
			}
			worktreeKey := strings.TrimSpace(in.AgentTaskID)
			if worktreeKey == "" {
				worktreeKey = in.ID
			}
			waveTasks = append(waveTasks, BatchTask{
				ID:              in.ID,
				Title:           in.Title,
				AgentTaskID:     in.AgentTaskID,
				Wave:            waveNum,
				WorktreePath:    paths.AgentWorktreeDir(projectRoot, worktreeKey),
				Branch:          TaskBranchName(in.ID),
				ConflictDomains: cloneStrings(in.ConflictDomains),
				DependsOn:       cloneStrings(in.DependsOn),
				PersonaRef:      in.PersonaRef,
				SubAgent:        in.SubAgent,
				Capability:      in.Capability,
				ModelTier:       in.ModelTier,
			})
			waveDomains = append(waveDomains, in.ConflictDomains...)
			assigned[in.ID] = true
		}

		plan.Waves = append(plan.Waves, BatchWave{
			Wave:  waveNum,
			Tasks: waveTasks,
		})
		for _, wt := range waveTasks {
			completed[wt.ID] = true
		}
		plan.TotalTasks += len(waveTasks)
		waveNum++
	}

	plan.TotalWaves = len(plan.Waves)
	return plan
}

// TaskInputFromObject extracts a TaskInput from a raw kernel object map (such as a backlog_item).
func TaskInputFromObject(obj map[string]any, agentTaskID string) TaskInput {
	id, _ := obj[objects.FieldKeyID].(string)
	title, _ := obj[objects.FieldKeyTitle].(string)
	subAgent, _ := obj["sub_agent"].(string)
	capability, _ := obj[objects.FieldKeyCapabilityType].(string)
	modelTier, _ := obj[objects.FieldKeyModelTier].(string)

	personaRef, _ := obj[objects.FieldKeyPersonaRef].(string)
	if personaRef == "" {
		if refs := extractStringSlice(obj[objects.FieldKeyPersonaRefs]); len(refs) > 0 {
			personaRef = refs[0]
		}
	}

	deps := mergeUniqueStrings(
		extractStringSlice(obj["depends_on"]),
		extractStringSlice(obj[objects.FieldKeyDependencies]),
		extractStringSlice(obj[objects.FieldKeyBlockedByRefs]),
		extractStringSlice(obj["dependency_refs"]),
	)
	targetFiles := mergeUniqueStrings(
		extractStringSlice(obj["target_files"]),
		extractStringSlice(obj["files"]),
		extractStringSlice(obj["affected_files"]),
		extractStringSlice(obj[objects.FieldKeyFilePath]),
		extractStringSlice(obj[objects.FieldKeySourceFile]),
	)
	targetPackages := mergeUniqueStrings(
		extractStringSlice(obj["target_packages"]),
		extractStringSlice(obj["packages"]),
		extractStringSlice(obj["affected_packages"]),
	)
	conflictDomains := mergeUniqueStrings(
		extractStringSlice(obj["conflict_domains"]),
		targetFiles,
		targetPackages,
	)

	return TaskInput{
		ID:              strings.TrimSpace(id),
		Title:           strings.TrimSpace(title),
		AgentTaskID:     strings.TrimSpace(agentTaskID),
		TargetFiles:     targetFiles,
		TargetPackages:  targetPackages,
		ConflictDomains: conflictDomains,
		DependsOn:       deps,
		PersonaRef:      strings.TrimSpace(personaRef),
		SubAgent:        strings.TrimSpace(subAgent),
		Capability:      strings.TrimSpace(capability),
		ModelTier:       strings.TrimSpace(modelTier),
	}
}

func normalizeInputs(inputs []TaskInput) []TaskInput {
	byID := make(map[string]TaskInput, len(inputs))
	for _, in := range inputs {
		id := strings.TrimSpace(in.ID)
		if id == "" {
			continue
		}
		if _, exists := byID[id]; exists {
			continue
		}
		rawDomains := mergeUniqueStrings(in.ConflictDomains, in.TargetFiles, in.TargetPackages)
		normDomains := make([]string, 0, len(rawDomains))
		for _, d := range rawDomains {
			if nd := normalizeDomain(d); nd != "" {
				normDomains = append(normDomains, nd)
			}
		}
		normDomains = dedupeSorted(normDomains)
		deps := dedupeSorted(trimNonEmpty(in.DependsOn))

		byID[id] = TaskInput{
			ID:              id,
			Title:           strings.TrimSpace(in.Title),
			AgentTaskID:     strings.TrimSpace(in.AgentTaskID),
			TargetFiles:     dedupeSorted(trimNonEmpty(in.TargetFiles)),
			TargetPackages:  dedupeSorted(trimNonEmpty(in.TargetPackages)),
			ConflictDomains: normDomains,
			DependsOn:       deps,
			PersonaRef:      strings.TrimSpace(in.PersonaRef),
			SubAgent:        strings.TrimSpace(in.SubAgent),
			Capability:      strings.TrimSpace(in.Capability),
			ModelTier:       strings.TrimSpace(in.ModelTier),
		}
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	out := make([]TaskInput, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

func normalizeDomain(d string) string {
	d = strings.TrimSpace(d)
	if d == "" {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(d))
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimSuffix(cleaned, "/...")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "." || cleaned == "..." || cleaned == "" {
		return ""
	}
	return cleaned
}

func domainsConflict(candidateDomains, waveDomains []string) bool {
	return len(overlappingDomains(candidateDomains, waveDomains)) > 0
}

func overlappingDomains(candidateDomains, waveDomains []string) []string {
	if len(candidateDomains) == 0 || len(waveDomains) == 0 {
		return nil
	}
	var overlaps []string
	for _, a := range candidateDomains {
		for _, b := range waveDomains {
			if singleDomainConflicts(a, b) {
				overlaps = append(overlaps, a)
				break
			}
		}
	}
	return dedupeSorted(overlaps)
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func singleDomainConflicts(a, b string) bool {
	if a == b {
		return true
	}
	if strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
		return true
	}
	return false
}

func allDepsCompleted(deps []string, completed map[string]bool) bool {
	for _, dep := range deps {
		if !completed[dep] {
			return false
		}
	}
	return true
}

func sanitizeBranchSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-.")
	for strings.Contains(res, "..") {
		res = strings.ReplaceAll(res, "..", "-")
	}
	for strings.HasSuffix(strings.ToLower(res), ".lock") {
		res = strings.TrimRight(res[:len(res)-len(".lock")], "-.")
		if res == "" {
			return "lock"
		}
		res += "-lock"
	}
	return res
}

func extractStringSlice(v any) []string {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case string:
		s := strings.TrimSpace(val)
		if s == "" || strings.EqualFold(s, "none") {
			return nil
		}
		return []string{s}
	case []string:
		out := make([]string, 0, len(val))
		for _, item := range val {
			s := strings.TrimSpace(item)
			if s != "" && !strings.EqualFold(s, "none") {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" && !strings.EqualFold(s, "none") {
					out = append(out, s)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func mergeUniqueStrings(groups ...[]string) []string {
	var all []string
	for _, g := range groups {
		all = append(all, g...)
	}
	return dedupeSorted(trimNonEmpty(all))
}

func trimNonEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func dedupeSorted(in []string) []string {
	cp := cloneStrings(in)
	if len(cp) == 0 {
		return nil
	}
	slices.Sort(cp)
	return slices.Compact(cp)
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return cp
}
