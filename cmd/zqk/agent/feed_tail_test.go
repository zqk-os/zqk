package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// seedAgentTailFeed rewrites the agent chat channel JSONL with events timestamped relative to now.
func seedAgentTailFeed(t *testing.T, root string) {
	t.Helper()
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	p := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755))

	rows := []struct {
		id, typ, from, to, msg string
		age                    time.Duration
	}{
		{"AT-OLD", "steering", "tpm", "peer", "stale", 72 * time.Hour},
		{"AT-1", "steering", "tpm", "peer", "first", 30 * time.Minute},
		{"AT-2", "chat", "peer", "tpm", "second", 20 * time.Minute},
		{"AT-3", "mesh_status", "tpm", "", "third", 10 * time.Minute},
	}
	var sb strings.Builder
	for _, r := range rows {
		ev := map[string]any{
			agentfeed.JSONFieldEventID:   r.id,
			"event_type":                 r.typ,
			agentfeed.JSONFieldAgentID:   r.from,
			agentfeed.JSONFieldMessage:   r.msg,
			agentfeed.JSONFieldTimestamp: time.Now().UTC().Add(-r.age).Format(time.RFC3339),
		}
		if r.to != "" {
			ev[agentfeed.JSONFieldToAgentID] = r.to
		}
		b, err := json.Marshal(ev)
		require.NoError(t, err)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	require.NoError(t, fileutil.WriteFile(p, []byte(sb.String()), paths.FilePerm644))
}

func agentTailIDs(t *testing.T, payload map[string]any) []string {
	t.Helper()
	raw, ok := payload["events"].([]any)
	require.True(t, ok, "events must be a list: %#v", payload["events"])
	ids := make([]string, 0, len(raw))
	for _, e := range raw {
		ids = append(ids, e.(map[string]any)["event_id"].(string))
	}
	return ids
}

func setupSeededAgentTail(t *testing.T) (string, storage.ObjectStorageProvider, func()) {
	t.Helper()
	root, provider, cleanup := setupAgentInProcessProject(t)
	seedAgentTailFeed(t, root)
	return root, provider, cleanup
}

func TestAgentFeedTail_BoundedFilteredParityAcrossFormats(t *testing.T) {
	root, provider, cleanup := setupSeededAgentTail(t)
	defer cleanup()

	args := []string{"feed", "tail", "--limit", "2", "--event-type", "steering,chat,mesh_status"}

	jsonOut, err := executeAgentCommand(t, root, provider, append(args, "--format", "json")...)
	require.NoError(t, err)
	yamlOut, err := executeAgentCommand(t, root, provider, append(args, "--format", "yaml")...)
	require.NoError(t, err)
	tableOut, err := executeAgentCommand(t, root, provider, append(args, "--format", "table")...)
	require.NoError(t, err)

	var fromJSON, fromYAML map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &fromJSON))
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &fromYAML))

	// cutoff is derived from the wall clock per invocation, so it may differ by a second.
	delete(fromJSON, "cutoff")
	delete(fromYAML, "cutoff")
	jb, err := json.Marshal(fromJSON)
	require.NoError(t, err)
	yb, err := json.Marshal(fromYAML)
	require.NoError(t, err)
	assert.JSONEq(t, string(jb), string(yb), "json and yaml payloads must match")

	assert.Equal(t, []string{"AT-2", "AT-3"}, agentTailIDs(t, fromJSON), "limit keeps the most recent, oldest first; 24h window drops AT-OLD")
	assert.Equal(t, true, fromJSON["truncated"])
	assert.EqualValues(t, 3, fromJSON["matched"])
	for _, id := range []string{"AT-2", "AT-3"} {
		assert.Contains(t, tableOut, id)
		assert.Contains(t, yamlOut, id)
	}
	assert.NotContains(t, tableOut, "AT-1")
	assert.NotContains(t, tableOut, "AT-OLD")
}

func TestAgentFeedTail_SenderRecipientFiltersAndLookback(t *testing.T) {
	root, provider, cleanup := setupSeededAgentTail(t)
	defer cleanup()

	run := func(args ...string) []string {
		t.Helper()
		out, err := executeAgentCommand(t, root, provider, append([]string{"feed", "tail", "--format", "json"}, args...)...)
		require.NoError(t, err)
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		return agentTailIDs(t, payload)
	}
	assert.Equal(t, []string{"AT-2"}, run("--agent-id", "peer"))
	assert.Equal(t, []string{"AT-1"}, run("--to-agent-id", "peer"))
	assert.Equal(t, []string{"AT-3"}, run("--since", "15m"))
	assert.Equal(t, []string{"AT-OLD", "AT-1", "AT-2", "AT-3"}, run("--since", "96h"))
}

func TestAgentFeedTail_FailClosedWithUsageHint(t *testing.T) {
	root, provider, cleanup := setupSeededAgentTail(t)
	defer cleanup()

	for name, args := range map[string][]string{
		"limit too large":    {"--limit", "501"},
		"since out of range": {"--since", "9999h"},
		"unknown type":       {"--event-type", "bogus"},
	} {
		_, err := executeAgentCommand(t, root, provider, append([]string{"feed", "tail"}, args...)...)
		require.Error(t, err, name)
		assert.ErrorIs(t, err, agentfeed.ErrTailFilter, name)
		assert.Contains(t, err.Error(), paths.CLIUsage("feed", "tail", "--help"), name)
	}
}
