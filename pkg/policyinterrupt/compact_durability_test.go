package policyinterrupt

import (
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCompactAckWAL_ClosesBeforeRenamePreserves0600AndLeavesNoTemp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if err := AppendAck(root, AckRecord{
		Profile:   "policy",
		DedupeKey: "dup-1",
		AckedBy:   "agent-a",
		Reason:    "first",
	}); err != nil {
		t.Fatalf("AppendAck 1: %v", err)
	}
	if err := AppendAck(root, AckRecord{
		Profile:   "policy",
		DedupeKey: "dup-1",
		AckedBy:   "agent-b",
		Reason:    "latest",
	}); err != nil {
		t.Fatalf("AppendAck 2: %v", err)
	}
	if err := AppendAck(root, AckRecord{
		Profile:          "policy",
		DedupeKey:        "expired-1",
		AckedBy:          "agent-c",
		ExpiresAtRFC3339: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("AppendAck expired: %v", err)
	}

	if err := CompactAckWAL(root); err != nil {
		t.Fatalf("CompactAckWAL: %v", err)
	}

	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, policyInterruptAckWALFileName)
	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(walPath)
		if err != nil {
			t.Fatalf("Stat ack WAL: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected compacted ack WAL mode 0600, got %#o", got)
		}
	}
	if _, err := fileutil.Stat(walPath + tmpFileSuffix); !fileutil.IsNotExist(err) {
		t.Fatalf("expected no temp file after CompactAckWAL, stat err=%v", err)
	}

	acks, err := LoadAcksIncremental(root)
	if err != nil {
		t.Fatalf("LoadAcksIncremental: %v", err)
	}
	if len(acks) != 1 {
		t.Fatalf("expected 1 live ack after compaction, got %d", len(acks))
	}
	state, ok := acks[ackKey("policy", "dup-1")]
	if !ok || state.AckedBy != "agent-b" {
		t.Fatalf("expected latest ack from agent-b, got %+v (ok=%v)", state, ok)
	}
}
