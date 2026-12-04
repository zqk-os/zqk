package whatsnext

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExternalIssues_FreshSnapshotAndGroomingCues(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()
	ambientDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient")
	if err := fileutil.MkdirAll(ambientDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	payload := map[string]any{
		"open_count":        5,
		"bug_count":         2,
		"security_count":    1,
		"enhancement_count": 2,
		"top_issue_numbers": []int{1442, 1443, 1444},
		"measured_at":       now.Add(-2 * time.Minute).Format(time.RFC3339),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	issuesPath := filepath.Join(root, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	if err := fileutil.WriteFile(issuesPath, b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	amb := loadKernelAmbienceAt(root, now)
	if amb.ExternalIssues == nil {
		t.Fatalf("expected ExternalIssues to be populated")
	}
	if !amb.ExternalIssues.Available || amb.ExternalIssues.CacheStale {
		t.Fatalf("expected fresh available snapshot, got %+v", amb.ExternalIssues)
	}
	if amb.ExternalIssues.OpenCount != 5 || amb.ExternalIssues.BugCount != 2 || amb.ExternalIssues.SecurityCount != 1 || amb.ExternalIssues.EnhancementCount != 2 {
		t.Fatalf("unexpected counts: %+v", amb.ExternalIssues)
	}
	if !reflect.DeepEqual(amb.ExternalIssues.TopIssueNumbers, []int{1442, 1443, 1444}) {
		t.Fatalf("unexpected top_issue_numbers: %+v", amb.ExternalIssues.TopIssueNumbers)
	}
	if amb.ExternalIssues.SourcePath != issuesPath {
		t.Fatalf("expected source_path %q, got %q", issuesPath, amb.ExternalIssues.SourcePath)
	}

	// Active plan mode: should emit CAP grooming triage cue.
	for _, want := range []string{"open_issues: 5 (bugs: 2, security: 1)", "CAP grooming", "new bli", "new technical_debt"} {
		if !strings.Contains(amb.StewardFocus, want) {
			t.Fatalf("expected %q in StewardFocus, got %q", want, amb.StewardFocus)
		}
	}

	// NoActivePlan == true: should explicitly direct TPM to triage into next priority_plan before runway starvation.
	amb.NoActivePlan = true
	noPlanFocus := ProjectStewardFocus(amb, "")
	for _, want := range []string{"open_issues: 5 (bugs: 2, security: 1)", "next priority_plan", "runway starvation"} {
		if !strings.Contains(noPlanFocus, want) {
			t.Fatalf("expected %q in no-active-plan StewardFocus, got %q", want, noPlanFocus)
		}
	}
}

func TestExternalIssues_StaleCacheIgnoredInStewardFocus(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()
	ambientDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient")
	if err := fileutil.MkdirAll(ambientDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	// Exceeds ExternalIssuesCacheTTL (10m).
	staleTime := now.Add(-15 * time.Minute)
	payload := map[string]any{
		"open_count":        9,
		"bug_count":         4,
		"security_count":    2,
		"enhancement_count": 3,
		"top_issue_numbers": []int{101, 102},
		"measured_at":       staleTime.Format(time.RFC3339),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	issuesPath := filepath.Join(root, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	if err := fileutil.WriteFile(issuesPath, b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	amb := loadKernelAmbienceAt(root, now)
	if amb.ExternalIssues == nil {
		t.Fatalf("expected ExternalIssues struct when stale cache exists")
	}
	if amb.ExternalIssues.Available {
		t.Fatalf("stale external issues cache must not be marked Available=true: %+v", amb.ExternalIssues)
	}
	if !amb.ExternalIssues.CacheStale {
		t.Fatalf("expected CacheStale=true for 15m-old snapshot: %+v", amb.ExternalIssues)
	}
	if amb.ExternalIssues.OpenCount != 0 || amb.ExternalIssues.BugCount != 0 || amb.ExternalIssues.SecurityCount != 0 {
		t.Fatalf("stale snapshot must not report live counts: %+v", amb.ExternalIssues)
	}
	if strings.Contains(amb.StewardFocus, "open_issues:") {
		t.Fatalf("stale external issues cache must not emit open_issues cue: %q", amb.StewardFocus)
	}

	// Also verify fallback to file mtime when measured_at is omitted.
	noTSPayload := []byte(`{"open_count": 3, "bug_count": 1}`)
	if err := fileutil.WriteFile(issuesPath, noTSPayload, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(issuesPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}
	snap := loadExternalIssuesSnapshotAt(root, now, ExternalIssuesCacheTTL)
	if snap == nil || !snap.CacheStale || snap.Available || snap.OpenCount != 0 {
		t.Fatalf("expected stale snapshot via mtime fallback, got %+v", snap)
	}
}

func TestStaleDaemons_LocalStaleDetectedAndForeignIgnored(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	foreignRoot := t.TempDir()
	locksDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	if err := fileutil.MkdirAll(locksDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	exeStat, err := fileutil.Stat(exePath)
	if err != nil {
		t.Fatalf("stat executable failed: %v", err)
	}
	binModTime := exeStat.ModTime().UTC()
	staleModTime := binModTime.Add(-30 * time.Minute)
	freshModTime := binModTime.Add(5 * time.Minute)

	// 1. Stale local lock in JSON format -> should be detected.
	localJSONLock := filepath.Join(locksDir, "ambient.lock")
	jsonBytes, err := json.Marshal(map[string]any{
		"pid":          12345,
		"daemon":       "ambient",
		"project_root": root,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(localJSONLock, jsonBytes, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localJSONLock, staleModTime, staleModTime); err != nil {
		t.Fatal(err)
	}

	// 2. Stale local lock in key-value format (singleton.AcquireDaemonLock) -> should be detected.
	localKVLock := filepath.Join(locksDir, "scheduler.lock")
	kvContent := "pid: 23456\ndaemon: scheduler\nproject_root: " + root + "\nstarted_at: 2026-01-01T00:00:00Z\n"
	if err := fileutil.WriteFile(localKVLock, []byte(kvContent), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localKVLock, staleModTime, staleModTime); err != nil {
		t.Fatal(err)
	}

	// 3. Stale lock belonging to a foreign project root -> MUST be ignored.
	foreignLock := filepath.Join(locksDir, "foreign_daemon.lock")
	foreignJSON, err := json.Marshal(map[string]any{
		"pid":          99999,
		"daemon":       "foreign_daemon",
		"project_root": foreignRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(foreignLock, foreignJSON, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(foreignLock, staleModTime, staleModTime); err != nil {
		t.Fatal(err)
	}

	// 4. Fresh local lock (newer than binary mtime) -> MUST be ignored.
	freshLock := filepath.Join(locksDir, "overseer.lock")
	freshJSON, err := json.Marshal(map[string]any{
		"pid":          34567,
		"daemon":       "overseer",
		"project_root": root,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(freshLock, freshJSON, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshLock, freshModTime, freshModTime); err != nil {
		t.Fatal(err)
	}

	amb := LoadKernelAmbience(root)
	wantDaemons := []string{"ambient", "scheduler"}
	if !reflect.DeepEqual(amb.StaleDaemons, wantDaemons) {
		t.Fatalf("expected StaleDaemons=%v, got %v", wantDaemons, amb.StaleDaemons)
	}
	for _, want := range []string{"stale_daemons: [ambient, scheduler]", "daemon restart"} {
		if !strings.Contains(amb.StewardFocus, want) {
			t.Fatalf("expected %q in StewardFocus, got %q", want, amb.StewardFocus)
		}
	}
	if strings.Contains(amb.StewardFocus, "foreign_daemon") || strings.Contains(amb.StewardFocus, "overseer") {
		t.Fatalf("unexpected foreign or fresh daemon in StewardFocus: %q", amb.StewardFocus)
	}
}

func TestStaleSpecs_MissingCapHeartbeatFlagsSyncSpecsNeeded(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	specDir := filepath.Join(root, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel")
	if err := fileutil.MkdirAll(specDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "scheduler_job.yaml")

	// Case 1: scheduler_job.yaml exists without cap_heartbeat -> SyncSpecsNeeded=true.
	if err := fileutil.WriteFile(specPath, []byte("kind: scheduler_job\ntask_types:\n  - metrics_rollup\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	amb := LoadKernelAmbience(root)
	if !amb.SyncSpecsNeeded {
		t.Fatalf("expected SyncSpecsNeeded=true when cap_heartbeat is missing")
	}
	for _, want := range []string{"sync_specs_needed: true", "system sync-specs"} {
		if !strings.Contains(amb.StewardFocus, want) {
			t.Fatalf("expected %q in StewardFocus, got %q", want, amb.StewardFocus)
		}
	}

	// Case 2: scheduler_job.yaml includes cap_heartbeat -> SyncSpecsNeeded=false.
	if err := fileutil.WriteFile(specPath, []byte("kind: scheduler_job\ntask_types:\n  - metrics_rollup\n  - cap_heartbeat\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	ambFresh := LoadKernelAmbience(root)
	if ambFresh.SyncSpecsNeeded {
		t.Fatalf("expected SyncSpecsNeeded=false when cap_heartbeat is present")
	}
	if strings.Contains(ambFresh.StewardFocus, "sync_specs_needed") {
		t.Fatalf("unexpected sync_specs_needed cue when spec is fresh: %q", ambFresh.StewardFocus)
	}
}
