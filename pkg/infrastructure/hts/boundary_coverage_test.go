package hts_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingSigner struct {
	err error
}

func (f failingSigner) Sign(_ []byte) (string, error) {
	return "", f.err
}

func (f failingSigner) PublicKey() string {
	return ""
}

func TestDataCell_MarshalAndSignFaultBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	_, err := hts.Assemble(ctx, "CELL-UNMARSHALABLE", []map[string]any{
		{objects.FieldKeyID: "OBJ-BAD", "fn": func() {}},
	})
	if err == nil {
		t.Fatal("expected Assemble to fail on unmarshalable object field")
	}

	badCell := &hts.DataCell{
		RootHash: "abc123",
		Metadata: map[string]any{"fn": func() {}},
	}
	outPath := filepath.Join(t.TempDir(), "bad.skill")
	if err := hts.CellPackage(ctx, badCell, outPath); err == nil {
		t.Fatal("expected CellPackage to fail on unmarshalable metadata")
	}

	dirTarget := filepath.Join(t.TempDir(), "existing-dir")
	if err := fileutil.MkdirAll(dirTarget, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dirTarget, "keep"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	validCell, err := hts.Assemble(ctx, "CELL-DIR", []map[string]any{{objects.FieldKeyID: "OBJ-1"}})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if err := hts.CellPackage(ctx, validCell, dirTarget); err == nil {
		t.Fatal("expected CellPackage to fail when output path is a directory")
	}

	injected := errors.New("injected sign fault")
	if err := validCell.Sign(failingSigner{err: injected}); !errors.Is(err, injected) {
		t.Fatalf("expected injected sign error, got %v", err)
	}
	if err := validCell.Sign(&crypto.Ed25519Manager{}); err == nil {
		t.Fatal("expected Sign to fail with uninitialized Ed25519Manager")
	}
}

func TestDataCell_VerifyIntegrityAndCryptoBoundaries(t *testing.T) {
	t.Parallel()

	unmarshalable := &hts.DataCell{
		RootHash: "deadbeef",
		Objects: map[string]map[string]any{
			"OBJ-1": {objects.FieldKeyID: "OBJ-1", "fn": func() {}},
		},
	}
	if err := unmarshalable.Verify(); err == nil {
		t.Fatal("expected Verify to fail on unmarshalable object")
	}

	missingManifest := &hts.DataCell{
		RootHash: "deadbeef",
		Objects: map[string]map[string]any{
			"OBJ-1": {objects.FieldKeyID: "OBJ-1"},
		},
		Manifest: map[string]string{
			"OBJ-OTHER": "deadbeef",
		},
	}
	if err := missingManifest.Verify(); err == nil || !strings.Contains(err.Error(), "missing from manifest") {
		t.Fatalf("expected missing-from-manifest error, got %v", err)
	}

	cell, err := hts.Assemble(context.Background(), "CELL-ROOT", []map[string]any{
		{objects.FieldKeyID: "OBJ-1", objects.FieldKeyTitle: "intact"},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	cell.Manifest = nil
	cell.RootHash = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := cell.Verify(); err == nil || !strings.Contains(err.Error(), "calculated root") {
		t.Fatalf("expected root hash mismatch error, got %v", err)
	}

	signerA, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair A: %v", err)
	}
	signerB, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair B: %v", err)
	}
	signedCell, err := hts.Assemble(context.Background(), "CELL-FORGE", []map[string]any{
		{objects.FieldKeyID: "OBJ-1"},
	})
	if err != nil {
		t.Fatalf("Assemble signedCell: %v", err)
	}
	if err := signedCell.Sign(signerA); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	forgedSig, err := signerB.Sign([]byte(signedCell.RootHash))
	if err != nil {
		t.Fatalf("signerB.Sign: %v", err)
	}
	signedCell.Signature = forgedSig
	if err := signedCell.Verify(); err == nil || !strings.Contains(err.Error(), "invalid cell signature") {
		t.Fatalf("expected invalid cell signature error, got %v", err)
	}
}

func TestDataCell_VerifyFailsClosedWhenGlobalVerifierNil(t *testing.T) {
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	cell, err := hts.Assemble(context.Background(), "CELL-NIL-VERIFIER", []map[string]any{
		{objects.FieldKeyID: "OBJ-1"},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if err := cell.Sign(signer); err != nil {
		t.Fatalf("Sign: %v", err)
	}

	orig := crypto.GlobalVerifier
	crypto.GlobalVerifier = nil
	defer func() { crypto.GlobalVerifier = orig }()

	if err := cell.Verify(); err == nil || !strings.Contains(err.Error(), "global verifier is nil") {
		t.Fatalf("expected global verifier nil error, got %v", err)
	}
}
