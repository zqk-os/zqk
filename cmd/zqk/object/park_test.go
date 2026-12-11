package object

import (
	"fmt"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLifecycleAllowsTransition_WildcardAndExact(t *testing.T) {
	life := &objects.Lifecycle{
		Transitions: []objects.Transition{
			{From: "exploring", To: "deferred", Manual: true},
			{From: "*", To: "archived", Manual: true},
		},
	}
	if !lifecycleAllowsTransition(life, "exploring", "deferred") {
		t.Fatal("expected exploring→deferred")
	}
	if !lifecycleAllowsTransition(life, "rejected", "archived") {
		t.Fatal("expected *→archived from rejected")
	}
	if lifecycleAllowsTransition(life, "rejected", "deferred") {
		t.Fatal("rejected→deferred must be false without an edge")
	}
	if lifecycleAllowsTransition(life, "exploring", "planned") {
		t.Fatal("missing edge must be false")
	}
}

func TestObjectParkCommand_PriorityPlanUnsetsActiveOrder(t *testing.T) {
	testEnv := SetupTestEnvironment(t)

	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("failed to load field registry: %v", err)
	}

	planFields, err := fieldRegistry.GetFieldsForKind(objects.KindPriorityPlan)
	if err != nil {
		t.Fatalf("failed to get priority_plan fields: %v", err)
	}

	root := testEnv.GetTestRoot()
	fs, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	planID := "PRI-PARK-001"
	plan := createTestObject(objects.KindPriorityPlan, planID, planFields, 0)
	plan[objects.FieldKeyStatus] = objects.ObjectStatusActive
	plan[objects.FieldKeyActiveOrder] = 57
	plan[objects.FieldKeyTitle] = "Priority Plan for Parking Test"

	storage.CreateCASVisible(t, fs, cliCtx, secCtx, plan, objects.ObjectStatusActive)

	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if err := fs.EnsureCLIObjectMutationVisible(flushCtx, []string{objects.KindPriorityPlan}); err != nil {
		t.Fatalf("ensure visible: %v", err)
	}

	cmd := testEnv.CreateCLICommand("object", "park", planID, "--to", "archived")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("object park failed: %v, output=%s", err, string(out))
	}
	t.Logf("park output: %s", string(out))

	fsReopened, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fsReopened)

	got, err := fsReopened.Read(cliCtx, secCtx, planID)
	if err != nil {
		t.Fatalf("read parked plan: %v", err)
	}

	if st, _ := got[objects.FieldKeyStatus].(string); st != objects.ObjectStatusArchived {
		t.Errorf("expected status 'archived', got '%v'", st)
	}

	if val, ok := got[objects.FieldKeyActiveOrder]; ok && val != nil {
		t.Errorf("expected active_order to be unset/removed, got %v", val)
	}
}

// Regression (#2722): question objects must progress originated -> open -> answered -> resolved
// via object promote and support parking originated -> deferred via object park.
func TestQuestionLifecycle_PromoteAndParkFromOriginated_GH2722(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()

	writeQuestionYAML := func(id, title string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), id+".yaml")
		content := fmt.Sprintf("kind: question\nschema_version: \"2.0.0\"\nid: %s\ntitle: %s\ndescription: Regression test question for lifecycle verification.\nquestion_text: Does this question advance cleanly through originated, open, answered, resolved, and deferred?\n", id, title)
		if err := fileutil.WriteFile(p, []byte(content), paths.FilePerm600); err != nil {
			t.Fatalf("write question yaml: %v", err)
		}
		return p
	}

	readStatus := func(id string) string {
		t.Helper()
		fs, err := storage.NewFileObjectStorage(root)
		if err != nil {
			t.Fatalf("open storage: %v", err)
		}
		defer func() { _ = fs.Shutdown(pkgctx.NewSystemContext()) }()
		got, err := fs.Read(storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext(), id)
		if err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		st, _ := got[objects.FieldKeyStatus].(string)
		return st
	}

	// 1. Forward lifecycle: originated -> open -> answered -> resolved
	q1ID := "QUE-TMP-LC-001"
	q1File := writeQuestionYAML(q1ID, "Lifecycle Promote Probe")
	if out, err := testEnv.CreateCLICommand("object", "create", "question", "--file", q1File, "--promote").CombinedOutput(); err != nil {
		t.Fatalf("create %s failed: %v, output=%s", q1ID, err, string(out))
	}
	if st := readStatus(q1ID); st != objects.ObjectStatusOriginated {
		t.Fatalf("expected %s status %q after create --promote, got %q", q1ID, objects.ObjectStatusOriginated, st)
	}

	for _, want := range []string{"open", "answered", "resolved"} {
		if out, err := testEnv.CreateCLICommand("object", "promote", q1ID).CombinedOutput(); err != nil {
			t.Fatalf("promote %s -> %s failed: %v, output=%s", q1ID, want, err, string(out))
		}
		if st := readStatus(q1ID); st != want {
			t.Fatalf("expected %s status %q after promote, got %q", q1ID, want, st)
		}
	}

	// 2. Lateral park directly from originated -> deferred
	q2ID := "QUE-TMP-LC-002"
	q2File := writeQuestionYAML(q2ID, "Lifecycle Park Probe")
	if out, err := testEnv.CreateCLICommand("object", "create", "question", "--file", q2File, "--promote").CombinedOutput(); err != nil {
		t.Fatalf("create %s failed: %v, output=%s", q2ID, err, string(out))
	}
	if st := readStatus(q2ID); st != objects.ObjectStatusOriginated {
		t.Fatalf("expected %s status %q after create --promote, got %q", q2ID, objects.ObjectStatusOriginated, st)
	}
	if out, err := testEnv.CreateCLICommand("object", "park", q2ID, "--to", "deferred").CombinedOutput(); err != nil {
		t.Fatalf("park %s -> deferred failed: %v, output=%s", q2ID, err, string(out))
	}
	if st := readStatus(q2ID); st != objects.ObjectStatusDeferred {
		t.Fatalf("expected %s status %q after park, got %q", q2ID, objects.ObjectStatusDeferred, st)
	}
}
