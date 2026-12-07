package inbox_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/hive/inbox"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPersistentInbox_Replay(t *testing.T) {
	tempDir, err := fileutil.MkdirTemp("", "inbox-test-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer fileutil.RemoveAll(tempDir)

	ibx, err := inbox.NewPersistentInbox(tempDir)
	if err != nil {
		t.Fatalf("Failed to create persistent inbox: %v", err)
	}

	env1 := inbox.TDEEnvelope{
		ID:      "env-1",
		AgentID: "agent-x",
		Intent:  "Delete log files",
	}
	env2 := inbox.TDEEnvelope{
		ID:      "env-2",
		AgentID: "agent-y",
		Intent:  "Format disk",
	}

	_ = ibx.Submit(env1)
	_ = ibx.Submit(env2)
	_ = ibx.Approve("env-1")
	_ = ibx.Reject("env-2", "Too dangerous")

	_ = ibx.Close()

	// Re-open and verify replay
	ibx2, err := inbox.NewPersistentInbox(tempDir)
	if err != nil {
		t.Fatalf("Failed to reopen persistent inbox: %v", err)
	}
	defer ibx2.Close()

	// Verify env-1 is approved
	fetched1, _ := ibx2.Get("env-1")
	if fetched1.Status != inbox.StatusApproved {
		t.Errorf("Expected env-1 to be approved, got %s", fetched1.Status)
	}

	// Verify env-2 is rejected
	fetched2, _ := ibx2.Get("env-2")
	if fetched2.Status != inbox.StatusRejected {
		t.Errorf("Expected env-2 to be rejected, got %s", fetched2.Status)
	}
	if fetched2.RejectReason != "Too dangerous" {
		t.Errorf("Expected reject reason 'Too dangerous', got '%s'", fetched2.RejectReason)
	}

	// Verify pending count is 0
	if len(ibx2.ListPending()) != 0 {
		t.Errorf("Expected 0 pending envelopes")
	}
}

func TestPersistentInbox_Errors(t *testing.T) {
	// Test failure to create dir
	_, err := inbox.NewPersistentInbox("/root/forbidden-dir-test-xyz")
	if err == nil {
		t.Errorf("Expected error creating persistent inbox in forbidden dir")
	}
}

func TestPersistentInbox_ReplayLargeEnvelopeOver64KiBAndCorruptLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	ibx, err := inbox.NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("NewPersistentInbox: %v", err)
	}

	largeIntent := strings.Repeat("A", 80*1024)
	if err := ibx.Submit(inbox.TDEEnvelope{
		ID:      "env-large",
		AgentID: "agent-1",
		Intent:  largeIntent,
	}); err != nil {
		t.Fatalf("Submit large: %v", err)
	}
	if err := ibx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Inject a malformed line into the WAL, then reopen and submit/approve a follow-on envelope
	walPath := filepath.Join(dir, "inbox_tde.jsonl")
	existing, err := fileutil.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile WAL: %v", err)
	}
	if err := fileutil.WriteFile(walPath, append(existing, []byte("{corrupt-json\n")...), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile WAL: %v", err)
	}

	ibx2, err := inbox.NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("Reopen after large + corrupt line: %v", err)
	}
	if err := ibx2.Submit(inbox.TDEEnvelope{ID: "env-after", AgentID: "agent-2", Intent: "after large"}); err != nil {
		t.Fatalf("Submit after: %v", err)
	}
	if err := ibx2.Approve("env-after"); err != nil {
		t.Fatalf("Approve after: %v", err)
	}
	_ = ibx2.Close()

	// Final reopen must recover both >64KiB envelope and subsequent approved envelope
	ibx3, err := inbox.NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("Final reopen: %v", err)
	}
	defer ibx3.Close()

	gotLarge, err := ibx3.Get("env-large")
	if err != nil || len(gotLarge.Intent) != len(largeIntent) {
		t.Fatalf("expected large envelope replayed intact (len=%d), got err=%v len=%d", len(largeIntent), err, len(gotLarge.Intent))
	}
	gotAfter, err := ibx3.Get("env-after")
	if err != nil || gotAfter.Status != inbox.StatusApproved {
		t.Fatalf("expected env-after approved after >64KiB line, got err=%v status=%s", err, gotAfter.Status)
	}
}
