package translation

import (
	"testing"
)

func TestRegister_NilTranslatorIsIgnoredWithoutPanic(t *testing.T) {
	t.Parallel()
	Register(nil)
}

func TestTranslators_DeterministicDomainAndSpecOrdering(t *testing.T) {
	t.Parallel()

	openapi := []byte(`{"openapi":"3.0.0","components":{"schemas":{"Zebra":{"type":"object"},"Alpha":{"type":"object"},"Middle":{"type":"object"}}}}`)
	jsonSchema := []byte(`{"$schema":"http://json-schema.org/draft-07/schema#","definitions":{"Zebra":{"type":"object"},"Alpha":{"type":"object"},"Middle":{"type":"object"}}}`)
	cypher := []byte("CREATE (a:Zebra)\nCREATE (b:Alpha)\nCREATE (c:Middle)\n")

	wantOrder := []string{"Alpha", "Middle", "Zebra"}
	cases := []struct {
		name   string
		format string
		raw    []byte
	}{
		{"openapi", FormatOpenAPI, openapi},
		{"json_schema", FormatJSONSchema, jsonSchema},
		{"cypher", FormatCypher, cypher},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for iter := 0; iter < 10; iter++ {
				res, err := TranslateByFormat(tc.format, tc.raw, nil)
				if err != nil {
					t.Fatalf("TranslateByFormat(%s): %v", tc.format, err)
				}
				if len(res.Specs) != len(wantOrder) {
					t.Fatalf("specs len = %d, want %d", len(res.Specs), len(wantOrder))
				}
				for i, want := range wantOrder {
					if got, _ := res.Specs[i][KeyOntology].(string); got != want {
						t.Fatalf("iter %d spec[%d] = %q, want %q", iter, i, got, want)
					}
				}
			}
		})
	}
}
