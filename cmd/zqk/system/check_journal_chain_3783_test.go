package system

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckJournalChainIntegrity_PassesAfterAuditedCheckpoint_GH3783(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.system.unit",
	})
	projectRoot := proj.Root
	storage.BuildPathAliasCacheForProject(projectRoot)

	kind := objects.KindChangeJournalEntry
	streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
	if err := fileutil.EnsureDir(streamDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir)); err != nil {
		t.Fatal(err)
	}

	daily := filepath.Join(streamDir, "2025-12-01_stream.json")
	writeSystemBrokenDailyGH3783(t, daily, kind, []string{storage.StreamChainGenesisHash, strings.Repeat("e", 64)})

	res := checkJournalChainIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != journalChainBrokenObjID {
		t.Fatalf("expected %s finding before acknowledgement, got %+v", journalChainBrokenObjID, res)
	}

	ackRes, err := storage.AcknowledgeStreamChainBreaks(context.Background(), pkgctx.NewSystemSecurityContext(), storage.StreamChainAcknowledgeOptions{
		ProjectRoot: projectRoot,
		StreamKinds: journalChainStreamKinds,
		Reason:      "pre-0.15.6 consolidated stream break",
	})
	if err != nil {
		t.Fatalf("AcknowledgeStreamChainBreaks failed: %v", err)
	}
	if ackRes.CheckpointsCreated != 1 {
		t.Fatalf("expected 1 checkpoint created, got %d", ackRes.CheckpointsCreated)
	}

	if res = checkJournalChainIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 findings after audited checkpoint, got %+v", res)
	}

	// Subsequent break after checkpoint must re-trigger the Layer 0 blocker.
	writeSystemBrokenDailyGH3783(t, daily, kind, []string{
		storage.StreamChainGenesisHash,
		strings.Repeat("e", 64),
		strings.Repeat("f", 64),
	})
	if res = checkJournalChainIntegrity(projectRoot); len(res) != 1 || res[0].ObjectID != journalChainBrokenObjID {
		t.Fatalf("expected %s finding for post-checkpoint break, got %+v", journalChainBrokenObjID, res)
	}
}

func writeSystemBrokenDailyGH3783(t *testing.T, path, kind string, prevHashes []string) {
	t.Helper()
	var payload []byte
	for i, prev := range prevHashes {
		rec := map[string]any{
			"id":        "CHA-SYS-" + string(rune('1'+i)),
			"kind":      kind,
			"message":   "msg",
			"signer":    "ACC-TEST",
			"prev_hash": prev,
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
		payload = append(payload, line...)
		payload = append(payload, '\n')
	}
	if err := fileutil.WriteFile(path, payload, paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
}
