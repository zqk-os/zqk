package agentfeed

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var tailTestNow = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func tailFeedPath(t *testing.T, root string) string {
	t.Helper()
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	p := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(p), 0o755))
	return p
}

func tailEventLine(t *testing.T, id, typ, from, to string, age time.Duration, msg string) string {
	t.Helper()
	ev := map[string]any{
		JSONFieldEventID:   id,
		"event_type":       typ,
		JSONFieldAgentID:   from,
		JSONFieldMessage:   msg,
		JSONFieldTimestamp: tailTestNow.Add(-age).Format(time.RFC3339),
	}
	if to != "" {
		ev[JSONFieldToAgentID] = to
	}
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	return string(b)
}

func writeTailFeed(t *testing.T, root string, lines ...string) {
	t.Helper()
	require.NoError(t, fileutil.WriteFile(tailFeedPath(t, root), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}

func ids(evs []TailEvent) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.EventID)
	}
	return out
}

func TestTailEvents_LimitKeepsMostRecentInOrder(t *testing.T) {
	root := setupTestFeedRoot(t)
	var lines []string
	for i := 1; i <= 7; i++ {
		lines = append(lines, tailEventLine(t, fmt.Sprintf("E%d", i), FeedEventTypeSteering, "a", "", time.Duration(8-i)*time.Minute, "m"))
	}
	writeTailFeed(t, root, lines...)

	res, err := TailEvents(root, TailFilter{Limit: 3, Now: tailTestNow})
	require.NoError(t, err)
	assert.Equal(t, []string{"E5", "E6", "E7"}, ids(res.Events))
	assert.Equal(t, 7, res.Matched)
	assert.True(t, res.Truncated())
	assert.True(t, res.FeedExists)

	// Exact fit and wrap boundaries.
	for _, limit := range []int{1, 2, 4, 6, 7, 8} {
		res, err := TailEvents(root, TailFilter{Limit: limit, Now: tailTestNow})
		require.NoError(t, err)
		want := min(limit, 7)
		require.Len(t, res.Events, want, "limit %d", limit)
		assert.Equal(t, fmt.Sprintf("E%d", 7), res.Events[want-1].EventID)
		assert.Equal(t, fmt.Sprintf("E%d", 7-want+1), res.Events[0].EventID)
	}
}

func TestTailEvents_DefaultsAndLookbackWindow(t *testing.T) {
	root := setupTestFeedRoot(t)
	writeTailFeed(t, root,
		tailEventLine(t, "OLD", FeedEventTypeChat, "a", "", 48*time.Hour, "old"),
		tailEventLine(t, "EDGE", FeedEventTypeChat, "a", "", 10*time.Minute, "edge"),
		tailEventLine(t, "NEW", FeedEventTypeChat, "a", "", time.Minute, "new"),
	)

	res, err := TailEvents(root, TailFilter{Now: tailTestNow})
	require.NoError(t, err)
	assert.Equal(t, DefaultTailLimit, res.Limit)
	assert.Equal(t, []string{"EDGE", "NEW"}, ids(res.Events))
	assert.Equal(t, tailTestNow.Add(-DefaultTailLookback), res.Cutoff)

	res, err = TailEvents(root, TailFilter{Since: 5 * time.Minute, Now: tailTestNow})
	require.NoError(t, err)
	assert.Equal(t, []string{"NEW"}, ids(res.Events))
	assert.False(t, res.Truncated())
}

func TestTailEvents_Filters(t *testing.T) {
	root := setupTestFeedRoot(t)
	writeTailFeed(t, root,
		tailEventLine(t, "S1", FeedEventTypeSteering, "tpm", "peer", time.Minute, "x"),
		tailEventLine(t, "C1", FeedEventTypeChat, "peer", "tpm", time.Minute, "y"),
		tailEventLine(t, "M1", FeedEventTypeMeshStatus, "tpm", "", time.Minute, "z"),
	)
	cases := []struct {
		name   string
		filter TailFilter
		want   []string
	}{
		{"type", TailFilter{EventTypes: []string{"Steering"}}, []string{"S1"}},
		{"types csv", TailFilter{EventTypes: []string{"steering, chat"}}, []string{"S1", "C1"}},
		{"types repeated dedup", TailFilter{EventTypes: []string{"chat", "chat"}}, []string{"C1"}},
		{"from", TailFilter{AgentID: "tpm"}, []string{"S1", "M1"}},
		{"to", TailFilter{ToAgentID: "tpm"}, []string{"C1"}},
		{"from+to+type", TailFilter{AgentID: "tpm", ToAgentID: "peer", EventTypes: []string{"steering"}}, []string{"S1"}},
		{"none", TailFilter{AgentID: "nobody"}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.filter.Now = tailTestNow
			res, err := TailEvents(root, tc.filter)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ids(res.Events))
		})
	}
}

