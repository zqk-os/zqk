package scenario

import (
	"errors"
	"io"
	"strings"
	"testing"
)

type stubDraftEncoder struct {
	encodeErr error
	closeErr  error
}

func (s *stubDraftEncoder) SetIndent(int) {}

func (s *stubDraftEncoder) Encode(any) error {
	return s.encodeErr
}

func (s *stubDraftEncoder) Close() error {
	return s.closeErr
}

func TestDraftBundleYAML_DefaultMetadataAndErrorPaths(t *testing.T) {
	origEncoder := newDraftBundleEncoder
	origLoader := loadDraftBundle
	t.Cleanup(func() {
		newDraftBundleEncoder = origEncoder
		loadDraftBundle = origLoader
	})

	// 1. Blank name and description fall back to defaults cleanly.
	raw, err := DraftBundleYAML("   ", "")
	if err != nil {
		t.Fatalf("DraftBundleYAML defaults failed: %v", err)
	}
	if !strings.Contains(string(raw), "name: draft-bundle") {
		t.Fatalf("expected default draft-bundle name in output:\n%s", string(raw))
	}

	// 2. Encoder.Encode error wraps and propagates.
	newDraftBundleEncoder = func(io.Writer) draftBundleEncoder {
		return &stubDraftEncoder{encodeErr: errors.New("encode boom")}
	}
	if _, err := DraftBundleYAML("demo", "desc"); err == nil || !strings.Contains(err.Error(), "encode bundle") {
		t.Fatalf("expected encode bundle error, got: %v", err)
	}

	// 3. Encoder.Close error propagates.
	newDraftBundleEncoder = func(io.Writer) draftBundleEncoder {
		return &stubDraftEncoder{closeErr: errors.New("close boom")}
	}
	if _, err := DraftBundleYAML("demo", "desc"); err == nil || !strings.Contains(err.Error(), "close boom") {
		t.Fatalf("expected close error, got: %v", err)
	}

	// 4. Round-trip LoadBundle failure wraps and propagates.
	newDraftBundleEncoder = origEncoder
	loadDraftBundle = func(io.Reader) (*Bundle, error) {
		return nil, errors.New("roundtrip invalid")
	}
	if _, err := DraftBundleYAML("demo", "desc"); err == nil || !strings.Contains(err.Error(), "generated bundle failed validation") {
		t.Fatalf("expected round-trip validation error, got: %v", err)
	}
}
