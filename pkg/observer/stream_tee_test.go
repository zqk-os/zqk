package observer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/featureflags"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func readStreamEventsFile(t *testing.T, eventsPath string) []StreamEvent {
	t.Helper()
	raw, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)

	var out []StreamEvent
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev StreamEvent
		require.NoError(t, json.Unmarshal(line, &ev))
		out = append(out, ev)
	}
	require.NoError(t, scanner.Err())
	return out
}

func TestStreamTee_DisabledByDefaultZeroAllocsAndNoDiskIO(t *testing.T) {
	t.Cleanup(CloseDefaultStreamTee)
	t.Setenv(streamObserverEnvKey, "")

	root := t.TempDir()
	require.False(t, IsStreamObserverEnabled(root))

	ev := StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:     StreamHookPreCommand,
			Vendor:   "generic",
			ToolName: "run_command",
			Decision: "allow",
		},
	}

	// Disabled StreamTee instance must allocate 0 bytes and do 0 I/O.
	disabledTee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		Enabled:     false,
	})
	allocs := testing.AllocsPerRun(50, func() {
		if disabledTee.Tee(ev) {
			t.Fatal("disabled StreamTee must return false")
		}
	})
	assert.Equal(t, float64(0), allocs, "disabled StreamTee.Tee must perform zero allocations")

	// Package-level TeeHookEvent with empty root or explicit env=0 must also allocate 0 bytes.
	allocsEmpty := testing.AllocsPerRun(50, func() {
		if TeeHookEvent("", ev) {
			t.Fatal("disabled TeeHookEvent must return false")
		}
	})
	assert.Equal(t, float64(0), allocsEmpty, "TeeHookEvent with empty root must perform zero allocations")

	t.Setenv(streamObserverEnvKey, "0")
	allocsEnvOff := testing.AllocsPerRun(50, func() {
		if TeeHookEvent(root, ev) {
			t.Fatal("explicitly disabled TeeHookEvent must return false")
		}
	})
	assert.Equal(t, float64(0), allocsEnvOff, "TeeHookEvent with ZQK_STREAM_OBSERVER=0 must perform zero allocations")

	// Verify zero disk I/O occurred under .zqk/streams/observer.
	assert.False(t, fileutil.Exists(paths.ObserverStreamDirPath(root)))
	assert.False(t, fileutil.Exists(paths.ObserverStreamEventsPath(root)))
}

func TestStreamTee_OptInViaEnvFeatureFlagAndConfig(t *testing.T) {
	t.Cleanup(CloseDefaultStreamTee)

	t.Run("env opt-in", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(streamObserverEnvKey, "1")
		require.True(t, IsStreamObserverEnabled(root))
		require.True(t, TeeHookEvent(root, StreamEvent{
			StreamEventCommon: StreamEventCommon{
				Hook:     StreamHookSessionStart,
				Vendor:   "claude_code",
				Decision: "allow",
			},
		}))
		FlushDefaultStreamTee(2 * time.Second)
		CloseDefaultStreamTee()

		eventsPath := paths.ObserverStreamEventsPath(root)
		events := readStreamEventsFile(t, eventsPath)
		require.Len(t, events, 1)
		assert.Equal(t, uint64(1), events[0].Seq)
		assert.Equal(t, StreamHookSessionStart, events[0].Hook)

		info, err := fileutil.Stat(eventsPath)
		require.NoError(t, err)
		assert.Equal(t, paths.FilePerm600, info.Mode().Perm())
	})

	t.Run("feature flag opt-in", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(streamObserverEnvKey, "")
		require.False(t, IsStreamObserverEnabled(root))

		ff := featureflags.NewFeatureFlags(root)
		require.NoError(t, ff.SetEnabled(featureflags.FlagStreamObserver, true))
		require.True(t, IsStreamObserverEnabled(root))

		require.True(t, TeeHookEvent(root, StreamEvent{
			StreamEventCommon: StreamEventCommon{
				Hook:     StreamHookPreEdit,
				Vendor:   "cursor",
				Decision: "allow",
			},
		}))
		FlushDefaultStreamTee(2 * time.Second)
		CloseDefaultStreamTee()

		events := readStreamEventsFile(t, paths.ObserverStreamEventsPath(root))
		require.Len(t, events, 1)
		assert.Equal(t, StreamHookPreEdit, events[0].Hook)

		// Env override "0" disables even when feature flag is enabled.
		t.Setenv(streamObserverEnvKey, "0")
		require.False(t, IsStreamObserverEnabled(root))
	})

	t.Run("config yaml opt-in", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(streamObserverEnvKey, "")
		cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkLocalConfigFileName)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("system:\n  stream_observer: true\n"), paths.FilePerm644))

		require.True(t, IsStreamObserverEnabled(root))
		require.True(t, TeeHookEvent(root, StreamEvent{
			StreamEventCommon: StreamEventCommon{
				Hook:     StreamHookContinuation,
				Vendor:   "antigravity",
				Decision: "continue",
			},
		}))
		FlushDefaultStreamTee(2 * time.Second)
		CloseDefaultStreamTee()

		events := readStreamEventsFile(t, paths.ObserverStreamEventsPath(root))
		require.Len(t, events, 1)
		assert.Equal(t, StreamHookContinuation, events[0].Hook)
	})
}

