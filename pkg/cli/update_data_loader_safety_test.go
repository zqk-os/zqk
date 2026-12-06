package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type failingUpdateReader struct{}

func (failingUpdateReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestParseFieldFlagRejectsBlankFieldName(t *testing.T) {
	for _, raw := range []string{"=val", "   =val", ":val", "  :val"} {
		if _, _, err := ParseFieldFlag(raw, nil); err == nil {
			t.Fatalf("expected error for blank field name in %q", raw)
		}
	}
}

func TestLoadUpdatesFromReaderSafetyAndBounds(t *testing.T) {
	if got, err := loadUpdatesFromReader(nil, nil); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for nil reader, got (%v, %v)", got, err)
	}

	if _, err := loadUpdatesFromReader(failingUpdateReader{}, nil); err == nil {
		t.Fatalf("expected error from failing reader")
	}

	oversized := bytes.NewReader(bytes.Repeat([]byte("a"), maxUpdateStdinBytes+2))
	if _, err := loadUpdatesFromReader(oversized, nil); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("expected max-size error, got %v", err)
	}

	got, err := loadUpdatesFromReader(strings.NewReader("title: hello\n"), nil)
	if err != nil {
		t.Fatalf("unexpected error for valid YAML: %v", err)
	}
	if got["title"] != "hello" {
		t.Fatalf("expected title=hello, got %v", got["title"])
	}
}
