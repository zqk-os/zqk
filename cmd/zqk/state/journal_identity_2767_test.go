package state

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestJournalIdentityStampingAndFiltering_2767(t *testing.T) {
	tmp := t.TempDir()
	streamDir := filepath.Join(tmp, paths.ProjectDataDir, paths.StreamsDir, "change_journal_entry")
	if err := fileutil.MkdirAll(streamDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	entries := []map[string]any{
		{
			"id":                "CHA-2767-001",
			"change_type":       "update",
			"object_ref":        "zqk_session:ZQK-101",
			"diff_summary":      "persona changed: PER-DEFAULT-DEV -> PER-DEFAULT-QA",
			"created_at":        now - 10,
			"created_by":        "ACC-AGENT-SEAT-1",
			"account_id":        "ACC-AGENT-SEAT-1",
			"roles":             []string{"ROL-AGENT-SEAT"},
			"persona_id":        "PER-DEFAULT-QA",
			"session_id":        "ZQK-101",
			"host_session_id":   "host-sess-101",
			"parent_session_id": "ZQK-001",
			"old_persona_id":    "PER-DEFAULT-DEV",
			"new_persona_id":    "PER-DEFAULT-QA",
		},
		{
			"id":                "CHA-2767-002",
			"change_type":       "update",
			"object_ref":        "zqk_session:ZQK-101",
			"diff_summary":      "persona changed: PER-DEFAULT-QA -> PER-DEFAULT-ARCH",
			"created_at":        now - 5,
			"created_by":        "ACC-AGENT-SEAT-1",
			"account_id":        "ACC-AGENT-SEAT-1",
			"roles":             []string{"ROL-AGENT-SEAT"},
			"persona_id":        "PER-DEFAULT-ARCH",
			"session_id":        "ZQK-101",
			"host_session_id":   "host-sess-101",
			"parent_session_id": "ZQK-001",
			"old_persona_id":    "PER-DEFAULT-QA",
			"new_persona_id":    "PER-DEFAULT-ARCH",
		},
		{
			"id":              "CHA-2767-003",
			"change_type":     "update",
			"object_ref":      "backlog_item:BLI-999",
			"diff_summary":    "updated title",
			"created_at":      now,
			"created_by":      "ACC-AGENT-SEAT-2",
			"account_id":      "ACC-AGENT-SEAT-2",
			"roles":           []string{"ROL-AGENT-SEAT"},
			"persona_id":      "PER-DEFAULT-PM",
			"session_id":      "ZQK-202",
			"host_session_id": "host-sess-202",
		},
	}

	var lines []byte
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, b...)
		lines = append(lines, '\n')
	}
	if err := fileutil.WriteSecureFile(filepath.Join(streamDir, "2026-12-11_stream.json"), lines); err != nil {
		t.Fatal(err)
	}

	all := readRecentJournalMutations(tmp, 100)
	if len(all) != 3 {
		t.Fatalf("expected 3 journal entries, got %d", len(all))
	}

	// Filter by account.
	byAcc := filterJournalMutations(all, "ACC-AGENT-SEAT-1", "", "", "", 20)
	if len(byAcc) != 2 {
		t.Fatalf("filter by account ACC-AGENT-SEAT-1: got %d, want 2", len(byAcc))
	}
	for _, m := range byAcc {
		if m.AccountID != "ACC-AGENT-SEAT-1" || m.SessionID != "ZQK-101" || m.HostSessionID != "host-sess-101" || m.ParentSessionID != "ZQK-001" {
			t.Errorf("unexpected identity fields on entry %s: %+v", m.ID, m)
		}
	}

	// Filter by persona.
	byPer := filterJournalMutations(all, "", "PER-DEFAULT-ARCH", "", "", 20)
	if len(byPer) != 1 || byPer[0].OldPersonaID != "PER-DEFAULT-QA" || byPer[0].NewPersonaID != "PER-DEFAULT-ARCH" {
		t.Fatalf("filter by persona PER-DEFAULT-ARCH: got %+v", byPer)
	}

	// Filter by session & host-session.
	byHost := filterJournalMutations(all, "", "", "ZQK-202", "host-sess-202", 20)
	if len(byHost) != 1 || byHost[0].AccountID != "ACC-AGENT-SEAT-2" {
		t.Fatalf("filter by session+host-session: got %+v", byHost)
	}

	// Ensure JSON serialization includes full identity record fields.
	rawJSON, err := json.Marshal(byAcc[0])
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for _, field := range []string{"account_id", "roles", "persona_id", "session_id", "host_session_id", "parent_session_id"} {
		if _, ok := decoded[field]; !ok {
			t.Errorf("expected field %q in JSON journal mutation: %s", field, string(rawJSON))
		}
	}
}
