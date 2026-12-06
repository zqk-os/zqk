//go:build !windows

package syscallutil

import (
	"errors"
	"syscall"
	"testing"
)

func TestFileFlock_NilFileReturnsEBADF(t *testing.T) {
	err := FileFlock(nil, LockEx|LockNB)
	if !errors.Is(err, syscall.EBADF) {
		t.Fatalf("expected syscall.EBADF for nil file, got %v", err)
	}
}
