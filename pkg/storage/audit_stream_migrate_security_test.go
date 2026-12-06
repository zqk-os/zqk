package storage

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRewriteStreamRegistryPaths_Preserves0600AndHandlesLongLinesAndCleansTemp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.jsonl")

	oldSeg := ".zqk/audit_streams/audit_stream_2026-01-01.jsonl"
	newSeg := ".zqk/streams/audit_event/2026-01-01_stream.json"
	// Include a >70KiB line to ensure bufio.Scanner handles lines beyond default 64KiB.
	longPad := strings.Repeat("x", 70*1024)
	content := `{"id":"AUD-1","loc":"` + oldSeg + SeparatorPathOffset + `42","pad":"` + longPad + `"}` + "\n"
	if err := fileutil.WriteFile(regPath, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	changed, err := rewriteStreamRegistryPaths(regPath, map[string]string{oldSeg: newSeg})
	if err != nil {
		t.Fatalf("rewriteStreamRegistryPaths: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}

	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(regPath)
		if err != nil {
			t.Fatalf("Stat registry: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected rewritten registry mode 0600, got %#o", got)
		}
	}

	// Verify no orphaned temp file remains.
	if _, err := fileutil.Stat(regPath + SuffixTempFile); !fileutil.IsNotExist(err) {
		t.Fatalf("expected no temp file after rewrite, stat err=%v", err)
	}

	updated, err := fileutil.ReadFile(regPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(updated), newSeg+SeparatorPathOffset+"42") {
		t.Fatalf("expected rewritten loc %q in registry", newSeg+SeparatorPathOffset+"42")
	}
}
