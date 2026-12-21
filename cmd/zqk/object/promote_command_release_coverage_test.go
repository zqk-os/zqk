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

func TestPromoteCommandReleaseCoverage_PreviewsAndAdvancesLifecycle(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)

	if err := provider.Create(storage.WithCLIOperation(stdctx.Background()), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-PROMO-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Draft promotion candidate",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}); err != nil {
		t.Fatalf("create draft: %v", err)
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-PROMO-002", "Planned promotion candidate"), objectStatusPlanned)

	before, err := provider.Read(stdctx.Background(), secCtx, "BLI-PROMO-001")
	if err != nil {
		t.Fatalf("read draft before dry run: %v", err)
	}
	initialStatus := before[objects.FieldKeyStatus]

	out, err := executeObjectCommand(t, projectRoot, provider, "promote", "BLI-PROMO-001", "BLI-PROMO-002", "--dry-run")
	if err != nil {
		t.Errorf("promote dry run: %v\n%s", err, out)
	}
	for _, id := range []string{"BLI-PROMO-001", "BLI-PROMO-002"} {
		if !strings.Contains(out, id) {
			t.Errorf("dry-run output missing %s:\n%s", id, out)
		}
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-PROMO-001")
	if err != nil {
		t.Fatalf("read draft: %v", err)
	}
	if obj[objects.FieldKeyStatus] != initialStatus {
		t.Errorf("dry run changed status from %v to %v", initialStatus, obj[objects.FieldKeyStatus])
	}

	out, err = executeObjectCommand(t, projectRoot, provider, "promote", "BLI-PROMO-002", "--dry-run", "--to", "complete", "--cascade", "--format", "json")
	if err != nil {
		t.Logf("targeted dry run: %v\n%s", err, out)
	}

	out, err = executeObjectCommand(t, projectRoot, provider, "promote", "BLI-PROMO-001")
	if err != nil {
		t.Errorf("promote draft: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Promoted BLI-PROMO-001 from 'conceptual' to 'originated'") {
		t.Errorf("promotion output:\n%s", out)
	}

	out, err = executeObjectCommand(t, projectRoot, provider, "promote", "BLI-PROMO-002", "--to", "originated")
	if err == nil {
		t.Errorf("promotion to an earlier status should fail:\n%s", out)
	}

	if _, err := executeObjectCommand(t, projectRoot, provider, "promote", "BLI-PROMO-404"); err == nil {
		t.Error("promoting a missing object should fail")
	}
}
