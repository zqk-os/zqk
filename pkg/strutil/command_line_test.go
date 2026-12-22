package strutil

import "testing"

func TestParseTrimmedURL(t *testing.T) {
	u, ok := ParseTrimmedURL("  https://example.com:8443/v1/models?limit=2#top  ")
	if !ok || u == nil {
		t.Fatalf("ParseTrimmedURL(valid) = (%v, %v), want parsed URL", u, ok)
	}
	if u.Scheme != "https" {
		t.Errorf("scheme = %q, want https", u.Scheme)
	}
	if u.Host != "example.com:8443" {
		t.Errorf("host = %q, want example.com:8443", u.Host)
	}
	if u.Path != "/v1/models" {
		t.Errorf("path = %q, want /v1/models", u.Path)
	}
	if u.Query().Get("limit") != "2" {
		t.Errorf("query limit = %q, want 2", u.Query().Get("limit"))
	}
	if u.Fragment != "top" {
		t.Errorf("fragment = %q, want top", u.Fragment)
	}

	relative, ok := ParseTrimmedURL("/local/path")
	if !ok || relative == nil {
		t.Fatalf("ParseTrimmedURL(relative) = (%v, %v), want parsed URL", relative, ok)
	}
	if relative.Path != "/local/path" || relative.Scheme != "" {
		t.Errorf("relative URL = scheme %q path %q, want empty scheme and /local/path", relative.Scheme, relative.Path)
	}

	for _, raw := range []string{"", "   ", "\t\n"} {
		u, ok := ParseTrimmedURL(raw)
		if ok || u != nil {
			t.Errorf("ParseTrimmedURL(%q) = (%v, %v), want (nil, false)", raw, u, ok)
		}
	}

	for _, raw := range []string{"http://example.com/%zz", "://missing-scheme", "http://[::1"} {
		u, ok := ParseTrimmedURL(raw)
		if ok || u != nil {
			t.Errorf("ParseTrimmedURL(%q) = (%v, %v), want (nil, false)", raw, u, ok)
		}
	}
}
