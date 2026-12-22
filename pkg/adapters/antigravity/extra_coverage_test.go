package antigravity

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestConversationID_EdgeCases(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", ""},
		{".", ""},
		{string(filepath.Separator), ""},
		{"/a/b/my-conversation-id", "my-conversation-id"},
	}

	for _, tc := range tests {
		got := ConversationID(tc.input)
		if got != tc.want {
			t.Errorf("ConversationID(%q) = %q; want %q", tc.input, got, tc.want)
		}
	}
}

func TestInboxAdapter_DeliverErrors(t *testing.T) {
	// 1. Invalid transcript path
	adapter := &InboxAdapter{TranscriptPath: "invalid-transcript"}
	err := adapter.Deliver(context.Background(), "msg", "id-1", nil)
	if err == nil {
		t.Fatal("expected error for invalid transcript path")
	}

	// 2. EnsureDir failure (convRoot is blocked by a file)
	tmp := t.TempDir()
	convRoot := filepath.Join(tmp, "blocked-conv")
	transcript := filepath.Join(convRoot, systemGeneratedDir, "logs", "transcript.jsonl")
	// Make a file where systemGeneratedDir should be a directory
	if err := fileutil.MkdirAll(convRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	blockedFile := filepath.Join(convRoot, systemGeneratedDir)
	if err := fileutil.WriteFile(blockedFile, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}

	adapterBlocked := &InboxAdapter{TranscriptPath: transcript}
	err = adapterBlocked.Deliver(context.Background(), "msg", "id-2", nil)
	if err == nil {
		t.Fatal("expected error when directory creation is blocked")
	}
}

func TestResolveActiveTranscript(t *testing.T) {
	tmp := t.TempDir()

	// Scenario 1: AG_TRANSCRIPT_PATH points to an existing file
	validFile := filepath.Join(tmp, "custom_transcript.jsonl")
	if err := fileutil.WriteFile(validFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.AGTranscriptPath().Key, validFile)

	got := ResolveActiveTranscript()
	if got != validFile {
		t.Fatalf("expected %q, got %q", validFile, got)
	}

	// Scenario 2: AG_TRANSCRIPT_PATH points to non-existent file, and HOME has mock brains
	t.Setenv(zqkenv.AGTranscriptPath().Key, filepath.Join(tmp, "non_existent.jsonl"))

	mockHome := filepath.Join(tmp, "home")
	t.Setenv("HOME", mockHome)

	// Sub-scenario 2a: No brain directory in mockHome
	if res := ResolveActiveTranscript(); res != "" {
		t.Fatalf("expected empty when no transcripts match, got %q", res)
	}

	// Sub-scenario 2b: Create two mock transcripts with different mod times
	conv1Log := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv1", systemGeneratedDir, "logs", "transcript.jsonl")
	conv2Log := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv2", systemGeneratedDir, "logs", "transcript.jsonl")

	if err := fileutil.EnsureDir(filepath.Dir(conv1Log)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Dir(conv2Log)); err != nil {
		t.Fatal(err)
	}

	if err := fileutil.WriteFile(conv1Log, []byte("conv1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(conv2Log, []byte("conv2"), 0o600); err != nil {
		t.Fatal(err)
	}
	olderTime := time.Now().Add(-2 * time.Minute)
	newerTime := time.Now().Add(-1 * time.Minute)
	if err := fileutil.Chtimes(conv1Log, olderTime, olderTime); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(conv2Log, newerTime, newerTime); err != nil {
		t.Fatal(err)
	}

	// conv2 is newer
	gotNewest := ResolveActiveTranscript()
	if gotNewest != conv2Log {
		t.Fatalf("expected newest %q, got %q", conv2Log, gotNewest)
	}

	// Scenario 3: Empty home
	t.Setenv(zqkenv.AGTranscriptPath().Key, "")
	t.Setenv("HOME", "")
	if res := ResolveActiveTranscript(); res != "" {
		t.Fatalf("expected empty transcript path when HOME is empty, got %q", res)
	}
}

func TestResolveActiveTranscriptForProject_Comprehensive(t *testing.T) {
	tmp := t.TempDir()
	projA := filepath.Join(tmp, "proj-a")
	projB := filepath.Join(tmp, "proj-b")
	if err := fileutil.EnsureDir(projA); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(projB); err != nil {
		t.Fatal(err)
	}

	// Empty project root returns "".
	if got := ResolveActiveTranscriptForProject("   "); got != "" {
		t.Fatalf("expected empty for blank projectRoot, got %q", got)
	}

	// canonicalizeWorkspacePath with blank and non-existent path.
	if got := canonicalizeWorkspacePath(" "); got != "" {
		t.Fatalf("expected empty canonical path, got %q", got)
	}
	missing := filepath.Join(tmp, "does-not-exist-yet")
	if got := canonicalizeWorkspacePath(missing); got == "" {
		t.Fatalf("expected non-empty fallback canonical path for %q", missing)
	}

	// AG_TRANSCRIPT_PATH with no workspace metadata -> returns p.
	noMetaConv := filepath.Join(tmp, "conv-nometa")
	noMetaTranscript := filepath.Join(noMetaConv, systemGeneratedDir, "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(noMetaTranscript)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(noMetaTranscript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.AGTranscriptPath().Key, noMetaTranscript)
	if got := ResolveActiveTranscriptForProject(projA); got != noMetaTranscript {
		t.Fatalf("expected %q when no workspace meta, got %q", noMetaTranscript, got)
	}

	// AG_TRANSCRIPT_PATH with workspace metadata for projB -> rejected for projA, accepted for projB.
	if err := fileutil.WriteFile(filepath.Join(noMetaConv, "metadata.json"), []byte(`{"workspaces":["", "`+projB+`", {"workspace_root":"`+projB+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveActiveTranscriptForProject(projA); got != "" {
		t.Fatalf("expected empty when AG_TRANSCRIPT_PATH belongs to another project, got %q", got)
	}
	if got := ResolveActiveTranscriptForProject(projB); got != noMetaTranscript {
		t.Fatalf("expected %q for matching projB, got %q", noMetaTranscript, got)
	}

	// Unset AG_TRANSCRIPT_PATH, test empty brain dir then multiple matching transcripts.
	t.Setenv(zqkenv.AGTranscriptPath().Key, "")
	mockHome := filepath.Join(tmp, "home")
	t.Setenv("HOME", mockHome)
	if got := ResolveActiveTranscriptForProject(projA); got != "" {
		t.Fatalf("expected empty with no brain dir, got %q", got)
	}

	// Two matching conversations for projA (older and newer) + one for projB.
	mkConv := func(name, metaJSON string) string {
		convDir := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", name)
		tr := filepath.Join(convDir, systemGeneratedDir, "logs", "transcript.jsonl")
		if err := fileutil.EnsureDir(filepath.Dir(tr)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(tr, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(convDir, "workspace.json"), []byte(metaJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	baseTime := time.Now().Add(-3 * time.Minute)
	oldestA := mkConv("c-old", `{"workspaces":["`+projA+`"]}`)
	newestA := mkConv("c-new", `{"workspaces":[{"projectRoot":"`+projA+`"}]}`)
	otherB := mkConv("c-other", `{"workspace":"`+projB+`"}`)
	if err := fileutil.Chtimes(oldestA, baseTime, baseTime); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(newestA, baseTime.Add(time.Minute), baseTime.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(otherB, baseTime.Add(2*time.Minute), baseTime.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	if got := ResolveActiveTranscriptForProject(projA); got != newestA {
		t.Fatalf("expected newest matching transcript %q, got %q", newestA, got)
	}
}

func TestLookPathAgentAPI_Branches(t *testing.T) {
	tmp := t.TempDir()

	// 1. Found in PATH.
	binDir := filepath.Join(tmp, "bin")
	if err := fileutil.EnsureDir(binDir); err != nil {
		t.Fatal(err)
	}
	pathBin := filepath.Join(binDir, "agentapi")
	if err := fileutil.WriteFile(pathBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	if got := LookPathAgentAPI(); got != pathBin {
		t.Fatalf("expected PATH agentapi %q, got %q", pathBin, got)
	}

	// 2. Not in PATH, found under HOME/.gemini/antigravity-cli/bin/agentapi.
	t.Setenv("PATH", filepath.Join(tmp, "empty-path"))
	mockHome := filepath.Join(tmp, "home")
	t.Setenv("HOME", mockHome)
	homeBin := filepath.Join(mockHome, DefaultAgentAPIBinarySubpath)
	if err := fileutil.EnsureDir(filepath.Dir(homeBin)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(homeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := LookPathAgentAPI(); got != homeBin {
		t.Fatalf("expected HOME agentapi %q, got %q", homeBin, got)
	}

	// 3. Not in PATH and HOME empty -> "".
	t.Setenv("HOME", "")
	if got := LookPathAgentAPI(); got != "" {
		t.Fatalf("expected empty when HOME and PATH have no agentapi, got %q", got)
	}
}
