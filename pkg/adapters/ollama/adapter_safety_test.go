package ollama

import "testing"

func TestAdapter_Match_BlocksPathPortSpoofing(t *testing.T) {
	t.Parallel()

	var a Adapter
	if !a.Match("", "http://127.0.0.1:11434/v1") {
		t.Fatal("expected port 11434 endpoint to match ollama")
	}
	if a.Match("", "https://evil.example.com/path/11434/v1") {
		t.Fatal("expected URL with 11434 in path (not port) not to match ollama")
	}
}
