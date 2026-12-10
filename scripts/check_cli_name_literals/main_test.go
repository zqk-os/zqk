package main

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
)

func TestFirstCanonicalCLIHit_UTF8PrefixAndWhitespaceDelimiters(t *testing.T) {
	t.Parallel()

	tok := brand.CanonicalExecutableToken

	// Newline/tab after verb must still be detected as a canonical CLI invocation.
	if hit, verb := firstCanonicalCLIHit("run " + tok + " system\nnext"); !hit || verb != "system" {
		t.Fatalf("expected newline-delimited verb hit, got hit=%v verb=%q", hit, verb)
	}
	if hit, verb := firstCanonicalCLIHit(tok + " workflow\twhats-next"); !hit || verb != "workflow" {
		t.Fatalf("expected tab-delimited verb hit, got hit=%v verb=%q", hit, verb)
	}

	// Non-ASCII letter immediately preceding the executable token must NOT false-positive.
	if hit, verb := firstCanonicalCLIHit("é" + tok + " system"); hit {
		t.Fatalf("expected UTF-8 letter prefix to be skipped, got hit=%v verb=%q", hit, verb)
	}

	// Non-ASCII punctuation/symbol preceding the token SHOULD still trigger.
	if hit, verb := firstCanonicalCLIHit("→" + tok + " system"); !hit || verb != "system" {
		t.Fatalf("expected UTF-8 arrow prefix to still detect invocation, got hit=%v verb=%q", hit, verb)
	}
}
