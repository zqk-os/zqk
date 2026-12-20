package testing

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestWaitForConditionNilAndNonPositiveIntervalGuards(t *testing.T) {
	t.Parallel()

	if WaitForCondition(context.Background(), nil, time.Millisecond) {
		t.Fatal("expected false for nil condition")
	}

	calls := 0
	ok := WaitForConditionWithTimeout(nilContext, func() bool {
		calls++
		return calls >= 2
	}, 200*time.Millisecond, 0)
	if !ok {
		t.Fatal("expected WaitForConditionWithTimeout to succeed with nil ctx and zero pollInterval")
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if WaitForCondition(cancelledCtx, func() bool { return false }, -5*time.Millisecond) {
		t.Fatal("expected false on cancelled context with negative pollInterval")
	}
}

func TestCopyDirCopiesFilesCleanly(t *testing.T) {
	t.Parallel()

	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "copy")
	if err := fileutil.WriteFile(filepath.Join(src, "sample.txt"), []byte("hello"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := CopyDir(src, dst); err != nil {
		t.Fatalf("CopyDir failed: %v", err)
	}
	got, err := fileutil.ReadFile(filepath.Join(dst, "sample.txt"))
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("expected 'hello', got %q", string(got))
	}
}
