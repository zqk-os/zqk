package system

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runAgentOnboardForIssueTest(t *testing.T, root string, args ...string) (map[string]any, string) {
	t.Helper()
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := fileutil.Chdir(root); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() {
		if err := fileutil.Chdir(originalDir); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	}()

	cmd := NewAgentOnboardCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	outPath := filepath.Join(root, "onboard-issue-output.json")
	cmd.SetArgs(append(args, "--format", "json", "--output", outPath))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("agent-onboard %v: %v\n%s", args, err, out.String())
	}
	data, err := fileutil.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read onboard output: %v", err)
	}
	payload := decodeAgentOnboardJSON(t, string(data))
	return payload, string(data)
}

func decodeAgentOnboardJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	start := strings.Index(raw, "{")
	if start < 0 {
		t.Fatalf("no JSON object in output:\n%s", raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw[start:]), &payload); err != nil {
		t.Fatalf("decode onboard JSON: %v\n%s", err, raw)
	}
	if data, ok := payload["data"].(map[string]any); ok {
		if _, hasStages := data["stages"]; hasStages {
			return data
		}
	}
	return payload
}

func onboardStages(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	stages, ok := payload["stages"].(map[string]any)
	if !ok {
		t.Fatalf("stages missing: %v", payload)
	}
	return stages
}

func isolatedOnboardProject(t *testing.T) string {
	t.Helper()
	return isolatedOnboardProjectWithSchema(t, false)
}

func isolatedOnboardProjectWithSchema(t *testing.T, seedSchema bool) string {
	t.Helper()
	isolateSystemTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
		SeedSchemaPlane:          seedSchema,
	})
	specsDir := filepath.Join(proj.Root, paths.ProcessInternalDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specs: %v", err)
	}
	return proj.Root
}

func accountFileExists(t *testing.T, root, accountID string) bool {
	t.Helper()
	return directoryContainsAccount(t, filepath.Join(root, paths.ProcessDir), accountID) ||
		directoryContainsAccount(t, filepath.Join(root, paths.ProjectDataDir, "drafts"), accountID)
}

func directoryContainsAccount(t *testing.T, dir, accountID string) bool {
	t.Helper()
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false
		}
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if directoryContainsAccount(t, path, accountID) {
				return true
			}
			continue
		}
		if strings.Contains(entry.Name(), accountID) {
			return true
		}
		if !strings.HasSuffix(entry.Name(), ".yaml") && !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read %s: %v", path, readErr)
		}
		if strings.Contains(string(data), "id: "+accountID) || strings.Contains(string(data), `"id": "`+accountID+`"`) {
			return true
		}
	}
	return false
}

// Issue #3118: --skip-seat skips the default seating seed. It must not silently
// drop per-seat accounts requested with --seats, and dry-run and apply must
// report the same per_seat_accounts stage.
func TestAgentOnboard_SkipSeatStillProvisionsPerSeatAccounts_Issue3118(t *testing.T) {
	dryRoot := isolatedOnboardProjectWithSchema(t, true)
	dryPayload, dryOut := runAgentOnboardForIssueTest(t, dryRoot,
		"--dry-run", "--skip-prime", "--skip-seat", "--seats", "agent-1")
	dryStages := onboardStages(t, dryPayload)
	dryStage, ok := dryStages[stagePerSeatAccounts]
	if !ok {
		t.Fatalf("dry-run with --skip-seat omitted %s:\n%s", stagePerSeatAccounts, dryOut)
	}
	if !strings.Contains(dryOut, "ACC-AGENT-AGENT-1") {
		t.Fatalf("dry-run must plan ACC-AGENT-AGENT-1:\n%s", dryOut)
	}
	if accountFileExists(t, dryRoot, "ACC-AGENT-AGENT-1") {
		t.Fatal("dry-run must not create ACC-AGENT-AGENT-1")
	}

	applyRoot := isolatedOnboardProjectWithSchema(t, true)
	applyPayload, applyOut := runAgentOnboardForIssueTest(t, applyRoot,
		"--apply", "--skip-prime", "--skip-seat", "--seats", "agent-1")
	applyStages := onboardStages(t, applyPayload)
	applyStage, ok := applyStages[stagePerSeatAccounts]
	if !ok {
		t.Fatalf("apply with --skip-seat omitted %s:\n%s", stagePerSeatAccounts, applyOut)
	}
	if !strings.Contains(applyOut, "ACC-AGENT-AGENT-1") {
		t.Fatalf("apply must report ACC-AGENT-AGENT-1:\n%s", applyOut)
	}
	if !accountFileExists(t, applyRoot, "ACC-AGENT-AGENT-1") {
		state, stateErr := fileutil.ReadFile(agentSeatsStatePath(applyRoot))
		if stateErr != nil || !strings.Contains(string(state), "ACC-AGENT-AGENT-1") {
			t.Fatalf("apply with --skip-seat did not create ACC-AGENT-AGENT-1; state error: %v", stateErr)
		}
	}

	dryStatus := stageStatus(dryStage)
	applyStatus := stageStatus(applyStage)
	if dryStatus != applyStatus {
		t.Fatalf("per_seat_accounts status differs: dry-run %q, apply %q", dryStatus, applyStatus)
	}
	for name := range dryStages {
		if _, present := applyStages[name]; !present {
			t.Errorf("stage %q is present in dry-run and missing from apply", name)
		}
	}
	for name := range applyStages {
		if _, present := dryStages[name]; !present {
			t.Errorf("stage %q is present in apply and missing from dry-run", name)
		}
	}
	seatStage, ok := applyStages[agentonboard.StageSeat].(map[string]any)
	if !ok || seatStage["status"] != agentonboard.StageSkipped {
		t.Fatalf("--skip-seat must still skip the default seating seed, got %v", applyStages[agentonboard.StageSeat])
	}
}

