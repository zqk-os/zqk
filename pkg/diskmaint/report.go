package diskmaint

import "time"

// Category names used in reports, flags and the removal log.
const (
	CategoryGoBuildCache      = "go_build_cache"
	CategoryGolangciLintCache = "golangci_lint_cache"
	CategoryScratch           = "scratch"
	CategoryWorktrees         = "worktrees"
)

// Skip records a candidate that was kept and why.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Removal records one removed (or, in a dry run, removable) path.
type Removal struct {
	Path     string    `json:"path"`
	Bytes    int64     `json:"bytes"`
	LastUsed time.Time `json:"last_used,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Task     string    `json:"task,omitempty"`
	Branch   string    `json:"branch,omitempty"`
}

// CategoryResult is the outcome for one category. Cache trims report counts
// only; scratch and worktree removals are listed individually.
type CategoryResult struct {
	Category string    `json:"category"`
	Target   string    `json:"target,omitempty"`
	DryRun   bool      `json:"dry_run"`
	Cutoff   time.Time `json:"cutoff,omitempty"`
	Entries  int       `json:"entries"`
	Bytes    int64     `json:"bytes"`
	Kept     int       `json:"kept,omitempty"`
	Removals []Removal `json:"removals,omitempty"`
	Skipped  []Skip    `json:"skipped,omitempty"`
	Failures int       `json:"failures,omitempty"`
	Error    string    `json:"error,omitempty"`
	Note     string    `json:"note,omitempty"`
}

func (r *CategoryResult) addRemoval(rm Removal) {
	r.Entries++
	r.Bytes += rm.Bytes
	r.Removals = append(r.Removals, rm)
}

func (r *CategoryResult) skip(path, reason, detail string) {
	r.Skipped = append(r.Skipped, Skip{Path: path, Reason: reason, Detail: detail})
}

// Report is the full maintenance outcome.
type Report struct {
	RunID          string           `json:"run_id"`
	DryRun         bool             `json:"dry_run"`
	ProjectRoot    string           `json:"project_root"`
	VolumePath     string           `json:"volume_path"`
	TotalBytes     int64            `json:"total_bytes"`
	FreeBefore     int64            `json:"free_before_bytes"`
	FreeAfter      int64            `json:"free_after_bytes"`
	ThresholdBytes int64            `json:"threshold_bytes"`
	Level          int              `json:"level"`
	Limits         *Level           `json:"limits,omitempty"`
	Categories     []CategoryResult `json:"categories"`
	ReclaimedBytes int64            `json:"reclaimed_bytes"`
	StillLow       bool             `json:"still_low"`
	Alert          string           `json:"alert,omitempty"`
	LogPath        string           `json:"log_path,omitempty"`
	Warnings       []string         `json:"warnings,omitempty"`
	// Interrupted is set when the run's context ended before every
	// selected category finished; unfinished work is kept, not removed.
	Interrupted string `json:"interrupted,omitempty"`
}
