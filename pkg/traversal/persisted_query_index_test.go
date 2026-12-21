package traversal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type countingQueryIndexSource struct {
	objects map[string][]map[string]any
	lists   map[string]int
	fail    map[string]error
}

func (s *countingQueryIndexSource) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	s.lists[filter.Kind]++
	if err := s.fail[filter.Kind]; err != nil {
		return nil, err
	}
	return &storage.QueryResult{Objects: s.objects[filter.Kind]}, nil
}

func writeKindObject(t *testing.T, root, dir, id, content string) string {
	t.Helper()
	path := filepath.Join(root, ".zqk", "process", dir)
	if err := fileutil.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	file := filepath.Join(path, id+".yaml")
	if err := fileutil.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return file
}

func touchLater(t *testing.T, file string, offset time.Duration) {
	t.Helper()
	when := time.Now().Add(offset)
	if err := fileutil.Chtimes(file, when, when); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
}

func persistedRequest(root string, source *countingQueryIndexSource, kinds []string) PersistedQueryIndexRequest {
	return PersistedQueryIndexRequest{
		ProjectRoot: root,
		Source:      source,
		Context:     context.Background(),
		Security:    pkgctx.NewSystemSecurityContext(),
		Storage:     pkgctx.NewStorageContext(),
		AllKinds:    kinds,
		Kinds:       kinds,
	}
}

func nodeTitle(t *testing.T, idx *GraphIndex, id string) string {
	t.Helper()
	node, ok := idx.GetNode(id)
	if !ok {
		t.Fatalf("node %s missing from index", id)
	}
	title, _ := node["title"].(string)
	return title
}

func TestPersistedQueryIndexReusesSavedIndex(t *testing.T) {
	root := t.TempDir()
	writeKindObject(t, root, "backlog_items", "BLI-1", "id: BLI-1\n")
	source := &countingQueryIndexSource{
		objects: map[string][]map[string]any{
			"backlog_item": {{"id": "BLI-1", "title": "first", "requirement_refs": []any{"REQ-1"}}},
		},
		lists: map[string]int{},
	}
	req := persistedRequest(root, source, []string{"backlog_item"})

	first := LoadPersistedQueryIndex(req)
	second := LoadPersistedQueryIndex(req)

	if source.lists["backlog_item"] != 1 {
		t.Fatalf("backlog_item listed %d times; want 1 because the second load reuses the saved index", source.lists["backlog_item"])
	}
	if nodeTitle(t, second, "BLI-1") != nodeTitle(t, first, "BLI-1") {
		t.Fatalf("reused index differs from the built index")
	}
	snap := second.Snapshot()
	found := false
	for _, edge := range snap.Edges {
		if edge.Source == "BLI-1" && edge.Target == "REQ-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reused index lost relationship edges: %+v", snap.Edges)
	}
}

func TestPersistedQueryIndexRefreshesChangedKind(t *testing.T) {
	root := t.TempDir()
	backlog := writeKindObject(t, root, "backlog_items", "BLI-1", "id: BLI-1\n")
	writeKindObject(t, root, "requirements", "REQ-1", "id: REQ-1\n")
	source := &countingQueryIndexSource{
		objects: map[string][]map[string]any{
			"backlog_item": {{"id": "BLI-1", "title": "before"}},
			"requirement":  {{"id": "REQ-1", "title": "requirement"}},
		},
		lists: map[string]int{},
	}
	req := persistedRequest(root, source, []string{"backlog_item", "requirement"})
	LoadPersistedQueryIndex(req)

	source.objects["backlog_item"] = []map[string]any{
		{"id": "BLI-1", "title": "after"},
		{"id": "BLI-2", "title": "created"},
	}
	if err := fileutil.WriteFile(backlog, []byte("id: BLI-1\ntitle: after\n"), 0o644); err != nil {
		t.Fatalf("update: %v", err)
	}
	writeKindObject(t, root, "backlog_items", "BLI-2", "id: BLI-2\n")
	touchLater(t, backlog, 2*time.Second)

	updated := LoadPersistedQueryIndex(req)
	if got := nodeTitle(t, updated, "BLI-1"); got != "after" {
		t.Fatalf("updated object title = %q; want after", got)
	}
	if got := nodeTitle(t, updated, "BLI-2"); got != "created" {
		t.Fatalf("created object title = %q; want created", got)
	}
	if source.lists["requirement"] != 1 {
		t.Fatalf("unchanged requirement kind listed %d times; want 1", source.lists["requirement"])
	}

	source.objects["backlog_item"] = []map[string]any{{"id": "BLI-2", "title": "created"}}
	if err := fileutil.Remove(backlog); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deleted := LoadPersistedQueryIndex(req)
	if _, ok := deleted.GetNode("BLI-1"); ok {
		t.Fatalf("deleted object BLI-1 is still in the index")
	}
	if got := nodeTitle(t, deleted, "REQ-1"); got != "requirement" {
		t.Fatalf("requirement title = %q; want requirement", got)
	}
}

