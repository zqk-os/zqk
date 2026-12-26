package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeLiveObjectFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCollectLiveReverseReferenceObjectIDs_IncludesProcessDraftAndStreamObjects(t *testing.T) {
	root := t.TempDir()
	processDir := filepath.Join(root, paths.ProjectDataDir, "process")
	writeLiveObjectFixture(t, filepath.Join(processDir, "backlog", "BLI-LIVE-001.yaml"), "id: BLI-LIVE-001\nkind: backlog_item\ntitle: Live\n")
	writeLiveObjectFixture(t, filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir, "requirement", "REQ-DRAFT-001.yaml"), "id: REQ-DRAFT-001\nkind: requirement\ntitle: Draft\n")

	streamDir := filepath.Join(root, paths.ProjectDataDir, "streams", "audit_event")
	writeLiveObjectFixture(t, filepath.Join(streamDir, "array.json"), `[{"id":"AUD-ARRAY-001"},{"id":"AUD-ARRAY-002"}]`)
	writeLiveObjectFixture(t, filepath.Join(streamDir, "lines.json"), "{\"id\":\"AUD-LINE-001\"}\n\n{\"id\":\"AUD-LINE-002\"}\nnot-json\n")
	writeLiveObjectFixture(t, filepath.Join(streamDir, "ignored.txt"), `{"id":"AUD-IGNORED-001"}`)
	writeLiveObjectFixture(t, filepath.Join(root, paths.ProjectDataDir, "streams", "loose.json"), `{"id":"AUD-LOOSE-001"}`)

	live := collectLiveReverseReferenceObjectIDs(root, processDir)
	for _, id := range []string{"BLI-LIVE-001", "REQ-DRAFT-001", "AUD-ARRAY-001", "AUD-ARRAY-002", "AUD-LINE-001", "AUD-LINE-002"} {
		if _, ok := live[id]; !ok {
			t.Errorf("live set missing %s: %v", id, live)
		}
	}
	for _, id := range []string{"AUD-IGNORED-001", "AUD-LOOSE-001"} {
		if _, ok := live[id]; ok {
			t.Errorf("live set unexpectedly contains %s", id)
		}
	}

	withoutRoot := collectLiveReverseReferenceObjectIDs("", processDir)
	if _, ok := withoutRoot["BLI-LIVE-001"]; !ok {
		t.Error("process objects should be collected when project root is empty")
	}
	if _, ok := withoutRoot["REQ-DRAFT-001"]; ok {
		t.Error("draft objects should not be collected when project root is empty")
	}

	missing := collectLiveReverseReferenceObjectIDs(t.TempDir(), filepath.Join(t.TempDir(), "missing"))
	if len(missing) != 0 {
		t.Errorf("missing directories should produce an empty live set, got %v", missing)
	}
}

func TestPruneReverseReferenceEntriesForMissingObjects_RemovesDeletedObjects(t *testing.T) {
	live := map[string]struct{}{
		"BLI-LIVE-001": {},
		"REQ-LIVE-001": {},
	}
	reverse := map[string][]string{
		"BLI-LIVE-001":    {"REQ-LIVE-001", "BLI-DELETED-001"},
		"BLI-DELETED-002": {"REQ-LIVE-001"},
		"REQ-LIVE-001":    {"BLI-DELETED-003"},
		"external label":  {"BLI-LIVE-001"},
	}
	forward := map[string][]string{
		"REQ-LIVE-001":    {"BLI-LIVE-001", "BLI-DELETED-001"},
		"BLI-DELETED-004": {"BLI-LIVE-001"},
		"BLI-LIVE-001":    {"BLI-DELETED-005"},
	}

	pruneReverseReferenceEntriesForMissingObjects(reverse, forward, live)

	if deps, ok := reverse["BLI-LIVE-001"]; !ok || len(deps) != 1 || deps[0] != "REQ-LIVE-001" {
		t.Errorf("reverse entry for live object = %v, present=%v", deps, ok)
	}
	if _, ok := reverse["BLI-DELETED-002"]; ok {
		t.Error("reverse key for deleted object was retained")
	}
	if _, ok := reverse["REQ-LIVE-001"]; ok {
		t.Error("reverse key whose dependents were all deleted was retained")
	}
	if _, ok := reverse["external label"]; !ok {
		t.Error("values that are not kernel object IDs should be retained")
	}

	if refs, ok := forward["REQ-LIVE-001"]; !ok || len(refs) != 1 || refs[0] != "BLI-LIVE-001" {
		t.Errorf("forward entry for live object = %v, present=%v", refs, ok)
	}
	if _, ok := forward["BLI-DELETED-004"]; ok {
		t.Error("forward key for deleted object was retained")
	}
	if _, ok := forward["BLI-LIVE-001"]; ok {
		t.Error("forward key whose references were all deleted was retained")
	}

	if reverseReferenceIDMissing("", live) {
		t.Error("empty id must not be treated as missing")
	}
	if reverseReferenceIDMissing("BLI-LIVE-001", live) {
		t.Error("live id must not be treated as missing")
	}
	if !reverseReferenceIDMissing("BLI-DELETED-009", live) {
		t.Error("deleted backlog item should be treated as missing")
	}
}
