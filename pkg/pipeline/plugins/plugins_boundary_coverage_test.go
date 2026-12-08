package plugins

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestPipelinePlugins_BoundaryCoverage(t *testing.T) {
	ctx := context.Background()

	// 1. GraphExclusiveStatePlugin: Name, nil payload, nested restricted path, Validate missing marker
	gp := NewGraphExclusiveStatePlugin()
	assert.Equal(t, "GraphExclusiveStatePlugin", gp.Name())
	out, err := gp.Execute(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, gp.Validate(ctx, out))
	require.Error(t, gp.Validate(ctx, map[string]any{}))
	_, err = gp.Execute(ctx, map[string]any{"nested": map[string]any{"path": "/tmp/.gemini/brain"}})
	require.Error(t, err)

	// 2. ContextHydrationPlugin: nil payload & Validate missing marker
	chp := NewContextHydrationPlugin()
	out, err = chp.Execute(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, chp.Validate(ctx, out))
	require.Error(t, chp.Validate(ctx, map[string]any{}))

	// 3. InteractiveInstantiationPlugin: nil payload, unknown kind error, Validate pending_user_input
	ip := NewInteractiveInstantiationPlugin(nil)
	out, err = ip.Execute(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, ip.Validate(ctx, out))
	require.Error(t, ip.Validate(ctx, map[string]any{"interactive_instantiation": "pending_user_input"}))
	_, err = ip.Execute(ctx, map[string]any{objects.FieldKeyKind: "nonexistent_kind_xyz"})
	require.Error(t, err)

	// 4. AuditLoggingPlugin & PerformanceMetricsPlugin: nil payload handling
	alp := NewAuditLoggingPlugin(nil)
	out, err = alp.Execute(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, out)

	pmp := NewPerformanceMetricsPlugin()
	out, err = pmp.Execute(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, out)
}
