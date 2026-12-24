package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newWave1GraphStorage(conn provider.GraphConnection, validator validation.Validator) *GraphObjectStorage {
	return &GraphObjectStorage{
		conn:        conn,
		validator:   validator,
		idValidator: validation.GetIDValidator(),
		projectRoot: "",
	}
}

func setWave1MockGraph(t *testing.T, mockGraph, adminMockGraph bool) {
	t.Helper()
	cfg := config.Get()
	origMock := cfg.Storage.MockGraph
	origAdmin := cfg.Storage.AdminMockGraph
	m := mockGraph
	a := adminMockGraph
	cfg.Storage.MockGraph = &m
	cfg.Storage.AdminMockGraph = &a
	t.Cleanup(func() {
		cfg.Storage.MockGraph = origMock
		cfg.Storage.AdminMockGraph = origAdmin
	})
}

func TestWave1_GraphValidation_BreakGlassAndSpecValidation(t *testing.T) {
	ctx := context.Background()
	conn := &wave1GraphConn{}

	// 1. Break-glass on core kernel kind without allow-delete and empty ZQK_TEST_ROOT fails closed
	t.Setenv(zqkenv.TestRoot().Name(), "")
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "test-override")
	g := newWave1GraphStorage(conn, &wave1StubValidator{})
	err := g.validateObject(bgCtx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "active")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "break_glass")

	// 2. Spec validator returns hard error: fails closed in normal mode, warns in mock graph mode
	errValidator := &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			return nil, errors.New("boom spec error")
		},
	}
	gErr := newWave1GraphStorage(conn, errValidator)
	setWave1MockGraph(t, false, false)
	require.Error(t, gErr.validateObject(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "active"))

	setWave1MockGraph(t, true, false)
	require.NoError(t, gErr.validateObject(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "active"))

	// 3. Invalid validation result: create warns, update fails closed, mock graph warns
	invalidValidator := &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			return &validation.ValidationResult{
				IsValid: false,
				Errors:  []validation.ValidationError{{Field: "title", Message: "missing title"}},
			}, nil
		},
	}
	gInvalid := newWave1GraphStorage(conn, invalidValidator)
	setWave1MockGraph(t, false, false)
	require.NoError(t, gInvalid.validateObject(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, ""))
	updateErr := gInvalid.validateObject(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "active")
	require.Error(t, updateErr)
	assert.Contains(t, updateErr.Error(), "title: missing title")

	setWave1MockGraph(t, false, true)
	require.NoError(t, gInvalid.validateObject(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "active"))
}

func TestWave1_GraphValidation_ReferencesAndSkipBoundaries(t *testing.T) {
	ctx := context.Background()
	setWave1MockGraph(t, false, false)

	existingIDs := map[string]bool{
		"GOAL-100": true,
		"alice":    true,
	}
	conn := &wave1GraphConn{
		getNodeFn: func(_ context.Context, id string, _ []string) (*provider.Node, error) {
			if existingIDs[id] {
				return &provider.Node{ID: id}, nil
			}
			if id == "GOAL-RETRY" {
				return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient timeout"}
			}
			return nil, errors.New("node not found")
		},
	}
	g := newWave1GraphStorage(conn, &wave1StubValidator{})

	validObj := map[string]any{
		objects.FieldKeyID:           "BLI-100",
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyGoalRefs:     []any{"GOAL-100", "GOAL-100"},
		objects.FieldKeyOwnerRef:     "account:alice",
		objects.FieldKeyCommitHashes: []string{"deadbeef"},
		"parent_ref":                 nil,
	}
	require.NoError(t, g.validateObject(ctx, validObj, objects.KindBacklogItem, "active"))

	codeRefObj := map[string]any{
		objects.FieldKeyID:              "CREF-100",
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyBacklogItemRefs: []string{"BLI-MISSING-1"},
		objects.FieldKeyMilestoneRefs:   []string{"MS-MISSING-1"},
		objects.FieldKeyGoalRefs:        []string{"GOAL-MISSING-1"},
		objects.FieldKeyWorkstreamRefs:  []string{"WS-MISSING-1"},
		objects.FieldKeyRequirementRefs: []string{"REQ-MISSING-1"},
	}
	require.NoError(t, g.validateObject(ctx, codeRefObj, objects.KindCodeReference, "active"))

	errorStatusObj := map[string]any{
		objects.FieldKeyID:       "BLI-ERR-1",
		objects.FieldKeyStatus:   "error",
		objects.FieldKeyGoalRefs: []string{"GOAL-MISSING-404"},
	}
	require.NoError(t, g.validateObject(ctx, errorStatusObj, objects.KindBacklogItem, "error"))

	missingRefObj := map[string]any{
		objects.FieldKeyID:       "BLI-MISS-1",
		objects.FieldKeyStatus:   "active",
		objects.FieldKeyGoalRefs: []string{"GOAL-MISSING-404"},
	}
	require.Error(t, g.validateObject(ctx, missingRefObj, objects.KindBacklogItem, "active"))

	setWave1MockGraph(t, true, false)
	require.NoError(t, g.validateObject(ctx, missingRefObj, objects.KindBacklogItem, "active"))
	setWave1MockGraph(t, false, false)

	retryObj := map[string]any{
		objects.FieldKeyID:       "BLI-RETRY-1",
		objects.FieldKeyStatus:   "active",
		objects.FieldKeyGoalRefs: []string{"GOAL-RETRY"},
	}
	require.Error(t, g.validateObject(ctx, retryObj, objects.KindBacklogItem, "active"))

	badRefObj := map[string]any{
		objects.FieldKeyID:       "BLI-BADREF-1",
		objects.FieldKeyStatus:   "active",
		objects.FieldKeyGoalRefs: []string{"UNKNOWABLE_REF_TOKEN"},
	}
	require.Error(t, g.validateObject(ctx, badRefObj, objects.KindBacklogItem, "active"))
}

func TestWave1_GraphValidation_InferReferenceKind(t *testing.T) {
	g := newWave1GraphStorage(&wave1GraphConn{}, &wave1StubValidator{})
	require.NoError(t, g.idValidator.LoadPatterns())

	kind, actualID, err := g.inferReferenceKind("zqk:kernel:goal:GOAL-123")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, kind)
	assert.Equal(t, "GOAL-123", actualID)

	kind, actualID, err = g.inferReferenceKind("account:alice")
	require.NoError(t, err)
	assert.Equal(t, objects.KindAccount, kind)
	assert.Equal(t, "alice", actualID)

	kind, actualID, err = g.inferReferenceKind("goal:GOAL-456")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, kind)
	assert.Equal(t, "GOAL-456", actualID)

	_, _, err = g.inferReferenceKind("zqk:UNKNOWABLE_TOKEN")
	require.Error(t, err)

	kind, actualID, err = g.inferReferenceKind("GOAL-789")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, kind)
	assert.Equal(t, "GOAL-789", actualID)

	_, _, err = g.inferReferenceKind("NO_KNOWN_PREFIX_999")
	require.Error(t, err)

	kind, actualID, err = g.inferKindFromColonFormat("GOAL-321")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, kind)
	assert.Equal(t, "GOAL-321", actualID)

	_, _, err = g.inferKindFromColonFormat("NO_KNOWN_PREFIX_999")
	require.Error(t, err)

	assert.False(t, g.isWorkItemReference("unrelated_ref"))
	assert.True(t, g.isWorkItemReference(objects.FieldKeyBacklogItemRefs))
}
