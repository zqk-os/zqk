package sync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	syncpkg "github.com/zqk-os/zqk/pkg/adapters/sync"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBuildAmbientIssuesSnapshot_EdgeCases(t *testing.T) {
	items := []*syncpkg.BacklogItemSyncData{
		nil,
		{ID: "BLI-local-1", Status: "planned"}, // non-external skipped
		{ID: PrefixBliGitHub + "1", ExternalSource: syncpkg.SourceGitHub, ExternalID: "#1", Status: "complete"},
		{ID: PrefixBliGitHub + "2", ExternalSource: syncpkg.SourceGitHub, ExternalID: "#2", Status: "archived"},
		{ID: PrefixBliGitHub + "3", ExternalSource: syncpkg.SourceGitHub, ExternalID: "#3", Status: "closed"},
	}

	// Add 12 open external items including duplicate issue numbers and labels.
	for i := 15; i >= 4; i-- {
		labels := ""
		switch i % 3 {
		case 0:
			labels = "bug, priority"
		case 1:
			labels = "security"
		case 2:
			labels = "enhancement"
		}
		items = append(items, &syncpkg.BacklogItemSyncData{
			ID:               fmt.Sprintf("%s%d", PrefixBliGitHub, i),
			ExternalSource:   syncpkg.SourceGitHub,
			ExternalID:       fmt.Sprintf("#%d", i),
			Status:           "planned",
			ExternalMetadata: map[string]string{"labels": labels},
		})
	}
	// Duplicate issue number should be deduplicated in TopIssueNumbers.
	items = append(items, &syncpkg.BacklogItemSyncData{
		ID:         PrefixBliLinear + "dup",
		ExternalID: "4",
		Status:     "in_progress",
	})

	// Zero time triggers time.Now().UTC() fallback.
	snap := BuildAmbientIssuesSnapshot(items, time.Time{})
	if snap.MeasuredAt == "" {
		t.Fatal("expected non-empty MeasuredAt when zero time passed")
	}
	if snap.OpenCount != 13 {
		t.Fatalf("expected OpenCount=13, got %d", snap.OpenCount)
	}
	if snap.BugCount != 4 || snap.SecurityCount != 4 || snap.EnhancementCount != 4 {
		t.Fatalf("unexpected label counts: bug=%d security=%d enhancement=%d", snap.BugCount, snap.SecurityCount, snap.EnhancementCount)
	}
	if len(snap.TopIssueNumbers) != maxTopIssueNumbers {
		t.Fatalf("expected TopIssueNumbers capped at %d, got %d (%v)", maxTopIssueNumbers, len(snap.TopIssueNumbers), snap.TopIssueNumbers)
	}
	if snap.TopIssueNumbers[0] != 4 || snap.TopIssueNumbers[len(snap.TopIssueNumbers)-1] != 13 {
		t.Fatalf("expected sorted top issue numbers [4..13], got %v", snap.TopIssueNumbers)
	}
}

func TestParseIssueNumber_EdgeCases(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{"", 0, false},
		{"   ", 0, false},
		{"#", 0, false},
		{"#0", 0, false},
		{"-5", 0, false},
		{"abc", 0, false},
		{"#42", 42, true},
		{"  7  ", 7, true},
	}
	for _, tc := range cases {
		got, ok := parseIssueNumber(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseIssueNumber(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestWriteAmbientIssuesSnapshot_EdgeAndErrorPaths(t *testing.T) {
	if _, err := WriteAmbientIssuesSnapshot("   ", AmbientIssuesSnapshot{}); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	tmpDir := t.TempDir()
	path, err := WriteAmbientIssuesSnapshot(tmpDir, AmbientIssuesSnapshot{OpenCount: 2})
	if err != nil {
		t.Fatalf("WriteAmbientIssuesSnapshot failed: %v", err)
	}
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read written snapshot: %v", err)
	}
	var decoded AmbientIssuesSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if decoded.OpenCount != 2 || decoded.MeasuredAt == "" {
		t.Fatalf("unexpected decoded snapshot: %+v", decoded)
	}

	// Block directory creation by placing a regular file at .zqk.
	blockedRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file-not-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("seed blocking file: %v", err)
	}
	if _, err := WriteAmbientIssuesSnapshot(blockedRoot, AmbientIssuesSnapshot{OpenCount: 1}); err == nil {
		t.Fatal("expected error when .zqk is a regular file")
	}
}

func TestWriteStructuredSyncOutput_AllFormatsAndError(t *testing.T) {
	payload := map[string]any{"ok": true, "count": 3}

	for _, format := range []cli.OutputFormat{cli.FormatJSON, cli.FormatYAML, cli.FormatJSONL} {
		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)
		if err := writeStructuredSyncOutput(cmd, format, payload); err != nil {
			t.Fatalf("writeStructuredSyncOutput(%s) failed: %v", format, err)
		}
		out := strings.TrimSpace(buf.String())
		if !strings.Contains(out, "count") {
			t.Fatalf("expected count in %s output, got %q", format, out)
		}
		if format == cli.FormatJSONL && strings.Contains(out, "\n") {
			t.Fatalf("expected single-line JSONL output, got %q", out)
		}
	}

	// Unmarshalable JSON value triggers marshal error.
	var errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&errBuf)
	if err := writeStructuredSyncOutput(cmd, cli.FormatJSON, map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatal("expected marshal error for channel payload")
	}
}

func TestParseSyncHooksOutput_AndExtractHookName(t *testing.T) {
	raw := strings.Join([]string{
		"",
		"  Installed pre-commit (v1)",
		"  Updated commit-msg",
		"  Repaired pre-push",
		"  Skipping post-checkout (custom)",
		"  Hook out of sync: prepare-commit-msg (checksum mismatch)",
		"  Unrelated informational line",
	}, "\n")

	res := parseSyncHooksOutput(raw, true, false)
	if res.UpToDate {
		t.Fatal("expected UpToDate=false when hooks were updated/out-of-sync")
	}
	if len(res.Updated) != 3 {
		t.Fatalf("expected 3 updated hooks, got %v", res.Updated)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "post-checkout" {
		t.Fatalf("expected skipped=[post-checkout], got %v", res.Skipped)
	}
	if len(res.OutOfSync) != 1 || res.OutOfSync[0] != "prepare-commit-msg" {
		t.Fatalf("expected out_of_sync=[prepare-commit-msg], got %v", res.OutOfSync)
	}

	if got := extractHookName("no-known-verb here"); got != "no-known-verb here" {
		t.Fatalf("expected fallback trimmed line, got %q", got)
	}
	if got := extractHookName("Installed "); got != "Installed " {
		t.Fatalf("expected fallback when verb has no trailing field, got %q", got)
	}
}

func TestResolveKernelSyncStore_NilProcessor(t *testing.T) {
	if _, err := resolveKernelSyncStore(nil); err == nil {
		t.Fatal("expected error when processor is nil")
	}
}
