package policyinterrupt

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseHelpers_And_IsCriticalUnackedEligible(t *testing.T) {
	if _, err := parseInterrupt([]byte("{not-json")); err == nil {
		t.Fatal("expected error from parseInterrupt on malformed JSON")
	}
	if _, err := parseAck([]byte("{not-json")); err == nil {
		t.Fatal("expected error from parseAck on malformed JSON")
	}

	now := time.Now().UTC()
	acks := map[string]AckState{
		ackKey(defaultPolicyProfile, "acked-key"): {},
	}

	// Empty profile defaults to defaultPolicyProfile; acked-key is filtered out
	ackedRec := &InterruptRecord{
		Severity:    SeverityCritical,
		AckRequired: true,
		DedupeKey:   "acked-key",
	}
	if isCriticalUnackedEligible(ackedRec, acks, now) {
		t.Fatal("expected false for acked interrupt")
	}
	if ackedRec.Profile != defaultPolicyProfile {
		t.Fatalf("expected default profile backfill, got %q", ackedRec.Profile)
	}

	// Expired interrupt is filtered out
	expiredRec := &InterruptRecord{
		Profile:          defaultPolicyProfile,
		Severity:         SeverityCritical,
		AckRequired:      true,
		DedupeKey:        "expired-key",
		ExpiresAtRFC3339: now.Add(-time.Hour).Format(time.RFC3339),
	}
	if isCriticalUnackedEligible(expiredRec, acks, now) {
		t.Fatal("expected false for expired interrupt")
	}

	// Non-critical or missing dedupe key is filtered out
	if isCriticalUnackedEligible(&InterruptRecord{Severity: "info", AckRequired: true, DedupeKey: "k"}, acks, now) {
		t.Fatal("expected false for non-critical severity")
	}
	if isCriticalUnackedEligible(&InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: ""}, acks, now) {
		t.Fatal("expected false for empty dedupe key")
	}

	// Unexpired, unacked critical interrupt is eligible
	liveRec := &InterruptRecord{
		Severity:         SeverityCritical,
		AckRequired:      true,
		DedupeKey:        "live-key",
		ExpiresAtRFC3339: now.Add(time.Hour).Format(time.RFC3339),
	}
	if !isCriticalUnackedEligible(liveRec, acks, now) {
		t.Fatal("expected true for live critical unacked interrupt")
	}
}

func TestPolicyInterruptWAL_DefaultProfile_Compaction_And_UnwritableRoot(t *testing.T) {
	tmpRoot := t.TempDir()
	now := time.Now().UTC()

	// AppendInterrupt and AppendAck with empty profile exercise default profile backfill
	if err := AppendInterrupt(tmpRoot, InterruptRecord{
		Severity:    SeverityCritical,
		AckRequired: true,
		DedupeKey:   "k1",
		Message:     "critical 1",
	}); err != nil {
		t.Fatalf("AppendInterrupt failed: %v", err)
	}
	if err := AppendAck(tmpRoot, AckRecord{
		DedupeKey:        "k-expired",
		ExpiresAtRFC3339: now.Add(-time.Hour).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("AppendAck expired failed: %v", err)
	}
	if err := AppendAck(tmpRoot, AckRecord{
		DedupeKey:        "k1",
		ExpiresAtRFC3339: now.Add(time.Hour).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("AppendAck live failed: %v", err)
	}
	if err := AppendAck(tmpRoot, AckRecord{
		DedupeKey:        "k1",
		ExpiresAtRFC3339: now.Add(2 * time.Hour).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("AppendAck duplicate live failed: %v", err)
	}

	if err := CompactAckWAL(tmpRoot); err != nil {
		t.Fatalf("CompactAckWAL failed: %v", err)
	}

	// After compaction, k1 should still be acked and k-expired should be dropped
	acksMap, err := LoadAcksIncremental(tmpRoot)
	if err != nil {
		t.Fatalf("LoadAcksIncremental failed: %v", err)
	}
	unacked, err := LoadCriticalUnacked(tmpRoot, acksMap, 10)
	if err != nil {
		t.Fatalf("LoadCriticalUnacked failed: %v", err)
	}
	if len(unacked) != 0 {
		t.Fatalf("expected 0 unacked after ack+compact, got %d", len(unacked))
	}

	// Unwritable projectRoot (regular file blocking .zqk) triggers errors cleanly
	blocker := filepath.Join(t.TempDir(), "file-not-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := AppendInterrupt(blocker, InterruptRecord{DedupeKey: "x"}); err == nil {
		t.Fatal("expected AppendInterrupt error on unwritable root")
	}
	if err := AppendAck(blocker, AckRecord{DedupeKey: "x"}); err == nil {
		t.Fatal("expected AppendAck error on unwritable root")
	}
	if err := CompactAckWAL(blocker); err == nil {
		t.Fatal("expected CompactAckWAL error on unwritable root")
	}
	if _, err := LoadLatestCriticalUnacked(blocker, nil); err == nil {
		t.Fatal("expected LoadLatestCriticalUnacked error on unwritable root")
	}
}
