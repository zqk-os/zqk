package sync

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	syncpkg "github.com/zqk-os/zqk/pkg/adapters/sync"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const maxTopIssueNumbers = 10

// AmbientIssuesSnapshot matches the on-disk schema consumed by
// pkg/workflow/whatsnext.LoadExternalIssuesSnapshot (.zqk/state/ambient/issues-latest.json).
type AmbientIssuesSnapshot struct {
	OpenCount        int    `json:"open_count"`
	BugCount         int    `json:"bug_count"`
	SecurityCount    int    `json:"security_count"`
	EnhancementCount int    `json:"enhancement_count"`
	TopIssueNumbers  []int  `json:"top_issue_numbers,omitempty"`
	MeasuredAt       string `json:"measured_at"`
}

// BuildAmbientIssuesSnapshot aggregates open external tracker items into a
// vendor-neutral ambient sensor snapshot for CAP grooming and whats-next.
func BuildAmbientIssuesSnapshot(items []*syncpkg.BacklogItemSyncData, now time.Time) AmbientIssuesSnapshot {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	snap := AmbientIssuesSnapshot{
		MeasuredAt: now.UTC().Format(time.RFC3339),
	}

	var issueNums []int
	seenNums := make(map[int]struct{})

	for _, it := range items {
		if it == nil {
			continue
		}
		if !isExternalBacklogItem(it) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(it.Status))
		if status == "complete" || status == "archived" || status == "closed" {
			continue
		}
		snap.OpenCount++

		labels := strings.ToLower(it.ExternalMetadata["labels"])
		if strings.Contains(labels, "bug") {
			snap.BugCount++
		}
		if strings.Contains(labels, "security") {
			snap.SecurityCount++
		}
		if strings.Contains(labels, "enhancement") {
			snap.EnhancementCount++
		}

		if num, ok := parseIssueNumber(it.ExternalID); ok {
			if _, exists := seenNums[num]; !exists {
				seenNums[num] = struct{}{}
				issueNums = append(issueNums, num)
			}
		}
	}

	sort.Ints(issueNums)
	if len(issueNums) > maxTopIssueNumbers {
		issueNums = issueNums[:maxTopIssueNumbers]
	}
	snap.TopIssueNumbers = issueNums
	return snap
}

// WriteAmbientIssuesSnapshot atomically persists the ambient external issues snapshot
// to <projectRoot>/.zqk/state/ambient/issues-latest.json.
func WriteAmbientIssuesSnapshot(projectRoot string, snap AmbientIssuesSnapshot) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is required to write ambient issues snapshot")
	}
	if strings.TrimSpace(snap.MeasuredAt) == "" {
		snap.MeasuredAt = time.Now().UTC().Format(time.RFC3339)
	}

	targetPath := filepath.Join(projectRoot, paths.ProjectDataDir, whatsnext.ExternalIssuesLatestRelativePath)
	if err := fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm750); err != nil {
		return "", errfmt.Newf("create ambient state directory").Wrap(err)
	}

	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return "", errfmt.Newf("marshal ambient issues snapshot").Wrap(err)
	}
	raw = append(raw, '\n')

	if err := fileutil.WriteFileAtomic(targetPath, raw, paths.FilePerm600); err != nil {
		return "", errfmt.Newf("write ambient issues snapshot").Wrap(err)
	}
	return targetPath, nil
}

func isExternalBacklogItem(it *syncpkg.BacklogItemSyncData) bool {
	if strings.TrimSpace(string(it.ExternalSource)) != "" {
		return true
	}
	return strings.HasPrefix(it.ID, PrefixBliGitHub) || strings.HasPrefix(it.ID, PrefixBliLinear)
}

func parseIssueNumber(raw string) (int, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
	if trimmed == "" {
		return 0, false
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