func stageStatus(stage any) string {
	m, ok := stage.(map[string]any)
	if !ok {
		return ""
	}
	status, _ := m["status"].(string)
	return status
}

func specsSyncMap(t *testing.T, payload map[string]any, raw string) map[string]any {
	t.Helper()
	sync, ok := payload["specs_sync"].(map[string]any)
	if !ok {
		t.Fatalf("specs_sync missing:\n%s", raw)
	}
	return sync
}

func jsonNumber(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return -1
	}
}

// Issue #3119: dry-run must report how many built-in spec files apply will write.
func TestAgentOnboard_DryRunReportsSpecsSyncFileCount_Issue3119(t *testing.T) {
	root := isolatedOnboardProject(t)
	payload, raw := runAgentOnboardForIssueTest(t, root,
		"--dry-run", "--skip-prime", "--skip-seat", "--seats", "agent-1")
	sync := specsSyncMap(t, payload, raw)
	outdated, _ := sync["outdated"].([]any)
	if len(outdated) == 0 {
		t.Fatalf("expected outdated built-in specs in an empty specs directory:\n%s", raw)
	}
	count := jsonNumber(sync["would_update_count"])
	if count != len(outdated) {
		t.Fatalf("would_update_count = %d, want %d outdated files\n%s", count, len(outdated), raw)
	}
	if jsonNumber(sync["outdated_count"]) != len(outdated) {
		t.Fatalf("outdated_count = %v, want %d", sync["outdated_count"], len(outdated))
	}

	res := &agentonboard.Result{
		Status: agentonboard.ResultSuccess,
		Stages: map[string]agentonboard.StageResult{
			agentonboard.StagePrimeWorkspace: {Status: agentonboard.StageOK, Detail: map[string]any{"dry_run": true}},
		},
		SpecsSync: &bootstrap.SyncSpecsResult{
			DryRun:           true,
			Outdated:         []string{".zqk/specs/objects/a.yaml", ".zqk/cli/specs/b.yaml"},
			OutdatedCount:    2,
			WouldUpdateCount: 2,
		},
	}
	summary := formatAgentOnboardSummary(res)
	if !strings.Contains(summary, "2") || !strings.Contains(summary, "built-in spec") {
		t.Fatalf("dry-run summary must print the built-in spec file count:\n%s", summary)
	}
	if !strings.Contains(strings.ToLower(summary), "would") {
		t.Fatalf("dry-run summary must say apply would change built-in spec files:\n%s", summary)
	}
}

// Issue #3119: --skip-specs-sync must leave built-in spec files unchanged.
func TestAgentOnboard_SkipSpecsSyncLeavesSpecsUnchanged_Issue3119(t *testing.T) {
	root := isolatedOnboardProject(t)
	specPath := filepath.Join(root, paths.CLICommandSpecsDir, "system", "agent_onboard_command.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(specPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cli specs: %v", err)
	}
	marker := []byte("name: agent-onboard\nshort: local customization\n")
	if err := fileutil.WriteFile(specPath, marker, paths.FilePerm644); err != nil {
		t.Fatalf("write local spec: %v", err)
	}

	cmd := NewAgentOnboardCmd()
	if cmd.Flags().Lookup("skip-specs-sync") == nil {
		t.Fatal("agent-onboard must define --skip-specs-sync")
	}
	help := cmd.Long + "\n" + cmd.Short
	if flag := cmd.Flags().Lookup("skip-specs-sync"); flag != nil {
		help += "\n" + flag.Usage
	}
	if !strings.Contains(help, "tracked") {
		t.Fatalf("help must say that apply can change tracked files:\n%s", cmd.UsageString())
	}

	payload, raw := runAgentOnboardForIssueTest(t, root,
		"--apply", "--skip-prime", "--skip-seat", "--skip-specs-sync", "--seats", "agent-1")
	after, err := fileutil.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read local spec: %v", err)
	}
	if string(after) != string(marker) {
		t.Fatalf("--skip-specs-sync changed %s", specPath)
	}
	missingPath := filepath.Join(root, paths.ProcessInternalDir, "lifecycles", "agent", "agent_architecture_lifecycle.yaml")
	if fileutil.Exists(missingPath) {
		t.Fatalf("--skip-specs-sync created %s", missingPath)
	}
	stages := onboardStages(t, payload)
	stage, ok := stages["specs_sync"]
	if !ok {
		t.Fatalf("--skip-specs-sync must report a skipped specs_sync stage:\n%s", raw)
	}
	if stageStatus(stage) != agentonboard.StageSkipped {
		t.Fatalf("specs_sync status = %q, want skipped\n%s", stageStatus(stage), raw)
	}
	if !strings.Contains(raw, "--skip-specs-sync") {
		t.Fatalf("skipped specs_sync stage must say why it was skipped:\n%s", raw)
	}
}
