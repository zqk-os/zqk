package crud_test

import (
	"fmt"
	"testing"

	"github.com/zqk-os/zqk/pkg/storage/crud"
)

func TestVerifyContentHash_ConstantTimeAndMismatch(t *testing.T) {
	t.Parallel()
	data := []byte("canonical kernel object payload")
	validHash := crud.CalculateSHA256Hash(data)

	if err := crud.VerifyContentHash(data, validHash); err != nil {
		t.Fatalf("VerifyContentHash valid failed: %v", err)
	}
	flipped := "0"
	if validHash[len(validHash)-1] == '0' {
		flipped = "1"
	}
	if err := crud.VerifyContentHash(data, validHash[:len(validHash)-1]+flipped); err == nil {
		t.Fatalf("expected error on mismatched content hash")
	}
}

func TestIsExpectedMissingErr_WrappedErrObjectNotFound(t *testing.T) {
	t.Parallel()
	wrapped := fmt.Errorf("lookup BLI-1: %w", crud.ErrObjectNotFound)
	if !crud.IsExpectedMissingErr(wrapped) {
		t.Fatalf("expected IsExpectedMissingErr to match wrapped ErrObjectNotFound")
	}
	if crud.IsExpectedMissingErr(nil) {
		t.Fatalf("expected IsExpectedMissingErr(nil) to be false")
	}
}
