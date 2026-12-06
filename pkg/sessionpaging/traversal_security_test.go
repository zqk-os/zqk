package sessionpaging

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
)

func TestSanitizeSegment_BlocksDotAndDotDotTraversal(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", ".", ".."} {
		got := sanitizeSegment(bad)
		if got == "." || got == ".." || got == "" {
			t.Fatalf("sanitizeSegment(%q) returned unsafe segment %q", bad, got)
		}
	}

	root := t.TempDir()
	hot, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := hot.Put("..", "p1", []byte("payload")); err != nil {
		t.Fatalf("hot.Put with .. sessionID: %v", err)
	}
	hotDir := hot.sessionDir("..")
	pagesRoot := filepath.Join(paths.StateDirPath(root), PagesSubdir)
	rel, err := filepath.Rel(pagesRoot, hotDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("sessionDir(..) escaped %s: got %s (rel=%q, err=%v)", pagesRoot, hotDir, rel, err)
	}

	cold, err := NewColdStore(root)
	if err != nil {
		t.Fatalf("NewColdStore: %v", err)
	}
	if err := cold.Put("..", "ep1", []byte("cold-payload")); err != nil {
		t.Fatalf("cold.Put with .. sessionID: %v", err)
	}
	epPath, err := cold.episodePath("..", "ep1")
	if err != nil {
		t.Fatalf("cold.episodePath: %v", err)
	}
	coldRoot := filepath.Join(paths.StateDirPath(root), ColdSubdir)
	coldRel, err := filepath.Rel(coldRoot, epPath)
	if err != nil || coldRel == ".." || strings.HasPrefix(coldRel, ".."+string(filepath.Separator)) {
		t.Fatalf("episodePath(..) escaped %s: got %s (rel=%q, err=%v)", coldRoot, epPath, coldRel, err)
	}

	// Null bytes in page/episode IDs must be rejected.
	if err := hot.Put("sess-1", "bad\x00id", []byte("x")); err != ErrInvalidPageID {
		t.Fatalf("expected ErrInvalidPageID for null byte, got %v", err)
	}
	if err := cold.Put("sess-1", "bad\x00ep", []byte("x")); err != ErrInvalidEpisodeID {
		t.Fatalf("expected ErrInvalidEpisodeID for null byte, got %v", err)
	}
}
