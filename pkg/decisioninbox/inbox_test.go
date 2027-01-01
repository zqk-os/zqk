package decisioninbox_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestDecisionInbox_AnsweredOnceNotAskedAgainIn10Repeats(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)

	// 1. Seat A asks an approval question with options, checked evidence, recommendation, and reversible default.
	askRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText:    "Should we enable fast cache prewarm for repo-x?",
		ActionClass:     "cache_prewarm",
		SafetyClass:     decisioninbox.SafetyClassReversible,
		ProjectScope:    "repo-x",
		SeatID:          "seat-alpha",
		Options:         []string{"approve", "defer"},
		Checked:         []string{"unit tests green", "disk headroom > 10GB"},
		Recommendation:  "approve",
		DefaultOption:   "approve",
		DefaultDeadline: now.Add(2 * time.Hour).Format(time.RFC3339),
		Now:             now,
	})
	require.NoError(t, err)
	require.True(t, askRes.Asked)
	require.NotEmpty(t, askRes.QuestionID)

	// 2. Operator answers once -> creates a scoped, expiring, revocable standing decision.
	ansRes, err := decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID: askRes.QuestionID,
		Answer:     "approve",
		DecidedBy:  "operator-1",
		TTL:        12 * time.Hour,
		Now:        now.Add(1 * time.Minute),
	})
	require.NoError(t, err)
	require.NotEmpty(t, ansRes.DecisionID)

	// 3. Another seat looks up standing decisions for (action_class, project) and cites it.
	found, err := decisioninbox.LookupDecisions(ctx, store, decisioninbox.LookupQuery{
		ActionClass:  "cache_prewarm",
		ProjectScope: "repo-x",
		SeatID:       "seat-beta",
		Now:          now.Add(2 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, ansRes.DecisionID, found[0].ID)
	assert.Equal(t, "approve", found[0].Answer)

	citeRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText:     "Should we enable fast cache prewarm for repo-x?",
		ActionClass:      "cache_prewarm",
		SafetyClass:      decisioninbox.SafetyClassReversible,
		ProjectScope:     "repo-x",
		SeatID:           "seat-beta",
		CitedDecisionRef: found[0].ID,
		Now:              now.Add(3 * time.Minute),
	})
	require.NoError(t, err)
	assert.False(t, citeRes.Asked)
	require.NotNil(t, citeRes.CitedDecision)
	assert.Equal(t, ansRes.DecisionID, citeRes.CitedDecision.ID)

	// 4. Pass criterion: 10 repeats by other seats never ask the question again.
	for i := 0; i < 10; i++ {
		repeatRes, repeatErr := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
			QuestionText: "Should we enable fast cache prewarm for repo-x?",
			ActionClass:  "cache_prewarm",
			SafetyClass:  decisioninbox.SafetyClassReversible,
			ProjectScope: "repo-x",
			SeatID:       "seat-repeat-" + string(rune('a'+i)),
			Now:          now.Add(time.Duration(i+4) * time.Minute),
		})
		require.NoError(t, repeatErr)
		assert.False(t, repeatRes.Asked, "repeat %d should reuse standing decision", i+1)
		require.NotNil(t, repeatRes.ReusedDecision)
		assert.Equal(t, ansRes.DecisionID, repeatRes.ReusedDecision.ID)
	}
}

