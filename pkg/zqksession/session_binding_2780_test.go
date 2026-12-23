package zqksession

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type recordingSessionStorage struct {
	mockSessionStorage
	updates []map[string]any
}

func (s *recordingSessionStorage) Update(_ context.Context, _ *storage.SecurityContext, _ string, updates map[string]any) error {
	copied := make(map[string]any, len(updates))
	for k, v := range updates {
		copied[k] = v
	}
	s.updates = append(s.updates, copied)
	return nil
}

func TestStartCLISessionAndTouch_PopulatesAgentAndPersona_GH2780(t *testing.T) {
	projectRoot := t.TempDir()
	store := &recordingSessionStorage{}

	t.Setenv("ZQK_AGENT_ID", "agent-seat-01")
	t.Setenv("ZQK_PERSONA", "PER-COMMUNITY-SWENG")

	secCtx := pkgctx.NewSystemSecurityContext()
	secCtx.PersonaID = "PER-COMMUNITY-SWENG"
	ctx := pkgctx.WithSecurityContext(context.Background(), secCtx)

	sid := StartCLISession(ctx, projectRoot, "auth login", pkgctx.SystemAccountID, store)
	require.NotEmpty(t, sid)
	require.Len(t, store.created, 1)
	assert.Equal(t, "agent-seat-01", objects.GetString(store.created[0], objects.FieldKeyAgentID))
	assert.Equal(t, "PER-COMMUNITY-SWENG", objects.GetString(store.created[0], objects.FieldKeyPersonaRef))

	// Update persona/agent via Touch
	t.Setenv("ZQK_AGENT_ID", "agent-seat-02")
	secCtx.PersonaID = "PER-COMMUNITY-QA"
	ctx2 := pkgctx.WithSecurityContext(context.Background(), secCtx)
	require.NoError(t, Touch(ctx2, projectRoot, sid, "agent seat", pkgctx.SystemAccountID, store))

	require.Len(t, store.updates, 1)
	assert.Equal(t, "agent-seat-02", objects.GetString(store.updates[0], objects.FieldKeyAgentID))
	assert.Equal(t, "PER-COMMUNITY-QA", objects.GetString(store.updates[0], objects.FieldKeyPersonaRef))
}
