package vet

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
)

func TestFirstCanonicalCLIHitUTF8AndWhitespaceDelimiters(t *testing.T) {
	tok := brand.CanonicalExecutableToken

	// Multi-byte UTF-8 letter directly preceding token must NOT trigger false positive.
	if hit, verb := firstCanonicalCLIHit("café" + tok + " workflow"); hit {
		t.Fatalf("expected UTF-8 letter prefix not to match, got hit with verb %q", verb)
	}

	// Newline/tab after verb must still be detected as a canonical CLI hit.
	for _, sample := range []string{
		tok + " workflow\nmore text",
		tok + " object\t--json",
		"run " + tok + " system\r\n",
	} {
		hit, verb := firstCanonicalCLIHit(sample)
		if !hit || verb == "" {
			t.Fatalf("expected canonical CLI hit for %q, got hit=%v verb=%q", sample, hit, verb)
		}
	}
}

func TestCheckPathsAndPermsAcceptsNilConfig(t *testing.T) {
	if _, err := CheckPathsAndPerms(t.TempDir(), nil); err != nil {
		t.Fatalf("CheckPathsAndPerms(nil cfg) returned error: %v", err)
	}
}

func TestScanDocumentLinesHandlesLongLinesPast64KiB(t *testing.T) {
	longDoc := strings.Repeat("a", 70*1024) + "\nBLI-1796528300197443000-be3cad14\n"
	findings := checkKernelIDLeaks("docs/sample.md", longDoc)
	if len(findings) != 1 || findings[0].Line != 2 {
		t.Fatalf("expected 1 kernel ID leak finding on line 2 after >64 KiB line, got %+v", findings)
	}
}
