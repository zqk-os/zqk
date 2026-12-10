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

func TestEntityGenerator_NilReceiverCommentSanitizationAndTagGuard(t *testing.T) {
	var nilGen *EntityGenerator
	if _, err := nilGen.GenerateEntityCode(EntitySpec{PackageName: "demo", EntityName: "Item"}); err == nil {
		t.Fatal("expected error for nil EntityGenerator")
	}

	gen := NewEntityGenerator()

	// Multi-line comment must not break out into executable Go code.
	code, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "demo",
		EntityName:  "Item",
		Kind:        "item",
		Fields: []FieldDefinition{
			{
				Name:    "Title",
				Type:    "string",
				Comment: "Line 1\nInjectedField int",
			},
		},
	})
	if err != nil {
		t.Fatalf("GenerateEntityCode multiline comment: %v", err)
	}
	src := string(code)
	if !strings.Contains(src, "// InjectedField int") {
		t.Fatalf("expected newline comment to remain commented, got:\n%s", src)
	}

	// Forbidden delimiter in struct tag must fail closed.
	if _, err := gen.GenerateEntityCode(EntitySpec{
		PackageName: "demo",
		EntityName:  "Item",
		Kind:        "item",
		Fields: []FieldDefinition{
			{
				Name:    "Title",
				Type:    "string",
				JSONTag: "title` // injected",
			},
		},
	}); err == nil {
		t.Fatal("expected error for struct tag containing backtick")
	}
}
