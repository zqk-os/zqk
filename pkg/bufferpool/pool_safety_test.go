package bufferpool

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestStreamRead_NilGuardsAndReuse(t *testing.T) {
	t.Parallel()

	if err := StreamRead(nil, func(_ *bufio.Reader) error { return nil }); !errors.Is(err, ErrNilReader) {
		t.Fatalf("expected ErrNilReader, got %v", err)
	}
	if err := StreamRead(strings.NewReader("ok"), nil); !errors.Is(err, ErrNilHandler) {
		t.Fatalf("expected ErrNilHandler, got %v", err)
	}

	// Sequential calls should not leak bytes from previous reader.
	for _, want := range []string{"first-payload", "second"} {
		var got string
		err := StreamRead(strings.NewReader(want), func(br *bufio.Reader) error {
			b, readErr := io.ReadAll(br)
			if readErr != nil {
				return readErr
			}
			got = string(b)
			return nil
		})
		if err != nil {
			t.Fatalf("StreamRead(%q): %v", want, err)
		}
		if got != want {
			t.Fatalf("StreamRead mismatch: got %q, want %q", got, want)
		}
	}
}