func TestStreamTee_RingOverflowDropsOldestNonBlocking(t *testing.T) {
	root := t.TempDir()
	eventsPath := paths.ObserverStreamEventsPath(root)

	enteredHook := make(chan struct{})
	releaseHook := make(chan struct{})
	var hookOnce sync.Once

	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		EventsPath:  eventsPath,
		Enabled:     true,
		BufferSize:  4,
	})
	tee.beforeWriteHook = func() {
		hookOnce.Do(func() {
			close(enteredHook)
			<-releaseHook
		})
	}
	defer func() { _ = tee.Close() }()

	// First event starts writer and blocks it inside beforeWriteHook.
	require.True(t, tee.Tee(StreamEvent{StreamEventCommon: StreamEventCommon{Hook: StreamHookPreCommand, Reason: "ev-1"}}))
	select {
	case <-enteredHook:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not enter beforeWriteHook in time")
	}

	// Push 10 more events into a 4-slot ring while writer is stalled.
	// None of these calls may block; oldest 6 (ev-2..ev-7) must be dropped.
	start := time.Now()
	for i := 2; i <= 11; i++ {
		require.True(t, tee.Tee(StreamEvent{
			StreamEventCommon: StreamEventCommon{
				Hook:   StreamHookPreCommand,
				Reason: fmt.Sprintf("ev-%d", i),
			},
		}))
	}
	assert.Less(t, time.Since(start), 200*time.Millisecond, "ring overflow must remain non-blocking")
	assert.Equal(t, uint64(6), tee.DroppedOldest())

	snapBefore := tee.Snapshot()
	assert.Equal(t, uint64(11), snapBefore.Enqueued)
	assert.Equal(t, uint64(6), snapBefore.DroppedOldest)
	assert.Equal(t, 4, snapBefore.Buffered)
	assert.Equal(t, 4, snapBefore.Capacity)

	close(releaseHook)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, tee.Flush(ctx))

	events := readStreamEventsFile(t, eventsPath)
	require.Len(t, events, 5)
	assert.Equal(t, "ev-1", events[0].Reason)
	assert.Equal(t, "ev-8", events[1].Reason)
	assert.Equal(t, "ev-9", events[2].Reason)
	assert.Equal(t, "ev-10", events[3].Reason)
	assert.Equal(t, "ev-11", events[4].Reason)
	for i := 1; i < len(events); i++ {
		assert.Greater(t, events[i].Seq, events[i-1].Seq, "seq must be strictly monotonic")
	}

	snapAfter := tee.Snapshot()
	assert.Equal(t, uint64(5), snapAfter.Written)
	assert.Equal(t, uint64(6), snapAfter.DroppedOldest)
	assert.Equal(t, 0, snapAfter.Buffered)
}

func TestStreamTee_RedactsSecretsBeforeDiskWrite(t *testing.T) {
	root := t.TempDir()
	eventsPath := paths.ObserverStreamEventsPath(root)

	awsKey := "AK" + "IA" + "1234567890ABCDEF"
	ghPat := "gh" + "p_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	slackTok := "xo" + "xb-123456789012-123456789012-abcdefghijklmnopqrstuvwx"
	slackWebhook := "https://" + "hooks.slack.com/services/T123/B456/789xyz"
	privKey := "-----BEGIN " + "RSA " + "PRI" + "VATE KEY-----"
	bearerSecret := "synthetic-bearer-token-4242"
	urlPass := "synthetic-url-password-99"
	cliPass := "synthetic-cli-password-55"
	querySecret := "synthetic-query-secret-88"
	kvSecret := "synthetic-env-secret-77"
	mapSecret := "synthetic-map-secret-66"

	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		EventsPath:  eventsPath,
		Enabled:     true,
	})
	require.True(t, tee.Tee(StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "claude_code",
			ToolName:    "Bash",
			Decision:    "allow",
			Reason:      "Authorization: Bearer " + bearerSecret + " webhook=" + slackWebhook,
			CommandLine: "GITHUB_TOKEN=" + kvSecret + " curl -u bob:" + cliPass + " https://bob:" + urlPass + "@api.example.com/v1?api_key=" + querySecret + " -H 'X-Token: " + ghPat + "'",
			TargetPath:  privKey,
			Metadata: map[string]any{
				"api_key": mapSecret,
				"author":  "alice",
				"notes": []any{
					slackTok,
					map[string]any{"password": mapSecret},
				},
			},
		},
		SessionID: "sess-safe-123",
		Cwd:       awsKey,
	}))
	require.NoError(t, tee.Close())

	rawBytes, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)
	raw := string(rawBytes)

	for _, secret := range []string{
		awsKey, ghPat, slackTok, slackWebhook, privKey,
		bearerSecret, urlPass, cliPass, querySecret, kvSecret, mapSecret,
	} {
		assert.NotContains(t, raw, secret, "secret leaked to disk")
	}
	assert.Contains(t, raw, secretpatterns.RedactedValue)
	assert.Contains(t, raw, "sess-safe-123")
	assert.Contains(t, raw, "alice")
}