func TestPersistedQueryIndexIgnoresChangesToOtherKinds(t *testing.T) {
	root := t.TempDir()
	writeKindObject(t, root, "backlog_items", "BLI-1", "id: BLI-1\n")
	audit := writeKindObject(t, root, "audit", "AUD-1", "id: AUD-1\n")
	source := &countingQueryIndexSource{
		objects: map[string][]map[string]any{"backlog_item": {{"id": "BLI-1", "title": "first"}}},
		lists:   map[string]int{},
	}
	req := persistedRequest(root, source, []string{"backlog_item"})
	LoadPersistedQueryIndex(req)

	if err := fileutil.WriteFile(audit, []byte("id: AUD-1\nchanged: true\n"), 0o644); err != nil {
		t.Fatalf("update: %v", err)
	}
	touchLater(t, audit, 2*time.Second)
	LoadPersistedQueryIndex(req)

	if source.lists["backlog_item"] != 1 {
		t.Fatalf("backlog_item listed %d times after another kind changed; want 1", source.lists["backlog_item"])
	}
}

func TestPersistedQueryIndexRebuildsInvalidFile(t *testing.T) {
	root := t.TempDir()
	writeKindObject(t, root, "backlog_items", "BLI-1", "id: BLI-1\n")
	source := &countingQueryIndexSource{
		objects: map[string][]map[string]any{"backlog_item": {{"id": "BLI-1", "title": "first"}}},
		lists:   map[string]int{},
	}
	req := persistedRequest(root, source, []string{"backlog_item"})
	LoadPersistedQueryIndex(req)

	entries, err := fileutil.ReadDir(queryIndexCacheDir(root))
	if err != nil || len(entries) == 0 {
		t.Fatalf("saved index missing: %v", err)
	}
	path := filepath.Join(queryIndexCacheDir(root), entries[0].Name())
	if err := fileutil.WriteFile(path, []byte("corrupt saved index"), 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	rebuilt := LoadPersistedQueryIndex(req)
	if source.lists["backlog_item"] != 2 {
		t.Fatalf("backlog_item listed %d times; want 2 after the saved index became invalid", source.lists["backlog_item"])
	}
	if got := nodeTitle(t, rebuilt, "BLI-1"); got != "first" {
		t.Fatalf("rebuilt title = %q; want first", got)
	}
}

func TestPersistedQueryIndexSeparatesSecurityScopes(t *testing.T) {
	root := t.TempDir()
	writeKindObject(t, root, "backlog_items", "BLI-1", "id: BLI-1\n")
	source := &countingQueryIndexSource{
		objects: map[string][]map[string]any{"backlog_item": {{"id": "BLI-1", "title": "first"}}},
		lists:   map[string]int{},
		fail:    map[string]error{},
	}
	req := persistedRequest(root, source, []string{"backlog_item"})
	LoadPersistedQueryIndex(req)

	other := req
	other.Security = &pkgctx.SecurityContext{AccountID: "restricted", Roles: []string{"reader"}}
	source.fail["backlog_item"] = storage.ErrPermissionDenied
	denied := LoadPersistedQueryIndex(other)
	if _, ok := denied.GetNode("BLI-1"); ok {
		t.Fatalf("a different security scope reused objects that its storage refused to list")
	}
	if !errors.Is(source.fail["backlog_item"], storage.ErrPermissionDenied) {
		t.Fatal("unexpected failure state")
	}
}
