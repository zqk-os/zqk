package feed_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/feed"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSecurityBatchB_FeedServeTokenFileAndDeprecation(t *testing.T) {
	dir := t.TempDir()
	goodFile := filepath.Join(dir, "token.0600")
	require.NoError(t, fileutil.WriteFile(goodFile, []byte("secret-file-token\n"), 0o600))

	badPermFile := filepath.Join(dir, "token.0644")
	require.NoError(t, fileutil.WriteFile(badPermFile, []byte("secret-file-token\n"), 0o644))

	symlinkFile := filepath.Join(dir, "token.link")
	require.NoError(t, os.Symlink(goodFile, symlinkFile))

	root := setupFeedAuthCLIProject(t, "serve_token_test", "AGF-serve-tok")
	humanCtx := pkgctx.WithSecurityContext(t.Context(), pkgctx.NewSecurityContext(pkgctx.FounderAccountID, []string{"operator"}, []string{"read:*", "write:*"}))

	// 1. Overly permissive --token-file (0644) rejected.
	_, err := executeFeedCmd(humanCtx, root, feed.NewServeCmd(), "--token-file", badPermFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overly permissive")
	assert.NotContains(t, err.Error(), "secret-file-token")

	// 2. Symlink --token-file rejected.
	_, err = executeFeedCmd(humanCtx, root, feed.NewServeCmd(), "--token-file", symlinkFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")

	// 3. Both --token and --token-file rejected without echoing token.
	_, err = executeFeedCmd(humanCtx, root, feed.NewServeCmd(), "--token", "raw-tok-123", "--token-file", goodFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most one")
	assert.NotContains(t, err.Error(), "raw-tok-123")

	// 4. --token emits deprecation warning without echoing raw token.
	cmd := feed.NewServeCmd()
	out, err := executeFeedCmd(humanCtx, root, cmd, "--token", "raw-argv-secret", "--listen", "invalid:port:bad")
	require.Error(t, err)
	assert.Contains(t, out, "deprecated")
	assert.NotContains(t, out, "raw-argv-secret")
	_ = bytes.Buffer{}
}

func TestSecurityBatchB_FeedSteerHumanSpoofingBlocked(t *testing.T) {
	projectRoot := setupFeedAuthCLIProject(t, "steer_spoof_test", "AGF-steer-spoof")
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(projectRoot)
	before := countFeedLines(t, eventsPath)

	// 1. Agent seat omitting --agent-id must fail closed (never default to human).
	workerCtx := newFeedAuthWorkerContext("ACC-AGENT-WORKER-A")
	_, err := executeFeedCmd(workerCtx, projectRoot, feed.NewSteerCmd(), "--no-wake", "--message", "stealth steer")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--agent-id is required")

	// 2. Privileged agent/orchestrator omitting --agent-id or passing --agent-id human must fail closed.
	orchCtx := pkgctx.WithSecurityContext(t.Context(), pkgctx.NewSecurityContext(
		"ACC-AGENT-ORCH-1",
		[]string{"agent-cap-orchestrator"},
		[]string{"read:*", "write:priority_plan", "agent:orchestrate"},
	))
	_, err = executeFeedCmd(orchCtx, projectRoot, feed.NewSteerCmd(), "--no-wake", "--message", "orch stealth")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--agent-id is required")

	_, err = executeFeedCmd(orchCtx, projectRoot, feed.NewSteerCmd(), "--no-wake", "--agent-id", "human", "--message", "orch spoof human")
	require.Error(t, err)
	assert.ErrorIs(t, err, agentfeed.ErrFeedSeatUnauthorized)

	assert.Equal(t, before, countFeedLines(t, eventsPath), "spoofed steer attempts must not append events")

	// 3. Authenticated human operator without --agent-id succeeds and stamps human.
	t.Setenv("ZQK_AGENT_SEAT", "")
	humanCtx := pkgctx.WithSecurityContext(t.Context(), pkgctx.NewSecurityContext(
		"ACC-DEFAULT-OPERATOR",
		[]string{"operator"},
		[]string{"read:*", "write:*"},
	))
	out, err := executeFeedCmd(humanCtx, projectRoot, feed.NewSteerCmd(), "--no-wake", "--message", "operator steer", "-f", "json")
	require.NoError(t, err)
	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.Equal(t, "success", res["status"])
	rawEvents, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)
	assert.Contains(t, string(rawEvents), `"agent_id":"human"`)
}

func TestSecurityBatchB_BridgeIngestAuthAndUntrustedTagging(t *testing.T) {
	projectRoot := setupFeedAuthCLIProject(t, "bridge_ingest_auth", "AGF-bridge-auth")
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(projectRoot)
	humanCtx := pkgctx.WithSecurityContext(t.Context(), pkgctx.NewSecurityContext(
		"ACC-DEFAULT-OPERATOR",
		[]string{"operator"},
		[]string{"read:*", "write:*"},
	))

	payload := `{"channel":"generic","text":"deploy hotfix","from_user":"alice"}`

	// 1. Unauthenticated bridge-ingest without secret or --allow-unverified fails closed.
	before := countFeedLines(t, eventsPath)
	_, err := executeFeedCmd(humanCtx, projectRoot, feed.NewBridgeIngestCmd(), "--channel", "generic", "--payload", payload, "--no-wake")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bridge HMAC security not configured")
	assert.Equal(t, before, countFeedLines(t, eventsPath))

	// 2. Explicit --allow-unverified records untrusted event_type (not steering) and untrusted metadata.
	out, err := executeFeedCmd(humanCtx, projectRoot, feed.NewBridgeIngestCmd(), "--channel", "generic", "--payload", payload, "--allow-unverified", "--no-wake", "-f", "json")
	require.NoError(t, err)
	var unverifiedRes map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &unverifiedRes), out)
	assert.Equal(t, false, unverifiedRes["bridge_verified"])

	rawLog, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)
	assert.Contains(t, string(rawLog), `"event_type":"bridge_unverified"`)
	assert.Contains(t, string(rawLog), `"bridge_verified":false`)

	// 3. With configured HMAC secret + allowlist, bad signature fails closed and valid signature records steering.
	secret := "bridge-hmac-secret-123"
	t.Setenv("ZQK_BRIDGE_GENERIC_SIGNING_SECRET", secret)
	t.Setenv("ZQK_BRIDGE_ALLOWLIST", "generic:alice=ACC-EXT-ALICE")

	_, err = executeFeedCmd(humanCtx, projectRoot, feed.NewBridgeIngestCmd(),
		"--channel", "generic",
		"--payload", payload,
		"--signature", "sha256=deadbeef",
		"--timestamp", strconv.FormatInt(time.Now().Unix(), 10),
		"--no-wake",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "feed bridge-ingest auth")

	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, err = fmt.Fprintf(mac, "%s.%s", ts, payload)
	require.NoError(t, err)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	verOut, err := executeFeedCmd(humanCtx, projectRoot, feed.NewBridgeIngestCmd(),
		"--channel", "generic",
		"--payload", payload,
		"--signature", sig,
		"--timestamp", ts,
		"--no-wake",
		"-f", "json",
	)
	require.NoError(t, err)
	var verRes map[string]any
	require.NoError(t, json.Unmarshal([]byte(verOut), &verRes), verOut)
	assert.Equal(t, true, verRes["bridge_verified"])

	rawLogAfter, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(rawLogAfter)), "\n")
	require.GreaterOrEqual(t, len(lines), 2)
	steeringRow := lines[len(lines)-2]
	assert.Contains(t, steeringRow, `"event_type":"steering"`)
	assert.Contains(t, steeringRow, `"bridge_verified":true`)
	assert.Contains(t, steeringRow, `"sender":"ACC-EXT-ALICE"`)
	_ = paths.ProjectDataDir
}
