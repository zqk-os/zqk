package community_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/community"
)

func TestCRDTConvergence_ConstantTimeDigestAndNilSelfMerge(t *testing.T) {
	t.Parallel()

	doc, err := community.NewCRDTDocument("cluster-1", "doc-1")
	if err != nil {
		t.Fatalf("NewCRDTDocument: %v", err)
	}
	if err := doc.SetRegister("status", "active", 10, "node-a"); err != nil {
		t.Fatalf("SetRegister: %v", err)
	}

	delta, err := doc.BuildDelta("node-a", 10)
	if err != nil {
		t.Fatalf("BuildDelta: %v", err)
	}
	if err := delta.Validate(); err != nil {
		t.Fatalf("expected valid delta, got: %v", err)
	}

	tampered := *delta
	tampered.Digest = strings.Repeat("e", 64)
	if err := tampered.Validate(); !errors.Is(err, community.ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got: %v", err)
	}

	// Nil receiver and self-merge must not panic or deadlock.
	var nilDoc *community.CRDTDocument
	if err := nilDoc.Merge(doc); err != nil {
		t.Fatalf("nil receiver Merge returned unexpected error: %v", err)
	}
	if err := doc.Merge(doc); err != nil {
		t.Fatalf("self-merge returned unexpected error: %v", err)
	}
}
