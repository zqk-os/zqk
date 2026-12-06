package community_test

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSnapshotSync_RejectsCrossClusterRestoreAndNilEnvelope(t *testing.T) {
	t.Parallel()

	var nilEnv *community.SnapshotEnvelope
	if err := nilEnv.VerifyChecksum(); err == nil {
		t.Fatal("expected error for nil SnapshotEnvelope")
	}

	alpha, err := community.NewSnapshotSyncController("cluster-alpha", "node-1")
	if err != nil {
		t.Fatalf("NewSnapshotSyncController(alpha): %v", err)
	}
	beta, err := community.NewSnapshotSyncController("cluster-beta", "node-2")
	if err != nil {
		t.Fatalf("NewSnapshotSyncController(beta): %v", err)
	}

	snap, err := alpha.CaptureSnapshot(1, map[string]string{"k": "v"})
	if err != nil {
		t.Fatalf("CaptureSnapshot: %v", err)
	}

	// Uppercase checksum still verifies via case-normalized constant-time comparison.
	snap.Header.PayloadSHA256 = strings.ToUpper(snap.Header.PayloadSHA256)
	if err := snap.VerifyChecksum(); err != nil {
		t.Fatalf("expected uppercase PayloadSHA256 to verify, got: %v", err)
	}

	// Cross-cluster restore must be rejected.
	if err := beta.RestoreSnapshot(snap); err == nil || !strings.Contains(err.Error(), "cluster mismatch") {
		t.Fatalf("expected cluster mismatch error on cross-cluster restore, got: %v", err)
	}
}

func TestVerificationMesh_PayloadIsolationSortedVotersAndOverflowSafeQuorum(t *testing.T) {
	t.Parallel()

	hugeStake := uint64(math.MaxUint64 / 4) // 3 * hugeStake * 67 would overflow uint64 without overflow-safe math
	mesh, err := community.NewVerificationMesh(1, 67)
	if err != nil {
		t.Fatalf("NewVerificationMesh: %v", err)
	}
	for _, peerID := range []string{"peer-c", "peer-a", "peer-b"} {
		if err := mesh.RegisterPeer(community.PeerNode{
			ID:        peerID,
			PublicKey: "pk-" + peerID,
			Stake:     hugeStake,
			Active:    true,
		}); err != nil {
			t.Fatalf("RegisterPeer(%s): %v", peerID, err)
		}
	}

	payload := []byte("immutable-claim-payload")
	submittedDigest, err := mesh.SubmitClaim(community.MeshClaim{
		ID:      "claim-1",
		Author:  "peer-a",
		Payload: payload,
	})
	if err != nil {
		t.Fatalf("SubmitClaim: %v", err)
	}

	// Mutate caller's slice in-place; stored claim must be unaffected.
	copy(payload, []byte("TAMPERED!"))

	// Only 1 of 3 peers votes (33% < 67% quorum): must NOT meet quorum even with huge stakes.
	if err := mesh.CastVote("claim-1", community.PeerVote{PeerID: "peer-c", Signature: "sig-c", Approve: true}); err != nil {
		t.Fatalf("CastVote(peer-c): %v", err)
	}
	res1, err := mesh.EvaluateConsensus("claim-1")
	if err != nil {
		t.Fatalf("EvaluateConsensus(1 vote): %v", err)
	}
	if res1.Digest != submittedDigest {
		t.Fatalf("stored claim digest mutated after caller modified payload slice: got %s want %s", res1.Digest, submittedDigest)
	}
	if res1.QuorumMet || res1.Approved {
		t.Fatalf("expected quorum not met with 1/3 huge-stake votes (uint64 overflow?): %+v", res1)
	}

	// Add remaining 2 votes (3/3 = 100% >= 67%): quorum met, approved, voters sorted.
	for _, peerID := range []string{"peer-b", "peer-a"} {
		if err := mesh.CastVote("claim-1", community.PeerVote{PeerID: peerID, Signature: "sig-" + peerID, Approve: true}); err != nil {
			t.Fatalf("CastVote(%s): %v", peerID, err)
		}
	}
	res3, err := mesh.EvaluateConsensus("claim-1")
	if err != nil {
		t.Fatalf("EvaluateConsensus(3 votes): %v", err)
	}
	if !res3.QuorumMet || !res3.Approved {
		t.Fatalf("expected quorum met and approved with 3/3 huge-stake votes: %+v", res3)
	}
	wantVoters := []string{"peer-a", "peer-b", "peer-c"}
	if len(res3.Voters) != len(wantVoters) {
		t.Fatalf("unexpected voters length: %v", res3.Voters)
	}
	for i, want := range wantVoters {
		if res3.Voters[i] != want {
			t.Fatalf("Voters[%d] = %q, want %q (full=%v)", i, res3.Voters[i], want, res3.Voters)
		}
	}
}

func TestCoverageRollup_AtomicWriteAndConstantTimeVerify(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	profilePath := filepath.Join(dir, "coverage.out")
	profile := "mode: atomic\ngithub.com/zqk-os/zqk/pkg/community/coverage_rollup.go:1.1,10.2 10 1\n"
	if err := fileutil.WriteFile(profilePath, []byte(profile), paths.FilePerm600); err != nil {
		t.Fatalf("write profile: %v", err)
	}
	report, err := community.ParseCoverProfile(profilePath)
	if err != nil {
		t.Fatalf("ParseCoverProfile: %v", err)
	}
	artifactPath, checksumPath, err := community.WriteVerifiedCoverageArtifact(dir, report)
	if err != nil {
		t.Fatalf("WriteVerifiedCoverageArtifact: %v", err)
	}
	if _, err := community.VerifyCoverageArtifact(artifactPath); err != nil {
		t.Fatalf("VerifyCoverageArtifact valid: %v", err)
	}
	// Corrupt checksum and verify tamper detection.
	if err := fileutil.WriteFileAtomic(checksumPath, []byte(strings.Repeat("0", 64)+"  package-coverage-rollup.json\n"), paths.FilePerm600); err != nil {
		t.Fatalf("corrupt checksum: %v", err)
	}
	if _, err := community.VerifyCoverageArtifact(artifactPath); err == nil {
		t.Fatal("expected tamper error after corrupting checksum")
	}
}
