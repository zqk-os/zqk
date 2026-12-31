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
