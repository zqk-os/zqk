package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestApplyAutoRemedyWALReconciliation_ClearsSystemCheckErrorOnReCheck(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer func() {
		_ = lifecycle.CloseLifecycleWAL(root)
		lifecycle.InvalidateWALStatusCache(root)
	}()

	kind := "goal"
	goalID := "GOAL-SYSCHECK-RECONCILE-001"
	goalDir := filepath.Join(root, paths.ProjectDataDir, "process", "goals")
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	// Journal an initial WAL transition to "active".
	wal, err := lifecycle.GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         goalID,
		FromStatus: "conceptual",
		ToStatus:   "active",
	}); err != nil {
		t.Fatalf("Append initial WAL transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}
	lifecycle.InvalidateWALStatusCache(root)
	walState, found, err := lifecycle.LookupLatestWALState(root, kind, goalID)
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState: found=%v err=%v", found, err)
	}

	// Write a newer valid CAS blob with status "complete".
	casContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Reconcile Goal\nstatus: complete\n")
	casHash := storage.CalculateSHA256Hash(casContent)
	casPath := filepath.Join(goalDir, casHash+".yaml")
	if err := fileutil.WriteFile(casPath, casContent, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile CAS blob: %v", err)
	}
	newerTime := walState.Timestamp.UTC().Add(5 * time.Second)
	if err := os.Chtimes(casPath, newerTime, newerTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	cas := storage.NewContentAddressableStorage(goalDir, kind)
	if err := cas.GetIndex().SetMapping(goalID, casHash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save index: %v", err)
	}

	ctx := cli.ContextForProjectRoot(root)
	parsed := &parser.ParsedObject{ID: goalID, Kind: kind, Status: "complete"}

	// 1. Initial check reports the Tier 1 Lifecycle WAL mismatch.
	issues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, casContent, nil, nil)
	if len(issues) != 1 || !strings.Contains(issues[0].Message, lifecycle.WALMismatchMessagePrefix) {
		t.Fatalf("expected 1 Lifecycle WAL mismatch issue before reconciliation, got %+v", issues)
	}

	// 2. Auto-remedy reconciles the WAL and clears the issue in-place.
	results := []CheckResult{
		{
			ObjectID:   goalID,
			ObjectKind: kind,
			FilePath:   casPath,
			Status:     "complete",
			Issues:     issues,
		},
	}
	reconciled := applyAutoRemedyWALReconciliation(root, results)
	if reconciled != 1 {
		t.Fatalf("expected reconciled=1, got %d", reconciled)
	}
	if len(results[0].Issues) != 0 {
		t.Fatalf("expected 0 remaining issues after auto-remedy, got %+v", results[0].Issues)
	}
	if len(results[0].AutoFixed) == 0 {
		t.Fatalf("expected AutoFixed audit trail to be populated")
	}

	// 3. Re-running system check integrity verification now returns 0 issues.
	recheckIssues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, casContent, nil, nil)
	if len(recheckIssues) != 0 {
		t.Fatalf("expected 0 integrity issues on re-check after reconciliation, got %+v", recheckIssues)
	}
}

func TestApplyAutoRemedyWALReconciliation_LawfulHistoricalOlderCAS(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer func() {
		_ = lifecycle.CloseLifecycleWAL(root)
		lifecycle.InvalidateWALStatusCache(root)
	}()

	kind := "goal"
	goalID := "GOAL-SYSCHECK-HISTORICAL-001"
	goalDir := filepath.Join(root, paths.ProjectDataDir, "process", "goals")
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	wal, err := lifecycle.GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         goalID,
		FromStatus: "conceptual",
		ToStatus:   "active",
	}); err != nil {
		t.Fatalf("Append initial WAL transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}
	lifecycle.InvalidateWALStatusCache(root)
	walState, found, err := lifecycle.LookupLatestWALState(root, kind, goalID)
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState: found=%v err=%v", found, err)
	}

	// Historical mismatch: CAS complete with mtime 1s older than wal_ts (live TST shape).
	casContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Historical Goal\nstatus: complete\n")
	casHash := storage.CalculateSHA256Hash(casContent)
	casPath := filepath.Join(goalDir, casHash+".yaml")
	if err := fileutil.WriteFile(casPath, casContent, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile CAS blob: %v", err)
	}
	olderTime := walState.Timestamp.UTC().Add(-1 * time.Second)
	if err := os.Chtimes(casPath, olderTime, olderTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	cas := storage.NewContentAddressableStorage(goalDir, kind)
	if err := cas.GetIndex().SetMapping(goalID, casHash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save index: %v", err)
	}

	ctx := cli.ContextForProjectRoot(root)
	parsed := &parser.ParsedObject{ID: goalID, Kind: kind, Status: "complete"}
	issues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, casContent, nil, nil)
	if len(issues) != 1 || !strings.Contains(issues[0].Message, lifecycle.WALMismatchMessagePrefix) {
		t.Fatalf("expected 1 Lifecycle WAL mismatch issue before reconciliation, got %+v", issues)
	}

	results := []CheckResult{{
		ObjectID:   goalID,
		ObjectKind: kind,
		FilePath:   casPath,
		Status:     "complete",
		Issues:     issues,
	}}
	reconciled := applyAutoRemedyWALReconciliation(root, results)
	if reconciled != 1 {
		t.Fatalf("expected reconciled=1 for lawful older-CAS historical repair, got %d", reconciled)
	}
	if len(results[0].Issues) != 0 {
		t.Fatalf("expected 0 remaining issues after auto-remedy, got %+v", results[0].Issues)
	}

	recheckIssues, _ := checkIntegrityWithRegistryAndContent(ctx, parsed, casPath, kind, casContent, nil, nil)
	if len(recheckIssues) != 0 {
		t.Fatalf("expected 0 integrity issues on re-check after historical reconciliation, got %+v", recheckIssues)
	}
}

