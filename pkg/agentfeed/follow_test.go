package agentfeed

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func appendRawToFeed(t *testing.T, feedPath, raw string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(feedPath), 0o755))
	f, err := fileutil.OpenFile(feedPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, 0o644)
	require.NoError(t, err)
	_, err = f.WriteString(raw)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func waitEvent(t *testing.T, ch <-chan TailEvent) TailEvent {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for followed feed event")
		return TailEvent{}
	}
}

func TestFollowEvents_MissingFileCreationAndLiveStreaming(t *testing.T) {
	root := setupTestFeedRoot(t)
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	feedPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	events := make(chan TailEvent, 16)
	done := make(chan error, 1)

	goroutinelabels.NewGoroutine("agentfeed_follow_test_missing", "test FollowEvents starting before feed exists").
		StartSimple(func() {
			done <- FollowEvents(ctx, root, FollowFilter{
				PollInterval: 20 * time.Millisecond,
				Now:          tailTestNow,
				OnReady:      func() { close(ready) },
			}, func(ev TailEvent) error {
				events <- ev
				return nil
			})
		})

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for follower ready")
	}

	// Create directory and file after follower is armed, with acks that should be skipped by default.
	appendRawToFeed(t, feedPath,
		tailEventLine(t, "K1", FeedEventTypeKernelAck, FeedKernelAgentID, "", time.Second, "k")+"\n"+
			tailEventLine(t, "P1", FeedEventTypePeerAck, "peer", "", time.Second, "p")+"\n"+
			tailEventLine(t, "S1", FeedEventTypeSteering, "tpm", "peer", time.Second, "live-1")+"\n",
	)
	got1 := waitEvent(t, events)
	assert.Equal(t, "S1", got1.EventID)
	assert.Equal(t, FeedEventTypeSteering, got1.EventType)

	// Write a partial line without newline, then finish it.
	fullLine := tailEventLine(t, "C1", FeedEventTypeChat, "peer", "tpm", time.Second, "split-line")
	mid := len(fullLine) / 2
	appendRawToFeed(t, feedPath, fullLine[:mid])
	appendRawToFeed(t, feedPath, fullLine[mid:]+"\n")
	got2 := waitEvent(t, events)
	assert.Equal(t, "C1", got2.EventID)
	assert.Equal(t, "split-line", got2.Message)

	// Truncate and rewrite file; follower should reopen cleanly from offset 0.
	require.NoError(t, fileutil.WriteFile(feedPath, []byte(tailEventLine(t, "ROT1", FeedEventTypeMeshStatus, "tpm", "", time.Second, "after-trunc")+"\n"), 0o644))
	got3 := waitEvent(t, events)
	assert.Equal(t, "ROT1", got3.EventID)

	cancel()
	select {
	case runErr := <-done:
		require.NoError(t, runErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for FollowEvents to exit on cancel")
	}
}

func TestFollowEvents_AckSuppressionFiltersAndIncludeAcks(t *testing.T) {
	root := setupTestFeedRoot(t)
	writeTailFeed(t, root,
		tailEventLine(t, "K1", FeedEventTypeKernelAck, FeedKernelAgentID, "", time.Minute, "k"),
		tailEventLine(t, "P1", FeedEventTypePeerAck, "peer", "", time.Minute, "p"),
		tailEventLine(t, "S1", FeedEventTypeSteering, "tpm", "peer", time.Minute, "s"),
	)

	t.Run("default suppresses acks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var got []string
		err := FollowEvents(ctx, root, FollowFilter{
			Now:     tailTestNow,
			OnReady: cancel,
		}, func(ev TailEvent) error {
			got = append(got, ev.EventID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"S1"}, got)
	})

	t.Run("include-acks emits acks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var got []string
		err := FollowEvents(ctx, root, FollowFilter{
			IncludeAcks: true,
			Now:         tailTestNow,
			OnReady:     cancel,
		}, func(ev TailEvent) error {
			got = append(got, ev.EventID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"K1", "P1", "S1"}, got)
	})

	t.Run("explicit event-type peer_ack includes peer_ack even without include-acks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var got []string
		err := FollowEvents(ctx, root, FollowFilter{
			EventTypes: []string{FeedEventTypePeerAck},
			Now:        tailTestNow,
			OnReady:    cancel,
		}, func(ev TailEvent) error {
			got = append(got, ev.EventID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"P1"}, got)
	})
}

func TestFollowEvents_CorruptOversizeAndValidationBoundaries(t *testing.T) {
	root := setupTestFeedRoot(t)
	huge := tailEventLine(t, "HUGE", FeedEventTypeChat, "a", "", time.Minute, strings.Repeat("x", MaxCorrespondenceLineSize+64))
	writeTailFeed(t, root,
		"{not json",
		huge,
		`{"event_id":"NO_TS","event_type":"chat","agent_id":"a","timestamp":"bad"}`,
		tailEventLine(t, "GOOD", FeedEventTypeChat, "a", "", time.Minute, "ok"),
	)

	ctx, cancel := context.WithCancel(context.Background())
	var got []string
	err := FollowEvents(ctx, root, FollowFilter{
		Now:     tailTestNow,
		OnReady: cancel,
	}, func(ev TailEvent) error {
		got = append(got, ev.EventID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"GOOD"}, got)

	// Invalid filters fail closed.
	err = FollowEvents(context.Background(), root, FollowFilter{EventTypes: []string{"bogus"}}, func(TailEvent) error { return nil })
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTailFilter)

	err = FollowEvents(context.Background(), root, FollowFilter{PollInterval: -time.Second}, func(TailEvent) error { return nil })
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTailFilter)

	// Emit callback error propagates immediately.
	sentinel := errors.New("broken pipe")
	err = FollowEvents(context.Background(), root, FollowFilter{Now: tailTestNow}, func(TailEvent) error {
		return sentinel
	})
	require.ErrorIs(t, err, sentinel)
}
