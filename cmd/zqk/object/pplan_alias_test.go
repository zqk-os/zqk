package object

import "testing"

func TestRootPPlanCmd_OmitsPlanAlias(t *testing.T) {
	t.Parallel()

	root := NewRootPPlanCmd()
	for _, alias := range root.Aliases {
		if alias == "plan" {
			t.Fatalf("root pplan aliases = %v; %q collides with zqk plan", root.Aliases, alias)
		}
	}

	scoped := NewPPlanCmd()
	found := false
	for _, alias := range scoped.Aliases {
		if alias == "plan" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("object pplan aliases = %v, want plan", scoped.Aliases)
	}
}
