package validation

import (
	"math"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFormatSchemaVersionFromFloat_NaNInfAndOverflow(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{math.NaN(), "0.0.0"},
		{math.Inf(1), "0.0.0"},
		{math.Inf(-1), "0.0.0"},
		{-1.5, "0.0.0"},
		{1500.0, "999.0.0"},
		{1e30, "999.0.0"},
		{2.0, "2.0.0"},
		{2.3, "2.3.0"},
	}
	for _, tc := range cases {
		if got := formatSchemaVersionFromFloat(tc.in); got != tc.want {
			t.Errorf("formatSchemaVersionFromFloat(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveStringForPatternValidation_RejectsNaNAndInf(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if s, ok := ResolveStringForPatternValidationWithField("schema_version", v); ok {
			t.Errorf("ResolveStringForPatternValidationWithField(schema_version, %v) = (%q, true), want false", v, s)
		}
		if s, ok := ResolveStringForPatternValidationWithField("created_at", v); ok {
			t.Errorf("ResolveStringForPatternValidationWithField(created_at, %v) = (%q, true), want false", v, s)
		}
	}
}

func TestValidateRequiredField_DescriptionUTF8RuneCount(t *testing.T) {
	// 4 CJK runes = 12 bytes, must fail the 10-character minimum
	err := ValidateRequiredField(objects.FieldKeyDescription, "测试测试", true, false)
	if err == nil || err.Rule != "minLength" {
		t.Fatalf("4-rune CJK description expected minLength error, got: %+v", err)
	}
	// 10 CJK runes passes
	if err := ValidateRequiredField(objects.FieldKeyDescription, "一二三四五六七八九十", true, false); err != nil {
		t.Fatalf("10-rune CJK description should pass, got: %+v", err)
	}
}
