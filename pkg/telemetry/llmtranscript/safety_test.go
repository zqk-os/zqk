package llmtranscript

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseTranscriptRejectsNilReader(t *testing.T) {
	if _, err := ParseTranscript(nil); err == nil {
		t.Fatalf("expected error for nil reader")
	}
}

func TestAnalyzeDirectorySafetyGuardsAndUTC(t *testing.T) {
	if _, err := AnalyzeDirectory("   ", "test-model"); err == nil {
		t.Fatalf("expected error for blank rootDir")
	}

	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	sampleLine := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"ok"}` + "\n"
	if err := fileutil.WriteFile(outside, []byte(sampleLine), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	// Symlink named transcript.jsonl must be skipped by !info.Mode().IsRegular().
	convDir := filepath.Join(root, "conv-symlink")
	if err := fileutil.MkdirAll(convDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir convDir: %v", err)
	}
	if err := fileutil.Symlink(outside, filepath.Join(convDir, "transcript.jsonl")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	report, err := AnalyzeDirectory(root, "test-model")
	if err != nil {
		t.Fatalf("AnalyzeDirectory: %v", err)
	}
	if report.ConversationsAnalyzed != 0 {
		t.Fatalf("expected symlink transcript to be skipped, got %d", report.ConversationsAnalyzed)
	}
	if report.GeneratedAt.Location() != time.UTC {
		t.Fatalf("expected UTC GeneratedAt, got %v", report.GeneratedAt.Location())
	}
}
