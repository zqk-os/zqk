package translation

import (
	"testing"
)

const (
	sampleUnknownData = "x"
	rdfOwlPrefixLine  = "@prefix ex: <http://example.org/> ."
	unknownFormatName = "unknown_format"
)

func assertRegistryFormatTranslates(t *testing.T, format string, raw []byte, minSpecs int) {
	t.Helper()
	tr := Get(format)
	if tr == nil {
		t.Fatalf("Get(%q) should return a translator", format)
	}
	result, err := tr.Translate(raw, nil)
	if err != nil {
		t.Fatalf("Translate(%q): %v", format, err)
	}
	if result == nil || len(result.Objects) == 0 {
		t.Fatalf("Translate(%q) should produce domain_registry", format)
	}
	if len(result.Specs) < minSpecs {
		t.Errorf("Translate(%q): expected at least %d specs, got %d", format, minSpecs, len(result.Specs))
	}
}

func TestRegistry_GetAndTranslate(t *testing.T) {
	t.Parallel()
	// CRIT-7642: at least one format translator implemented and testable.
	t.Run("rdf_owl", func(t *testing.T) {
		tr := Get(FormatRDFOWL)
		if tr == nil {
			t.Fatal("Get(\"rdf_owl\") should return a translator")
		}
		if tr.SourceFormat() != FormatRDFOWL {
			t.Errorf("SourceFormat() = %q, want rdf_owl", tr.SourceFormat())
		}
		result, err := tr.Translate([]byte(rdfOwlPrefixLine), nil)
		if err != nil {
			t.Fatalf("Translate: %v", err)
		}
		if result == nil {
			t.Fatal("Translate result should be non-nil")
		}
		if result.Objects == nil {
			t.Error("result.Objects should be non-nil (may be empty)")
		}
	})
	t.Run("turtle", func(t *testing.T) {
		tr := Get(FormatTurtle)
		if tr == nil {
			t.Fatal("Get(\"turtle\") should return a translator")
		}
		if tr.SourceFormat() != FormatTurtle {
			t.Errorf("SourceFormat() = %q, want turtle", tr.SourceFormat())
		}
	})
	t.Run("cypher", func(t *testing.T) {
		assertRegistryFormatTranslates(
			t,
			FormatCypher,
			[]byte("CREATE CONSTRAINT IF NOT EXISTS FOR (o:Organization) REQUIRE o.id IS UNIQUE;"),
			1,
		)
	})
	t.Run("json_schema", func(t *testing.T) {
		assertRegistryFormatTranslates(
			t,
			FormatJSONSchema,
			[]byte(`{"$schema":"http://json-schema.org/draft-07/schema#","definitions":{"Organization":{"type":"object","title":"Org"},"Division":{"type":"object"}}}`),
			2,
		)
	})
	t.Run("openapi", func(t *testing.T) {
		assertRegistryFormatTranslates(
			t,
			FormatOpenAPI,
			[]byte("openapi: 3.0.0\ncomponents:\n  schemas:\n    Organization:\n      type: object\n      title: Org\n    Division:\n      type: object\n"),
			2,
		)
	})
}

func TestRegistry_UnknownAndEmptyFormat(t *testing.T) {
	t.Parallel()
	t.Run("unknown_format", func(t *testing.T) {
		tr := Get(FormatUnknown)
		if tr != nil {
			t.Errorf("Get(%q) should return nil", unknownFormatName)
		}
		_, err := TranslateByFormat(FormatUnknown, []byte(sampleUnknownData), nil)
		if err == nil {
			t.Fatal("TranslateByFormat(unknown) should return error")
		}
		if _, ok := err.(ErrNoTranslator); !ok {
			t.Errorf("expected ErrNoTranslator, got %T", err)
		}
		if err.Error() == "" {
			t.Error("expected non-empty error message from ErrNoTranslator")
		}
	})
	t.Run("register_empty_key", func(t *testing.T) {
		Register(&dummyEmptyTranslator{})
	})
}

func TestRegistry_FormatEdgeCases(t *testing.T) {
	t.Parallel()
	emptyCases := []struct {
		name   string
		format string
		raw    []byte
	}{
		{"json_schema_nil", FormatJSONSchema, nil},
		{"json_schema_invalid", FormatJSONSchema, []byte("{invalid-json")},
		{"json_schema_empty_defs", FormatJSONSchema, []byte(`{"definitions":{}}`)},
		{"openapi_nil", FormatOpenAPI, nil},
		{"openapi_invalid_json", FormatOpenAPI, []byte(`{"components": invalid}`)},
		{"openapi_invalid_yaml", FormatOpenAPI, []byte(":\ninvalid: [")},
		{"openapi_empty_schemas", FormatOpenAPI, []byte("openapi: 3.0.0\ncomponents:\n  schemas: {}\n")},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := Get(tc.format)
			res, err := tr.Translate(tc.raw, nil)
			if err != nil || len(res.Objects) != 0 {
				t.Errorf("expected empty result for %s, got %+v, %v", tc.name, res, err)
			}
		})
	}
	t.Run("openapi_definitions_fallback_json", func(t *testing.T) {
		assertRegistryFormatTranslates(t, FormatOpenAPI, []byte(`{"definitions":{"Legacy":{"type":"object"}}}`), 1)
	})
}

type dummyEmptyTranslator struct{}

func (d *dummyEmptyTranslator) SourceFormat() string { return "" }
func (d *dummyEmptyTranslator) Translate(_ []byte, _ *TranslateOptions) (*TranslateResult, error) {
	return nil, nil
}
