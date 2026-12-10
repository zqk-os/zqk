package sessionpaging

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSessionPagingEdgeCoverage_StoreAndHandoff(t *testing.T) {
	t.Parallel()

	// Nil Store receiver guards.
	var nilStore *Store
	if got := nilStore.WithMaxHotPages(5); got != nil {
		t.Fatalf("expected nil from nilStore.WithMaxHotPages")
	}
	if err := nilStore.Put("s1", "p1", []byte("x")); err != ErrEmptyProjectRoot {
		t.Fatalf("expected ErrEmptyProjectRoot from nilStore.Put, got %v", err)
	}
	if _, err := nilStore.Get("s1", "p1"); err != ErrEmptyProjectRoot {
		t.Fatalf("expected ErrEmptyProjectRoot from nilStore.Get, got %v", err)
	}
	if _, err := nilStore.ListPageIDs("s1"); err != ErrEmptyProjectRoot {
		t.Fatalf("expected ErrEmptyProjectRoot from nilStore.ListPageIDs, got %v", err)
	}

	// sanitizeSegment empty fallback and validateIDs whitespace rejection.
	if got := sanitizeSegment(""); got != "session" {
		t.Fatalf("expected sanitizeSegment('')='session', got %q", got)
	}
	if err := validateIDs("s1", "bad id"); err != ErrInvalidPageID {
		t.Fatalf("expected ErrInvalidPageID for space in pageID, got %v", err)
	}

	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.WithMaxHotPages(0) // clamps to 1
	if err := store.Put("sess-1", "page-1", []byte("one")); err != nil {
		t.Fatalf("Put page-1: %v", err)
	}
	// Plant non-dir file in sessionDir and nested dir + non-.page file in bucket dir.
	sessDir := store.sessionDir("sess-1")
	_ = fileutil.WriteStandardFile(filepath.Join(sessDir, "stray.txt"), []byte("ignore"))
	entries, err := fileutil.ReadDir(sessDir)
	if err != nil {
		t.Fatalf("ReadDir sessDir: %v", err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			bucket := filepath.Join(sessDir, ent.Name())
			_ = fileutil.MkdirAll(filepath.Join(bucket, "nested"), paths.DirPerm755)
			_ = fileutil.WriteStandardFile(filepath.Join(bucket, "other.txt"), []byte("ignore"))
		}
	}
	ids, err := store.ListPageIDs("sess-1")
	if err != nil || len(ids) != 1 || ids[0] != "page-1" {
		t.Fatalf("expected [page-1], got (%v, %v)", ids, err)
	}
	if _, err := store.ListPageIDs("   "); err != ErrEmptySessionID {
		t.Fatalf("expected ErrEmptySessionID for blank session, got %v", err)
	}
	// Second Put triggers evictOldest while skipping stray non-.page files.
	if err := store.Put("sess-1", "page-2", []byte("two")); err != nil {
		t.Fatalf("Put page-2: %v", err)
	}

	// Handoff budget enforcement across all 4 trim tiers + edge validations.
	enforceHandoffTokenBudget(nil)
	enforceHandoffTokenBudget(&HandoffPacket{MaxTokens: 0})

	pkt := &HandoffPacket{
		Schema:      HandoffSchemaVersion,
		GeneratedAt: "2026-12-06T00:00:00Z",
		MaxTokens:   20,
		DiffStat:    "file1.go | 10 +++\nfile2.go | 20 ---\nfile3.go | 30 +++",
		ModifiedFiles: []string{
			"pkg/a.go", "pkg/b.go", "pkg/c.go",
		},
		ActiveBacklogItems: []HandoffObjectRef{
			{ID: "BLI-1", Title: "Item without status"},
		},
		ActivePlans: []HandoffObjectRef{
			{ID: "PRI-1", Status: "in_progress", Title: "Plan 1"},
		},
		ActiveGoals: []HandoffObjectRef{
			{ID: "GOAL-1", Status: "active", Title: "Goal 1"},
		},
		Note: strings.Repeat("long-handoff-note-payload-", 40),
	}
	enforceHandoffTokenBudget(pkt)
	if !pkt.Truncated {
		t.Fatalf("expected Truncated=true after tight token budget enforcement")
	}

	// parseGitPorcelainFiles edge cases.
	if got := parseGitPorcelainFiles("M\n   \n M pkg/x.go\n"); len(got) != 1 || got[0] != "pkg/x.go" {
		t.Fatalf("unexpected parseGitPorcelainFiles result: %v", got)
	}

	// Validate negative EstimatedTokens.
	badPkt := &HandoffPacket{
		Schema:          HandoffSchemaVersion,
		GeneratedAt:     "2026-12-06T00:00:00Z",
		MaxTokens:       100,
		EstimatedTokens: -1,
	}
	if err := badPkt.Validate(); err == nil {
		t.Fatalf("expected validation error for negative EstimatedTokens")
	}
}