func TestStreamTee_RetentionMaxEventsMaxAgeAndMonotonicSeqAcrossRestarts(t *testing.T) {
	root := t.TempDir()
	eventsPath := paths.ObserverStreamEventsPath(root)
	baseTime := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	tee1 := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		EventsPath:  eventsPath,
		Enabled:     true,
		MaxEvents:   4,
		MaxAge:      time.Hour,
		Now:         func() time.Time { return baseTime },
	})

	// Two expired events + 6 fresh events => expired and excess oldest events pruned to <= 4.
	require.True(t, tee1.Tee(StreamEvent{Timestamp: baseTime.Add(-3 * time.Hour), StreamEventCommon: StreamEventCommon{Hook: StreamHookPreCommand, Reason: "old-1"}}))
	require.True(t, tee1.Tee(StreamEvent{Timestamp: baseTime.Add(-2 * time.Hour), StreamEventCommon: StreamEventCommon{Hook: StreamHookPreCommand, Reason: "old-2"}}))
	for i := 1; i <= 6; i++ {
		require.True(t, tee1.Tee(StreamEvent{
			Timestamp: baseTime.Add(time.Duration(i) * time.Minute),
			StreamEventCommon: StreamEventCommon{
				Hook:   StreamHookPreCommand,
				Reason: fmt.Sprintf("fresh-%d", i),
			},
		}))
	}
	require.NoError(t, tee1.Close())

	events1 := readStreamEventsFile(t, eventsPath)
	require.Len(t, events1, 4)
	assert.Equal(t, "fresh-3", events1[0].Reason)
	assert.Equal(t, "fresh-6", events1[3].Reason)
	assert.Greater(t, tee1.Snapshot().PrunedEvents, uint64(0))

	info, err := fileutil.Stat(eventsPath)
	require.NoError(t, err)
	assert.Equal(t, paths.FilePerm600, info.Mode().Perm())

	// Second StreamTee instance continues monotonic seq from existing file.
	tee2 := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		EventsPath:  eventsPath,
		Enabled:     true,
		MaxEvents:   4,
		MaxAge:      time.Hour,
		Now:         func() time.Time { return baseTime.Add(10 * time.Minute) },
	})
	require.True(t, tee2.Tee(StreamEvent{
		Timestamp: baseTime.Add(10 * time.Minute),
		StreamEventCommon: StreamEventCommon{
			Hook:   StreamHookPreEdit,
			Reason: "fresh-7",
		},
	}))
	require.NoError(t, tee2.Close())

	events2 := readStreamEventsFile(t, eventsPath)
	require.Len(t, events2, 4)
	assert.Equal(t, "fresh-7", events2[3].Reason)
	assert.Greater(t, events2[3].Seq, events1[3].Seq)
}

func TestStreamTee_ConcurrentTeeFlushClose(t *testing.T) {
	root := t.TempDir()
	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		Enabled:     true,
		BufferSize:  16,
		MaxEvents:   50,
	})

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		worker := g
		goroutinelabels.NewGoroutine("stream-tee-test-worker", "concurrent tee stress worker").
			AsControlPlane().
			WithWaitGroup(&wg).
			StartSimple(func() {
				for i := 0; i < 20; i++ {
					tee.Tee(StreamEvent{
						StreamEventCommon: StreamEventCommon{
							Hook:   StreamHookPreCommand,
							Reason: fmt.Sprintf("w%d-%d", worker, i),
						},
					})
				}
			})
	}
	wg.Wait()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, tee.Flush(ctx))
	require.NoError(t, tee.Close())

	snap := tee.Snapshot()
	assert.Equal(t, uint64(80), snap.Enqueued)
	assert.Equal(t, uint64(80), snap.Written+snap.DroppedOldest)
	assert.Equal(t, uint64(0), snap.WriteErrors)
}
