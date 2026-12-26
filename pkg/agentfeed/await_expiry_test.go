package agentfeed_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func readFeedJSONLRows(t *testing.T, feedPath string) []map[string]any {
	t.Helper()
	f, err := fileutil.Open(feedPath)
	require.NoError(t, err)
	defer f.Close()

	var rows []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m))
		rows = append(rows, m)
	}
	require.NoError(t, sc.Err())
	return rows
}

func TestExpireStalePeerAckAwaits_AppendsAuditEventAndPreservesFresh(t *testing.T) {
	root := t.TempDir()
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(feedPath)))
	require.NoError(t, fileutil.WriteStandardFile(feedPath, []byte(`{"event_id":"AFE-SEED","event_type":"steering","message":"seed"}`+"\n")))

	awaitsPath := paths.PeerAckAwaitsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(awaitsPath)))
	staleTime := time.Now().UTC().Add(-25 * time.Minute).Format(time.RFC3339)
	freshTime := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	awaitsContent := fmt.Sprintf(`{
  "awaits": [
    {"id":"AWAIT-STALE-1","event_id":"AFE-STALE-1","from_agent_id":"tpm-seat","to_agent_id":"eng-seat","action":"wake","status":"open","created_at":"%s"},
    {"id":"AWAIT-FRESH-1","event_id":"AFE-FRESH-1","from_agent_id":"tpm-seat","to_agent_id":"eng-seat","action":"wake","status":"open","created_at":"%s"}
  ]
}`, staleTime, freshTime)
	require.NoError(t, fileutil.WriteStandardFile(awaitsPath, []byte(awaitsContent)))

	// Dry-run reports candidate without mutating awaits or appending JSONL.
	dryRes, err := agentfeed.ExpireStalePeerAckAwaits(root, 10*time.Minute, true)
	require.NoError(t, err)
	require.True(t, dryRes.DryRun)
	require.Equal(t, 1, dryRes.ExpiredCount)
	require.Equal(t, "AWAIT-STALE-1", dryRes.Expired[0].ID)
	require.Len(t, readFeedJSONLRows(t, feedPath), 1, "dry-run must not append to JSONL")

	// Real expiry expires only stale await and appends deterministic await_expired event.
	res, err := agentfeed.ExpireStalePeerAckAwaits(root, 10*time.Minute, false)
	require.NoError(t, err)
	require.False(t, res.DryRun)
	require.Equal(t, 1, res.ExpiredCount)
	require.Equal(t, "AWAIT-STALE-1", res.Expired[0].ID)
	require.Equal(t, agentfeed.AwaitStatusExpired, res.Expired[0].Status)
	require.Equal(t, []string{"AFE-EXPIRED-AWAIT-STALE-1"}, res.EventIDs)

	// Fresh await must remain open.
	open, err := agentfeed.ListOpenPeerAckAwaits(root, "")
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Equal(t, "AWAIT-FRESH-1", open[0].ID)

	// Append-only JSONL preserved seed row and appended valid await_expired row.
	rows := readFeedJSONLRows(t, feedPath)
	require.Len(t, rows, 2)
	require.Equal(t, "AFE-SEED", rows[0][agentfeed.JSONFieldEventID])
	require.Equal(t, "AFE-EXPIRED-AWAIT-STALE-1", rows[1][agentfeed.JSONFieldEventID])
	require.Equal(t, agentfeed.FeedEventTypeAwaitExpired, rows[1][objects.FieldKeyEventType])
	require.Equal(t, "AFE-STALE-1", rows[1][agentfeed.JSONFieldInReplyTo])
	require.Equal(t, agentfeed.FeedKernelAgentID, rows[1][agentfeed.JSONFieldAgentID])
	require.Equal(t, agentfeed.FeedSenderCoordinator, rows[1][agentfeed.JSONFieldSender])
}