func TestTailEvents_ValidationFailsClosed(t *testing.T) {
	root := setupTestFeedRoot(t)
	for name, f := range map[string]TailFilter{
		"negative limit": {Limit: -1},
		"huge limit":     {Limit: MaxTailLimit + 1},
		"negative since": {Since: -time.Second},
		"huge since":     {Since: MaxTailLookback + time.Second},
		"unknown type":   {EventTypes: []string{"nope"}},
	} {
		_, err := TailEvents(root, f)
		require.Error(t, err, name)
		assert.ErrorIs(t, err, ErrTailFilter, name)
	}
	_, err := TailEvents("  ", TailFilter{})
	require.Error(t, err)
}

func TestTailEvents_MissingFeedIsEmptyNotError(t *testing.T) {
	root := setupTestFeedRoot(t)
	res, err := TailEvents(root, TailFilter{Now: tailTestNow})
	require.NoError(t, err)
	assert.False(t, res.FeedExists)
	assert.Empty(t, res.Events)
	assert.NotNil(t, res.Events)
	assert.NotEmpty(t, res.FeedPath)
}

func TestTailEvents_SkipsCorruptOversizeAndUntimed(t *testing.T) {
	root := setupTestFeedRoot(t)
	huge := tailEventLine(t, "HUGE", FeedEventTypeChat, "a", "", time.Minute, strings.Repeat("x", MaxCorrespondenceLineSize+10))
	untimed := `{"event_id":"NOTIME","event_type":"chat","agent_id":"a","timestamp":"yesterday-ish"}`
	writeTailFeed(t, root,
		"{not json",
		huge,
		untimed,
		tailEventLine(t, "OK", FeedEventTypeChat, "a", "", time.Minute, strings.Repeat("é", 1000)),
	)
	res, err := TailEvents(root, TailFilter{Now: tailTestNow})
	require.NoError(t, err)
	assert.Equal(t, []string{"OK"}, ids(res.Events))
	assert.Equal(t, 1, res.CorruptLines)
	assert.Equal(t, 1, res.OversizeLine)
	assert.Equal(t, 1, res.Untimed)
	assert.LessOrEqual(t, len([]rune(res.Events[0].Message)), TailMessageMaxRunes+1)
}

func TestTailEvents_LastLineWithoutNewlineAndLongRealLines(t *testing.T) {
	root := setupTestFeedRoot(t)
	long := tailEventLine(t, "LONG", FeedEventTypeChat, "a", "", time.Minute, strings.Repeat("y", 200*1024))
	last := tailEventLine(t, "LAST", FeedEventTypeChat, "a", "", time.Minute, "z")
	require.NoError(t, fileutil.WriteFile(tailFeedPath(t, root), []byte(long+"\n"+last), 0o644))
	res, err := TailEvents(root, TailFilter{Now: tailTestNow})
	require.NoError(t, err)
	assert.Equal(t, []string{"LONG", "LAST"}, ids(res.Events))
}

func TestTailEvents_ConcurrentAppendersAreRaceClean(t *testing.T) {
	root := setupTestFeedRoot(t)
	p := tailFeedPath(t, root)
	require.NoError(t, fileutil.WriteFile(p, []byte(tailEventLine(t, "SEED", FeedEventTypeChat, "a", "", time.Second, "s")+"\n"), 0o644))
	appended := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		appended = append(appended, tailEventLine(t, fmt.Sprintf("W%d", i), FeedEventTypeChat, "a", "", 0, "w")+"\n")
	}
	var wg sync.WaitGroup
	var writeErr error
	goroutinelabels.NewGoroutine("agentfeed_tail_test_appender", "concurrent JSONL append during TailEvents").
		WithWaitGroup(&wg).
		StartSimple(func() {
			f, err := fileutil.OpenFile(p, fileutil.O_APPEND|fileutil.O_WRONLY, 0o644)
			if err != nil {
				writeErr = err
				return
			}
			defer f.Close()
			for _, line := range appended {
				if _, err := f.WriteString(line); err != nil {
					writeErr = err
					return
				}
			}
		})
	for i := 0; i < 20; i++ {
		_, err := TailEvents(root, TailFilter{Limit: 5, Now: tailTestNow})
		require.NoError(t, err)
	}
	wg.Wait()
	require.NoError(t, writeErr)
}

func TestKnownFeedEventTypes_SortedAndCoversWriters(t *testing.T) {
	types := KnownFeedEventTypes()
	assert.IsIncreasing(t, types)
	assert.Contains(t, types, FeedEventTypeSteering)
	assert.Contains(t, types, FeedEventTypeApprovalDecision)
}
