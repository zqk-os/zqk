package qa

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInterruptEmitter_EmitDisparityInterrupt(t *testing.T) {
	tmpDir := t.TempDir()

	emitter := NewInterruptEmitter(tmpDir)
	err := emitter.EmitDisparityInterrupt(context.Background(), "BLI-123", "Stubbed test logic found.")
	if err != nil {
		t.Fatalf("failed to emit interrupt: %v", err)
	}

	// Verify append via LoadAcksIncremental and LoadLatestCriticalUnacked
	acks, err := policyinterrupt.LoadAcksIncremental(tmpDir)
	if err != nil {
		t.Fatalf("failed to load acks: %v", err)
	}

	latest, err := policyinterrupt.LoadLatestCriticalUnacked(tmpDir, acks)
	if err != nil {
		t.Fatalf("failed to load latest interrupt: %v", err)
	}

	if latest == nil {
		t.Fatal("expected an interrupt record, got nil")
	}

	if latest.DedupeKey != "qa-disparity-BLI-123" {
		t.Errorf("unexpected dedupe key: %s", latest.DedupeKey)
	}
}

func TestInterruptEmitter_AckDisparityOnPass(t *testing.T) {
	tmpDir := t.TempDir()
	emitter := NewInterruptEmitter(tmpDir)
	if err := emitter.EmitDisparityInterrupt(context.Background(), "BLI-ACK", "missing tests"); err != nil {
		t.Fatal(err)
	}
	acks, err := policyinterrupt.LoadAcksIncremental(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := policyinterrupt.LoadLatestCriticalUnacked(tmpDir, acks)
	if err != nil || latest == nil {
		t.Fatalf("expected unacked interrupt, latest=%v err=%v", latest, err)
	}
	emitter.AckDisparityOnPass("BLI-ACK")
	acks, err = policyinterrupt.LoadAcksIncremental(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	latest, err = policyinterrupt.LoadLatestCriticalUnacked(tmpDir, acks)
	if err != nil {
		t.Fatal(err)
	}
	if latest != nil {
		t.Fatalf("expected interrupt cleared after ack-on-pass, got %+v", latest)
	}
}

func TestInterruptEmitter_LastDisparityTracksMostRecentReasonPerItem(t *testing.T) {
	e := NewInterruptEmitter(t.TempDir())
	_, ok := e.LastDisparity("BLI-NONE")
	if ok {
		t.Fatal("expected no disparity before emission")
	}
	if err := e.EmitDisparityInterrupt(context.Background(), "BLI-A", "first"); err != nil {
		t.Fatal(err)
	}
	if err := e.EmitDisparityInterrupt(context.Background(), "BLI-A", "second"); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.LastDisparity("BLI-A"); !ok || got != "second" {
		t.Fatalf("LastDisparity = %q,%v want second,true", got, ok)
	}
	var nilEmitter *InterruptEmitter
	if _, ok := nilEmitter.LastDisparity("BLI-A"); ok {
		t.Fatal("nil emitter must report no disparity")
	}
}

func readPolicyAckRecords(t *testing.T, projectRoot string) []policyinterrupt.AckRecord {
	t.Helper()
	ackPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, "policy_interrupt_acks.wal")
	var records []policyinterrupt.AckRecord
	if _, err := fileutil.Stat(ackPath); fileutil.IsNotExist(err) {
		return records
	}
	err := policyinterrupt.ReplayFrom[policyinterrupt.AckRecord](ackPath, 0, func(line []byte) (*policyinterrupt.AckRecord, error) {
		var rec policyinterrupt.AckRecord
		if uErr := json.Unmarshal(line, &rec); uErr != nil {
			return nil, uErr
		}
		return &rec, nil
	}, func(rec *policyinterrupt.AckRecord) error {
		records = append(records, *rec)
		return nil
	})
	if err != nil {
		t.Fatalf("replay ack WAL: %v", err)
	}
	return records
}

type autoAckTestFixture struct {
	root    string
	store   *mockQASuccessStore
	svc     *AuditorService
	emitter *InterruptEmitter
}

func newAutoAckTestFixture(t *testing.T) *autoAckTestFixture {
	t.Helper()
	root := t.TempDir()
	store := newMockQASuccessStore()
	signer, err := NewAuditorSigner("")
	if err != nil {
		t.Fatalf("create signer: %v", err)
	}
	emitter := NewInterruptEmitter(root)
	gate := NewAuditorGateForProject(store, root)
	svc := NewAuditorService(nil, store, signer, emitter, NewGuidanceEngine(), gate)
	return &autoAckTestFixture{root: root, store: store, svc: svc, emitter: emitter}
}

func seedCleanBLIForAutoAck(t *testing.T, fix *autoAckTestFixture, bliID, filename, commitHash string) {
	t.Helper()
	cleanFile := filepath.Join(fix.root, filename)
	if err := fileutil.WriteSecureFile(cleanFile, []byte("package cleanautoack\n\nfunc Valid() string { return \"ok\" }\n")); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	fix.store.objs[bliID] = map[string]any{
		objects.FieldKeyID:           bliID,
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeyCommitHashes: []any{commitHash},
		objects.FieldKeyArtifacts:    []any{cleanFile},
		objects.FieldKeyTitle:        "Verified BLI deliverable",
		objects.FieldKeyDescription:  "Clean implementation ready for QASuccess attestation",
	}
}

func TestQADisparityAutoAck_BLI_QASuccess_ClearsPending(t *testing.T) {
	fix := newAutoAckTestFixture(t)
	const bliID = "BLI-AUTOACK-PASS"

	if err := fix.emitter.EmitDisparityInterrupt(context.Background(), bliID, "prior missing test"); err != nil {
		t.Fatalf("emit disparity: %v", err)
	}
	pending, err := policyinterrupt.HasPendingCriticalInterrupt(fix.root, disparityInterruptProfile, DisparityDedupeKey(bliID))
	if err != nil || !pending {
		t.Fatalf("expected pending interrupt before QASuccess, pending=%v err=%v", pending, err)
	}

	seedCleanBLIForAutoAck(t, fix, bliID, "clean_autoack.go", "abc1234")
	fix.svc.AuditNow(context.Background(), bliID, objects.KindBacklogItem)

	pending, err = policyinterrupt.HasPendingCriticalInterrupt(fix.root, disparityInterruptProfile, DisparityDedupeKey(bliID))
	if err != nil || pending {
		t.Fatalf("expected qa-disparity-%s to be cleared after QASuccess, pending=%v err=%v", bliID, pending, err)
	}
	acks := readPolicyAckRecords(t, fix.root)
	if len(acks) != 1 || acks[0].SteeringAction != disparityAutoAckSteeringAction {
		t.Fatalf("expected 1 verified auto-ack record, got: %+v", acks)
	}
	if err := ResolveDisparityInterrupt(fix.root, bliID, "repeat_pass"); err != nil {
		t.Fatalf("repeat resolve: %v", err)
	}
	if got := len(readPolicyAckRecords(t, fix.root)); got != 1 {
		t.Fatalf("expected idempotent no-op with 1 ack record, got %d", got)
	}
}

func TestQADisparityAutoAck_BLI_QASuccess_IdempotentWhenNoPending(t *testing.T) {
	fix := newAutoAckTestFixture(t)
	const bliID = "BLI-AUTOACK-NOINT"

	seedCleanBLIForAutoAck(t, fix, bliID, "clean_noint.go", "def5678")
	fix.svc.AuditNow(context.Background(), bliID, objects.KindBacklogItem)

	if acks := readPolicyAckRecords(t, fix.root); len(acks) != 0 {
		t.Fatalf("expected 0 spurious acks when no disparity interrupt existed, got %d: %+v", len(acks), acks)
	}
}

func TestQADisparityAutoAck_BLI_QASuccess_FailingAuditPreservesPending(t *testing.T) {
	fix := newAutoAckTestFixture(t)
	const bliID = "BLI-AUTOACK-FAIL"

	if err := fix.emitter.EmitDisparityInterrupt(context.Background(), bliID, "missing artifacts"); err != nil {
		t.Fatalf("emit disparity: %v", err)
	}
	fix.store.objs[bliID] = map[string]any{
		objects.FieldKeyID:          bliID,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyStatus:      objects.ObjectStatusComplete,
		objects.FieldKeyTitle:       "Incomplete BLI",
		objects.FieldKeyDescription: "TODO finish implementation",
	}

	fix.svc.AuditNow(context.Background(), bliID, objects.KindBacklogItem)

	pending, err := policyinterrupt.HasPendingCriticalInterrupt(fix.root, disparityInterruptProfile, DisparityDedupeKey(bliID))
	if err != nil || !pending {
		t.Fatalf("failing QA audit must leave qa-disparity-%s pending, pending=%v err=%v", bliID, pending, err)
	}
	if acks := readPolicyAckRecords(t, fix.root); len(acks) != 0 {
		t.Fatalf("expected 0 acks on failing QA audit, got %d", len(acks))
	}
}
