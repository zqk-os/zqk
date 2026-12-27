package objects

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSuggestKindIDPrefix(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"my_observation":       "MOB-",
		"observation":          "OBS-",
		"build_latency_metric": "BLM-",
		"a_b_c_d_e":            "ABCD-",
		"ab":                   "AB-",
		"":                     "",
	}
	for ontology, want := range cases {
		if got := SuggestKindIDPrefix(ontology); got != want {
			t.Errorf("SuggestKindIDPrefix(%q) = %q, want %q", ontology, got, want)
		}
	}
}

// GH #3527: the scaffold must name a registration command that exists and carry an ID prefix,
// otherwise the registered kind cannot mint objects.
func TestGenerateObjectSpecKindDraft_PointsAtRegistrationCommand_GH3527(t *testing.T) {
	t.Parallel()
	draft, err := GenerateObjectSpecKindDraft(NewSpecLoader(findSpecsDir()), "my_observation", "base_metric")
	if err != nil {
		t.Fatalf("GenerateObjectSpecKindDraft: %v", err)
	}
	if strings.Contains(draft, "generate-spec-index") {
		t.Errorf("draft still refers to generate-spec-index:\n%s", draft)
	}
	for _, want := range []string{"system spec-origination --ontology my_observation --dry-run=false", "new object my_observation"} {
		if !strings.Contains(draft, want) {
			t.Errorf("draft missing %q:\n%s", want, draft)
		}
	}
	var doc struct {
		Extends    string   `yaml:"extends"`
		IDPrefixes []string `yaml:"id_prefixes"`
	}
	if err := yaml.Unmarshal([]byte(draft), &doc); err != nil {
		t.Fatalf("draft is not YAML: %v", err)
	}
	if doc.Extends != "base_metric" || len(doc.IDPrefixes) != 1 || doc.IDPrefixes[0] != "MOB-" {
		t.Fatalf("draft extends=%q id_prefixes=%v, want base_metric [MOB-]", doc.Extends, doc.IDPrefixes)
	}
}
