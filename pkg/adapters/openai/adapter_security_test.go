package openai

import "testing"

func TestAdapter_ExactHostnameMatching(t *testing.T) {
	var a Adapter

	validURLs := []string{
		"https://api.openai.com/v1",
		"https://API.OPENAI.COM:443/v1",
		"  https://api.openai.com  ",
	}
	for _, u := range validURLs {
		if !a.Match("", u) {
			t.Fatalf("expected Match to accept %q", u)
		}
		if !a.IsPublicCloud(u) {
			t.Fatalf("expected IsPublicCloud to accept %q", u)
		}
	}

	spoofedURLs := []string{
		"https://api.openai.com.evil.com/v1",
		"https://evil.com/api.openai.com/v1",
		"https://evil.com?next=api.openai.com",
		"https://api.openai.com@evil.com/v1",
		"",
		"   ",
	}
	for _, u := range spoofedURLs {
		if a.Match("", u) {
			t.Fatalf("expected Match to reject spoofed URL %q", u)
		}
		if a.IsPublicCloud(u) {
			t.Fatalf("expected IsPublicCloud to reject spoofed URL %q", u)
		}
	}

	if a.IsPublicCloud("http://api.openai.com/v1") {
		t.Fatal("expected IsPublicCloud to require https scheme")
	}
}
