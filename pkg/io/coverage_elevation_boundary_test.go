package io

import (
	"bytes"
	"context"
	"errors"
	stdIO "io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type closeErrReadCloser struct {
	reader stdIO.Reader
}

func (c *closeErrReadCloser) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func (c *closeErrReadCloser) Close() error {
	return errors.New("simulated body close failure")
}

func TestExtractCleanContent_BlankInput(t *testing.T) {
	t.Parallel()

	if got := ExtractCleanContent("   \n\t  "); got != "" {
		t.Fatalf("ExtractCleanContent(blank) = %q, want empty", got)
	}
}

func TestFetch_ThrottleAbortBodyCloseAndTruncationBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Primed throttler with canceled context aborts Fetch when AllowPrivateNetworks bypasses DNS.
	tr := NewThrottler(5 * time.Second)
	if err := tr.Wait(ctx, "http://127.0.0.1/prime"); err != nil {
		t.Fatalf("prime throttler: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Fetch(cancelCtx, nil, tr, "http://127.0.0.1/next", FetchOptions{AllowPrivateNetworks: true}); err == nil || !strings.Contains(err.Error(), "rate limit throttle aborted") {
		t.Fatalf("expected throttle abort error, got: %v", err)
	}

	// 2. executeFetchHTTP with nil context triggers http.NewRequestWithContext error.
	if _, _, _, err := executeFetchHTTP(nil, "http://127.0.0.1/x", "http://127.0.0.1/x", FetchOptions{AllowPrivateNetworks: true}); err == nil || !strings.Contains(err.Error(), "failed to create HTTP request") { //nolint:staticcheck // intentional nil-context error-path test
		t.Fatalf("expected NewRequestWithContext error, got: %v", err)
	}

	// 3. Body exceeding maxResponseBodySize sets Truncated=true and logs body Close error cleanly.
	oversized := bytes.Repeat([]byte("a"), maxResponseBodySize+32)
	truncClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       &closeErrReadCloser{reader: bytes.NewReader(oversized)},
			}, nil
		}),
	}
	res, err := Fetch(ctx, nil, NewThrottler(time.Millisecond), "http://127.0.0.1/big", FetchOptions{
		HTTPClient:           truncClient,
		AllowPrivateNetworks: true,
	})
	if err != nil {
		t.Fatalf("Fetch oversized failed: %v", err)
	}
	if !res.Truncated {
		t.Fatal("expected res.Truncated to be true")
	}
	if len(res.RawContent) != maxResponseBodySize {
		t.Fatalf("len(res.RawContent) = %d, want %d", len(res.RawContent), maxResponseBodySize)
	}
}

