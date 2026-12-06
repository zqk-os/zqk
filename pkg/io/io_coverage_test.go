package io

import (
	"context"
	"testing"
	"time"
)

func TestThrottler_IntervalsLastAccessAndReset(t *testing.T) {
	// Non-positive interval defaults to 500ms.
	def := NewThrottler(0)
	if def.defaultInterval != 500*time.Millisecond {
		t.Fatalf("NewThrottler(0) defaultInterval = %v, want 500ms", def.defaultInterval)
	}

	tr := NewThrottler(5 * time.Millisecond)
	tr.SetDefaultInterval(0) // ignored
	if tr.defaultInterval != 5*time.Millisecond {
		t.Fatalf("SetDefaultInterval(0) mutated defaultInterval to %v", tr.defaultInterval)
	}
	tr.SetDefaultInterval(2 * time.Millisecond)
	if tr.defaultInterval != 2*time.Millisecond {
		t.Fatalf("SetDefaultInterval(2ms) = %v, want 2ms", tr.defaultInterval)
	}

	tr.SetDomainInterval("  ", time.Second) // ignored
	tr.SetDomainInterval(" Example.COM ", 1*time.Millisecond)
	if got := tr.domainIntervals["example.com"]; got != 1*time.Millisecond {
		t.Fatalf("domainIntervals[example.com] = %v, want 1ms", got)
	}

	if !tr.GetLastAccess("example.com").IsZero() {
		t.Fatal("expected zero GetLastAccess before first Wait")
	}

	ctx := context.Background()
	if err := tr.Wait(ctx, "https://Example.COM/path"); err != nil {
		t.Fatalf("Wait(example.com) err: %v", err)
	}
	if tr.GetLastAccess("EXAMPLE.COM").IsZero() {
		t.Fatal("expected non-zero GetLastAccess after Wait")
	}

	// Second call exercises waitDuration > 0 with custom domain interval.
	if err := tr.WaitDomain(ctx, "example.com"); err != nil {
		t.Fatalf("second WaitDomain err: %v", err)
	}

	// Empty domain fails cleanly.
	if err := tr.WaitDomain(ctx, "   "); err == nil {
		t.Fatal("expected error for empty domain")
	}

	// Invalid URL fails cleanly in Wait and ExtractDomain.
	if err := tr.Wait(ctx, "http://"); err == nil {
		t.Fatal("expected error for empty host URL")
	}
	if _, err := ExtractDomain("http://[::1"); err == nil {
		t.Fatal("expected parse error for malformed URL")
	}

	tr.Reset()
	if !tr.GetLastAccess("example.com").IsZero() {
		t.Fatal("expected zero GetLastAccess after Reset")
	}
}

func TestIoIndex_SaveAndFindPreviousFetch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetURL := "https://docs.example.test/page"

	// Guard against empty root or nil record.
	saveToIoIndex("", targetURL, &IoCacheRecord{ID: "IOC-1", URL: targetURL})
	saveToIoIndex(root, targetURL, nil)
	if got := findPreviousFetch(ctx, nil, root, targetURL); got != nil {
		t.Fatalf("expected nil before save, got %+v", got)
	}

	rec1 := &IoCacheRecord{
		ID:           "IOC-1",
		URL:          targetURL,
		CleanHash:    "abc123",
		CleanContent: "hello world",
	}
	saveToIoIndex(root, targetURL, rec1)

	got := findPreviousFetch(ctx, nil, root, targetURL)
	if got == nil || got.ID != "IOC-1" || got.CleanHash != "abc123" {
		t.Fatalf("findPreviousFetch got %+v, want IOC-1", got)
	}

	// Updating an existing index merges with previous entries.
	otherURL := "https://docs.example.test/other"
	rec2 := &IoCacheRecord{
		ID:           "IOC-2",
		URL:          otherURL,
		CleanHash:    "def456",
		CleanContent: "second page",
	}
	saveToIoIndex(root, otherURL, rec2)

	if got1 := findPreviousFetch(ctx, nil, root, targetURL); got1 == nil || got1.ID != "IOC-1" {
		t.Fatalf("expected IOC-1 preserved after merge, got %+v", got1)
	}
	if got2 := findPreviousFetch(ctx, nil, root, otherURL); got2 == nil || got2.ID != "IOC-2" {
		t.Fatalf("expected IOC-2 present after merge, got %+v", got2)
	}

	if got := min(3, 5); got != 3 {
		t.Fatalf("min(3, 5) = %d, want 3", got)
	}
	if got := min(7, 2); got != 2 {
		t.Fatalf("min(7, 2) = %d, want 2", got)
	}
}
