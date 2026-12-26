package idebridge

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubWriteCloser struct {
	writeErr error
	closeErr error
	written  []byte
	closed   bool
}

func (s *stubWriteCloser) Write(p []byte) (int, error) {
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	s.written = append(s.written, p...)
	return len(p), nil
}

func (s *stubWriteCloser) Close() error {
	s.closed = true
	return s.closeErr
}

func TestAppendRequestWithOpener_WriteAndCloseBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	t.Run("write error with clean close", func(t *testing.T) {
		t.Parallel()
		stub := &stubWriteCloser{writeErr: errors.New("disk full")}
		_, err := appendRequestWithOpener(root, "zqk.test.writefail", "req-w1", nil, func(string) (io.WriteCloser, error) {
			return stub, nil
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "write control jsonl")
		assert.Contains(t, err.Error(), "disk full")
		assert.NotContains(t, err.Error(), "close failed")
		assert.True(t, stub.closed)
	})

	t.Run("write error with close error", func(t *testing.T) {
		t.Parallel()
		stub := &stubWriteCloser{
			writeErr: errors.New("io error"),
			closeErr: errors.New("bad fd"),
		}
		_, err := appendRequestWithOpener(root, "zqk.test.writeclosefail", "req-w2", nil, func(string) (io.WriteCloser, error) {
			return stub, nil
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "write control jsonl")
		assert.Contains(t, err.Error(), "close failed")
		assert.Contains(t, err.Error(), "bad fd")
		assert.True(t, stub.closed)
	})

	t.Run("close error after successful write", func(t *testing.T) {
		t.Parallel()
		stub := &stubWriteCloser{closeErr: errors.New("flush failed")}
		_, err := appendRequestWithOpener(root, "zqk.test.closefail", "req-c1", []any{"payload"}, func(string) (io.WriteCloser, error) {
			return stub, nil
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "close control jsonl")
		assert.Contains(t, err.Error(), "flush failed")
		assert.True(t, stub.closed)
		assert.True(t, strings.HasSuffix(string(stub.written), "\n"))
	})
}
