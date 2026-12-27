package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

const gh3626TaskID = "ATK-1798389906206474000-5d5777ca"

// gh3626AgentTaskAtWindowEdge renders a key-sorted agent_task whose description
// block ends at byte 4088, so "id: ATK-" fills the 4096-byte inspect window.
func gh3626AgentTaskAtWindowEdge(t *testing.T) []byte {
	t.Helper()
	const idOffset = 4088
	header := "assignee_persona_ref: PER-COMMUNITY-SOFTWARE-ENGINEER\ncreated_at: \"2026-12-27T00:00:00Z\"\n" +
		"created_by: ACC-SYSTEM\ndescription: |\n"
	pad := idOffset - len(header) - len("    \n")
	raw := header + "    " + strings.Repeat("x", pad) + "\n" +
		"id: " + gh3626TaskID + "\nkind: agent_task\nschema_version: \"" + objects.DefaultSchemaVersion +
		"\"\nstatus: implemented\ntitle: GH-3626 window edge\nupdated_at: \"2026-12-27T00:00:00Z\"\nupdated_by: ACC-SYSTEM\n"
	if got := strings.Index(raw, "\nid: ") + 1; got != idOffset {
		t.Fatalf("fixture id offset = %d, want %d", got, idOffset)
	}
	return []byte(raw)
}

func seedGH3626AgentTask(t *testing.T, projectRoot string) {
	t.Helper()
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), objects.GetDirectoryFromKind(objects.KindAgentTask))
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll %s: %v", kindDir, err)
	}
	raw := gh3626AgentTaskAtWindowEdge(t)
	hash := filecas.CalculateSHA256Hash(raw)
	if err := fileutil.WriteFile(filepath.Join(kindDir, hash+".yaml"), raw, paths.FilePerm644); err != nil {
		t.Fatalf("write CAS file: %v", err)
	}
	cas := openWave9CAS(kindDir, objects.KindAgentTask)
	if err := cas.GetIndex().SetMapping(gh3626TaskID, hash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("save CAS index: %v", err)
	}
}

// gh3626SummaryVPC enqueues each key against the window-edge task file, the way
// discovery does when the object-id cache holds a cut key such as "ATK-".
func gh3626SummaryVPC(t *testing.T, seedFileState bool, keys ...string) *ValidationProgressContext {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "task.yaml")
	if err := fileutil.WriteFile(path, gh3626AgentTaskAtWindowEdge(t), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	validator := validation.NewAsyncValidator(pkgctx.NewSystemContext(), root, 1, time.Hour)
	if seedFileState {
		if _, err := validator.ValidateNow(context.Background(), gh3626TaskID, objects.KindAgentTask, path); err != nil {
			t.Fatalf("seed validator state: %v", err)
		}
	}
	vpc := &ValidationProgressContext{
		EnqueuedObjectIDs:  map[string]bool{},
		EnqueuedObjectInfo: map[string]struct{ Kind, FilePath string }{},
		CachedCheckResults: map[string]CheckResult{},
		Metrics:            validation.NewValidationMetrics(),
		Validator:          validator,
		ProjectRoot:        root,
	}
	for _, key := range keys {
		vpc.EnqueuedObjectIDs[key] = true
		vpc.EnqueuedObjectInfo[key] = struct{ Kind, FilePath string }{Kind: objects.KindAgentTask, FilePath: path}
	}
	return vpc
}

func TestCollectResults_CutCacheKeyUsesFileState_GH3626(t *testing.T) {
	t.Parallel()
	results := collectResultsForCompletion(gh3626SummaryVPC(t, true, "ATK-"), nil)
	if len(results) != 1 || results[0].ObjectID != gh3626TaskID {
		t.Fatalf("expected one result under %s, got %+v", gh3626TaskID, results)
	}
	if len(results[0].Issues) != 0 {
		t.Fatalf("validated task must not carry a cache_coherence finding, got %+v", results[0].Issues)
	}
}

