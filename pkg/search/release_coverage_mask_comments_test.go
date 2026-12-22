package search

import (
	"strings"
	"testing"
)

func joinMasked(lines [][]byte) string {
	parts := make([]string, len(lines))
	for i, line := range lines {
		parts[i] = string(line)
	}
	return strings.Join(parts, "\n")
}

func TestReleaseCoverageMaskCLikeNonCodeLines(t *testing.T) {
	goLines := [][]byte{
		[]byte(`target := "BLI-hidden" // BLI-comment`),
		[]byte(`/* BLI-block`),
		[]byte(`BLI-still-block */ visible := BLI-1`),
		[]byte("raw := `BLI-raw"),
		[]byte("BLI-raw-end` + BLI-2"),
		[]byte(`quoted := "escaped \" BLI-string"`),
		[]byte(`char := '\''`),
	}
	got := joinMasked(maskCLikeNonCodeLines(".go", goLines))
	for _, hidden := range []string{"BLI-hidden", "BLI-comment", "BLI-block", "BLI-still-block", "BLI-raw", "BLI-raw-end", "BLI-string"} {
		if strings.Contains(got, hidden) {
			t.Errorf("masked Go output still contains %q:\n%s", hidden, got)
		}
	}
	for _, kept := range []string{"target", "visible", "BLI-1", "BLI-2", "quoted"} {
		if !strings.Contains(got, kept) {
			t.Errorf("masked Go output lost %q:\n%s", kept, got)
		}
	}
	if len(maskCLikeNonCodeLines(".go", goLines)) != len(goLines) {
		t.Fatal("masking changed the number of lines")
	}

	rust := joinMasked(maskCLikeNonCodeLines(".rs", [][]byte{
		[]byte(`let lifetime: &'a str = 'x'; let escaped = '\n'; // BLI-rust`),
		[]byte(`fn reference<'static>(value: BLI-3) {}`),
	}))
	if strings.Contains(rust, "BLI-rust") || strings.Contains(rust, "'x'") {
		t.Errorf("Rust literals or comments were not masked:\n%s", rust)
	}
	if !strings.Contains(rust, "'a") || !strings.Contains(rust, "'static") || !strings.Contains(rust, "BLI-3") {
		t.Errorf("Rust lifetimes or code were masked:\n%s", rust)
	}

	vue := joinMasked(maskCLikeNonCodeLines(".vue", [][]byte{
		[]byte(`<div>BLI-4</div> <!-- BLI-html`),
		[]byte(`BLI-html-end --> <span>BLI-5</span>`),
	}))
	if strings.Contains(vue, "BLI-html") {
		t.Errorf("Vue comment was not masked:\n%s", vue)
	}
	if !strings.Contains(vue, "BLI-4") || !strings.Contains(vue, "BLI-5") {
		t.Errorf("Vue markup content was masked:\n%s", vue)
	}

	if original := string(goLines[0]); !strings.Contains(original, "BLI-hidden") {
		t.Fatal("masking modified the input lines")
	}
}
