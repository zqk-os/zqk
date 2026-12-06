package matrix

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCommandCheckRunner_PreservesSpacedAndFlagLikePathsAsSingleArg(t *testing.T) {
	dir := t.TempDir()
	argcFile := filepath.Join(dir, "argc.txt")
	scriptPath := filepath.Join(dir, "inspect_args.sh")
	script := "#!/bin/sh\nprintf '%d|%s\\n' \"$#\" \"$1\" > " + argcFile + "\nexit 0\n"
	if err := fileutil.WriteFile(scriptPath, []byte(script), paths.FilePerm700); err != nil {
		t.Fatalf("write script: %v", err)
	}

	runner := NewCommandCheckRunner("CHK-ARG-SAFE", scriptPath+" {{file}}", nil)
	res, err := runner.Run(context.Background(), dir, &FileEntry{Path: "docs/my file --evil-flag.md"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != CheckStatusPassed {
		t.Fatalf("expected passed status, got %s (%s)", res.Status, res.Feedback)
	}
	raw, err := fileutil.ReadFile(argcFile)
	if err != nil {
		t.Fatalf("read argc file: %v", err)
	}
	got := strings.TrimSpace(string(raw))
	want := "1|docs/my file --evil-flag.md"
	if got != want {
		t.Fatalf("expected path to remain a single argv token (%q), got %q", want, got)
	}
}

func TestCommandCheckRunner_NilEntryDoesNotPanic(t *testing.T) {
	runner := NewCommandCheckRunner("CHK-NIL", "echo {{file}}", nil)
	res, err := runner.Run(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != CheckStatusSkipped {
		t.Fatalf("expected skipped status for nil entry, got %s", res.Status)
	}
}
