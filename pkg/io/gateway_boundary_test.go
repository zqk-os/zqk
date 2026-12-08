package io

import (
	"context"
	"errors"
	stdIO "io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type failingReadCloser struct{}

func (failingReadCloser) Read([]byte) (int, error) {
	return 0, errors.New("simulated body read failure")
}

func (failingReadCloser) Close() error { return nil }

type createFailFallbackStore struct {
	*mockIoStorage
	failCreate   bool
	emptyFilter  bool
	updateCalled bool
}

func (s *createFailFallbackStore) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	if s.failCreate {
		return errors.New("already exists")
	}
	return s.mockIoStorage.Create(ctx, sec, obj)
}

func (s *createFailFallbackStore) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	s.updateCalled = true
	return s.mockIoStorage.Update(ctx, sec, id, updates)
}

func (s *createFailFallbackStore) List(ctx context.Context, sec *pkgctx.SecurityContext, sc *storage.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.emptyFilter && len(filter.Filters) > 0 {
		return &storage.QueryResult{Objects: nil}, nil
	}
	return s.mockIoStorage.List(ctx, sec, sc, filter)
}

func TestFetch_ErrorAndBoundaryPaths(t *testing.T) {
	ctx := context.Background()

	// 1. Empty URL.
	if _, err := Fetch(ctx, nil, nil, "   ", FetchOptions{}); err == nil {
		t.Fatal("expected error for empty URL")
	}

	// 2. Malformed URL fails ExtractDomain.
	if _, err := Fetch(ctx, nil, nil, "http://[::1", FetchOptions{}); err == nil {
		t.Fatal("expected error for malformed URL")
	}

	// 3. Throttle canceled context returns error.
	tr := NewThrottler(2 * time.Second)
	if err := tr.Wait(ctx, "https://throttle-cancel.test/a"); err != nil {
		t.Fatalf("priming throttle failed: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Fetch(cancelCtx, nil, tr, "https://throttle-cancel.test/b", FetchOptions{}); err == nil {
		t.Fatal("expected throttle abort error on canceled context")
	}

	// 4. HTTP client Do failure.
	failClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial refused")
		}),
	}
	if _, err := Fetch(ctx, nil, NewThrottler(time.Millisecond), "https://fail-do.test/page", FetchOptions{HTTPClient: failClient, AllowPrivateNetworks: true}); err == nil || !strings.Contains(err.Error(), "failed to fetch URL") {
		t.Fatalf("expected fetch error, got %v", err)
	}

	// 5. Response body read failure.
	bodyErrClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       failingReadCloser{},
			}, nil
		}),
	}
	if _, err := Fetch(ctx, nil, NewThrottler(time.Millisecond), "https://fail-body.test/page", FetchOptions{HTTPClient: bodyErrClient, AllowPrivateNetworks: true}); err == nil || !strings.Contains(err.Error(), "failed to read response body") {
		t.Fatalf("expected body read error, got %v", err)
	}
}

func TestFetch_NilClientDefaultTimeoutDiffNoPreviousAndCreateFallback(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = stdIO.WriteString(w, "<html><body><h1>Title</h1><p>Body line</p></body></html>")
	}))
	defer srv.Close()

	// Exercise nil throttler, nil HTTPClient (default timeout), Diff with no previous fetch, and CacheCAS Create->Update fallback.
	root := t.TempDir()
	base := newMockIoStorage()
	store := &createFailFallbackStore{
		mockIoStorage: base,
		failCreate:    true,
		emptyFilter:   true,
	}

	res, err := Fetch(ctx, store, nil, srv.URL, FetchOptions{
		CacheCAS:             true,
		Diff:                 true,
		AllowPrivateNetworks: true,
		ProjectRoot:          root,
	})
	if err != nil {
		t.Fatalf("Fetch returned unexpected error: %v", err)
	}
	if !res.Cached {
		t.Fatal("expected Cached=true")
	}
	if res.Diff != "No previous fetch found for URL to diff against." {
		t.Fatalf("unexpected Diff: %q", res.Diff)
	}
	if !store.updateCalled {
		t.Fatal("expected Create error to fall back to Update")
	}

	// Seed an object directly in store so findPreviousFetch exercises the unfiltered fallback scan.
	secCtx := pkgctx.NewSystemSecurityContext()
	fallbackURL := "https://fallback-scan.test/doc"
	_ = base.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:   "IOC-fallback",
		objects.FieldKeyKind: KindIoCache,
		"url":                fallbackURL,
		"clean_hash":         "hash-prev",
		"clean_content":      "old content",
		"fetched_at":         "2026-01-01T00:00:00Z",
	})
	got := findPreviousFetch(ctx, store, "", fallbackURL)
	if got == nil || got.ID != "IOC-fallback" || got.CleanHash != "hash-prev" {
		t.Fatalf("findPreviousFetch fallback got %+v, want IOC-fallback", got)
	}
}

func TestDiffClean_DefaultLabelsAndExtractDomainWithoutScheme(t *testing.T) {
	diff := DiffClean("alpha\nbeta", "alpha\ngamma", "", "")
	if !strings.Contains(diff, "--- previous") || !strings.Contains(diff, "+++ current") {
		t.Fatalf("expected default previous/current labels in diff, got:\n%s", diff)
	}

	dom, err := ExtractDomain("Example.ORG/docs")
	if err != nil || dom != "example.org" {
		t.Fatalf("ExtractDomain(no scheme) = (%q, %v), want (example.org, nil)", dom, err)
	}
}
