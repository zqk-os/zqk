package feed

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunSubscriberLoop_ExitsPromptlyOnContextCancel(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	// Accept a connection and keep it open without sending anything to simulate an idle server.
	serverDone := make(chan struct{})
	defer close(serverDone)
	goroutinelabels.NewGoroutine("test_feed_watch_server", "hold open TCP connection for cancel test").
		StartSimple(func() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			defer conn.Close()
			<-serverDone
		})

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	runSubscriberLoop(ctx, logging.GetLoggerFromProfile(""), ln.Addr().String(), t.TempDir(), "agent-1", "", false)
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 2*time.Second, "runSubscriberLoop must unblock promptly when ctx is canceled")
}

func TestReadBridgePayload_RejectsOversizedAndNulBytePaths(t *testing.T) {
	t.Parallel()

	// NUL byte in path rejected
	_, err := readBridgePayload("bad\x00.json", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NUL byte")

	// Oversized file rejected cleanly
	bigPath := filepath.Join(t.TempDir(), "big.json")
	bigData := make([]byte, maxBridgePayloadBytes+10)
	require.NoError(t, fileutil.WriteFileAtomic(bigPath, bigData, paths.FilePerm600))
	_, err = readBridgePayload(bigPath, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum size")

	// Oversized inline rejected cleanly
	_, err = readBridgePayload("", strings.Repeat("a", maxBridgePayloadBytes+1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum size")

	// Valid small payload succeeds
	got, err := readBridgePayload("", `{"ok":true}`)
	require.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, string(got))
}
