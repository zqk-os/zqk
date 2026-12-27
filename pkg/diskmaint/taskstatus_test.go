package diskmaint

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type fakeObjectReader map[string]map[string]any

func (f fakeObjectReader) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	return f[id], nil
}

func TestStorageTaskStatus_EndedOnlyForTerminalStatuses(t *testing.T) {
	store := fakeObjectReader{
		"ATK-done":   {objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: "implemented"},
		"ATK-busy":   {objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: "in_progress"},
		"ATK-nostat": {objects.FieldKeyKind: objects.KindAgentTask},
	}
	lookup := StorageTaskStatus(store, nil)
	if status, ended, err := lookup(t.Context(), "ATK-done"); err != nil || !ended || status != "implemented" {
		t.Fatalf("implemented: %s %v %v", status, ended, err)
	}
	if _, ended, err := lookup(t.Context(), "ATK-busy"); err != nil || ended {
		t.Fatalf("in_progress must not count as ended: %v %v", ended, err)
	}
	for _, id := range []string{"ATK-missing", "ATK-nostat"} {
		if _, ended, err := lookup(t.Context(), id); err == nil || ended {
			t.Fatalf("%s must be an error: %v %v", id, ended, err)
		}
	}
	if _, _, err := StorageTaskStatus(nil, nil)(t.Context(), "ATK-done"); err == nil {
		t.Fatal("nil store must be an error")
	}
}
