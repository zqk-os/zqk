package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIDValidator_InferKindFromID_DefaultPrefixFallback(t *testing.T) {
	t.Parallel()

	config := &IDPrefixesConfig{
		KindToPrefixes: map[string][]string{
			"policy": {"POL-CODE-", "POL-SEC-"},
		},
		InferenceRules:  InferenceRulesConfig{Patterns: []InferencePattern{}},
		DefaultStrategy: DefaultStrategyConfig{Method: "first_part_upper_3"},
	}
	v := NewIDValidatorWithConfigs(
		getTestSpecsDir(t),
		config,
		getTestPathsConfig(t),
	)
	_ = v.LoadPatterns()

	assert.Equal(t, "policy", v.InferKindFromID("POL-CODE-001"))
	assert.Equal(t, "policy", v.InferKindFromID("POL-1796419122825103000-505268d1"),
		"bare POL- ID should fall back to canonical default prefix mapping so delete/rename/repair can address it")
	assert.Equal(t, "", v.InferKindFromID("UNKNOWN-PREFIX-123"))
}