func TestCollectResults_CutCacheKeyWithoutStateNamesFileID_GH3626(t *testing.T) {
	t.Parallel()
	results := collectResultsForCompletion(gh3626SummaryVPC(t, false, "ATK-"), nil)
	if len(results) != 1 || results[0].ObjectID != gh3626TaskID {
		t.Fatalf("finding must carry the full id %s, got %+v", gh3626TaskID, results)
	}
	issues := results[0].Issues
	if len(issues) != 1 || issues[0].Tier != 3 || issues[0].Category != categoryCacheCoherence {
		t.Fatalf("expected one Tier 3 cache_coherence issue, got %+v", issues)
	}
	if !strings.Contains(issues[0].Message, `"ATK-"`) || !strings.Contains(issues[0].Message, "--refresh-cache") {
		t.Fatalf("message must name the stale key and the --refresh-cache remedy, got %q", issues[0].Message)
	}
}

func TestCollectResults_CutKeyAliasOfEnqueuedIDIsDropped_GH3626(t *testing.T) {
	t.Parallel()
	results := collectResultsForCompletion(gh3626SummaryVPC(t, false, "ATK-", gh3626TaskID), nil)
	if len(results) != 1 || results[0].ObjectID != gh3626TaskID || len(results[0].Issues) != 1 {
		t.Fatalf("expected the alias folded into one %s result with one issue, got %+v", gh3626TaskID, results)
	}
	msg := results[0].Issues[0].Message
	if !strings.Contains(msg, "missing at summary time") || !strings.Contains(msg, "--refresh-cache") || strings.Contains(msg, "--clear-cache") {
		t.Fatalf("generic miss must name --refresh-cache, not --clear-cache, got %q", msg)
	}
}

func TestOutputResults_InformationalOnlyExitsZero_GH3626(t *testing.T) {
	t.Parallel()
	info := []CheckResult{{
		ObjectID: gh3626TaskID, ObjectKind: objects.KindAgentTask, Status: objects.ObjectStatusImplemented,
		Issues: []Issue{
			{Tier: 3, Category: categoryCacheCoherence, Message: "validation state missing at summary time"},
			{Tier: 4, Category: "documentation_policy", Message: "add a summary"},
		},
	}}
	var buf bytes.Buffer
	cmd, ctx := buildTierCheckTestCmd(t, &buf, 0)
	if err := outputResultsWithUnfiltered(cmd, ctx, info, info, nil, nil, nil); err != nil {
		t.Fatalf("informational/recommendation-only results must exit 0, got %v", err)
	}
	if strings.Contains(buf.String(), "non-blocking warning") {
		t.Fatalf("informational-only output must not report warnings:\n%s", buf.String())
	}

	mixed := append([]CheckResult{{ObjectID: "BLI-3626-WARN", ObjectKind: objects.KindBacklogItem, Status: objects.ObjectStatusPlanned,
		Issues: []Issue{{Tier: 2, Category: "instance_validation", Message: "advisory"}}}}, info...)
	err := evaluateSystemCheckPristine(mixed, nil, "")
	scErr, ok := err.(*SystemCheckError)
	if !ok || scErr.ExitCode() != 3 || scErr.WarningsCount != 1 || !strings.Contains(scErr.Error(), "1 non-blocking warning(s)") {
		t.Fatalf("one Tier 2 warning must still exit 3 counting only that warning, got %+v", err)
	}
}

func TestSystemCheck_AgentTaskIDAtInspectWindowEdge_GH3626(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.check.gh3626",
		SeedSchemaPlane: true,
	})
	seedGH3626AgentTask(t, project.Root)

	stdout, stderr, err := executeGH3538Check(t, project.Root, "--refresh-cache")
	combined := stdout + stderr
	if strings.Contains(combined, "missing at summary time") {
		t.Fatalf("summary reported a validation-state cache miss for the window-edge task:\n%s", combined)
	}
	if strings.Contains(combined, `"ATK-"`) {
		t.Fatalf("finding carried a truncated id:\n%s", combined)
	}
	if err != nil {
		t.Fatalf("rebuilt object-id cache must leave a clean kernel (exit 0), got %v\n%s", err, combined)
	}
}
