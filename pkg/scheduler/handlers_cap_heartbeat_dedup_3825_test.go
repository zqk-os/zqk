package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCapHeartbeat_Issue3825_SuppressesDuplicateUnackedWakes(t *testing.T) {
	root := t.TempDir()
	cfg := datacell.DefaultAgentChatChannelConfig()
	cfg.Enabled = true
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, cfg))
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:       primaryorch.AdapterClaudeCode,
		AgentID:      "primary",
		DispatchMode: primaryorch.ClaudeDispatchModeAgentFeed,
	})

	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.now = func() time.Time { return now }

	job := &ScheduledJob{ID: CapHeartbeatJobID}

	// 1. First tick dispatches a wake into the agent feed.
	require.NoError(t, h.Execute(context.Background(), job))
	ev1 := readCapHeartbeatEvidenceForTest(t, root)
	assert.Equal(t, CAPHeartbeatOutcomeDispatched, ev1.Outcome)

	// 2. Second and third ticks (5m apart) with unacked identical wake must suppress.
	now = now.Add(5 * time.Minute)
	require.NoError(t, h.Execute(context.Background(), job))
	ev2 := readCapHeartbeatEvidenceForTest(t, root)
	assert.Equal(t, CAPHeartbeatOutcomeSkippedDuplicateWake, ev2.Outcome)
	assert.Equal(t, 1, ev2.SuppressedCount)
	assert.NotEmpty(t, ev2.UpdatedAt)

	now = now.Add(5 * time.Minute)
	require.NoError(t, h.Execute(context.Background(), job))
	ev3 := readCapHeartbeatEvidenceForTest(t, root)
	assert.Equal(t, CAPHeartbeatOutcomeSkippedDuplicateWake, ev3.Outcome)
	assert.Equal(t, 2, ev3.SuppressedCount)

	// Verify only 1 wake line was appended to the feed.
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	raw, err := fileutil.ReadFile(datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg))
	require.NoError(t, err)
	wakeLines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["event_type"] == "wake" {
			wakeLines++
		}
	}
	assert.Equal(t, 1, wakeLines, "feed must contain only 1 unacked CAP heartbeat wake")

	// 3. Acknowledge the wake -> next tick dispatches again.
	items, err := agentfeed.ListInboxUnacked(root, agentfeed.Seat{AgentID: "primary"}, 0)
	require.NoError(t, err)
	require.Len(t, items, 1)
	_, err = agentfeed.AppendPeerAck(root, "primary", "PER-COMMUNITY-TPM", items[0].EventID, "acked")
	require.NoError(t, err)

	now = now.Add(5 * time.Minute)
	require.NoError(t, h.Execute(context.Background(), job))
	ev4 := readCapHeartbeatEvidenceForTest(t, root)
	assert.Equal(t, CAPHeartbeatOutcomeDispatched, ev4.Outcome)
}
