package system

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckJournalChainIntegrity_ReportsBrokenChain_GH3675(t *testing.T) {
	projectRoot := t.TempDir()
	if res := checkJournalChainIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 results when no streams exist, got %d", len(res))
	}

	kind := objects.KindChangeJournalEntry
	streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
	if err := fileutil.EnsureDir(streamDir); err != nil {
		t.Fatal(err)
	}
	seg := filepath.Join(streamDir, "2020-01-03_pid7_stream.json")
	writeSystemGH3675Segment(t, seg, kind, "CHA-OK-1")
	if res := checkJournalChainIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 results for a valid chain, got %+v", res)
	}

	raw, err := fileutil.ReadFile(seg)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(raw), "CHA-OK-1", "CHA-TAMPER", 1)
	if err := fileutil.WriteFile(seg, []byte(tampered), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	res := checkJournalChainIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != journalChainBrokenObjID {
		t.Fatalf("expected %s finding for a broken chain, got %+v", journalChainBrokenObjID, res)
	}
	if len(res[0].Issues) != 1 || res[0].Issues[0].Category != categoryIntegrity || res[0].Issues[0].Tier != 1 {
		t.Fatalf("expected tier-1 integrity issue, got %+v", res[0].Issues)
	}

	appended := appendJournalChainIntegrityResults(nil, projectRoot, nil)
	if len(appended) != 1 {
		t.Fatalf("expected append to surface the journal chain finding, got %+v", appended)
	}
}

func writeSystemGH3675Segment(t *testing.T, path, kind, id string) {
	t.Helper()
	rec := map[string]any{
		"id":        id,
		"kind":      kind,
		"message":   id,
		"signer":    "ACC-TEST",
		"prev_hash": storage.StreamChainGenesisHash,
	}
	hash, err := storage.ComputeStreamEntryHash(rec)
	if err != nil {
		t.Fatal(err)
	}
	rec["entry_hash"] = hash
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, append(line, '\n'), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
}
