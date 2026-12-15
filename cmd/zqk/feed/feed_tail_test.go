package feed

import (
	"encoding/json"
	"fmt"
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

// seedTailFeed writes events (oldest first) with timestamps relative to now.
func seedTailFeed(t *testing.T, root string, rows []map[string]any, ages []time.Duration) string {
	t.Helper()
	require.Len(t, ages, len(rows))
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	p := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755))
	var sb strings.Builder
	for i, row := range rows {
		row[agentfeed.JSONFieldTimestamp] = time.Now().UTC().Add(-ages[i]).Format(time.RFC3339)
		b, err := json.Marshal(row)
		require.NoError(t, err)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	require.NoError(t, fileutil.WriteFile(p, []byte(sb.String()), paths.FilePerm644))
	return p
}

func tailRow(id, typ, from, to, msg string) map[string]any {
	row := map[string]any{
		agentfeed.JSONFieldEventID: id,
		"event_type":               typ,
		agentfeed.JSONFieldAgentID: from,
		agentfeed.JSONFieldMessage: msg,
	}
	if to != "" {
		row[agentfeed.JSONFieldToAgentID] = to
	}
	return row
}

func setupTailProject(t *testing.T) (string, storage.ObjectStorageProvider) {
	t.Helper()
	root, provider, _ := setupFeedTestProjectWithStorage(t)
	return root, provider
}

func tailEventIDs(t *testing.T, payload map[string]any) []string {
	t.Helper()
	raw, ok := payload["events"].([]any)
	require.True(t, ok, "events must be a list: %#v", payload["events"])
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		out = append(out, e.(map[string]any)["event_id"].(string))
	}
	return out
}

func seedStandardTail(t *testing.T, root string) {
	t.Helper()
	seedTailFeed(t, root, []map[string]any{
		tailRow("OLD-1", "steering", "tpm", "peer", "too old"),
		tailRow("S-1", "steering", "tpm", "peer", "first steer"),
		tailRow("C-1", "chat", "peer", "tpm", "reply"),
		tailRow("M-1", "mesh_status", "tpm", "", "status"),
		tailRow("S-2", "steering", "tpm", "peer", "second steer"),
	}, []time.Duration{72 * time.Hour, 50 * time.Minute, 40 * time.Minute, 30 * time.Minute, 20 * time.Minute})
}

func TestFeedTail_WiredIntoFeedGroup(t *testing.T) {
	cmd := NewFeedCmd()
	tail, _, err := cmd.Find([]string{"tail"})
	require.NoError(t, err)
	require.Equal(t, "tail", tail.Name())
	require.NotNil(t, tail.RunE)
	for _, flag := range []string{"limit", "since", "event-type", "agent-id", "to-agent-id", "format"} {
		assert.NotNil(t, tail.Flags().Lookup(flag), "missing --%s", flag)
	}
}

func TestFeedTail_BoundedDefaultsAndLimit(t *testing.T) {
	root, provider := setupTailProject(t)
	seedStandardTail(t, root)

	out, err := executeFeedCommand(t, root, provider, "tail", "--format", "json")
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, []string{"S-1", "C-1", "M-1", "S-2"}, tailEventIDs(t, payload), "default 24h window drops OLD-1")
	assert.EqualValues(t, 20, payload["limit"])
	assert.Equal(t, false, payload["truncated"])
	assert.Equal(t, "success", payload["status"])

	out, err = executeFeedCommand(t, root, provider, "tail", "--format", "json", "--limit", "2")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, []string{"M-1", "S-2"}, tailEventIDs(t, payload))
	assert.Equal(t, true, payload["truncated"])
	assert.EqualValues(t, 4, payload["matched"])
	assert.EqualValues(t, 2, payload["returned"])

	out, err = executeFeedCommand(t, root, provider, "tail", "--format", "json", "--since", "35m")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, []string{"M-1", "S-2"}, tailEventIDs(t, payload))

	out, err = executeFeedCommand(t, root, provider, "tail", "--format", "json", "--since", "96h")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, []string{"OLD-1", "S-1", "C-1", "M-1", "S-2"}, tailEventIDs(t, payload))
}

