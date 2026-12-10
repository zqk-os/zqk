package whatsnext

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ExternalIssuesLatestRelativePath is the project-local cache path under .zqk/
// where background issue-sync jobs persist open external tracker counts.
const ExternalIssuesLatestRelativePath = "state/ambient/issues-latest.json"

// ExternalIssuesCacheTTL defines the maximum age for cached external issue snapshots
// before whats-next treats them as stale rather than live truth.
const ExternalIssuesCacheTTL = 10 * time.Minute

// ExternalIssuesSnapshot summarizes cached open issues from an external tracker
// so whats-next and CAP grooming can surface triage cues without network I/O.
type ExternalIssuesSnapshot struct {
	Available        bool   `json:"available"`
	OpenCount        int    `json:"open_count"`
	BugCount         int    `json:"bug_count,omitempty"`
	SecurityCount    int    `json:"security_count,omitempty"`
	EnhancementCount int    `json:"enhancement_count,omitempty"`
	TopIssueNumbers  []int  `json:"top_issue_numbers,omitempty"`
	MeasuredAt       string `json:"measured_at,omitempty"`
	SourcePath       string `json:"source_path,omitempty"`
	CacheStale       bool   `json:"cache_stale,omitempty"`
}

type externalIssuesCacheFile struct {
	OpenCount        int    `json:"open_count"`
	BugCount         int    `json:"bug_count"`
	SecurityCount    int    `json:"security_count"`
	EnhancementCount int    `json:"enhancement_count"`
	TopIssueNumbers  []int  `json:"top_issue_numbers"`
	MeasuredAt       string `json:"measured_at"`
}

// LoadExternalIssuesSnapshot reads the cached external issues snapshot from
// .zqk/state/ambient/issues-latest.json without performing any network I/O.
func LoadExternalIssuesSnapshot(projectRoot string) *ExternalIssuesSnapshot {
	return loadExternalIssuesSnapshotAt(projectRoot, time.Now().UTC(), ExternalIssuesCacheTTL)
}

func loadExternalIssuesSnapshotAt(projectRoot string, now time.Time, ttl time.Duration) *ExternalIssuesSnapshot {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = ExternalIssuesCacheTTL
	}
	path := filepath.Join(projectRoot, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	st, err := fileutil.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	b, err := fileutil.ReadFile(path)
	if err != nil {
		return nil
	}
	var parsed externalIssuesCacheFile
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil
	}

	measuredTime := st.ModTime().UTC()
	if rawTS := strings.TrimSpace(parsed.MeasuredAt); rawTS != "" {
		if ts, err := time.Parse(time.RFC3339Nano, rawTS); err == nil {
			measuredTime = ts.UTC()
		}
	}
	measuredAt := measuredTime.Format(time.RFC3339)

	if now.Sub(measuredTime) > ttl {
		return &ExternalIssuesSnapshot{
			Available:  false,
			MeasuredAt: measuredAt,
			SourcePath: path,
			CacheStale: true,
		}
	}

	return &ExternalIssuesSnapshot{
		Available:        true,
		OpenCount:        parsed.OpenCount,
		BugCount:         parsed.BugCount,
		SecurityCount:    parsed.SecurityCount,
		EnhancementCount: parsed.EnhancementCount,
		TopIssueNumbers:  parsed.TopIssueNumbers,
		MeasuredAt:       measuredAt,
		SourcePath:       path,
		CacheStale:       false,
	}
}

// EnrichExternalIssues populates KernelAmbience.ExternalIssues from the local cache.
func EnrichExternalIssues(amb *KernelAmbience, projectRoot string) {
	enrichExternalIssuesAt(amb, projectRoot, time.Now().UTC(), ExternalIssuesCacheTTL)
}

func enrichExternalIssuesAt(amb *KernelAmbience, projectRoot string, now time.Time, ttl time.Duration) {
	if amb == nil {
		return
	}
	amb.ExternalIssues = loadExternalIssuesSnapshotAt(projectRoot, now, ttl)
}
