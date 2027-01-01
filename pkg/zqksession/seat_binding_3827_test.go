package zqksession

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionSeatBinding_Issue3827_SharedHostSessionIDAndAmbiguity(t *testing.T) {
	root := t.TempDir()

	// Session 1: terminal token A, shared host session_id "shared-sess-1"
	t.Setenv("ZQK_AGENT_ID", "")
	t.Setenv("ZQK_SEAT_ID", "")
	t.Setenv("ZQK_SEAT_TOKEN", "term-token-a")
	_, err := BindSessionSeat(root, "seat-a", "PER-A", "shared-sess-1")
	require.NoError(t, err)

	// Session 2: terminal token B, SAME host session_id "shared-sess-1"
	t.Setenv("ZQK_SEAT_TOKEN", "term-token-b")
	_, err = BindSessionSeat(root, "seat-b", "PER-B", "shared-sess-1")
	require.NoError(t, err)

	// Resolving from terminal A resolves to seat-a without ambiguity.
	t.Setenv("ZQK_SEAT_TOKEN", "term-token-a")
	resA := ResolveSessionSeat(root, "", "shared-sess-1")
	assert.Equal(t, "seat-a", resA.AgentID)
	assert.Equal(t, "PER-A", resA.PersonaRef)
	assert.False(t, resA.Ambiguous)

	// Resolving from terminal B resolves to seat-b without ambiguity.
	t.Setenv("ZQK_SEAT_TOKEN", "term-token-b")
	resB := ResolveSessionSeat(root, "", "shared-sess-1")
	assert.Equal(t, "seat-b", resB.AgentID)
	assert.Equal(t, "PER-B", resB.PersonaRef)
	assert.False(t, resB.Ambiguous)

	// Resolving with NO terminal token and NO pgrp match falls back to host_session_id
	// and MUST refuse ambiguity when multiple seats share it.
	t.Setenv("ZQK_SEAT_TOKEN", "term-token-unknown")
	findings := DetectSeatBindingAmbiguities(root)
	assert.NotEmpty(t, findings)
}
