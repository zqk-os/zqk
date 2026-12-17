package validation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestValidateFromComposedDefinition_StarterMilestoneMissingDateNoNoise(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	starterMil := map[string]any{
		objects.FieldKeyID:     "MIL-STARTER-COMMUNITY-001",
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyTitle:  "Starter Onboarding Milestone",
		objects.FieldKeyStatus: objects.ObjectStatusNotStarted,
	}
	starterErrs := validateFromComposedDefinition(ctx, objects.KindMilestone, nil, starterMil, nil)
	for _, e := range starterErrs {
		assert.NotEqual(t, objects.FieldKeyTargetDate, e.Field,
			"MIL-STARTER-COMMUNITY-001 without target_date must not emit target_date warning/error: %+v", e)
	}

	userMil := map[string]any{
		objects.FieldKeyID:     "MIL-USER-001",
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyTitle:  "User Release Milestone",
		objects.FieldKeyStatus: objects.ObjectStatusNotStarted,
	}
	userErrs := validateFromComposedDefinition(ctx, objects.KindMilestone, nil, userMil, nil)
	require.NotEmpty(t, userErrs, "non-starter scheduled milestone missing target_date must still trigger validation error")
	foundTargetDateErr := false
	for _, e := range userErrs {
		if e.Field == objects.FieldKeyTargetDate {
			foundTargetDateErr = true
			break
		}
	}
	assert.True(t, foundTargetDateErr, "expected target_date rule error on MIL-USER-001, got %+v", userErrs)
}
