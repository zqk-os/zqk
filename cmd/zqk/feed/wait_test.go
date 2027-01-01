package feed

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
)

func TestFeedWaitCLI_RegisterListAndClear(t *testing.T) {
	tempDir, provider, cleanup := initFeedTestHarness(t)
	defer cleanup()

	expiresAt := time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339)

	// 1. Register a wait via CLI.
	regOut, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"wait", "register",
		"--agent-id", "SEAT-001",
		"--object", "BLI-WAIT-CLI-1",
		"--kind", "person",
		"--expires-at", expiresAt,
		"--cleared-by", "ACC-TEST-HARNESS",
		"--reason", "awaiting external partner signoff",
		"--format", "json",
	)
	require.NoError(t, err, "feed wait register output: %s", regOut)

	var regResp struct {
		Status string               `json:"status"`
		ID     string               `json:"id"`
		Wait   agentfeed.WaitRecord `json:"wait"`
	}
	require.NoError(t, json.Unmarshal([]byte(regOut), &regResp))
	assert.Equal(t, "success", regResp.Status)
	require.NotEmpty(t, regResp.ID)
	assert.Equal(t, regResp.ID, regResp.Wait.ID)
	assert.Equal(t, "SEAT-001", regResp.Wait.SeatID)
	assert.Equal(t, "BLI-WAIT-CLI-1", regResp.Wait.ObjectID)
	assert.Equal(t, agentfeed.WaitConditionPerson, regResp.Wait.ConditionKind)
	assert.Equal(t, "ACC-TEST-HARNESS", regResp.Wait.ClearedBy)
	assert.Equal(t, agentfeed.WaitStatusOpen, regResp.Wait.Status)
	assert.Equal(t, "awaiting external partner signoff", regResp.Wait.WakeMessage)

	// 2. List waits via CLI (filtered by --agent-id).
	listOut, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"wait", "list",
		"--agent-id", "SEAT-001",
		"--format", "json",
	)
	require.NoError(t, err, "feed wait list output: %s", listOut)

	var listResp struct {
		Status    string                 `json:"status"`
		Count     int                    `json:"count"`
		LiveCount int                    `json:"live_count"`
		Waits     []agentfeed.WaitRecord `json:"waits"`
	}
	require.NoError(t, json.Unmarshal([]byte(listOut), &listResp))
	assert.Equal(t, "success", listResp.Status)
	require.Equal(t, 1, listResp.Count)
	require.Equal(t, 1, listResp.LiveCount)
	assert.Equal(t, regResp.ID, listResp.Waits[0].ID)

	// 3. Clear wait via positional <id>.
	clearOut, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"wait", "clear",
		regResp.ID,
		"--reason", "partner signed off",
		"--format", "json",
	)
	require.NoError(t, err, "feed wait clear output: %s", clearOut)

	var clearResp struct {
		Status          string               `json:"status"`
		Wait            agentfeed.WaitRecord `json:"wait"`
		AlreadyClosed   bool                 `json:"already_closed"`
		Expired         bool                 `json:"expired"`
		EmittedEventIDs []string             `json:"emitted_event_ids"`
	}
	require.NoError(t, json.Unmarshal([]byte(clearOut), &clearResp))
	assert.Equal(t, "success", clearResp.Status)
	assert.False(t, clearResp.AlreadyClosed)
	assert.False(t, clearResp.Expired)
	assert.Equal(t, agentfeed.WaitStatusCleared, clearResp.Wait.Status)
	assert.Len(t, clearResp.EmittedEventIDs, 1)

	// 4. Register another wait and clear via --id flag.
	regOut2, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"wait", "register",
		"--agent-id", "SEAT-002",
		"--kind", "job",
		"--expires-at", expiresAt,
		"--cleared-by", "system",
		"--reason", "ci job running",
		"--format", "json",
	)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(regOut2), &regResp))

	clearOut2, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"wait", "clear",
		"--id", regResp.ID,
		"--actor", "system",
		"--format", "json",
	)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(clearOut2), &clearResp))
	assert.Equal(t, agentfeed.WaitStatusCleared, clearResp.Wait.Status)
}

func TestFeedWaitCLI_NegativeBoundaries(t *testing.T) {
	tempDir, provider, cleanup := initFeedTestHarness(t)
	defer cleanup()

	past := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	future := time.Now().UTC().Add(20 * time.Minute).Format(time.RFC3339)

	// Invalid kind
	_, err := executeFeedCommand(
		t, tempDir, provider,
		"wait", "register",
		"--agent-id", "SEAT-001",
		"--kind", "bogus",
		"--expires-at", future,
		"--cleared-by", "system",
	)
	require.Error(t, err)

	// Past expiry
	_, err = executeFeedCommand(
		t, tempDir, provider,
		"wait", "register",
		"--agent-id", "SEAT-001",
		"--kind", "date",
		"--expires-at", past,
		"--cleared-by", "system",
	)
	require.Error(t, err)

	// Invalid RFC3339 expiry
	_, err = executeFeedCommand(
		t, tempDir, provider,
		"wait", "register",
		"--agent-id", "SEAT-001",
		"--kind", "date",
		"--expires-at", "not-a-date",
		"--cleared-by", "system",
	)
	require.Error(t, err)

	// Clear without id
	_, err = executeFeedCommand(t, tempDir, provider, "wait", "clear")
	require.Error(t, err)
}
