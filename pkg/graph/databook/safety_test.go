package databook

import (
	"strings"
	"testing"
)

func TestExportNilDataBookSafety(t *testing.T) {
	if _, err := ExportToJSONLD(nil); err == nil {
		t.Fatal("expected error from ExportToJSONLD(nil)")
	}
	if got := ExportToTurtle(nil); got != "" {
		t.Fatalf("expected empty string from ExportToTurtle(nil), got %q", got)
	}
}

func TestExportToTurtleSingleEscapesLiteralsWithoutDoubleEscaping(t *testing.T) {
	db, err := BuildDataBookFromObjects([]map[string]any{
		nil,
		{
			"id":                        "GOAL-ESC",
			"kind":                      "goal",
			"title":                     "Say \"hello\"\nline2\\end",
			"status":                    "active",
			"acceptance_considerations": "Must quote \"ok\"\r\tnow",
		},
	}, "   ")
	if err != nil {
		t.Fatalf("BuildDataBookFromObjects failed: %v", err)
	}
	if db.Generator != "zqk-kernel" {
		t.Fatalf("expected default generator zqk-kernel for whitespace input, got %q", db.Generator)
	}

	ttl := ExportToTurtle(db)
	wantTitle := `holon:title "Say \"hello\"\nline2\\end" ;`
	if !strings.Contains(ttl, wantTitle) {
		t.Fatalf("expected single-escaped title %s in Turtle output:\n%s", wantTitle, ttl)
	}
	if strings.Contains(ttl, `\\\"`) || strings.Contains(ttl, `\\n`) {
		t.Fatalf("found double-escaped sequence in Turtle output:\n%s", ttl)
	}
	wantInv := `holon:invariant "Must quote \"ok\"\r\tnow" ;`
	if !strings.Contains(ttl, wantInv) {
		t.Fatalf("expected single-escaped invariant %s in Turtle output:\n%s", wantInv, ttl)
	}
}

func TestExportToTurtlePreventsIRIAndTypeInjection(t *testing.T) {
	db := &DataBook{
		ID:          "urn:zqk:db:1> . <http://evil.example/pwn> a <http://evil.example/X",
		GeneratedAt: "2026-01-01T00:00:00Z",
		Generator:   "zqk",
		Holons: []Holon{
			{
				AtID:   "urn:zqk:object:goal:G1> ; holon:evil <x",
				AtType: []string{"holon:Holon ; <http://evil> a <bad>"},
				ID:     "G1",
				Kind:   "goal",
				Parts:  []string{"urn:zqk:ref:P1>\n<evil"},
				Wholes: []string{"urn:zqk:ref:W1 \"quoted\""},
			},
		},
	}

	ttl := ExportToTurtle(db)
	if strings.Contains(ttl, "<http://evil") {
		t.Fatalf("Turtle output allowed IRI injection:\n%s", ttl)
	}
	if !strings.Contains(ttl, "%3E%20") {
		t.Fatalf("expected percent-encoded '>' and space in sanitized IRI:\n%s", ttl)
	}
	if strings.Contains(ttl, "> ; holon:evil") {
		t.Fatalf("Turtle output allowed raw predicate injection via AtID:\n%s", ttl)
	}
	if !strings.Contains(ttl, "> a holon:Holon ;") {
		t.Fatalf("expected invalid AtType to fall back to holon:Holon:\n%s", ttl)
	}
}
