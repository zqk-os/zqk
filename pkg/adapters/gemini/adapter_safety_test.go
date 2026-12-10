package gemini

import "testing"

func TestAdapter_IsPublicCloud_BlocksHostPrefixSpoofing(t *testing.T) {
	t.Parallel()

	var a Adapter
	if !a.IsPublicCloud("https://generativelanguage.googleapis.com/v1beta") {
		t.Fatal("expected official Gemini endpoint to be public cloud")
	}
	for _, spoofed := range []string{
		"https://generativelanguage.googleapis.com.evil.com/v1beta",
		"http://generativelanguage.googleapis.com/v1beta",
		"https://evil.com/generativelanguage.googleapis.com",
		"",
	} {
		if a.IsPublicCloud(spoofed) {
			t.Fatalf("expected spoofed/non-https URL %q to return false", spoofed)
		}
	}
}
