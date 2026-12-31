package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCriteriaArchivedToComplete_RequiresPassingTestCase_F030(t *testing.T) {
	t.Parallel()

	gv := NewGoValidatorWithLoaders(nil, objects.GetGlobalLifecycleLoader())
	critID := "CRIT-F030-1"

	t.Run("rejects archived to complete with no linked test_case", func(t *testing.T) {
		t.Parallel()
		obj := map[string]any{
			objects.FieldKeyID:     critID,
			objects.FieldKeyKind:   objects.KindCriteria,
			objects.FieldKeyStatus: objects.ObjectStatusArchived,
		}
		errs := gv.appendUnmetLifecyclePreconditions(nil, objects.KindCriteria, objects.ObjectStatusArchived, objects.ObjectStatusComplete, obj, &ValidationOptions{
			ObjectStatusLookup: func(id string) (string, error) {
				return "", fmt.Errorf("not found: %s", id)
			},
		}, false)
		require.NotEmpty(t, errs)
	})

	for _, tcStatus := range []string{"originated", "draft", "active", "failing", "archived"} {
		tcStatus := tcStatus
		t.Run("rejects archived to complete when linked test_case is "+tcStatus, func(t *testing.T) {
			t.Parallel()
			obj := map[string]any{
				objects.FieldKeyID:     critID,
				objects.FieldKeyKind:   objects.KindCriteria,
				objects.FieldKeyStatus: objects.ObjectStatusArchived,
				"test_case_refs":       []string{"TST-F030-1"},
			}
			errs := gv.appendUnmetLifecyclePreconditions(nil, objects.KindCriteria, objects.ObjectStatusArchived, objects.ObjectStatusComplete, obj, &ValidationOptions{
				ObjectStatusLookup: func(id string) (string, error) {
					return tcStatus, nil
				},
			}, false)
			require.NotEmpty(t, errs, "status %s must not satisfy passing test_case requirement", tcStatus)
		})
	}

	for _, tcStatus := range []string{"passing", "complete"} {
		tcStatus := tcStatus
		t.Run("allows archived to complete when linked test_case is "+tcStatus, func(t *testing.T) {
			t.Parallel()
			obj := map[string]any{
				objects.FieldKeyID:     critID,
				objects.FieldKeyKind:   objects.KindCriteria,
				objects.FieldKeyStatus: objects.ObjectStatusArchived,
				"test_case_refs":       []string{"TST-F030-1"},
			}
			errs := gv.appendUnmetLifecyclePreconditions(nil, objects.KindCriteria, objects.ObjectStatusArchived, objects.ObjectStatusComplete, obj, &ValidationOptions{
				ObjectStatusLookup: func(id string) (string, error) {
					return tcStatus, nil
				},
			}, false)
			assert.Empty(t, errs)
		})
	}
}
