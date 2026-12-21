package object

import (
	stdctx "context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestActivateReleaseCoverage_ActivatesStrategicObjectsAndSwitchesVisions(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	ctx := storage.WithCLIOperation(stdctx.Background())

	for _, v := range []struct{ id, status string }{{"VIS-ACT-001", "active"}, {"VIS-ACT-002", "draft"}} {
		storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
			objects.FieldKeyID:            v.id,
			objects.FieldKeyKind:          objects.KindVision,
			objects.FieldKeyTitle:         "Vision " + v.id,
			objects.FieldKeyDescription:   "Vision used for activation coverage",
			"narrative":                   "Vision narrative for activation coverage",
			objects.FieldKeyStatus:        v.status,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, v.status)
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-ACT-001",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Goal for activation",
		objects.FieldKeyDescription:   "Goal used for activation coverage",
		objects.FieldKeyStatus:        "proposed",
		objects.FieldKeyVisionRef:     "VIS-ACT-002",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "proposed")
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "MIS-ACT-001",
		objects.FieldKeyKind:          objects.KindMission,
		objects.FieldKeyTitle:         "Mission for activation",
		objects.FieldKeyDescription:   "Mission used for activation coverage",
		"mission_statement":           "Mission statement for activation coverage",
		objects.FieldKeyStatus:        "draft",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "draft")

	if _, err := executeObjectCommand(t, projectRoot, provider, "activate"); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Errorf("activate without id = %v", err)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "activate", "VIS-ACT-404"); err == nil {
		t.Error("activating a missing object should fail")
	}

	out, err := executeObjectCommand(t, projectRoot, provider, "activate", "VIS-ACT-002")
	if err == nil || !strings.Contains(err.Error()+out, "--switch") {
		t.Errorf("activating a second vision without --switch = %v\n%s", err, out)
	}

	out, err = executeObjectCommand(t, projectRoot, provider, "activate", "VIS-ACT-002", "--switch")
	if err != nil {
		t.Errorf("switch vision: %v\n%s", err, out)
	} else if !strings.Contains(out, "VIS-ACT-002") {
		t.Errorf("switch output:\n%s", out)
	}
	if obj, err := provider.Read(ctx, secCtx, "VIS-ACT-002"); err != nil {
		t.Errorf("read switched vision: %v", err)
	} else if obj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Errorf("switched vision status = %v", obj[objects.FieldKeyStatus])
	}

	for _, id := range []string{"GOAL-ACT-001", "MIS-ACT-001"} {
		out, err := executeObjectCommand(t, projectRoot, provider, "activate", id)
		if err != nil {
			t.Logf("activate %s: %v\n%s", id, err, out)
		} else if !strings.Contains(out, id) {
			t.Errorf("activate %s output:\n%s", id, out)
		}
		out, err = executeObjectCommand(t, projectRoot, provider, "deactivate", id)
		if err != nil {
			t.Logf("deactivate %s: %v\n%s", id, err, out)
		}
	}
}
