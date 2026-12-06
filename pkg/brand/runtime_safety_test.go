package brand

import "testing"

func TestBrandRuntime_WhitespaceAndBlankGuards(t *testing.T) {
	origExe := ExecutableName()
	origProd := ProductName()
	origNS := NamespacePrefix()
	t.Cleanup(func() {
		SetExecutableName(origExe)
		SetProductName(origProd)
		SetNamespacePrefix(origNS)
	})

	SetExecutableName("acme")
	SetExecutableName("   ")
	if got := ExecutableName(); got != "acme" {
		t.Fatalf("whitespace SetExecutableName overwrote value: got %q, want %q", got, "acme")
	}

	SetProductName("AcmeOS")
	SetProductName("\t\n ")
	if got := ProductName(); got != "AcmeOS" {
		t.Fatalf("whitespace SetProductName overwrote value: got %q, want %q", got, "AcmeOS")
	}

	SetNamespacePrefix("acme")
	SetNamespacePrefix("   ")
	if got := NamespacePrefix(); got != "acme" {
		t.Fatalf("whitespace SetNamespacePrefix overwrote value: got %q, want %q", got, "acme")
	}

	if IsProductExecutable("") || IsProductExecutable("   ") {
		t.Fatal("expected IsProductExecutable to return false for blank input")
	}

	cfg := LoadFromProject("   ")
	if cfg.ExecutableName != defaultExecutableNameValue || cfg.ProductName != defaultProductNameValue || cfg.NamespacePrefix != defaultNamespacePrefixValue {
		t.Fatalf("LoadFromProject blank root returned unexpected config: %+v", cfg)
	}

	if got := ApplyCanonicalExecutable("run zqk now", "  zqk  "); got != "run zqk now" {
		t.Fatalf("ApplyCanonicalExecutable canonical with spaces = %q", got)
	}
	if got := ApplyCanonicalExecutable("run zqk now", "  acme  "); got != "run acme now" {
		t.Fatalf("ApplyCanonicalExecutable trimmed = %q", got)
	}
}
