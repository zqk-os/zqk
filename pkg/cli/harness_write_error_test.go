package cli

import (
	"errors"
	"testing"
)

type failingListWriter struct {
	err error
}

func (w failingListWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestWriteListTable_ReturnsWriteError(t *testing.T) {
	want := errors.New("output closed")
	items := []map[string]any{{"id": "BLI-1", "title": "one"}}

	if err := writeListTable(failingListWriter{err: want}, items, nil, false, []string{"id", "title"}); !errors.Is(err, want) {
		t.Fatalf("writeListTable error = %v, want %v", err, want)
	}

	groups := map[string][]map[string]any{"open": items}
	if err := writeListTable(failingListWriter{err: want}, items, groups, true, []string{"id", "title"}); !errors.Is(err, want) {
		t.Fatalf("grouped writeListTable error = %v, want %v", err, want)
	}
}
