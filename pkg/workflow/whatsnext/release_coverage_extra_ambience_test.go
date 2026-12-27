package whatsnext

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeAmbienceFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageExtraAmbienceDaemonAndSpecState(t *testing.T) {
	root := t.TempDir()
	locks := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	old := time.Now().Add(-48 * time.Hour)

	writeAmbienceFile(t, filepath.Join(locks, "scheduler.lock"), `{"project_root":"`+root+`","daemon":"scheduler"}`)
	writeAmbienceFile(t, filepath.Join(locks, "named.lock"), `{"daemon_name":"validator"}`)
	writeAmbienceFile(t, filepath.Join(locks, "text.lock"), "project_root: "+root+"\ndaemon_name: observer\nignored\n")
	writeAmbienceFile(t, filepath.Join(locks, "plain.lock"), "")
	writeAmbienceFile(t, filepath.Join(locks, "foreign.lock"), `{"project_root":"`+filepath.Join(t.TempDir(), "elsewhere")+`","daemon":"foreign"}`)
	writeAmbienceFile(t, filepath.Join(locks, "fresh.lock"), `{"daemon":"fresh"}`)
	writeAmbienceFile(t, filepath.Join(locks, "notes.txt"), "ignored")
	writeAmbienceFile(t, filepath.Join(locks, "._sidecar.lock"), "ignored")
	if err := fileutil.MkdirAll(filepath.Join(locks, "dir.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(48 * time.Hour)
	if err := fileutil.Chtimes(filepath.Join(locks, "fresh.lock"), future, future); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"scheduler.lock", "named.lock", "text.lock", "plain.lock", "foreign.lock", "._sidecar.lock"} {
		if err := fileutil.Chtimes(filepath.Join(locks, name), old, old); err != nil {
			t.Fatal(err)
		}
	}

	amb := &KernelAmbience{}
	enrichStaleDaemonsWithBinModTime(amb, root, time.Now())
	got := strings.Join(amb.StaleDaemons, ",")
	for _, want := range []string{"scheduler", "validator", "observer", "plain"} {
		if !strings.Contains(got, want) {
			t.Errorf("stale daemons %q missing %q", got, want)
		}
	}
	if strings.Contains(got, "foreign") || strings.Contains(got, "fresh") || strings.Contains(got, "dir") {
		t.Fatalf("stale daemons included excluded locks: %q", got)
	}

	untouched := &KernelAmbience{}
	enrichStaleDaemonsWithBinModTime(nil, root, time.Now())
	enrichStaleDaemonsWithBinModTime(untouched, "", time.Now())
	enrichStaleDaemonsWithBinModTime(untouched, root, time.Time{})
	enrichStaleDaemonsWithBinModTime(untouched, t.TempDir(), time.Now())
	EnrichStaleDaemons(nil, root)
	EnrichStaleDaemons(untouched, "")
	EnrichStaleDaemons(untouched, root)
	if len(untouched.StaleDaemons) != 0 && !strings.Contains(strings.Join(untouched.StaleDaemons, ","), "scheduler") {
		t.Fatalf("unexpected stale daemons: %v", untouched.StaleDaemons)
	}

	if projectRoot, daemon := parseDaemonLockMetadata([]byte("{invalid")); projectRoot != "" || daemon != "" {
		t.Fatalf("invalid JSON metadata = %q, %q", projectRoot, daemon)
	}
	if projectRoot, daemon := parseDaemonLockMetadata([]byte("daemon: first\ndaemon_name: second\n")); projectRoot != "" || daemon != "first" {
		t.Fatalf("text metadata = %q, %q", projectRoot, daemon)
	}
	if !sameProjectRoot(root, root+"/.") || sameProjectRoot(root, filepath.Join(root, "other")) {
		t.Fatal("project root comparison is wrong")
	}
	if !sameProjectRoot(filepath.Join(root, "missing-a"), filepath.Join(root, "missing-a")) {
		t.Fatal("identical missing roots differ")
	}

	specPath := filepath.Join(root, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel", "scheduler_job.yaml")
	writeAmbienceFile(t, specPath, "kind: scheduler_job\n")
	EnrichStaleSpecs(amb, root)
	if !amb.SyncSpecsNeeded {
		t.Fatal("scheduler spec without cap_heartbeat did not request spec sync")
	}
	writeAmbienceFile(t, specPath, "kind: scheduler_job\njob: cap_heartbeat\n")
	current := &KernelAmbience{}
	EnrichStaleSpecs(current, root)
	if current.SyncSpecsNeeded {
		t.Fatal("current scheduler spec requested spec sync")
	}
	EnrichStaleSpecs(nil, root)
	EnrichStaleSpecs(current, "")
	EnrichStaleSpecs(current, t.TempDir())
}

func TestReleaseCoverageExtraStrategicAlignmentSnapshots(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, paths.ProjectDataDir, AlignLatestRelativePath)

	amb := &KernelAmbience{}
	EnrichStrategicAlignment(amb, root)
	if amb.StrategicAlignment == nil || amb.StrategicAlignment.Available || amb.StrategicAlignment.Note == "" {
		t.Fatalf("missing alignment snapshot = %+v", amb.StrategicAlignment)
	}
	EnrichStrategicAlignment(nil, root)
	EnrichStrategicAlignment(amb, "")

	writeAmbienceFile(t, path, "{invalid")
	EnrichStrategicAlignment(amb, root)
	if amb.StrategicAlignment.Available || !strings.Contains(amb.StrategicAlignment.Note, "invalid") {
		t.Fatalf("invalid alignment snapshot = %+v", amb.StrategicAlignment)
	}

	writeAmbienceFile(t, path, `{
  "alignment": {"alignment_score": 72.5, "goal_work": {"items_with_goals": 4, "items_without_goals": 2, "items_parked": 1}},
  "goals_count": 6,
  "active_vision": "  release  "
}`)
	EnrichStrategicAlignment(amb, root)
	snap := amb.StrategicAlignment
	if !snap.Available || snap.AlignmentScore != 72.5 || snap.GoalsCount != 6 || snap.ActiveVision != "release" {
		t.Fatalf("nested alignment snapshot = %+v", snap)
	}
	if snap.ItemsWithGoals != 4 || snap.ItemsWithoutGoals != 2 || snap.ItemsParked != 1 || snap.SourcePath != path {
		t.Fatalf("nested goal work = %+v", snap)
	}

	writeAmbienceFile(t, path, `{"overall_alignment_score": 80, "goal_work": {"items_with_goals": 3, "items_without_goals": 1, "items_parked": 0}}`)
	EnrichStrategicAlignment(amb, root)
	if amb.StrategicAlignment.AlignmentScore != 80 || amb.StrategicAlignment.ItemsWithGoals != 3 {
		t.Fatalf("top-level alignment snapshot = %+v", amb.StrategicAlignment)
	}

	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dirRoot, paths.ProjectDataDir, AlignLatestRelativePath), 0o755); err != nil {
		t.Fatal(err)
	}
	EnrichStrategicAlignment(amb, dirRoot)
	if amb.StrategicAlignment.Available {
		t.Fatal("directory alignment snapshot was available")
	}
}

