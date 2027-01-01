package workflow

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestWhatsNext_ShowsStandingDecisionsAndDelegationsForSeat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	projectScope := filepath.Base(proj.Root)
	now := time.Now().UTC()

	// Empty project: standing_decisions and delegations omitted.
	outEmpty := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outEmpty, proj.Root, "seat-alpha", nil)
	assert.Empty(t, outEmpty.StandingDecisions)
	assert.Empty(t, outEmpty.Delegations)
	rawEmpty, err := json.Marshal(outEmpty)
	require.NoError(t, err)
	assert.NotContains(t, string(rawEmpty), `"standing_decisions"`)
	assert.NotContains(t, string(rawEmpty), `"delegations"`)

	// Ask and answer a question creating a standing delegation for seat-alpha.
	qRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText: "Allow seat-alpha to run prewarm?",
		ActionClass:  "cache_prewarm",
		SafetyClass:  decisioninbox.SafetyClassReversible,
		ProjectScope: projectScope,
		SeatID:       "seat-alpha",
		Now:          now,
	})
	require.NoError(t, err)

	ansRes, err := decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID:  qRes.QuestionID,
		Answer:      "approve",
		DecidedBy:   "operator",
		SeatScope:   []string{"seat-alpha"},
		TTL:         6 * time.Hour,
		Delegation:  true,
		DelegatedTo: []string{"seat-alpha"},
		Now:         now,
	})
	require.NoError(t, err)

	// seat-alpha sees both standing decision and delegation in JSON and table output.
	outAlpha := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outAlpha, proj.Root, "seat-alpha", nil)
	require.Len(t, outAlpha.StandingDecisions, 1)
	require.Len(t, outAlpha.Delegations, 1)
	assert.Equal(t, ansRes.DecisionID, outAlpha.StandingDecisions[0].ID)

	rawAlpha, err := json.Marshal(outAlpha)
	require.NoError(t, err)
	assert.Contains(t, string(rawAlpha), `"standing_decisions"`)
	assert.Contains(t, string(rawAlpha), `"delegations"`)
	assert.Contains(t, string(rawAlpha), ansRes.DecisionID)

	table := formatWhatsNextTable(outAlpha)
	assert.Contains(t, table, "Standing Decisions:")
	assert.Contains(t, table, "Delegations:")
	assert.Contains(t, table, ansRes.DecisionID)

	// seat-beta (outside seat_scope) does NOT see seat-alpha's scoped decision.
	outBeta := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outBeta, proj.Root, "seat-beta", nil)
	assert.Empty(t, outBeta.StandingDecisions)
	assert.Empty(t, outBeta.Delegations)
}

func TestWhatsNext_SurfacesOpenQuestionsCount(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	projectScope := filepath.Base(proj.Root)
	now := time.Now().UTC()

	// Empty project: open_questions_count is 0 and omitted.
	outEmpty := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outEmpty, proj.Root, "seat-alpha", nil)
	assert.Equal(t, 0, outEmpty.OpenQuestionsCount)
	rawEmpty, err := json.Marshal(outEmpty)
	require.NoError(t, err)
	assert.NotContains(t, string(rawEmpty), `"open_questions_count"`)
	assert.NotContains(t, formatWhatsNextTable(outEmpty), "Open questions:")

	// Ask a question (status: open).
	qRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText: "Sync CLI specs?",
		ActionClass:  "sync-specs",
		SafetyClass:  decisioninbox.SafetyClassReversible,
		ProjectScope: projectScope,
		SeatID:       "seat-alpha",
		Now:          now,
	})
	require.NoError(t, err)
	require.True(t, qRes.Asked)

	outWithQ := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outWithQ, proj.Root, "seat-alpha", nil)
	assert.Equal(t, 1, outWithQ.OpenQuestionsCount)
	rawWithQ, err := json.Marshal(outWithQ)
	require.NoError(t, err)
	assert.Contains(t, string(rawWithQ), `"open_questions_count":1`)
	assert.Contains(t, formatWhatsNextTable(outWithQ), "Open questions: 1")

	// Answer the question -> open_questions_count returns to 0.
	_, err = decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID: qRes.QuestionID,
		Answer:     "approve",
		DecidedBy:  "operator",
		Now:        now,
	})
	require.NoError(t, err)

	outAfter := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextStandingDecisions(ctx, store, &outAfter, proj.Root, "seat-alpha", nil)
	assert.Equal(t, 0, outAfter.OpenQuestionsCount)
}