func TestFeedTail_Filters(t *testing.T) {
	root, provider := setupTailProject(t)
	seedStandardTail(t, root)

	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"event-type", []string{"--event-type", "steering"}, []string{"S-1", "S-2"}},
		{"event-type csv", []string{"--event-type", "steering,chat"}, []string{"S-1", "C-1", "S-2"}},
		{"event-type repeated", []string{"--event-type", "chat", "--event-type", "mesh_status"}, []string{"C-1", "M-1"}},
		{"agent-id", []string{"--agent-id", "peer"}, []string{"C-1"}},
		{"to-agent-id", []string{"--to-agent-id", "peer"}, []string{"S-1", "S-2"}},
		{"combined", []string{"--agent-id", "tpm", "--to-agent-id", "peer", "--event-type", "steering", "--limit", "1"}, []string{"S-2"}},
		{"no match", []string{"--agent-id", "ghost"}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"tail", "--format", "json"}, tc.args...)
			out, err := executeFeedCommand(t, root, provider, args...)
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, tc.want, tailEventIDs(t, payload))
		})
	}
}

func TestFeedTail_TableJSONYAMLParity(t *testing.T) {
	root, provider := setupTailProject(t)
	seedStandardTail(t, root)
	args := []string{"tail", "--limit", "3", "--event-type", "steering,chat"}

	jsonOut, err := executeFeedCommand(t, root, provider, append(args, "--format", "json")...)
	require.NoError(t, err)
	yamlOut, err := executeFeedCommand(t, root, provider, append(args, "--format", "yaml")...)
	require.NoError(t, err)
	tableOut, err := executeFeedCommand(t, root, provider, append(args, "--format", "table")...)
	require.NoError(t, err)

	var fromJSON, fromYAML map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &fromJSON))
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &fromYAML))

	// cutoff is derived from the wall clock per invocation, so it may differ by a second.
	delete(fromJSON, "cutoff")
	delete(fromYAML, "cutoff")
	// Compare structurally after normalizing numeric types through JSON.
	normalize := func(m map[string]any) string {
		b, err := json.Marshal(m)
		require.NoError(t, err)
		return string(b)
	}
	assert.JSONEq(t, normalize(fromJSON), normalize(fromYAML), "json and yaml must carry identical payloads")

	wantIDs := []string{"S-1", "C-1", "S-2"}
	assert.Equal(t, wantIDs, tailEventIDs(t, fromJSON))
	for _, id := range wantIDs {
		assert.Contains(t, tableOut, id, "table must list every event")
		assert.Contains(t, yamlOut, id)
	}
	assert.NotContains(t, tableOut, "OLD-1")
	for _, key := range []string{"feed_path", "scanned", "matched", "returned", "truncated", "events"} {
		assert.Contains(t, tableOut, key, "table must surface %s", key)
		assert.Contains(t, fromJSON, key)
	}
}

func TestFeedTail_MissingFeedIsEmpty(t *testing.T) {
	root, provider := setupTailProject(t)
	out, err := executeFeedCommand(t, root, provider, "tail", "--format", "json")
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, false, payload["feed_exists"])
	assert.Empty(t, payload["events"])
	assert.EqualValues(t, 0, payload["returned"])
}

func TestFeedTail_FailClosedWithUsageHints(t *testing.T) {
	root, provider := setupTailProject(t)
	seedStandardTail(t, root)
	usage := paths.CLIUsage("feed", "tail", "--help")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"limit negative", []string{"--limit", "-3"}, "out of range"},
		{"limit too large", []string{"--limit", fmt.Sprint(agentfeed.MaxTailLimit + 1)}, "out of range"},
		{"since negative", []string{"--since", "-1h"}, "since"},
		{"since too large", []string{"--since", "9999h"}, "since"},
		{"unknown event type", []string{"--event-type", "bogus"}, "unknown event type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executeFeedCommand(t, root, provider, append([]string{"tail"}, tc.args...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), usage)
			assert.ErrorIs(t, err, agentfeed.ErrTailFilter)
		})
	}

	_, err := executeFeedCommand(t, root, provider, "tail", "extra-positional")
	require.Error(t, err, "positional args must be rejected")
}
