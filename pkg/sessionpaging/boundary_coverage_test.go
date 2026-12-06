package sessionpaging

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHandoffPacket_BoundaryAndValidationCases(t *testing.T) {
	t.Parallel()

	if got := FormatHandoffMarkdown(nil); got != "" {
		t.Fatalf("FormatHandoffMarkdown(nil) = %q, want empty", got)
	}

	// Nil and non-positive budget are no-ops.
	enforceHandoffTokenBudget(nil)
	enforceHandoffTokenBudget(&HandoffPacket{MaxTokens: 0})

	// ParseHandoffPacketJSON error boundaries.
	if _, err := ParseHandoffPacketJSON([]byte("   ")); err == nil {
		t.Fatal("expected error for empty JSON")
	}
	if _, err := ParseHandoffPacketJSON([]byte("{invalid")); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
	if _, err := ParseHandoffPacketJSON([]byte(`{"schema":"wrong","generated_at":"2026-01-01T00:00:00Z","max_tokens":100}`)); err == nil {
		t.Fatal("expected error for unsupported schema")
	}

	// Validate error boundaries: blank GeneratedAt, non-positive MaxTokens, negative EstimatedTokens.
	if err := (&HandoffPacket{Schema: HandoffSchemaVersion, GeneratedAt: " ", MaxTokens: 10}).Validate(); err == nil {
		t.Fatal("expected error for blank GeneratedAt")
	}
	if err := (&HandoffPacket{Schema: HandoffSchemaVersion, GeneratedAt: "2026-01-01T00:00:00Z", MaxTokens: 0}).Validate(); err == nil {
		t.Fatal("expected error for non-positive MaxTokens")
	}
	if err := (&HandoffPacket{Schema: HandoffSchemaVersion, GeneratedAt: "2026-01-01T00:00:00Z", MaxTokens: 10, EstimatedTokens: -1}).Validate(); err == nil {
		t.Fatal("expected error for negative EstimatedTokens")
	}

	// BuildHandoffPacket with IncludeDiff on non-git dir + statusless refs + round-trip JSON.
	pkt, err := BuildHandoffPacket(HandoffOptions{
		ProjectRoot: t.TempDir(),
		MaxTokens:   2000,
		IncludeDiff: true,
		Note:        "handoff note",
		ActiveGoals: []HandoffObjectRef{{ID: "GOAL-1", Title: "No Status Goal"}},
		ActivePlans: []HandoffObjectRef{{ID: "PRI-1", Title: "Plan One", Status: "active"}},
		ActiveBacklogItems: []HandoffObjectRef{
			{ID: "BLI-1", Title: "Item One", Status: "planned"},
			{ID: "BLI-2", Title: "Item Two"},
		},
	})
	if err != nil {
		t.Fatalf("BuildHandoffPacket failed: %v", err)
	}
	md := FormatHandoffMarkdown(pkt)
	if !strings.Contains(md, "- `GOAL-1`: No Status Goal") {
		t.Fatalf("expected statusless object ref line in markdown, got:\n%s", md)
	}
	raw, err := MarshalHandoffPacketJSON(pkt)
	if err != nil {
		t.Fatalf("MarshalHandoffPacketJSON failed: %v", err)
	}
	parsed, err := ParseHandoffPacketJSON(raw)
	if err != nil || parsed.Schema != HandoffSchemaVersion {
		t.Fatalf("ParseHandoffPacketJSON round-trip failed: %+v err=%v", parsed, err)
	}

	// Tight budget trims ActiveBacklogItems, ActivePlans, ActiveGoals, and Note.
	tight := &HandoffPacket{
		Schema:             HandoffSchemaVersion,
		GeneratedAt:        "2026-01-01T00:00:00Z",
		MaxTokens:          5,
		ActiveBacklogItems: []HandoffObjectRef{{ID: "BLI-1", Title: "Long BLI title"}},
		ActivePlans:        []HandoffObjectRef{{ID: "PRI-1", Title: "Long Plan title"}},
		ActiveGoals:        []HandoffObjectRef{{ID: "GOAL-1", Title: "Long Goal title"}},
		Note:               strings.Repeat("x", 200),
	}
	enforceHandoffTokenBudget(tight)
	if !tight.Truncated || len(tight.ActiveBacklogItems) != 0 || len(tight.ActivePlans) != 0 || len(tight.ActiveGoals) != 0 {
		t.Fatalf("expected all ref slices trimmed under 5-token budget: %+v", tight)
	}

	// parseGitPorcelainFiles skips short/empty lines and parses valid paths.
	files := parseGitPorcelainFiles("?? \nM  pkg/a.go\nab\n A pkg/b.go\n")
	if len(files) != 2 || files[0] != "pkg/a.go" || files[1] != "pkg/b.go" {
		t.Fatalf("parseGitPorcelainFiles unexpected: %+v", files)
	}
}

func TestStore_BoundaryAndFilterCases(t *testing.T) {
	t.Parallel()

	var nilStore *Store
	if nilStore.WithMaxHotPages(5) != nil {
		t.Fatal("expected nil from nilStore.WithMaxHotPages")
	}

	if err := RefuseStudioModulePath("   "); err != nil {
		t.Fatalf("expected nil for blank module path, got %v", err)
	}
	if err := RefuseStudioModulePath("github.com/zqk-os/zqk/pkg/sessionpaging"); err != nil {
		t.Fatalf("expected nil for allowed module path, got %v", err)
	}
	if err := RefuseStudioModulePath("github.com/zqk-os/zqke/pkg/virtualcontext"); !errors.Is(err, ErrStudioPagingDep) {
		t.Fatalf("expected ErrStudioPagingDep, got %v", err)
	}

	if got := sanitizeSegment(""); got != "session" {
		t.Fatalf("sanitizeSegment(\"\") = %q, want session", got)
	}

	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.WithMaxHotPages(2)

	// Non-existent session returns nil, nil on ListPageIDs and evictOldest.
	if ids, err := store.ListPageIDs("fresh-sess"); err != nil || len(ids) != 0 {
		t.Fatalf("ListPageIDs fresh = (%+v, %v)", ids, err)
	}
	if err := store.evictOldest("fresh-sess"); err != nil {
		t.Fatalf("evictOldest fresh failed: %v", err)
	}

	if err := store.Put("s1", "p1", []byte("one")); err != nil {
		t.Fatalf("Put p1: %v", err)
	}
	// Plant a stray file at session root and a stray subdir + non-.page file in a bucket to cover skip branches.
	sessDir := store.sessionDir("s1")
	if err := fileutil.WriteFile(filepath.Join(sessDir, "stray.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write stray.txt: %v", err)
	}
	strayBucket := filepath.Join(sessDir, "zz")
	if err := fileutil.MkdirAll(filepath.Join(strayBucket, "nested_dir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested_dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(strayBucket, "ignore.tmp"), []byte("y"), paths.FilePerm644); err != nil {
		t.Fatalf("write ignore.tmp: %v", err)
	}

	ids, err := store.ListPageIDs("s1")
	if err != nil || len(ids) != 1 || ids[0] != "p1" {
		t.Fatalf("ListPageIDs with stray entries = (%+v, %v), want [p1]", ids, err)
	}
}
