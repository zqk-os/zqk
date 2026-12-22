package antigravity

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestResolveActiveTranscriptForProject_ScopesStrictlyToProjectRoot(t *testing.T) {
	tmp := t.TempDir()
	mockHome := filepath.Join(tmp, "home")
	projectA := filepath.Join(tmp, "proj-a")
	projectB := filepath.Join(tmp, "proj-b")
	projectC := filepath.Join(tmp, "proj-c")
	for _, d := range []string{mockHome, projectA, projectB, projectC} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HOME", mockHome)
	t.Setenv(zqkenv.AGTranscriptPath().Key, "")

	// Conversation 1 belongs to projectA (via metadata.json), older.
	convA := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv-a")
	logA := filepath.Join(convA, systemGeneratedDir, "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(logA)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(convA, "metadata.json"), []byte(`{"workspace_path": "`+filepath.ToSlash(projectA)+`"}`)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(logA, []byte(`{"step_index":1,"type":"USER_INPUT","content":"hello A"}`+"\n")); err != nil {
		t.Fatal(err)
	}

	// Conversation 2 belongs to projectB (via transcript cwd), newer.
	convB := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv-b")
	logB := filepath.Join(convB, systemGeneratedDir, "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(logB)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(logB, []byte(`{"step_index":1,"cwd":"`+filepath.ToSlash(projectB)+`","type":"USER_INPUT","content":"hello B"}`+"\n")); err != nil {
		t.Fatal(err)
	}
	olderTime := time.Now().Add(-2 * time.Minute)
	newerTime := time.Now().Add(-1 * time.Minute)
	if err := fileutil.Chtimes(logA, olderTime, olderTime); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(logB, newerTime, newerTime); err != nil {
		t.Fatal(err)
	}

	// Project A must resolve conv-a even though conv-b is newer.
	if got := ResolveActiveTranscriptForProject(projectA); got != logA {
		t.Fatalf("projectA: got %q, want %q", got, logA)
	}
	// Project B must resolve conv-b.
	if got := ResolveActiveTranscriptForProject(projectB); got != logB {
		t.Fatalf("projectB: got %q, want %q", got, logB)
	}
	// Project C has no matching conversation; must return "" instead of leaking conv-b.
	if got := ResolveActiveTranscriptForProject(projectC); got != "" {
		t.Fatalf("projectC: expected empty string, got %q", got)
	}
}
