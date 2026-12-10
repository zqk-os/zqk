package agentidle

import (
	"path/filepath"
	"testing"
)

func TestRecordCVSSnapshot_GuardsNilStoreAndFlagInjection(t *testing.T) {
	if err := RecordCVSSnapshot(nil, "CVS-123"); err == nil {
		t.Fatal("expected error for nil FileStore")
	}

	store, err := NewFileStore(filepath.Join(t.TempDir(), "idle.json"))
	if err != nil {
		t.Fatalf("NewFileStore failed: %v", err)
	}
	invalidIDs := []string{
		"",
		"   ",
		"--help",
		"-f",
		"CVS-123 --field x=y",
		"CVS-123\n--help",
		"CVS-123\x00",
	}
	for _, id := range invalidIDs {
		if err := RecordCVSSnapshot(store, id); err == nil {
			t.Errorf("expected RecordCVSSnapshot to reject invalid cvsID %q", id)
		}
	}
}
