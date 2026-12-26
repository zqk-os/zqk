package antigravity

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInboxAdapter_DeliverSymlinkEscapeAndWriteFaults(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	conv := filepath.Join(tmp, "conv-boundary")
	transcript := filepath.Join(conv, systemGeneratedDir, "logs", "transcript.jsonl")
	undelivered := undeliveredInboxDir(conv)
	msgDir := filepath.Dir(undelivered)
	if err := fileutil.EnsureDir(undelivered); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	adapter := &InboxAdapter{TranscriptPath: transcript}

	outsideJSON := filepath.Join(tmp, "outside.json")
	if err := fileutil.Symlink(outsideJSON, filepath.Join(msgDir, "esc-json.json")); err != nil {
		t.Fatalf("Symlink json: %v", err)
	}
	if err := adapter.Deliver(context.Background(), "hi", "esc-json", nil); err == nil || !strings.Contains(err.Error(), "message path escapes inbox") {
		t.Fatalf("expected message path escape error, got %v", err)
	}

	outsideMarker := filepath.Join(tmp, "outside.marker")
	if err := fileutil.Symlink(outsideMarker, filepath.Join(undelivered, "esc-marker")); err != nil {
		t.Fatalf("Symlink marker: %v", err)
	}
	if err := adapter.Deliver(context.Background(), "hi", "esc-marker", nil); err == nil || !strings.Contains(err.Error(), "marker path escapes undelivered inbox") {
		t.Fatalf("expected marker path escape error, got %v", err)
	}

	blockedJSONDir := filepath.Join(msgDir, "dir-json.json")
	if err := fileutil.MkdirAll(blockedJSONDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll blockedJSONDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(blockedJSONDir, "keep"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile blockedJSONDir: %v", err)
	}
	if err := adapter.Deliver(context.Background(), "hi", "dir-json", nil); err == nil {
		t.Fatal("expected WriteFileAtomic failure when message JSON target is a non-empty directory")
	}

	blockedMarkerDir := filepath.Join(undelivered, "dir-marker")
	if err := fileutil.MkdirAll(blockedMarkerDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll blockedMarkerDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(blockedMarkerDir, "keep"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile blockedMarkerDir: %v", err)
	}
	if err := adapter.Deliver(context.Background(), "hi", "dir-marker", nil); err == nil {
		t.Fatal("expected WriteFileAtomic failure when marker target is a non-empty directory")
	}
}

func TestResolveActiveTranscript_BrokenSymlinkMalformedMetaAndStandaloneEnv(t *testing.T) {
	tmp := t.TempDir()
	mockHome := filepath.Join(tmp, "home")
	projA := filepath.Join(tmp, "proj-a")
	projB := filepath.Join(tmp, "proj-b")
	for _, dir := range []string{mockHome, projA, projB} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatalf("EnsureDir %s: %v", dir, err)
		}
	}

	brainRoot := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain")
	brokenConv := filepath.Join(brainRoot, "conv-broken")
	brokenLog := filepath.Join(brokenConv, systemGeneratedDir, "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(brokenLog)); err != nil {
		t.Fatalf("EnsureDir brokenLog: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(brokenConv, "metadata.json"), []byte(`{"workspace_path":"`+filepath.ToSlash(projA)+`"}`)); err != nil {
		t.Fatalf("WriteSecureFile broken metadata: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(tmp, "nonexistent-target.jsonl"), brokenLog); err != nil {
		t.Fatalf("Symlink brokenLog: %v", err)
	}

	validConv := filepath.Join(brainRoot, "conv-valid")
	validLog := filepath.Join(validConv, systemGeneratedDir, "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(validLog)); err != nil {
		t.Fatalf("EnsureDir validLog: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(validConv, "metadata.json"), []byte("{malformed-json")); err != nil {
		t.Fatalf("WriteSecureFile malformed metadata: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(validConv, "conversation.json"), []byte("null")); err != nil {
		t.Fatalf("WriteSecureFile null conversation: %v", err)
	}
	transcriptLines := "not-valid-json\nnull\n" + `{"cwd":"` + filepath.ToSlash(projA) + `"}` + "\n"
	if err := fileutil.WriteSecureFile(validLog, []byte(transcriptLines)); err != nil {
		t.Fatalf("WriteSecureFile validLog: %v", err)
	}

	t.Setenv("HOME", mockHome)
	t.Setenv(zqkenv.AGTranscriptPath().Key, "")

	if got := ResolveActiveTranscript(); got != validLog {
		t.Fatalf("ResolveActiveTranscript() = %q, want %q", got, validLog)
	}
	if got := ResolveActiveTranscriptForProject(projA); got != validLog {
		t.Fatalf("ResolveActiveTranscriptForProject(projA) = %q, want %q", got, validLog)
	}

	standalone := filepath.Join(tmp, "standalone.jsonl")
	if err := fileutil.WriteSecureFile(standalone, []byte("{}\n")); err != nil {
		t.Fatalf("WriteSecureFile standalone: %v", err)
	}
	t.Setenv(zqkenv.AGTranscriptPath().Key, standalone)
	if got := ResolveActiveTranscriptForProject(projA); got != standalone {
		t.Fatalf("standalone transcript without workspace meta = %q, want %q", got, standalone)
	}

	if err := fileutil.WriteSecureFile(standalone, []byte(`{"cwd":"`+filepath.ToSlash(projB)+`"}`+"\n")); err != nil {
		t.Fatalf("WriteSecureFile standalone projB: %v", err)
	}
	if got := ResolveActiveTranscriptForProject(projA); got != "" {
		t.Fatalf("standalone transcript belonging to projB leaked to projA: %q", got)
	}
}
