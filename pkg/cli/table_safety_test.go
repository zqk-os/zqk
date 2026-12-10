package cli

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

func TestTruncateStringUTF8AndNegativeMaxLen(t *testing.T) {
	if got := TruncateString("hello", -5); got != "" {
		t.Fatalf("TruncateString(hello, -5) = %q, want empty", got)
	}
	if got := TruncateString("hello", 0); got != "" {
		t.Fatalf("TruncateString(hello, 0) = %q, want empty", got)
	}
	got := TruncateString("αβγδεζ", 5)
	if !utf8.ValidString(got) {
		t.Fatalf("TruncateString produced invalid UTF-8: %q", got)
	}
	if got != "αβ..." {
		t.Fatalf("TruncateString(αβγδεζ, 5) = %q, want %q", got, "αβ...")
	}
	gotShort := TruncateString("αβγδε", 2)
	if !utf8.ValidString(gotShort) || gotShort != "αβ" {
		t.Fatalf("TruncateString(αβγδε, 2) = %q, want %q", gotShort, "αβ")
	}
}

func TestParseColumnsFlagAndGetColumnWidthSafety(t *testing.T) {
	if _, err := ParseColumnsFlag(":10"); err == nil {
		t.Fatalf("ParseColumnsFlag(:10) = nil error, want error for empty field name")
	}
	if got := GetColumnWidth("title", nil, nil, 42); got != 42 {
		t.Fatalf("GetColumnWidth with nil cmd = %d, want 42", got)
	}
}

func TestStreamTableNilWriterNilChanAndNegativeWidthSafety(t *testing.T) {
	if err := StreamTable(nil, "t", []string{"id"}, []int{5}, nil); err == nil {
		t.Fatalf("StreamTable(nil writer) should return error")
	}
	var buf bytes.Buffer
	if err := StreamTable(&buf, "Title", []string{"id", "name"}, []int{-10, 4}, nil); err != nil {
		t.Fatalf("StreamTable with negative width and nil channel failed: %v", err)
	}
	if buf.Len() == 0 {
		t.Fatalf("expected non-empty table output")
	}
}
