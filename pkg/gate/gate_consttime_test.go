package gate

import "testing"

func TestDigestsMatch_ConstantTimeAndEmptyRejection(t *testing.T) {
	t.Parallel()

	sum := ComputePayloadDigest([]byte("approved-mutation-payload"))
	if !digestsMatch(sum, sum) {
		t.Fatal("expected identical digests to match")
	}
	if digestsMatch("", "") {
		t.Fatal("expected empty digests to fail closed")
	}
	if digestsMatch(sum, "") || digestsMatch("", sum) {
		t.Fatal("expected mismatch when either digest is empty")
	}
	tampered := sum[:len(sum)-1]
	if sum[len(sum)-1] == '0' {
		tampered += "1"
	} else {
		tampered += "0"
	}
	if digestsMatch(sum, tampered) {
		t.Fatal("expected tampered digest to fail")
	}
}
