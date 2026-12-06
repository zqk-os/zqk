package dna

import "testing"

func TestProvenanceAndAuditableNilReceiverGuards(t *testing.T) {
	var nilProv *Provenance
	nilProv.Attest("agent-1", []byte("payload"))

	var nilAud *Auditable
	if got := nilAud.GetProvenance(); got.Actor() != "" {
		t.Fatalf("expected zero Provenance from nil Auditable, got %#v", got)
	}
	digest, err := nilAud.ComputeDigest()
	if err != nil || digest == "" {
		t.Fatalf("expected deterministic non-empty digest from nil Auditable, got %q err=%v", digest, err)
	}
}
