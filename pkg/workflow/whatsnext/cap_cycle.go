package whatsnext

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	strutil "github.com/zqk-os/zqk/pkg/stringutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// CapStages is the ordered CAP loop. Selection peeks; advance is explicit after
// stage delivery evidence (see CapOrchestratorHandler).
var CapStages = []string{
	"cap_stage_planning",
	"cap_stage_design",
	"cap_stage_grooming",
	"cap_stage_orchestrating",
	"cap_stage_review",
	"cap_stage_metrics",
	"cap_stage_self_improvement",
	"cap_stage_sentinel",
}

const (
	capCycleFileName          = "cap_cycle"
	capAdvanceJournalFileName = "cap_advance_journal.jsonl"
	capStageGrooming          = "cap_stage_grooming"
	actionablePlanned         = "planned"
	actionableInProgress      = "in_progress"
	actionableVerifying       = "verifying"
	actionableBlocked         = "blocked"
	actionableValidated       = "validated"
)

// CapAdvanceJournalEntry records a legitimate CAP stage advance (CRIT-CAPH-002).
type CapAdvanceJournalEntry struct {
	Timestamp       string   `json:"timestamp" yaml:"timestamp"`
	CompletedStage  string   `json:"completed_stage" yaml:"completed_stage"`
	NextStage       string   `json:"next_stage" yaml:"next_stage"`
	CvsID           string   `json:"cvs_id,omitempty" yaml:"cvs_id,omitempty"`
	FocusChildCvsID string   `json:"focus_child_cvs_id,omitempty" yaml:"focus_child_cvs_id,omitempty"`
	ArtifactIDs     []string `json:"artifact_ids,omitempty" yaml:"artifact_ids,omitempty"`
	Source          string   `json:"source" yaml:"source"`
}

func capCyclePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, capCycleFileName)
}

func capAdvanceJournalPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, capAdvanceJournalFileName)
}

// PeekCAPStage returns the current CAP stage without advancing the cycle.
func PeekCAPStage(projectRoot string) string {
	if strings.TrimSpace(projectRoot) == "" {
		return CapStages[0]
	}
	stateFile := capCyclePath(projectRoot)
	info, err := fileutil.Lstat(stateFile)
	if err != nil || !info.Mode().IsRegular() {
		return CapStages[0]
	}
	b, err := fileutil.ReadFile(stateFile)
	if err != nil {
		return CapStages[0]
	}
	current := strings.TrimSpace(string(b))
	if current == "" {
		return CapStages[0]
	}
	for _, stage := range CapStages {
		if stage == current {
			return current
		}
	}
	return CapStages[0]
}

// EnsureCAPStage writes stage as the current pointer without advancing past it.
// Prefer AdvanceCAPStageFromOrchestrator for production advances (journaled).
func EnsureCAPStage(projectRoot, stage string) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(stage) == "" {
		return
	}
	stateFile := capCyclePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(stateFile)); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if info, err := fileutil.Lstat(stateFile); err == nil && !info.Mode().IsRegular() {
		return
	}
	if err := fileutil.WriteFileAtomic(stateFile, []byte(strings.TrimSpace(stage)), paths.FilePerm600); err != nil {
		logging.LogSwallowedError(err)
	}
}

// LastCapAdvanceJournalEntry returns the last journal line, if any.
func LastCapAdvanceJournalEntry(projectRoot string) (CapAdvanceJournalEntry, bool) {
	if strings.TrimSpace(projectRoot) == "" {
		return CapAdvanceJournalEntry{}, false
	}
	journalPath := capAdvanceJournalPath(projectRoot)
	info, err := fileutil.Lstat(journalPath)
	if err != nil || !info.Mode().IsRegular() {
		return CapAdvanceJournalEntry{}, false
	}
	b, err := fileutil.ReadFile(journalPath)
	if err != nil || len(b) == 0 {
		return CapAdvanceJournalEntry{}, false
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var e CapAdvanceJournalEntry
		if json.Unmarshal([]byte(line), &e) == nil && e.NextStage != "" {
			return e, true
		}
	}
	return CapAdvanceJournalEntry{}, false
}

// CapCycleTamperDetected reports when cap_cycle disagrees with the last journaled next stage.
func CapCycleTamperDetected(projectRoot string) bool {
	last, ok := LastCapAdvanceJournalEntry(projectRoot)
	if !ok {
		return false
	}
	return PeekCAPStage(projectRoot) != last.NextStage
}

