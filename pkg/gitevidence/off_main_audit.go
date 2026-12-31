package gitevidence

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultAuditMaxItems    = 200
	defaultAuditMaxDuration = 2 * time.Second
	defaultAuditMaxReported = 25
	defaultMainRevListCap   = 5000
	mainlineIndexCacheTTL   = 30 * time.Second
)

// AuditItemInput describes a completed backlog_item (and its parent plan) for off-main auditing.
type AuditItemInput struct {
	PlanID         string
	PlanTitle      string
	PlanBranchName string
	BLIID          string
	BLITitle       string
	BranchName     string
	RecordedText   []string
	CommitHashes   []string
}

// OffMainEvidenceItem reports a completed backlog_item whose cited commit_hashes
// are not reachable from the default remote branch or a merged/squash-merged PR.
type OffMainEvidenceItem struct {
	PlanID        string   `json:"plan_id,omitempty" yaml:"plan_id,omitempty"`
	PlanTitle     string   `json:"plan_title,omitempty" yaml:"plan_title,omitempty"`
	BLIID         string   `json:"bli_id" yaml:"bli_id"`
	BLITitle      string   `json:"bli_title,omitempty" yaml:"bli_title,omitempty"`
	BranchName    string   `json:"branch_name,omitempty" yaml:"branch_name,omitempty"`
	DefaultBranch string   `json:"default_branch" yaml:"default_branch"`
	OffMainSHAs   []string `json:"off_main_shas" yaml:"off_main_shas"`
	RecoveryHint  string   `json:"recovery_hint" yaml:"recovery_hint"`
}

// AuditOptions bounds runtime and result cardinality of AuditOffMainEvidence.
type AuditOptions struct {
	MaxItems    int
	MaxDuration time.Duration
	MaxReported int
}

// MainlineIndex caches recent commits on the default branch for fast O(1) reachability checks.
type MainlineIndex struct {
	RepoRoot      string
	DefaultBranch string
	MainCommits   map[string]bool
	mu            sync.Mutex
	ancestors     map[string]bool
}

type cachedMainlineEntry struct {
	idx       *MainlineIndex
	expiresAt time.Time
}

var mainlineIndexCache sync.Map // map[string]cachedMainlineEntry

// GetCachedMainlineIndex returns a short-lived cached MainlineIndex for repoRoot.
func GetCachedMainlineIndex(repoRoot string) (*MainlineIndex, error) {
	clean := filepath.Clean(strings.TrimSpace(repoRoot))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("git repo root is required")
	}
	now := time.Now()
	if v, ok := mainlineIndexCache.Load(clean); ok {
		entry := v.(cachedMainlineEntry)
		if now.Before(entry.expiresAt) && entry.idx != nil {
			return entry.idx, nil
		}
	}
	idx, err := NewMainlineIndex(clean)
	if err != nil {
		return nil, err
	}
	mainlineIndexCache.Store(clean, cachedMainlineEntry{
		idx:       idx,
		expiresAt: now.Add(mainlineIndexCacheTTL),
	})
	return idx, nil
}

// NewMainlineIndex builds a bounded commit index for repoRoot's default branch.
func NewMainlineIndex(repoRoot string) (*MainlineIndex, error) {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return nil, fmt.Errorf("git repo root is required")
	}
	def, err := defaultBranch(root)
	if err != nil {
		return nil, err
	}
	idx := &MainlineIndex{
		RepoRoot:      root,
		DefaultBranch: def,
		MainCommits:   make(map[string]bool),
		ancestors:     make(map[string]bool),
	}
	if out, err := gitOutput(root, "rev-list", fmt.Sprintf("--max-count=%d", defaultMainRevListCap), def); err == nil {
		for _, sha := range strings.Fields(out) {
			idx.MainCommits[sha] = true
		}
	}
	return idx, nil
}