func TestCacheFetchResult_AndSaveToIoIndex_FilesystemErrorBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Blocking .zqk regular file triggers EnsureDir and WriteSecureFile error logging paths.
	blockedRoot := t.TempDir()
	blockerPath := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.WriteFile(blockerPath, []byte("blocker"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	recResult := &FetchResult{
		URL:          "http://127.0.0.1/doc",
		SourceURL:    "http://127.0.0.1/doc",
		Domain:       "127.0.0.1",
		RawHash:      "1111111111111111",
		CleanHash:    "2222222222222222",
		RawContent:   "raw",
		CleanContent: "clean",
		FetchedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	cacheFetchResult(ctx, nil, FetchOptions{ProjectRoot: blockedRoot}, recResult, []byte("raw"))

	// 2. Corrupt io_index.json triggers Unmarshal error logging and recovers on write.
	corruptRoot := t.TempDir()
	indexPath := getIoIndexPath(corruptRoot)
	if err := fileutil.EnsureDir(filepath.Dir(indexPath)); err != nil {
		t.Fatalf("EnsureDir index parent: %v", err)
	}
	if err := fileutil.WriteFile(indexPath, []byte("{corrupt-json"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt index: %v", err)
	}
	saveToIoIndex(corruptRoot, recResult.URL, &IoCacheRecord{ID: "IOC-recover", URL: recResult.URL, CleanHash: "abc"})
	if got := findPreviousFetch(ctx, nil, corruptRoot, recResult.URL); got == nil || got.ID != "IOC-recover" {
		t.Fatalf("expected index recovery after corrupt JSON, got: %+v", got)
	}

	// 3. Directory at io_index.json path triggers WriteFileAtomic error path root-safely.
	dirIndexRoot := t.TempDir()
	dirIndexPath := getIoIndexPath(dirIndexRoot)
	if err := fileutil.EnsureDir(dirIndexPath); err != nil {
		t.Fatalf("EnsureDir blocking index dir: %v", err)
	}
	saveToIoIndex(dirIndexRoot, recResult.URL, &IoCacheRecord{ID: "IOC-dir-fail", URL: recResult.URL})
	if err := os.Remove(dirIndexPath); err != nil {
		t.Fatalf("cleanup blocking index dir: %v", err)
	}
}

func TestSSRF_ValidateBlockedAndHardenedClientBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Missing host returns error.
	if err := ValidateFetchURL(ctx, "https:///no-host", false); err == nil || !strings.Contains(err.Error(), "missing host") {
		t.Fatalf("expected missing host error, got: %v", err)
	}
	// Public IP literal passes ValidateFetchURL without DNS and exercises isBlockedAddr false path.
	if err := ValidateFetchURL(ctx, "https://93.184.216.34/docs", false); err != nil {
		t.Fatalf("expected public IP literal to pass ValidateFetchURL, got: %v", err)
	}
	// Invalid netip.Addr is blocked fail-closed.
	if !isBlockedAddr(netip.Addr{}) {
		t.Fatal("expected zero netip.Addr to be blocked")
	}

	// Hardened transport DialContext boundary checks (zero external network calls).
	hardened := newHardenedFetchClient(nil, 0, false)
	tr, ok := hardened.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatalf("expected hardened *http.Transport with DialContext, got %T", hardened.Transport)
	}
	if _, err := tr.DialContext(ctx, "tcp", "missing-port"); err == nil {
		t.Fatal("expected SplitHostPort error for address without port")
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := tr.DialContext(canceledCtx, "tcp", "nonexistent.invalid:443"); err == nil {
		t.Fatal("expected LookupIPAddr error on canceled context")
	}
	if _, err := tr.DialContext(ctx, "tcp", "127.0.0.1:80"); err == nil || !strings.Contains(err.Error(), "SSRF guard blocked dial") {
		t.Fatalf("expected SSRF dial block on loopback, got: %v", err)
	}
	if _, err := tr.DialContext(canceledCtx, "tcp", "93.184.216.34:443"); err == nil {
		t.Fatal("expected dial to fail immediately under canceled context")
	}

	// CheckRedirect boundaries: redirect cap, prevCheckRedirect delegation, and nil prevCheckRedirect.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/next", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	if err := hardened.CheckRedirect(req, make([]*http.Request, maxFetchRedirects)); err == nil || !strings.Contains(err.Error(), "stopped after") {
		t.Fatalf("expected max redirect error, got: %v", err)
	}
	if err := hardened.CheckRedirect(req, []*http.Request{req}); err != nil {
		t.Fatalf("expected valid public redirect to pass, got: %v", err)
	}

	wantCustom := errors.New("custom redirect rejected")
	customClient := newHardenedFetchClient(&http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return wantCustom },
	}, 0, true)
	if err := customClient.CheckRedirect(req, []*http.Request{req}); !errors.Is(err, wantCustom) {
		t.Fatalf("expected prevCheckRedirect error, got: %v", err)
	}
}

func TestThrottler_NilCtxZeroMapAndCancelDuringWait(t *testing.T) {
	t.Parallel()

	// Zero-value Throttler lazily initializes domains map and accepts nil context.
	zeroTr := &Throttler{defaultInterval: time.Millisecond}
	if err := zeroTr.WaitDomain(nil, "lazy-init.test"); err != nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatalf("zero-value WaitDomain(nil) failed: %v", err)
	}

	// Active wait aborted by context timeout hits select <-ctx.Done() branch.
	tr := NewThrottler(5 * time.Second)
	if err := tr.WaitDomain(context.Background(), "cancel-mid-wait.test"); err != nil {
		t.Fatalf("prime WaitDomain: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := tr.WaitDomain(waitCtx, "cancel-mid-wait.test"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during throttle wait, got: %v", err)
	}
}
