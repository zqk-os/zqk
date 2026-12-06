package generators

import (
	"strings"
	"testing"
)

func TestEntityGenerator_BlocksIdentifierTagAndCommentInjection(t *testing.T) {
	t.Parallel()

	gen := NewEntityGenerator()

	if _, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "evil\nimport \"os/exec\"",
		EntityName:  "Widget",
	}); err == nil {
		t.Fatalf("expected invalid package identifier to fail closed")
	}
	if _, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "demo",
		EntityName:  "func",
	}); err == nil {
		t.Fatalf("expected Go keyword entity name to fail closed")
	}
	if _, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "demo",
		EntityName:  "Widget",
		Fields: []FieldDefinition{
			{Name: "BadField", Type: "string", JSONTag: "a` + evil + `"},
		},
	}); err == nil {
		t.Fatalf("expected backtick in struct tag to fail closed")
	}

	// Multiline comments must remain commented on every line (no code breakout).
	code, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "demo",
		EntityName:  "Widget",
		Kind:        "widget\nfunc Injected() {}",
		Fields: []FieldDefinition{
			{Name: "Title", Type: "string", Comment: "line1\nfunc Evil() {}"},
		},
	})
	if err != nil {
		t.Fatalf("expected multiline comment sanitization to succeed: %v", err)
	}
	out := string(code)
	if strings.Contains(out, "\nfunc Evil()") || strings.Contains(out, "\nfunc Injected()") {
		t.Fatalf("newline broke out of comment into generated code:\n%s", out)
	}
}
