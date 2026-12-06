package observer

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubLLMClient struct {
	llm.Client
	resp string
	err  error
}

func (s *stubLLMClient) GenerateCompletion(context.Context, string, string) (string, error) {
	return s.resp, s.err
}

func TestCoach_GenerateDynamicTips_And_CleanJSONResponse(t *testing.T) {
	// cleanJSONResponse cases
	if got := cleanJSONResponse("  [\"a\"]  "); got != `["a"]` {
		t.Fatalf("unexpected plain cleanJSONResponse: %q", got)
	}
	fenced := "```json\n[\"tip1\", \"tip2\"]\n```"
	if got := cleanJSONResponse(fenced); got != `["tip1", "tip2"]` {
		t.Fatalf("unexpected fenced cleanJSONResponse: %q", got)
	}

	// LLM error propagation
	_, err := GenerateDynamicTips(context.Background(), &stubLLMClient{err: errors.New("offline")}, t.TempDir(), "state")
	if err == nil || !strings.Contains(err.Error(), "failed to generate tips") {
		t.Fatalf("expected wrapped LLM error, got %v", err)
	}

	// Invalid JSON response
	_, err = GenerateDynamicTips(context.Background(), &stubLLMClient{resp: "not json"}, t.TempDir(), "state")
	if err == nil || !strings.Contains(err.Error(), "failed to unmarshal tips") {
		t.Fatalf("expected unmarshal error, got %v", err)
	}

	// Valid fenced JSON response
	tips, err := GenerateDynamicTips(context.Background(), &stubLLMClient{
		resp: "```json\n[\"ZQK Observer Tip: Run zqk test run\", \"ZQK Observer Tip: Orchestrate BLIs\"]\n```",
	}, t.TempDir(), "state")
	if err != nil {
		t.Fatalf("GenerateDynamicTips failed: %v", err)
	}
	if len(tips) != 2 || !strings.Contains(tips[0], "ZQK Observer Tip:") {
		t.Fatalf("unexpected tips: %v", tips)
	}
}

func TestCoach_CachedTips_ReadWriteFormat(t *testing.T) {
	tmpRoot := t.TempDir()

	// Missing cache returns nil / empty string
	if got := ReadCachedTips(tmpRoot); got != nil {
		t.Fatalf("expected nil tips on missing cache, got %v", got)
	}
	if got := FormatCachedTips(tmpRoot); got != "" {
		t.Fatalf("expected empty formatted tips on missing cache, got %q", got)
	}

	// Write + Read + Format round-trip
	want := []string{"ZQK Observer Tip: One", "ZQK Observer Tip: Two"}
	if err := WriteCachedTips(tmpRoot, want); err != nil {
		t.Fatalf("WriteCachedTips failed: %v", err)
	}
	got := ReadCachedTips(tmpRoot)
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("ReadCachedTips mismatch: got %v want %v", got, want)
	}
	formatted := FormatCachedTips(tmpRoot)
	if !strings.Contains(formatted, "AST Observer Insights") || !strings.Contains(formatted, want[0]) || !strings.Contains(formatted, want[1]) {
		t.Fatalf("unexpected FormatCachedTips output:\n%s", formatted)
	}

	// Corrupt JSON returns nil
	if err := fileutil.WriteFile(paths.ObserverTipsPath(tmpRoot), []byte("{corrupt"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if got := ReadCachedTips(tmpRoot); got != nil {
		t.Fatalf("expected nil tips on corrupt JSON, got %v", got)
	}

	// Unwritable project root fails EnsureDir cleanly
	blocker := filepath.Join(t.TempDir(), "file-not-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := WriteCachedTips(blocker, want); err == nil {
		t.Fatal("expected WriteCachedTips error on unwritable root")
	}
}