// IsOnMainOrMergedPR reports whether rawHash is reachable from DefaultBranch or covered by a merged/squash-merged PR.
func (idx *MainlineIndex) IsOnMainOrMergedPR(item AuditItemInput, rawHash string) (bool, string) {
	entry := strings.TrimSpace(rawHash)
	if entry == "" {
		return true, ""
	}
	entryRoot, hash := splitRepoCommitEntry(idx.RepoRoot, entry)
	if err := validateGitRefToken("commit_hashes entry", hash); err != nil {
		return false, hash
	}
	targetDef := idx.DefaultBranch
	sameRepo := filepath.Clean(entryRoot) == filepath.Clean(idx.RepoRoot)
	if !sameRepo {
		var err error
		targetDef, err = defaultBranch(entryRoot)
		if err != nil {
			return false, hash
		}
	}
	fullOut, err := gitOutput(entryRoot, "rev-parse", "--verify", hash+"^{commit}")
	if err != nil {
		return false, hash
	}
	full := strings.TrimSpace(fullOut)
	if sameRepo && idx.MainCommits[full] {
		return true, short(full)
	}
	if sameRepo {
		idx.mu.Lock()
		cached, seen := idx.ancestors[full]
		idx.mu.Unlock()
		if seen {
			if cached {
				return true, short(full)
			}
		} else {
			anc := isAncestor(entryRoot, full, targetDef)
			idx.mu.Lock()
			idx.ancestors[full] = anc
			idx.mu.Unlock()
			if anc {
				return true, short(full)
			}
		}
	} else if isAncestor(entryRoot, full, targetDef) {
		return true, short(full)
	}

	in := newItemTies(
		strings.TrimSpace(item.BLIID),
		strings.TrimSpace(item.PlanID),
		DefaultForm,
		[]string{strings.TrimSpace(item.BranchName), strings.TrimSpace(item.PlanBranchName)},
		item.RecordedText,
	)
	if cov := loadMainlineCoverageWithTies(entryRoot, in, nil); cov != nil && cov.covers(full) {
		return true, short(full)
	}
	return false, short(full)
}

// AuditSingleItem checks a single completed BLI against idx and returns an advisory if any commit_hashes are off main.
func (idx *MainlineIndex) AuditSingleItem(item AuditItemInput) *OffMainEvidenceItem {
	if idx == nil || len(item.CommitHashes) == 0 {
		return nil
	}
	var offMain []string
	for _, raw := range item.CommitHashes {
		ok, label := idx.IsOnMainOrMergedPR(item, raw)
		if !ok && label != "" {
			offMain = append(offMain, label)
		}
	}
	if len(offMain) == 0 {
		return nil
	}
	branch := strings.TrimSpace(item.BranchName)
	if branch == "" {
		branch = strings.TrimSpace(item.PlanBranchName)
	}
	return &OffMainEvidenceItem{
		PlanID:        strings.TrimSpace(item.PlanID),
		PlanTitle:     strings.TrimSpace(item.PlanTitle),
		BLIID:         strings.TrimSpace(item.BLIID),
		BLITitle:      strings.TrimSpace(item.BLITitle),
		BranchName:    branch,
		DefaultBranch: idx.DefaultBranch,
		OffMainSHAs:   offMain,
		RecoveryHint:  buildOffMainRecoveryHint(item.BLIID, branch, idx.DefaultBranch),
	}
}

func buildOffMainRecoveryHint(bliID, branch, defBranch string) string {
	if branch != "" {
		return fmt.Sprintf("Push and merge branch %q into %s via PR, then update %s commit_hashes to the merged/squash commit on %s", branch, defBranch, bliID, defBranch)
	}
	return fmt.Sprintf("Land the cited commits onto %s via PR, then update %s commit_hashes to the merged/squash commit on %s", defBranch, bliID, defBranch)
}

// AuditOffMainEvidence scans items under bounded time/count limits and returns advisories
// for any completed BLI whose commit_hashes are not reachable from the default remote branch
// or a merged/squash-merged PR.
func AuditOffMainEvidence(repoRoot string, items []AuditItemInput, opts AuditOptions) []OffMainEvidenceItem {
	if len(items) == 0 {
		return nil
	}
	idx, err := NewMainlineIndex(repoRoot)
	if err != nil {
		return nil
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = defaultAuditMaxItems
	}
	maxDuration := opts.MaxDuration
	if maxDuration <= 0 {
		maxDuration = defaultAuditMaxDuration
	}
	maxReported := opts.MaxReported
	if maxReported <= 0 {
		maxReported = defaultAuditMaxReported
	}
	deadline := time.Now().Add(maxDuration)

	var out []OffMainEvidenceItem
	for i, item := range items {
		if i >= maxItems || len(out) >= maxReported || time.Now().After(deadline) {
			break
		}
		if adv := idx.AuditSingleItem(item); adv != nil {
			out = append(out, *adv)
		}
	}
	return out
}
