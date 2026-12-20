package zqkdev

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestConcurrentGenerate_NilGuardsAndDeterministicErrors(t *testing.T) {
	t.Parallel()

	items := []GenerateItem{
		{YAMLPath: "z.yaml", BaseName: "z"},
		{YAMLPath: "a.yaml", BaseName: "a"},
		{YAMLPath: "m.yaml", BaseName: "m"},
	}

	res := ConcurrentGenerate(nilContext, items, nil)
	if res.Errors != 3 || len(res.ErrorDetails) != 3 {
		t.Fatalf("expected 3 errors for nil fn, got %+v", res)
	}
	if res.ErrorDetails[0].Path != "a.yaml" || res.ErrorDetails[1].Path != "m.yaml" || res.ErrorDetails[2].Path != "z.yaml" {
		t.Fatalf("expected sorted error details, got %+v", res.ErrorDetails)
	}

	res = ConcurrentGenerate(nilContext, items, func(ctx context.Context, item GenerateItem) error {
		return errors.New("boom")
	})
	if res.Errors != 3 || res.ErrorDetails[0].Path != "a.yaml" || res.ErrorDetails[2].Path != "z.yaml" {
		t.Fatalf("expected deterministic sorted errors with nil ctx, got %+v", res)
	}
}

func TestCollectGenerateItems_GuardsAndSkipsSymlinks(t *testing.T) {
	t.Parallel()

	if _, _, err := CollectGenerateItems("   ", nil, true, func(b string, _ os.DirEntry) (string, string) { return b, "" }); err == nil {
		t.Fatal("expected error for blank dir")
	}
	if _, _, err := CollectGenerateItems(t.TempDir(), nil, true, nil); err == nil {
		t.Fatal("expected error for nil resolveOutput")
	}
	if err := LogSummaryAndCheckErrors(nil, 1, 0, 0); err != nil {
		t.Fatalf("expected nil logger to succeed when errors=0, got %v", err)
	}
	AddBuilderFlags(nil, nil, "", "", "", nil, "", nil)

	dir := t.TempDir()
	realYAML := filepath.Join(dir, "valid.yaml")
	if err := fileutil.WriteFile(realYAML, []byte("kind: test\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := fileutil.WriteFile(outside, []byte("kind: secret\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.yaml")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	items, _, err := CollectGenerateItems(dir, nil, true, func(base string, _ os.DirEntry) (string, string) {
		return base, ""
	})
	if err != nil {
		t.Fatalf("CollectGenerateItems failed: %v", err)
	}
	if len(items) != 1 || items[0].BaseName != "valid" {
		t.Fatalf("expected only valid.yaml (skipping symlink), got %+v", items)
	}
}
