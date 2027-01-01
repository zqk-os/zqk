package inbox

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestInboxCLI_DecisionInboxLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// 1. Ask a question via CLI.
	askOut, err := executeInbox(t, proj.Root,
		"ask",
		"--question", "Enable parallel lint?",
		"--action-class", "lint_parallel",
		"--safety-class", "reversible",
		"--project", "proj-1",
		"--seat", "seat-a",
		"--option", "enable",
		"--option", "disable",
		"--checked", "cpu cores >= 4",
		"--recommendation", "enable",
		"--default-option", "enable",
		"--default-deadline", time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339),
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask failed: %s", askOut)

	var askRes decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(askOut), &askRes))
	require.True(t, askRes.Asked)
	require.NotEmpty(t, askRes.QuestionID)

	// 2. Answer it once -> creates a scoped expiring decision.
	ansOut, err := executeInbox(t, proj.Root,
		"answer",
		"--id", askRes.QuestionID,
		"--answer", "enable",
		"--decided-by", "operator",
		"--ttl", "12h",
		"--format", "json",
	)
	require.NoError(t, err, "inbox answer failed: %s", ansOut)

	var ansRes decisioninbox.AnswerResult
	require.NoError(t, json.Unmarshal([]byte(ansOut), &ansRes))
	require.NotEmpty(t, ansRes.DecisionID)

	// 3. Lookup finds the standing decision.
	lookupOut, err := executeInbox(t, proj.Root,
		"lookup",
		"--action-class", "lint_parallel",
		"--project", "proj-1",
		"--seat", "seat-b",
		"--format", "json",
	)
	require.NoError(t, err, "inbox lookup failed: %s", lookupOut)
	assert.Contains(t, lookupOut, ansRes.DecisionID)

	// 4. Asking again reuses the standing decision and does NOT create a new question.
	repeatOut, err := executeInbox(t, proj.Root,
		"ask",
		"--question", "Enable parallel lint?",
		"--action-class", "lint_parallel",
		"--safety-class", "reversible",
		"--project", "proj-1",
		"--seat", "seat-b",
		"--format", "json",
	)
	require.NoError(t, err)
	var repeatRes decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(repeatOut), &repeatRes))
	assert.False(t, repeatRes.Asked)
	require.NotNil(t, repeatRes.ReusedDecision)
	assert.Equal(t, ansRes.DecisionID, repeatRes.ReusedDecision.ID)

	// 5. Revoke removes the standing decision.
	revOut, err := executeInbox(t, proj.Root,
		"revoke",
		"--id", ansRes.DecisionID,
		"--revoked-by", "operator",
		"--reason", "no longer needed",
	)
	require.NoError(t, err)
	assert.True(t, strings.Contains(revOut, ansRes.DecisionID))

	afterLookup, err := executeInbox(t, proj.Root,
		"lookup",
		"--action-class", "lint_parallel",
		"--project", "proj-1",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, afterLookup, ansRes.DecisionID)

	// 6. Must-wait class rejects default option/deadline via CLI.
	_, err = executeInbox(t, proj.Root,
		"ask",
		"--question", "Publish release?",
		"--action-class", "release",
		"--safety-class", "publishing",
		"--project", "proj-1",
		"--default-option", "yes",
		"--default-deadline", time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	)
	require.Error(t, err)
}

func TestInboxCLI_ListShowsOpenQuestions(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	askOut, err := executeInbox(t, proj.Root,
		"ask",
		"--seat", "seat-alpha",
		"--action-class", "sync-specs",
		"--safety-class", "reversible",
		"--question", "Sync CLI specs now?",
		"--option", "approve",
		"--option", "skip",
		"--recommendation", "approve",
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask failed: %s", askOut)

	var askRes decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(askOut), &askRes))
	require.True(t, askRes.Asked)
	require.NotEmpty(t, askRes.QuestionID)

	listOut, err := executeInbox(t, proj.Root, "list")
	require.NoError(t, err, "inbox list failed: %s", listOut)
	assert.NotContains(t, listOut, "Inbox is empty")
	assert.Contains(t, listOut, askRes.QuestionID)
	assert.Contains(t, listOut, "seat-alpha")
	assert.Contains(t, listOut, "sync-specs")
	assert.Contains(t, listOut, "reversible")
	assert.Contains(t, listOut, "Sync CLI specs now?")
	assert.Contains(t, listOut, "approve")
	assert.Contains(t, listOut, "skip")
	assert.Contains(t, listOut, "zqk inbox answer --id "+askRes.QuestionID)

	jsonOut, err := executeInbox(t, proj.Root, "list", "--format", "json")
	require.NoError(t, err, "inbox list --format json failed: %s", jsonOut)
	assert.Contains(t, jsonOut, askRes.QuestionID)
	assert.Contains(t, jsonOut, "Sync CLI specs now?")

	// Answering the question clears it from open questions in inbox list.
	_, err = executeInbox(t, proj.Root,
		"answer",
		"--id", askRes.QuestionID,
		"--answer", "approve",
		"--decided-by", "operator",
	)
	require.NoError(t, err)

	afterOut, err := executeInbox(t, proj.Root, "list")
	require.NoError(t, err)
	assert.Contains(t, afterOut, "Inbox is empty")
	assert.NotContains(t, afterOut, askRes.QuestionID)
}

