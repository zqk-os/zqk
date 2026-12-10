package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEmbeddedTSDBProviderNilAndContextGuards(t *testing.T) {
	var nilProvider *EmbeddedTSDBProvider
	if err := nilProvider.Initialize(context.Background()); err == nil {
		t.Fatalf("expected error on nil Initialize")
	}
	if err := nilProvider.WriteBatch(context.Background(), nil); err == nil {
		t.Fatalf("expected error on nil WriteBatch")
	}
	if _, err := nilProvider.Query(context.Background(), TSDBQuery{}); err == nil {
		t.Fatalf("expected error on nil Query")
	}
	if !nilProvider.IsClosed() {
		t.Fatalf("expected nil provider IsClosed() == true")
	}
	if err := nilProvider.Close(context.Background()); err != nil {
		t.Fatalf("expected nil provider Close() == nil, got %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	p := NewEmbeddedTSDBProvider(t.TempDir())
	if err := p.Initialize(canceledCtx); err == nil {
		t.Fatalf("expected canceled context error on Initialize")
	}
	if err := NewEmbeddedTSDBProvider("   ").Initialize(context.Background()); err == nil {
		t.Fatalf("expected error for blank baseDir")
	}
}

func TestEmbeddedTSDBProviderUTCBucketAndReinitializeClosesPriorFD(t *testing.T) {
	dir := t.TempDir()
	p := NewEmbeddedTSDBProvider(dir)
	if err := p.Initialize(context.Background()); err != nil {
		t.Fatalf("first Initialize: %v", err)
	}
	// Re-initializing must cleanly close prior logFile and keep provider open.
	if err := p.Initialize(context.Background()); err != nil {
		t.Fatalf("second Initialize: %v", err)
	}
	defer func() { _ = p.Close(context.Background()) }()

	if p.IsClosed() {
		t.Fatalf("expected provider to be open after Initialize")
	}

	expectedFile := filepath.Join(dir, "metrics-"+time.Now().UTC().Format("2006-01-02")+".tsdb")
	if _, err := fileutil.Stat(expectedFile); err != nil {
		t.Fatalf("expected UTC daily TSDB file %q to exist: %v", expectedFile, err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := p.WritePoint(context.Background(), TSDBPoint{
		Measurement: "cpu",
		Tags:        map[string]string{"host": "n1"},
		Fields:      map[string]any{"pct": 42.5},
		Timestamp:   now,
	}); err != nil {
		t.Fatalf("WritePoint: %v", err)
	}

	res, err := p.Query(context.Background(), TSDBQuery{
		Measurement: "cpu",
		StartTime:   now.Add(-time.Minute),
		EndTime:     now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(res.Points) != 1 || res.Points[0].Timestamp.Location() != time.UTC {
		t.Fatalf("expected 1 UTC point, got %#v", res.Points)
	}
}

func TestTDEInboxFilePathRejectsTraversalAndUsesUTC(t *testing.T) {
	root := t.TempDir()
	// 2026-12-06 23:30:00-08:00 is 2026-12-07 07:30:00Z in UTC.
	pst := time.FixedZone("PST", -8*3600)
	ts := time.Date(2026, 12, 6, 23, 30, 0, 0, pst)

	p, ok := tdeInboxFilePath(root, "BLI-123", ts)
	if !ok {
		t.Fatalf("expected valid TDE inbox path")
	}
	if !strings.HasSuffix(p, "tde_BLI-123_20261207073000.json") {
		t.Fatalf("expected UTC filename suffix, got %q", p)
	}

	for _, bad := range []string{"", " ", ".", "..", "../escape", "sub/id", `..\escape`} {
		if got, ok := tdeInboxFilePath(root, bad, ts); ok {
			t.Fatalf("expected rejection for bad id %q, got %q", bad, got)
		}
	}
}