// RestoreCAPStageFromJournal resets cap_cycle to the last journaled next stage when present.
func RestoreCAPStageFromJournal(projectRoot string) (string, bool) {
	last, ok := LastCapAdvanceJournalEntry(projectRoot)
	if !ok {
		return "", false
	}
	EnsureCAPStage(projectRoot, last.NextStage)
	return last.NextStage, true
}

// AppendCapAdvanceJournal writes one JSONL advance record.
func AppendCapAdvanceJournal(projectRoot string, e CapAdvanceJournalEntry) error {
	if err := strutil.ErrorOnBlank(projectRoot, "cap_cycle: projectRoot cannot be empty"); err != nil {
		return err
	}
	if e.Timestamp == "" {
		e.Timestamp = zqktime.NowRFC3339UTC()
	}
	if e.Source == "" {
		e.Source = "cap_orchestrator"
	}
	path := capAdvanceJournalPath(projectRoot)
	if info, err := fileutil.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("cap_cycle: refusing to append to non-regular journal %s", path)
	}
	return walutil.AppendJSONLine(path, e)
}

// AdvanceCAPStage moves cap_cycle from completedStage to the next stage.
func AdvanceCAPStage(projectRoot, completedStage string) string {
	current := PeekCAPStage(projectRoot)
	if completedStage != "" && current != completedStage {
		return current
	}

	next := CapStages[0]
	for i, stage := range CapStages {
		if stage == current {
			if i+1 < len(CapStages) {
				next = CapStages[i+1]
			}
			break
		}
	}
	EnsureCAPStage(projectRoot, next)
	return next
}

// AdvanceCAPStageFromOrchestrator advances and appends a journal entry attributed to cap_orchestrator.
func AdvanceCAPStageFromOrchestrator(projectRoot, completedStage, cvsID, focusChild string, artifactIDs []string) string {
	return AdvanceCAPStageWithSource(projectRoot, completedStage, cvsID, focusChild, artifactIDs, "cap_orchestrator")
}

// AdvanceCAPStageWithSource advances cap_cycle and appends a journal entry attributed
// to source (e.g. "cap_orchestrator" or "cap_heartbeat").
func AdvanceCAPStageWithSource(projectRoot, completedStage, cvsID, focusChild string, artifactIDs []string, source string) string {
	if strings.TrimSpace(source) == "" {
		source = "cap_orchestrator"
	}
	next := AdvanceCAPStage(projectRoot, completedStage)
	if err := AppendCapAdvanceJournal(projectRoot, CapAdvanceJournalEntry{
		CompletedStage:  completedStage,
		NextStage:       next,
		CvsID:           cvsID,
		FocusChildCvsID: focusChild,
		ArtifactIDs:     artifactIDs,
		Source:          source,
	}); err != nil {
		logging.LogSwallowedError(err)
	}
	return next
}

// ActionableBacklogCount sums statuses that mean the swarm/strategy still has
// work inventory (including validated BLIs awaiting planned dispatch).
func ActionableBacklogCount(counts map[string]int) int {
	if counts == nil {
		return 0
	}
	return counts[actionablePlanned] + counts[actionableInProgress] + counts[actionableVerifying] + counts[actionableBlocked] + counts[actionableValidated]
}

// SwarmStarved reports whether CAP should prioritize TPM grooming so strategy
// stays ahead of execution (empty actionable backlog).
func SwarmStarved(counts map[string]int) bool {
	return ActionableBacklogCount(counts) == 0
}

// SelectCAPInstruction peeks the cycle, but pins to grooming when the swarm
// has no actionable backlog so CAP cannot skip past an empty grooming pass.
func SelectCAPInstruction(projectRoot string, backlogCounts map[string]int) string {
	if SwarmStarved(backlogCounts) {
		EnsureCAPStage(projectRoot, capStageGrooming)
		return capStageGrooming
	}
	return PeekCAPStage(projectRoot)
}

// getSystemCAPInstruction is the legacy name used by Execute; it peeks (and
// may pin grooming when starved) and must not advance the cycle.
func getSystemCAPInstruction(projectRoot string) string {
	return PeekCAPStage(projectRoot)
}
