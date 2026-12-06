package audit

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuditStreamNilGuardsAndWALPermissions(t *testing.T) {
	var nilStream *AuditStream
	ch := nilStream.Subscribe(context.Background())
	if _, ok := <-ch; ok {
		t.Fatalf("expected closed channel from nil AuditStream.Subscribe")
	}
	nilStream.Publish(context.Background(), AuditRecord{ID: "noop"})

	root := t.TempDir()
	s := NewAuditStream(root)
	s.Publish(context.Background(), AuditRecord{ID: "rec-1", Action: "test", Target: "OBJ-1"})

	walPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "audit", "wal.jsonl")
	info, err := fileutil.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal.jsonl: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("expected wal.jsonl perm %#o, got %#o", paths.FilePerm600, perm)
	}
}
