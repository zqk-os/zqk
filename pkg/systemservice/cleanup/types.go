package cleanup

import (
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

// ResultKindEchoLimit is the threshold past which echoing scanned kinds obscures counts.
const ResultKindEchoLimit = 12

// KindProgressFunc is invoked when a kind completes during parallel cleanup.
type KindProgressFunc func(kind string, completedIndex, total int)

// DuplicatesContext groups configuration and callbacks for duplicate cleanup.
type DuplicatesContext struct {
	ProjectRoot                  string
	ProcessDir                   string
	Kinds                        []string
	DryRun                       bool
	Verbose                      bool
	HashDuplicates               bool
	DeleteHashDuplicates         bool
	DeleteHashDuplicatesForKinds map[string]bool
	QuarantineDir                string
	Logger                       logging.Logger
	OnKindProgress               KindProgressFunc
	OnCacheInvalidate            func(projectRoot string)
}

// DuplicatesResult is the structured outcome of a duplicate cleanup run.
type DuplicatesResult struct {
	DryRun         bool     `json:"dry_run"`
	KindsScanned   int      `json:"kinds_scanned"`
	Kinds          []string `json:"kinds,omitempty"`
	HashDuplicates bool     `json:"hash_duplicates"`
	QuarantineDir  string   `json:"quarantine_dir,omitempty"`
	Removed        int      `json:"removed"`
	Skipped        int      `json:"skipped"`
	Errors         []string `json:"errors,omitempty"`
}

// KindCleanupResult captures counts and errors for a single kind.
type KindCleanupResult struct {
	Kind    string
	Deleted int
	Skipped int
	Errors  []error
}

// QuarantineContext configures a quarantine pruning run.
type QuarantineContext struct {
	ProjectRoot    string
	QuarantineRoot string
	OlderThan      time.Duration
	DryRun         bool
	Verbose        bool
	Logger         logging.Logger
}

// StaleCASResult summarizes stale CAS cleanup executed against check results.
type StaleCASResult struct {
	KindsRun     []string
	FilesHandled int
}

// GitFileState classifies git tracking status for a candidate CAS file path.
type GitFileState int

const (
	// GitStateUnknown indicates git metadata is unavailable or unreadable.
	GitStateUnknown GitFileState = iota
	// GitStateCleanTracked indicates a tracked file with no worktree modifications.
	GitStateCleanTracked
	// GitStateModifiedTracked indicates a tracked file modified in the worktree.
	GitStateModifiedTracked
	// GitStateDeletedTracked indicates a tracked file deleted in the worktree.
	GitStateDeletedTracked
	// GitStateUntracked indicates a file not tracked by git.
	GitStateUntracked
)