func TestResourceHygieneTimeoutConfiguration(t *testing.T) {
	t.Parallel()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))

	// 1. Verify scripts/scheduler_jobs/resource_hygiene_periodic.yaml has generous timeout headroom.
	jobTemplatePath := filepath.Join(repoRoot, "scripts", "scheduler_jobs", "resource_hygiene_periodic.yaml")
	jobBytes, err := fileutil.ReadFile(jobTemplatePath)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", jobTemplatePath, err)
	}
	var job struct {
		ID                string   `yaml:"id"`
		MaxRuntimeSeconds int      `yaml:"max_runtime_seconds"`
		CommandArgs       []string `yaml:"command_args"`
	}
	if err := yaml.Unmarshal(jobBytes, &job); err != nil {
		t.Fatalf("Unmarshal resource_hygiene_periodic.yaml: %v", err)
	}
	if job.ID != "SCH-resource-hygiene" {
		t.Errorf("expected id=SCH-resource-hygiene, got %q", job.ID)
	}
	if job.MaxRuntimeSeconds < 300 {
		t.Errorf("expected max_runtime_seconds >= 300, got %d", job.MaxRuntimeSeconds)
	}
	joinedArgs := strings.Join(job.CommandArgs, " ")
	if !strings.Contains(joinedArgs, "system resource-hygiene") || !strings.Contains(joinedArgs, "--timeout 240s") {
		t.Errorf("expected SCH-resource-hygiene command_args to invoke 'system resource-hygiene --timeout 240s', got: %s", joinedArgs)
	}

	// 2. Verify config/command_timeouts.yaml configures >= 60s headroom for system resource-hygiene.
	timeoutsPath := filepath.Join(repoRoot, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
	timeoutsBytes, err := fileutil.ReadFile(timeoutsPath)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", timeoutsPath, err)
	}
	var cfg struct {
		Rules []struct {
			Pattern               string `yaml:"pattern"`
			Timeout               string `yaml:"timeout"`
			IdleShutdownDuration  string `yaml:"idle_shutdown_duration"`
			ChildMaxTimeoutExempt bool   `yaml:"child_max_timeout_exempt"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(timeoutsBytes, &cfg); err != nil {
		t.Fatalf("Unmarshal command_timeouts.yaml: %v", err)
	}
	foundRule := false
	for _, r := range cfg.Rules {
		if r.Pattern == "system resource-hygiene" {
			foundRule = true
			d, parseErr := time.ParseDuration(r.Timeout)
			if parseErr != nil || d < 60*time.Second {
				t.Errorf("expected system resource-hygiene timeout >= 60s, got %q (err=%v)", r.Timeout, parseErr)
			}
			idle, idleErr := time.ParseDuration(r.IdleShutdownDuration)
			if idleErr != nil || idle < 60*time.Second {
				t.Errorf("expected system resource-hygiene idle_shutdown_duration >= 60s, got %q (err=%v)", r.IdleShutdownDuration, idleErr)
			}
			if !r.ChildMaxTimeoutExempt {
				t.Errorf("expected system resource-hygiene child_max_timeout_exempt=true")
			}
			break
		}
	}
	if !foundRule {
		t.Fatalf("expected 'system resource-hygiene' rule in %s", timeoutsPath)
	}

	// 3. Verify init_gut_check default template also ships the system resource-hygiene rule.
	if !strings.Contains(defaultInitCommandTimeoutsYAML, `pattern: "system resource-hygiene"`) {
		t.Errorf("expected defaultInitCommandTimeoutsYAML to contain system resource-hygiene rule")
	}
}
