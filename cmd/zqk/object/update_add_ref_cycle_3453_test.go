package object

import (
	stdctx "context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestObjectUpdateAddRef_RejectsCyclesAndSelfRef_Issue3453(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	bliA := plannedBLI("BLI-3453-A", "BLI A", map[string]any{objects.FieldKeyRelatedObjectRefs: []string{}})
	bliB := plannedBLI("BLI-3453-B", "BLI B", map[string]any{objects.FieldKeyRelatedObjectRefs: []string{}})
	bliC := plannedBLI("BLI-3453-C", "BLI C", map[string]any{objects.FieldKeyRelatedObjectRefs: []string{}})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliA, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliB, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, bliC, objectStatusPlanned)

	// 1. Establish A -> B via object ref add.
	if out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-3453-A", "BLI-3453-B", "--field", "related_object_refs"); err != nil {
		t.Fatalf("ref add A -> B failed: %v\noutput: %s", err, out)
	}

	// 2. Reverse link B -> A via object update --add-ref must fail with bidirectional cycle error and leave B unchanged.
	_, errBidi := executeObjectCommand(t, tempDir, provider, "update", "BLI-3453-B", "--add-ref", "related_object_refs=BLI-3453-A")
	if errBidi == nil || !strings.Contains(errBidi.Error(), "bidirectional cycle prohibited") {
		t.Fatalf("expected bidirectional cycle error from update --add-ref B -> A, got: %v", errBidi)
	}
	bAfter, readErr := provider.Read(stdctx.Background(), secCtx, "BLI-3453-B")
	if readErr != nil {
		t.Fatalf("read BLI-3453-B: %v", readErr)
	}
	if refs := getRefSlice(bAfter, nil, objects.FieldKeyRelatedObjectRefs); len(refs) != 0 {
		t.Fatalf("expected BLI-3453-B related_object_refs unchanged, got %v", refs)
	}

	// 3. Transitive cycle: A -> B -> C, then update C --add-ref related_object_refs=A must fail.
	if out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", "BLI-3453-B", "BLI-3453-C", "--field", "related_object_refs"); err != nil {
		t.Fatalf("ref add B -> C failed: %v\noutput: %s", err, out)
	}
	_, errTrans := executeObjectCommand(t, tempDir, provider, "update", "BLI-3453-C", "--add-ref", "related_object_refs=BLI-3453-A")
	if errTrans == nil || !strings.Contains(errTrans.Error(), "cycle detected") {
		t.Fatalf("expected transitive cycle error from update --add-ref C -> A, got: %v", errTrans)
	}

	// 4. Self-reference via update --add-ref must fail.
	_, errSelf := executeObjectCommand(t, tempDir, provider, "update", "BLI-3453-A", "--add-ref", "related_object_refs=BLI-3453-A")
	if errSelf == nil || !strings.Contains(errSelf.Error(), "cannot reference self") {
		t.Fatalf("expected self-reference error from update --add-ref A -> A, got: %v", errSelf)
	}
}
