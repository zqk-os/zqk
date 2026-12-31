package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadTestBundleHealthTailLines_AlreadyCanceled(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	p := TestHealthFilePath(root)
	if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(p, []byte(`{"a":1}`+"\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ReadTestHealthTailLines(ctx, root, 500)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled before read, got %v", err)
	}
}

func TestReadTestBundleHealthTailLines_CanceledMidScan(t *testing.T) {
	// Uses package-level test hooks; must not run parallel with other hook tests.
	root := t.TempDir()
	p := TestHealthFilePath(root)
	if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for range 70 {
		b.WriteString(`{}` + "\n")
	}
	if err := fileutil.WriteSecureFile(p, []byte(b.String())); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	prevHook := testHookAfterHealthJSONLScanLine
	prevYield := healthJSONLScanYieldInterval
	t.Cleanup(func() {
		testHookAfterHealthJSONLScanLine = prevHook
		healthJSONLScanYieldInterval = prevYield
	})

	healthJSONLScanYieldInterval = 64
	testHookAfterHealthJSONLScanLine = func(line int) {
		if line == 64 {
			cancel()
		}
	}

	_, err := ReadTestHealthTailLines(ctx, root, 500)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled mid-scan, got %v", err)
	}
}