func TestReleaseCoverageExtraAmbienceHelpersAndProjection(t *testing.T) {
	if firstFloat(map[string]any{"a": float32(1.5)}, "missing", "a") != 1.5 ||
		firstFloat(map[string]any{"a": 2}, "a") != 2 ||
		firstFloat(map[string]any{"a": int64(3)}, "a") != 3 ||
		firstFloat(map[string]any{"a": json.Number("4.5")}, "a") != 4.5 ||
		firstFloat(map[string]any{"a": "x"}, "a") != 0 {
		t.Fatal("float extraction is wrong")
	}
	if firstInt(map[string]any{"a": 2.9}, "a") != 2 ||
		firstInt(map[string]any{"a": 3}, "a") != 3 ||
		firstInt(map[string]any{"a": int64(4)}, "a") != 4 ||
		firstInt(map[string]any{"a": json.Number("5")}, "a") != 5 ||
		firstInt(nil, "a") != 0 {
		t.Fatal("integer extraction is wrong")
	}
	if firstString(map[string]any{"a": " ", "b": " value "}, "a", "b") != "value" || firstString(map[string]any{"a": 1}, "a") != "" {
		t.Fatal("string extraction is wrong")
	}
	if got := stringSliceField([]string{" a ", "", "b"}); strings.Join(got, ",") != "a,b" {
		t.Fatalf("string slice = %v", got)
	}
	if got := stringSliceField([]any{" a ", 2, ""}); strings.Join(got, ",") != "a" {
		t.Fatalf("mixed slice = %v", got)
	}
	if stringSliceField("a") != nil {
		t.Fatal("scalar produced a string slice")
	}
	if firstNonEmptyLine("\n  \n first line \nsecond") != "first line" || firstNonEmptyLine(" \n") != "" {
		t.Fatal("first non-empty line is wrong")
	}
	if workflowSummaryTruncation.Apply("abcdef", 4) != "abc…" || workflowSummaryTruncation.Apply("abc", 1) != "a" || workflowSummaryTruncation.Apply("abc", 0) != "abc" || workflowSummaryTruncation.Apply("abc", 5) != "abc" {
		t.Fatal("rune truncation is wrong")
	}

	if !isFixtureWorkflow(nil, "WFL-001") || !isFixtureWorkflow(nil, "WFL-X-FIXTURE") || !isFixtureWorkflow(map[string]any{"title": "Sample Fixture"}, "WFL-2") {
		t.Fatal("fixture workflow was not recognized")
	}
	if isFixtureWorkflow(map[string]any{"title": "Release"}, "WFL-2") {
		t.Fatal("ordinary workflow treated as fixture")
	}
	if !isCoreOperationalWorkflow("WFL-MULTI-AGENT-WORK-CLAIM") || isCoreOperationalWorkflow("WFL-OTHER") {
		t.Fatal("core workflow recognition is wrong")
	}
	if LoadEmployedWorkflowHints(t.Context(), nil, "", nil) != nil {
		t.Fatal("nil storage returned workflow hints")
	}

	if IsTPMProcessAdminSeat("") || !IsTPMProcessAdminSeat("peer-tpm-1") || !IsTPMProcessAdminSeat("TPM") || !IsTPMProcessAdminSeat("release-tpm") || IsTPMProcessAdminSeat("peer-worker") {
		t.Fatal("TPM seat recognition is wrong")
	}
	if IsTPMProcessAdminSeatIn(t.TempDir(), "peer-worker") {
		t.Fatal("unseated worker recognized as TPM")
	}

	for _, mode := range []string{SeatModeTPMProcessAdmin, SeatModePeerExecution, ""} {
		focus := ProjectStewardFocus(KernelAmbience{
			SeatMode:           mode,
			NoActivePlan:       true,
			BranchAhead:        2,
			Available:          true,
			BlockingIssues:     1,
			StrategicAlignment: &StrategicAlignmentSnapshot{Available: false, Note: "alignment unavailable"},
		}, "")
		if mode != "" && focus == "" {
			t.Errorf("seat mode %q produced no focus", mode)
		}
		projected := PrependStewardProjectionForSeat("do the work", "focus: no active priority_plan", mode)
		if !strings.Contains(projected, "do the work") || !strings.Contains(projected, "no active priority_plan") {
			t.Errorf("projection for %q = %q", mode, projected)
		}
		projected = PrependStewardProjectionForSeat("", "focus: active plan", mode)
		if !strings.Contains(projected, "focus: active plan") {
			t.Errorf("empty instruction projection for %q = %q", mode, projected)
		}
	}
	if PrependStewardProjection("instruction", " ") != "instruction" {
		t.Fatal("blank focus changed instruction")
	}
	prefixed := PrependStewardProjection("", "focus")
	if PrependStewardProjection(prefixed, "other focus") != prefixed {
		t.Fatal("projection was applied twice")
	}
	amb := &KernelAmbience{}
	ApplySeatOperatingMode(amb, "peer-tpm-1", "")
	if amb.SeatMode != SeatModeTPMProcessAdmin {
		t.Fatalf("TPM seat mode = %q", amb.SeatMode)
	}
	ApplySeatOperatingMode(nil, "peer", "")
}
