package sessionpaging

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
)

func TestSanitizeSegment_BlocksDotDotTraversal(t *testing.T) {
	for _, input := range []string{"", ".", ".."} {
		got := sanitizeSegment(input)
		if got != "session" {
			t.Fatalf("sanitizeSegment(%q) = %q, want %q", input, got, "session")
		}
	}

	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	pagesRoot := filepath.Join(paths.StateDirPath(root), PagesSubdir)
	dir := store.sessionDir("..")
	if !strings.HasPrefix(dir, pagesRoot+string(filepath.Separator)) {
		t.Fatalf("sessionDir(\"..\") escaped PagesSubdir: got %q, want prefix %q", dir, pagesRoot)
	}

	cold, err := NewColdStore(root)
	if err != nil {
		t.Fatalf("NewColdStore: %v", err)
	}
	coldRoot := filepath.Join(paths.StateDirPath(root), ColdSubdir)
	epPath, err := cold.episodePath("..", "ep1")
	if err != nil {
		t.Fatalf("episodePath: %v", err)
	}
	if !strings.HasPrefix(epPath, coldRoot+string(filepath.Separator)) {
		t.Fatalf("episodePath(\"..\") escaped ColdSubdir: got %q, want prefix %q", epPath, coldRoot)
	}
}

func TestStoreAndColdStore_ZeroValueAndControlCharGuards(t *testing.T) {
	zeroStore := &Store{}
	if err := zeroStore.Put("s1", "p1", []byte("x")); err != ErrEmptyProjectRoot {
		t.Fatalf("zero Store.Put = %v, want ErrEmptyProjectRoot", err)
	}
	if _, err := zeroStore.Get("s1", "p1"); err != ErrEmptyProjectRoot {
		t.Fatalf("zero Store.Get = %v, want ErrEmptyProjectRoot", err)
	}
	if _, err := zeroStore.ListPageIDs("s1"); err != ErrEmptyProjectRoot {
		t.Fatalf("zero Store.ListPageIDs = %v, want ErrEmptyProjectRoot", err)
	}

	zeroCold := &ColdStore{}
	if err := zeroCold.Put("s1", "e1", []byte("x")); err != ErrEmptyProjectRoot {
		t.Fatalf("zero ColdStore.Put = %v, want ErrEmptyProjectRoot", err)
	}
	if _, err := zeroCold.Recall("s1", "e1"); err != ErrEmptyProjectRoot {
		t.Fatalf("zero ColdStore.Recall = %v, want ErrEmptyProjectRoot", err)
	}

	// Store with projectRoot set but maxHotPages=0 must not evict its own freshly written page.
	root := t.TempDir()
	unconfiguredMax := &Store{projectRoot: root}
	if err := unconfiguredMax.Put(" s1 ", " p1 ", []byte("hello")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := unconfiguredMax.Get("s1", "p1")
	if err != nil {
		t.Fatalf("Get after Put with maxHotPages=0: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("Get = %q, want hello", string(got))
	}

	if err := unconfiguredMax.Put("s1", "bad\x00id", []byte("x")); err != ErrInvalidPageID {
		t.Fatalf("Put with NUL byte = %v, want ErrInvalidPageID", err)
	}
	cold, _ := NewColdStore(root)
	if err := cold.Put("s1", "bad\x00id", []byte("x")); err != ErrInvalidEpisodeID {
		t.Fatalf("ColdStore.Put with NUL byte = %v, want ErrInvalidEpisodeID", err)
	}
}
