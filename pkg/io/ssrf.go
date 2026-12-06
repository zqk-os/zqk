package io

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// ProvenanceExternalWebUntrusted marks all externally fetched web content as untrusted.
	ProvenanceExternalWebUntrusted = "external_web_untrusted"
	maxFetchRedirects              = 10
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

var sensitiveQueryKeySubstrings = []string{
	"token",
	"secret",
	"password",
	"passwd",
	"pwd",
	"api_key",
	"apikey",
	"auth",
	"key",
	"sig",
	"credential",
	"jwt",
	"bearer",
	"session",
	"cookie",
}

// RedactFetchURL strips URL userinfo credentials and redacts sensitive query parameter values
// so secrets are never persisted in output, cache indexes, or error logs.
func RedactFetchURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for k := range q {
			if isSensitiveQueryKey(k) {
				q.Set(k, "REDACTED")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}

func isSensitiveQueryKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	for _, sub := range sensitiveQueryKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// ValidateFetchURL validates that rawURL uses http/https and, unless allowPrivate is true,
// blocks loopback, RFC1918 private, link-local/cloud-metadata, CGNAT, and unspecified addresses.
func ValidateFetchURL(ctx context.Context, rawURL string, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errfmt.Errorf("invalid URL %q: %v", RedactFetchURL(rawURL), err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errfmt.Errorf("unsupported URL scheme %q (only http and https are allowed)", u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errfmt.Errorf("URL %q missing host", RedactFetchURL(rawURL))
	}
	if allowPrivate {
		return nil
	}

	lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowerHost == "localhost" ||
		strings.HasSuffix(lowerHost, ".localhost") ||
		lowerHost == "metadata.google.internal" ||
		lowerHost == "metadata.goog" ||
		lowerHost == "instance-data" {
		return errfmt.Errorf("SSRF guard blocked fetch to internal host %q (pass --allow-private to override)", host)
	}

	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if isBlockedAddr(addr) {
			return errfmt.Errorf("SSRF guard blocked fetch to non-public address %s (pass --allow-private to override)", addr.String())
		}
		return nil
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, lookupErr := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if lookupErr != nil {
		return errfmt.Errorf("failed to resolve host %q: %v", host, lookupErr)
	}
	if len(ips) == 0 {
		return errfmt.Errorf("host %q resolved to no IP addresses", host)
	}
	for _, ipAddr := range ips {
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			continue
		}
		if isBlockedAddr(addr) {
			return errfmt.Errorf("SSRF guard blocked fetch to host %q resolving to non-public address %s (pass --allow-private to override)", host, addr.String())
		}
	}
	return nil
}

func isBlockedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) {
		return true
	}
	return false
}

func newHardenedFetchClient(base *http.Client, timeout time.Duration, allowPrivate bool) *http.Client {
	var client http.Client
	if base != nil {
		client = *base
	} else {
		if timeout <= 0 {
			timeout = defaultFetchTimeout
		}
		client = http.Client{Timeout: timeout}
	}

	if !allowPrivate && client.Transport == nil {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		client.Transport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				for _, ipAddr := range ips {
					parsed, ok := netip.AddrFromSlice(ipAddr.IP)
					if ok && isBlockedAddr(parsed) {
						return nil, errfmt.Errorf("SSRF guard blocked dial to non-public address %s", parsed.Unmap().String())
					}
				}
				if len(ips) == 0 {
					return nil, errfmt.Errorf("host %q resolved to no IP addresses", host)
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}

	prevCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxFetchRedirects {
			return errfmt.Errorf("stopped after %d redirects", maxFetchRedirects)
		}
		if err := ValidateFetchURL(req.Context(), req.URL.String(), allowPrivate); err != nil {
			return err
		}
		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		return nil
	}
	return &client
}