func TestInspectFeed_PruneStaleAwaitsClearsStalledAndRecoversHealth(t *testing.T) {
	root := t.TempDir()
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	policyPath := datacell.AgentChatChannelConfigPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(feedPath)))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(policyPath)))
	require.NoError(t, fileutil.WriteStandardFile(feedPath, []byte(`{"event_id":"AFE-1"}`+"\n")))
	require.NoError(t, fileutil.WriteStandardFile(policyPath, []byte(`{"enabled":true}`)))

	awaitsPath := paths.PeerAckAwaitsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(awaitsPath)))
	staleTime := time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339)
	freshTime := time.Now().UTC().Add(-3 * time.Minute).Format(time.RFC3339)
	awaitsContent := fmt.Sprintf(`{"awaits":[
		{"id":"AWAIT-OLD","event_id":"AFE-OLD","from_agent_id":"agent-1","action":"wake","status":"open","created_at":"%s"},
		{"id":"AWAIT-NEW","event_id":"AFE-NEW","from_agent_id":"agent-1","action":"wake","status":"open","created_at":"%s"}
	]}`, staleTime, freshTime)
	require.NoError(t, fileutil.WriteStandardFile(awaitsPath, []byte(awaitsContent)))

	// Before prune: 20m await (< 24h safe TTL) is flagged stalled.
	before := agentfeed.InspectFeed(agentfeed.DoctorOptions{ProjectRoot: root})
	require.Equal(t, "degraded", before.FeedHealth)
	require.True(t, containsIssueSubstring(before.Issues, "feed_unacked_awaits_stalled"), "issues=%v", before.Issues)

	// With PruneStaleAwaits: stale await expires, fresh await preserved, stalled issue cleared.
	after := agentfeed.InspectFeed(agentfeed.DoctorOptions{
		ProjectRoot:      root,
		PruneStaleAwaits: true,
	})
	require.NotNil(t, after.ExpiredAwaits)
	require.Equal(t, 1, after.ExpiredAwaits.ExpiredCount)
	require.False(t, containsIssueSubstring(after.Issues, "feed_unacked_awaits_stalled"), "issues=%v", after.Issues)
	if after.NodeSovereignty.Severity == "ok" {
		require.Equal(t, "healthy", after.FeedHealth)
	}

	open, err := agentfeed.ListOpenPeerAckAwaits(root, "")
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Equal(t, "AWAIT-NEW", open[0].ID)
}

func TestInspectFeed_AutoExpiresPastSafeTTL(t *testing.T) {
	root := t.TempDir()
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	policyPath := datacell.AgentChatChannelConfigPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(feedPath)))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(policyPath)))
	require.NoError(t, fileutil.WriteStandardFile(feedPath, []byte(`{"event_id":"AFE-1"}`+"\n")))
	require.NoError(t, fileutil.WriteStandardFile(policyPath, []byte(`{"enabled":true}`)))

	awaitsPath := paths.PeerAckAwaitsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(awaitsPath)))
	ancientTime := time.Now().UTC().Add(-25 * time.Hour).Format(time.RFC3339)
	freshTime := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	awaitsContent := fmt.Sprintf(`{"awaits":[
		{"id":"AWAIT-ANCIENT","event_id":"AFE-ANCIENT","from_agent_id":"agent-1","action":"wake","status":"open","created_at":"%s"},
		{"id":"AWAIT-FRESH","event_id":"AFE-FRESH","from_agent_id":"agent-1","action":"wake","status":"open","created_at":"%s"}
	]}`, ancientTime, freshTime)
	require.NoError(t, fileutil.WriteStandardFile(awaitsPath, []byte(awaitsContent)))

	// Default InspectFeed auto-expires > 24h await without needing explicit flag.
	res := agentfeed.InspectFeed(agentfeed.DoctorOptions{ProjectRoot: root})
	require.NotNil(t, res.ExpiredAwaits)
	require.Equal(t, 1, res.ExpiredAwaits.ExpiredCount)
	require.Equal(t, "AWAIT-ANCIENT", res.ExpiredAwaits.Expired[0].ID)
	require.False(t, containsIssueSubstring(res.Issues, "feed_unacked_awaits_stalled"), "issues=%v", res.Issues)
	if res.NodeSovereignty.Severity == "ok" {
		require.Equal(t, "healthy", res.FeedHealth)
	}

	// Fresh await is untouched.
	open, err := agentfeed.ListOpenPeerAckAwaits(root, "")
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Equal(t, "AWAIT-FRESH", open[0].ID)
}

func containsIssueSubstring(issues []string, substr string) bool {
	for _, issue := range issues {
		if strings.Contains(issue, substr) {
			return true
		}
	}
	return false
}
