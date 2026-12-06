package cli

import "testing"

func TestAliasRegistry_NilZeroAndBlankGuards(t *testing.T) {
	var nilReg *AliasRegistry
	nilReg.RegisterDefaults()
	nilReg.Register("goal", []string{"g"})
	if len(nilReg.Resolve("g")) != 0 || nilReg.ResolveToSingle("  G  ") != "g" {
		t.Fatal("nil AliasRegistry Resolve/ResolveToSingle failed")
	}
	if len(nilReg.GetAliases("goal")) != 0 || nilReg.HasAlias("goal") {
		t.Fatal("nil AliasRegistry GetAliases/HasAlias failed")
	}
	if err := nilReg.LoadAliasesFromSpecs(t.TempDir()); err == nil {
		t.Fatal("nil AliasRegistry LoadAliasesFromSpecs expected error")
	}

	// Zero-value registry must initialize maps without panicking
	zero := &AliasRegistry{}
	zero.Register("   ", []string{"ignored"})
	if zero.HasAlias("ignored") || zero.HasAlias("") {
		t.Fatal("blank canonical should not register aliases")
	}
	zero.Register("goal", []string{"", "   ", "g", "G"})
	aliases := zero.GetAliases("goal")
	if len(aliases) != 1 || aliases[0] != "g" {
		t.Fatalf("GetAliases(goal) = %v, want [g]", aliases)
	}
	if got := zero.Resolve("g"); len(got) != 1 || got[0] != "goal" {
		t.Fatalf("Resolve(g) = %v, want [goal]", got)
	}
}
