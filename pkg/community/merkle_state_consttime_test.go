package community_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/community"
)

func TestMerkleDAG_ConstantTimeDigestAndRangeProofVerification(t *testing.T) {
	t.Parallel()

	contentHash := community.ComputeSHA256Hex([]byte("state-v1"))
	merkleHash := community.ComputeMerkleNodeHash("node-1", "us-west", 1, contentHash, nil)
	node := community.MerkleDAGNode{
		NodeID:      "node-1",
		RegionID:    "us-west",
		Sequence:    1,
		ContentHash: contentHash,
		MerkleHash:  merkleHash,
	}
	if err := node.Validate(); err != nil {
		t.Fatalf("expected valid MerkleDAGNode, got: %v", err)
	}

	tamperedNode := node
	tamperedNode.MerkleHash = strings.Repeat("a", 64)
	if err := tamperedNode.Validate(); !errors.Is(err, community.ErrTamperedMerkleRoot) {
		t.Fatalf("expected ErrTamperedMerkleRoot, got: %v", err)
	}

	proof, err := community.BuildRangeProof("us-west", "a", "z", []string{contentHash})
	if err != nil {
		t.Fatalf("BuildRangeProof: %v", err)
	}
	if err := community.VerifyRangeProof(proof); err != nil {
		t.Fatalf("VerifyRangeProof valid: %v", err)
	}

	badBoundary := proof
	badBoundary.BoundaryPath = []string{strings.Repeat("b", 64)}
	if err := community.VerifyRangeProof(badBoundary); !errors.Is(err, community.ErrInvalidRangeProof) {
		t.Fatalf("expected ErrInvalidRangeProof on tampered boundary tag, got: %v", err)
	}

	badRoot := proof
	badRoot.ExpectedRoot = strings.Repeat("c", 64)
	if err := community.VerifyRangeProof(badRoot); !errors.Is(err, community.ErrTamperedMerkleRoot) {
		t.Fatalf("expected ErrTamperedMerkleRoot on tampered root, got: %v", err)
	}
}

func TestStateReplication_ConstantTimeSnapshotAndEntryDigestVerification(t *testing.T) {
	t.Parallel()

	state := map[string]string{"k1": "v1", "k2": "v2"}
	snap := community.MerkleSnapshot{
		SnapshotID:    "snap-1",
		Sequence:      2,
		State:         state,
		MerkleRoot:    community.ComputeMerkleRoot(state),
		CreatedAt:     time.Now().UTC(),
		SourceReplica: "replica-a",
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("expected valid MerkleSnapshot, got: %v", err)
	}

	tamperedSnap := snap
	tamperedSnap.MerkleRoot = strings.Repeat("0", 64)
	if err := tamperedSnap.Validate(); err == nil {
		t.Fatal("expected error for tampered MerkleSnapshot root")
	}

	replica, err := community.NewStateReplica("replica-a", community.ReplicationConfig{
		ClusterID:           "cluster-1",
		TailWindow:          16,
		CompactionThreshold: 64,
	})
	if err != nil {
		t.Fatalf("NewStateReplica: %v", err)
	}
	entry, err := community.NewLogEntry(1, community.OpSet, "k1", "v1")
	if err != nil {
		t.Fatalf("NewLogEntry: %v", err)
	}
	applied, err := replica.Apply(entry)
	if err != nil || !applied {
		t.Fatalf("first Apply failed: applied=%v err=%v", applied, err)
	}
	// Idempotent replay with identical digest succeeds with applied=false.
	applied, err = replica.Apply(entry)
	if err != nil || applied {
		t.Fatalf("idempotent replay failed: applied=%v err=%v", applied, err)
	}
	// Divergent entry at same sequence returns digest divergence error.
	divergent, err := community.NewLogEntry(1, community.OpSet, "k1", "v-evil")
	if err != nil {
		t.Fatalf("NewLogEntry(divergent): %v", err)
	}
	if _, err := replica.Apply(divergent); err == nil || !strings.Contains(err.Error(), "digest divergence") {
		t.Fatalf("expected digest divergence error, got: %v", err)
	}
}
