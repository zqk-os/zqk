package io

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiffClean_AndThrottlerEdges(t *testing.T) {
	if got := DiffClean("same", "same", "", ""); !strings.Contains(got, "No changes") {
		t.Fatalf("DiffClean equal = %q", got)
	}
	diff := DiffClean("a\nb\nc", "a\nx\nc\nd", "", "")
	if !strings.Contains(diff, "--- previous") || !strings.Contains(diff, "+++ current") || !strings.Contains(diff, "- b") || !strings.Contains(diff, "+ x") || !strings.Contains(diff, "+ d") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}

	th := NewThrottler(0)
	th.SetDefaultInterval(50 * time.Millisecond)
	th.SetDomainInterval("example.com", 200*time.Millisecond)

	if dom, err := ExtractDomain("example.com/path"); err != nil || dom != "example.com" {
		t.Fatalf("ExtractDomain bare = (%q, %v)", dom, err)
	}
	if _, err := ExtractDomain("://bad-url"); err == nil {
		t.Fatal("expected ExtractDomain error for bad URL")
	}
	if _, err := ExtractDomain("https:///no-host"); err == nil {
		t.Fatal("expected ExtractDomain error for empty host")
	}
	if err := th.WaitDomain(context.Background(), "   "); err == nil {
		t.Fatal("expected WaitDomain error for empty domain")
	}

	// First call succeeds immediately; second call with canceled ctx aborts during throttle wait.
	if err := th.WaitDomain(context.Background(), "example.com"); err != nil {
		t.Fatalf("first WaitDomain: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := th.WaitDomain(canceledCtx, "example.com"); err == nil {
		t.Fatal("expected canceled WaitDomain error")
	}
}

func TestFetch_CacheAndDiffRoundTrip(t *testing.T) {
	body := "<html><body><h1>Version 1</h1></body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	ctx := context.Background()
	th := NewThrottler(time.Millisecond)
	root := t.TempDir()

	if _, err := Fetch(ctx, nil, th, "   ", FetchOptions{}); err == nil {
		t.Fatal("expected error for empty URL")
	}

	res1, err := Fetch(ctx, nil, th, srv.URL, FetchOptions{
		HTTPClient:           srv.Client(),
		ProjectRoot:          root,
		CacheCAS:             true,
		Diff:                 true,
		AllowPrivateNetworks: true,
	})
	if err != nil {
		t.Fatalf("Fetch 1 failed: %v", err)
	}
	if !res1.Cached || !strings.Contains(res1.Diff, "No previous fetch") {
		t.Fatalf("unexpected res1: cached=%v diff=%q", res1.Cached, res1.Diff)
	}

	body = "<html><body><h1>Version 2</h1></body></html>"
	res2, err := Fetch(ctx, nil, th, srv.URL, FetchOptions{
		HTTPClient:           srv.Client(),
		ProjectRoot:          root,
		CacheCAS:             true,
		Diff:                 true,
		AllowPrivateNetworks: true,
	})
	if err != nil {
		t.Fatalf("Fetch 2 failed: %v", err)
	}
	if res2.PreviousHash == "" || !strings.Contains(res2.Diff, "Version 2") {
		t.Fatalf("expected diff against previous cached fetch, got prev=%q diff=%q", res2.PreviousHash, res2.Diff)
	}

	// mapToRecord round-trip.
	rec := mapToRecord(map[string]any{
		"id":            "IOC-1",
		"title":         "t",
		"url":           srv.URL,
		"domain":        "127.0.0.1",
		"raw_hash":      "rh",
		"clean_hash":    "ch",
		"raw_content":   "rc",
		"clean_content": "cc",
		"fetched_at":    "now",
	})
	if rec.ID != "IOC-1" || rec.CleanContent != "cc" {
		t.Fatalf("unexpected mapToRecord: %+v", rec)
	}
}
