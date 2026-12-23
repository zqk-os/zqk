package whatsnext

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadAndEnrichExternalIssues_DirectHelpers(t *testing.T) {
	// Empty root returns nil.
	if got := LoadExternalIssuesSnapshot(""); got != nil {
		t.Fatalf("expected nil for empty projectRoot, got %+v", got)
	}
	// Nil ambience guard.
	EnrichExternalIssues(nil, t.TempDir())

	root := t.TempDir()
	cachePath := filepath.Join(root, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	payload := `{"open_count":5,"bug_count":2,"security_count":1,"enhancement_count":2,"top_issue_numbers":[10,11],"measured_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}`
	if err := fileutil.WriteFile(cachePath, []byte(payload), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	snap := LoadExternalIssuesSnapshot(root)
	if snap == nil || !snap.Available || snap.OpenCount != 5 {
		t.Fatalf("expected available snapshot with OpenCount=5, got %+v", snap)
	}

	amb := &KernelAmbience{}
	EnrichExternalIssues(amb, root)
	if amb.ExternalIssues == nil || amb.ExternalIssues.SecurityCount != 1 {
		t.Fatalf("expected enriched ExternalIssues with SecurityCount=1, got %+v", amb.ExternalIssues)
	}
}

func TestLLMSpendFormattingAndTimestampParsing(t *testing.T) {
	if got := formatLLMSpendWindow(2 * time.Hour); got != "2h" {
		t.Fatalf("expected 2h, got %q", got)
	}
	if got := formatLLMSpendWindow(15 * time.Minute); got != "15m" {
		t.Fatalf("expected 15m, got %q", got)
	}
	if got := formatLLMSpendWindow(90 * time.Second); got != "1m30s" {
		t.Fatalf("expected 1m30s, got %q", got)
	}

	if _, ok := parseLLMSpendTimestamp(""); ok {
		t.Fatal("expected false for empty timestamp")
	}
	if _, ok := parseLLMSpendTimestamp("not-a-timestamp"); ok {
		t.Fatal("expected false for malformed timestamp")
	}
	if ts, ok := parseLLMSpendTimestamp("2026-12-06T12:00:00Z"); !ok || ts.IsZero() {
		t.Fatalf("expected valid parsed timestamp, got %v ok=%v", ts, ok)
	}
}

func TestMaterializedView_RecentEventsCapAndWALSubscribers(t *testing.T) {
	root := t.TempDir()
	view := NewWhatsNextMaterializedView(root)

	view.mu.Lock()
	for i := 0; i < maxRecentEventsCapacity+5; i++ {
		view.appendRecentEventLocked(WhatsNextEventSummary{
			Message: "event",
		})
	}
	gotLen := len(view.recentEvents)
	view.mu.Unlock()
	if gotLen != maxRecentEventsCapacity {
		t.Fatalf("expected recentEvents capped at %d, got %d", maxRecentEventsCapacity, gotLen)
	}

	// Exercise SubscribeWAL and StartBackgroundWALSubscriber with nil engine + canceled ctx.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	view.engine = nil
	updateCh := make(chan struct{}, 1)
	view.SubscribeWAL(ctx, updateCh)
	view.StartBackgroundWALSubscriber(ctx, updateCh)
	// Yield so the already-canceled subscriber goroutine can observe ctx.Done() and exit.
	runtime.Gosched()
}