func TestInboxCLI_AnswerPositionalIDAndMissingIDError(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// 1. Missing both positional ID and --id returns actionable error naming --id.
	_, err := executeInbox(t, proj.Root,
		"answer",
		"--answer", "approve",
		"--decided-by", "operator",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "question_id is required")
	assert.Contains(t, err.Error(), "--id")

	// 2. Ask a question and answer it using a positional ID.
	askOut, err := executeInbox(t, proj.Root,
		"ask",
		"--seat", "seat-alpha",
		"--action-class", "pos_arg_test",
		"--safety-class", "reversible",
		"--question", "Approve positional arg test?",
		"--option", "approve",
		"--option", "reject",
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask failed: %s", askOut)
	var askRes decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(askOut), &askRes))
	require.True(t, askRes.Asked)

	// Conflicting positional ID and --id is rejected.
	_, err = executeInbox(t, proj.Root,
		"answer",
		askRes.QuestionID,
		"--id", "QUE-OTHER",
		"--answer", "approve",
		"--decided-by", "operator",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting question IDs")

	// Positional ID works.
	ansOut, err := executeInbox(t, proj.Root,
		"answer",
		askRes.QuestionID,
		"--answer", "approve",
		"--decided-by", "operator",
		"--format", "json",
	)
	require.NoError(t, err, "inbox answer with positional id failed: %s", ansOut)
	var ansRes decisioninbox.AnswerResult
	require.NoError(t, json.Unmarshal([]byte(ansOut), &ansRes))
	assert.Equal(t, askRes.QuestionID, ansRes.QuestionID)
	assert.NotEmpty(t, ansRes.DecisionID)

	listOut, err := executeInbox(t, proj.Root, "list")
	require.NoError(t, err)
	assert.Contains(t, listOut, "Inbox is empty")
}

func TestInboxCLI_AnswerOnceAndTTLZeroDoNotMintStandingDecision(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// 1. Ask a publishing question.
	ask1Out, err := executeInbox(t, proj.Root,
		"ask",
		"--seat", "seat-alpha",
		"--action-class", "publish_artifact",
		"--safety-class", "publishing",
		"--project", "proj-oneoff",
		"--question", "Publish artifact #1?",
		"--option", "approve",
		"--option", "reject",
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask #1 failed: %s", ask1Out)
	var ask1 decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(ask1Out), &ask1))
	require.True(t, ask1.Asked)

	// 2. Answer with positional ID and --once.
	ans1Out, err := executeInbox(t, proj.Root,
		"answer",
		ask1.QuestionID,
		"--answer", "approve",
		"--decided-by", "operator",
		"--once",
		"--format", "json",
	)
	require.NoError(t, err, "inbox answer --once failed: %s", ans1Out)
	var ans1 decisioninbox.AnswerResult
	require.NoError(t, json.Unmarshal([]byte(ans1Out), &ans1))
	assert.Equal(t, ask1.QuestionID, ans1.QuestionID)
	assert.True(t, ans1.Once)
	assert.Empty(t, ans1.DecisionID)

	// Question #1 is closed in inbox list, and no standing decision was minted.
	listOut, err := executeInbox(t, proj.Root, "list")
	require.NoError(t, err)
	assert.Contains(t, listOut, "Inbox is empty")

	lookupOut, err := executeInbox(t, proj.Root,
		"lookup",
		"--action-class", "publish_artifact",
		"--project", "proj-oneoff",
		"--format", "json",
	)
	require.NoError(t, err)
	var lookedUp []decisioninbox.StandingDecision
	require.NoError(t, json.Unmarshal([]byte(lookupOut), &lookedUp))
	assert.Empty(t, lookedUp)

	// 3. Subsequent question of the same action class is NOT auto-resolved.
	ask2Out, err := executeInbox(t, proj.Root,
		"ask",
		"--seat", "seat-beta",
		"--action-class", "publish_artifact",
		"--safety-class", "publishing",
		"--project", "proj-oneoff",
		"--question", "Publish artifact #2?",
		"--option", "approve",
		"--option", "reject",
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask #2 failed: %s", ask2Out)
	var ask2 decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(ask2Out), &ask2))
	assert.True(t, ask2.Asked, "subsequent question must not auto-resolve from --once answer")
	assert.Nil(t, ask2.ReusedDecision)
	assert.NotEmpty(t, ask2.QuestionID)

	// 4. Answer question #2 with --ttl 0 -> also treated as one-off.
	ans2Out, err := executeInbox(t, proj.Root,
		"answer",
		ask2.QuestionID,
		"--answer", "approve",
		"--decided-by", "operator",
		"--ttl", "0",
		"--format", "json",
	)
	require.NoError(t, err, "inbox answer --ttl 0 failed: %s", ans2Out)
	var ans2 decisioninbox.AnswerResult
	require.NoError(t, json.Unmarshal([]byte(ans2Out), &ans2))
	assert.True(t, ans2.Once)
	assert.Empty(t, ans2.DecisionID)

	// 5. Question #3 of the same action class is still asked.
	ask3Out, err := executeInbox(t, proj.Root,
		"ask",
		"--seat", "seat-gamma",
		"--action-class", "publish_artifact",
		"--safety-class", "publishing",
		"--project", "proj-oneoff",
		"--question", "Publish artifact #3?",
		"--option", "approve",
		"--option", "reject",
		"--format", "json",
	)
	require.NoError(t, err, "inbox ask #3 failed: %s", ask3Out)
	var ask3 decisioninbox.AskResult
	require.NoError(t, json.Unmarshal([]byte(ask3Out), &ask3))
	assert.True(t, ask3.Asked, "subsequent question must not auto-resolve from --ttl 0 answer")
	assert.Nil(t, ask3.ReusedDecision)
}