func TestDecisionInbox_MustWaitClassesNeverAcceptOrApplyDefaults(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	now := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)

	mustWaitCases := []struct {
		name        string
		safetyClass string
		actionClass string
	}{
		{name: "destructive", safetyClass: decisioninbox.SafetyClassDestructive, actionClass: "prune_branches"},
		{name: "permission", safetyClass: decisioninbox.SafetyClassPermission, actionClass: "grant_admin"},
		{name: "credential", safetyClass: decisioninbox.SafetyClassCredential, actionClass: "rotate_token"},
		{name: "publishing", safetyClass: decisioninbox.SafetyClassPublishing, actionClass: "publish_release"},
		{name: "scope_change", safetyClass: decisioninbox.SafetyClassScopeChange, actionClass: "expand_sprint"},
		{name: "action_class_publishing_even_if_reversible_claimed", safetyClass: decisioninbox.SafetyClassReversible, actionClass: "publishing"},
		{name: "action_class_permission_even_if_reversible_claimed", safetyClass: decisioninbox.SafetyClassReversible, actionClass: "permission_grant"},
		{name: "action_class_scope_change_even_if_reversible_claimed", safetyClass: decisioninbox.SafetyClassReversible, actionClass: "scope_change"},
	}

	for _, tc := range mustWaitCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.True(t, decisioninbox.MustWait(tc.safetyClass, tc.actionClass))

			_, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
				QuestionText:    "Approve " + tc.name + "?",
				ActionClass:     tc.actionClass,
				SafetyClass:     tc.safetyClass,
				ProjectScope:    "repo-x",
				Options:         []string{"approve", "reject"},
				DefaultOption:   "approve",
				DefaultDeadline: now.Add(1 * time.Hour).Format(time.RFC3339),
				Now:             now,
			})
			require.Error(t, err, "must-wait class %s must reject default option/deadline", tc.name)
		})
	}

	// Even if a raw stored must-wait question has default_option + expired default_deadline,
	// ApplyExpiredDefaults must NEVER apply a default to it.
	rawMustWaitID := "QUE-MUSTWAIT-RAW-1"
	require.NoError(t, store.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              rawMustWaitID,
		objects.FieldKeyKind:            objects.KindQuestion,
		objects.FieldKeyStatus:          objects.ObjectStatusOpen,
		objects.FieldKeyTitle:           "Raw must-wait question",
		objects.FieldKeyQuestionText:    "Delete production bucket?",
		objects.FieldKeyActionClass:     "destructive_delete",
		objects.FieldKeySafetyClass:     decisioninbox.SafetyClassDestructive,
		objects.FieldKeyDefaultOption:   "approve",
		objects.FieldKeyDefaultDeadline: now.Add(-1 * time.Hour).Format(time.RFC3339),
	}))

	// Meanwhile, an expired reversible question SHOULD have its default applied.
	revRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText:    "Use compact log format?",
		ActionClass:     "log_format",
		SafetyClass:     decisioninbox.SafetyClassReversible,
		ProjectScope:    "repo-x",
		Options:         []string{"compact", "verbose"},
		DefaultOption:   "compact",
		DefaultDeadline: now.Add(10 * time.Minute).Format(time.RFC3339),
		Now:             now,
	})
	require.NoError(t, err)

	applyRes, err := decisioninbox.ApplyExpiredDefaults(ctx, store, now.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Contains(t, applyRes.SkippedMustWait, rawMustWaitID)
	require.Len(t, applyRes.Applied, 1)
	assert.Equal(t, revRes.QuestionID, applyRes.Applied[0].QuestionID)

	// Confirm raw must-wait question is still open and unanswered.
	rawObj, err := store.Read(ctx, secCtx, rawMustWaitID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusOpen, objects.GetString(rawObj, objects.FieldKeyStatus))
	assert.Empty(t, objects.GetString(rawObj, objects.FieldKeyAnswer))
}

func TestDecisionInbox_ExpiryRevocationScopeAndDelegations(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)

	qRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText: "Allow auto-triage for seat-alpha?",
		ActionClass:  "auto_triage",
		SafetyClass:  decisioninbox.SafetyClassReversible,
		ProjectScope: "repo-a",
		SeatID:       "seat-alpha",
		Options:      []string{"allow", "deny"},
		Now:          now,
	})
	require.NoError(t, err)

	ansRes, err := decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID:  qRes.QuestionID,
		Answer:      "allow",
		DecidedBy:   "lead-tpm",
		SeatScope:   []string{"seat-alpha"},
		TTL:         1 * time.Hour,
		Delegation:  true,
		DelegatedTo: []string{"seat-alpha"},
		Now:         now,
	})
	require.NoError(t, err)

	// Applies to seat-alpha in repo-a, and appears in delegations.
	decisions, delegations, err := decisioninbox.ListStandingForSeat(ctx, store, "repo-a", "seat-alpha", nil, now.Add(10*time.Minute))
	require.NoError(t, err)
	require.Len(t, decisions, 1)
	require.Len(t, delegations, 1)
	assert.Equal(t, ansRes.DecisionID, delegations[0].ID)

	// Does NOT apply to seat-beta or repo-b.
	otherSeat, _, err := decisioninbox.ListStandingForSeat(ctx, store, "repo-a", "seat-beta", nil, now.Add(10*time.Minute))
	require.NoError(t, err)
	assert.Empty(t, otherSeat)

	otherProject, _, err := decisioninbox.ListStandingForSeat(ctx, store, "repo-b", "seat-alpha", nil, now.Add(10*time.Minute))
	require.NoError(t, err)
	assert.Empty(t, otherProject)

	// After expiry, no longer returned.
	expired, _, err := decisioninbox.ListStandingForSeat(ctx, store, "repo-a", "seat-alpha", nil, now.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, expired)

	// Before expiry, revoking removes it immediately.
	require.NoError(t, decisioninbox.RevokeDecision(ctx, store, decisioninbox.RevokeInput{
		DecisionID: ansRes.DecisionID,
		RevokedBy:  "lead-tpm",
		Reason:     "policy changed",
		Now:        now.Add(15 * time.Minute),
	}))
	afterRevoke, err := decisioninbox.LookupDecisions(ctx, store, decisioninbox.LookupQuery{
		ActionClass:  "auto_triage",
		ProjectScope: "repo-a",
		SeatID:       "seat-alpha",
		Now:          now.Add(20 * time.Minute),
	})
	require.NoError(t, err)
	assert.Empty(t, afterRevoke)
}

func TestDecisionInbox_OneOffAnswerDoesNotMintStandingDecision(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	store := proj.FileStorage
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	now := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)

	qRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText: "Publish v0.15.7 release?",
		ActionClass:  "publish_release",
		SafetyClass:  decisioninbox.SafetyClassPublishing,
		ProjectScope: "repo-x",
		SeatID:       "seat-alpha",
		Options:      []string{"approve", "reject"},
		Now:          now,
	})
	require.NoError(t, err)
	require.True(t, qRes.Asked)

	// Combining Once with Delegation is rejected.
	_, err = decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID: qRes.QuestionID,
		Answer:     "approve",
		DecidedBy:  "operator-1",
		Delegation: true,
		Once:       true,
		Now:        now.Add(1 * time.Minute),
	})
	require.Error(t, err)

	// One-off answer resolves the question without minting a standing decision.
	ansRes, err := decisioninbox.AnswerQuestion(ctx, store, decisioninbox.AnswerInput{
		QuestionID: qRes.QuestionID,
		Answer:     "approve",
		DecidedBy:  "operator-1",
		Once:       true,
		Now:        now.Add(2 * time.Minute),
	})
	require.NoError(t, err)
	assert.Equal(t, qRes.QuestionID, ansRes.QuestionID)
	assert.True(t, ansRes.Once)
	assert.Empty(t, ansRes.DecisionID)
	assert.Empty(t, ansRes.ExpiresAt)

	qObj, err := store.Read(ctx, secCtx, qRes.QuestionID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusResolved, objects.GetString(qObj, objects.FieldKeyStatus))
	assert.Equal(t, "approve", objects.GetString(qObj, objects.FieldKeyAnswer))
	assert.Empty(t, objects.GetString(qObj, objects.FieldKeyAnswerRef))

	open, err := decisioninbox.ListOpenQuestions(ctx, store)
	require.NoError(t, err)
	assert.Empty(t, open)

	found, err := decisioninbox.LookupDecisions(ctx, store, decisioninbox.LookupQuery{
		ActionClass:  "publish_release",
		ProjectScope: "repo-x",
		SeatID:       "seat-beta",
		Now:          now.Add(3 * time.Minute),
	})
	require.NoError(t, err)
	assert.Empty(t, found)

	// A subsequent question of the same action class must still be asked, not auto-resolved.
	nextRes, err := decisioninbox.AskQuestion(ctx, store, decisioninbox.AskInput{
		QuestionText: "Publish v0.15.8 release?",
		ActionClass:  "publish_release",
		SafetyClass:  decisioninbox.SafetyClassPublishing,
		ProjectScope: "repo-x",
		SeatID:       "seat-beta",
		Options:      []string{"approve", "reject"},
		Now:          now.Add(4 * time.Minute),
	})
	require.NoError(t, err)
	assert.True(t, nextRes.Asked)
	assert.NotEmpty(t, nextRes.QuestionID)
	assert.Nil(t, nextRes.ReusedDecision)
}
