package feed

import (
	"bufio"
	"bytes"
	stdctx "context"
	"encoding/json"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type cliSpecFlag struct {
	Name string `yaml:"name"`
}

type cliCommandSpec struct {
	Name  string        `yaml:"name"`
	Flags []cliSpecFlag `yaml:"flags"`
}

func repoRootFromTestFile(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func readCLISpec(t *testing.T, relPath string) cliCommandSpec {
	t.Helper()
	raw, err := fileutil.ReadFile(filepath.Join(repoRootFromTestFile(t), relPath))
	require.NoError(t, err)
	var spec cliCommandSpec
	require.NoError(t, yaml.Unmarshal(raw, &spec))
	return spec
}

func feedJSONLPathForRoot(t *testing.T, root string) string {
	t.Helper()
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	return datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
}

func appendFeedLine(t *testing.T, feedPath string, rawLine string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(feedPath), paths.DirPerm755))
	f, err := fileutil.OpenFile(feedPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm644)
	require.NoError(t, err)
	_, err = f.WriteString(rawLine)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func marshalFeedEventLine(t *testing.T, id, typ, from, to, msg string) string {
	t.Helper()
	row := tailRow(id, typ, from, to, msg)
	row[agentfeed.JSONFieldTimestamp] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(row)
	require.NoError(t, err)
	return string(b) + "\n"
}

func startStreamingFeedCmd(
	t *testing.T,
	ctx stdctx.Context,
	projectRoot string,
	provider storage.ObjectStorageProvider,
	args ...string,
) (<-chan string, <-chan error, <-chan struct{}) {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() {
		_ = pr.Close()
		_ = pw.Close()
	})

	readyCh := make(chan struct{})
	runCtx := withFeedFollowReady(ctx, func() {
		select {
		case <-readyCh:
		default:
			close(readyCh)
		}
	})

	rootCmd := clitool.NewCommandBuilder("zqk").Build()
	if rootCmd.PersistentFlags().Lookup("format") == nil {
		rootCmd.PersistentFlags().String("format", "table", "Output format")
	}
	rootCmd.AddCommand(NewFeedCmd())
	rootCmd.SetArgs(append([]string{"feed"}, args...))

	var errBuf bytes.Buffer
	testCtx := setFeedCLIContext(t, rootCmd, projectRoot, provider, runCtx)
	testCtx = pkgctx.WithCommandOutputWriter(testCtx, pw)

	var propagate func(c *cobra.Command)
	propagate = func(c *cobra.Command) {
		c.SetContext(testCtx)
		c.SetOut(pw)
		c.SetErr(&errBuf)
		for _, child := range c.Commands() {
			propagate(child)
		}
	}
	propagate(rootCmd)

	linesCh := make(chan string, 64)
	doneCh := make(chan error, 1)

	goroutinelabels.NewGoroutine("feed_tail_follow_test_reader", "read streamed lines from test pipe").
		StartSimple(func() {
			defer close(linesCh)
			sc := bufio.NewScanner(pr)
			sc.Buffer(make([]byte, 0, 64*1024), agentfeed.MaxCorrespondenceLineSize)
			for sc.Scan() {
				linesCh <- sc.Text()
			}
		})

	goroutinelabels.NewGoroutine("feed_tail_follow_test_exec", "execute streaming feed CLI command").
		StartSimple(func() {
			err := rootCmd.ExecuteContext(testCtx)
			_ = pw.Close()
			doneCh <- err
		})

	return linesCh, doneCh, readyCh
}

func waitSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func waitStreamLine(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-ch:
		require.True(t, ok, "stream closed before expected line arrived")
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for streamed output line")
		return ""
	}
}

func waitDoneNoErr(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for command to exit on cancel")
	}
}

func TestFeedTailFollowAndDaemonlessWatch3168(t *testing.T) {
	t.Run("StaticFloor_FlagsAndSpecBuilderParity", func(t *testing.T) {
		cases := []struct {
			specPath  string
			cmd       *cobra.Command
			mustFlags []string
		}{
			{
				specPath:  ".zqk/cli/specs/feed/tail_command.yaml",
				cmd:       NewTailCmd(),
				mustFlags: []string{"follow", "include-acks", "limit", "since", "event-type", "agent-id", "to-agent-id"},
			},
			{
				specPath:  ".zqk/cli/specs/agent/feed/tail_command.yaml",
				cmd:       bldr_cli_cmd_v1.NewAgentFeedTailCommandBuilder(),
				mustFlags: []string{"follow", "include-acks", "limit", "since", "event-type", "agent-id", "to-agent-id"},
			},
			{
				specPath:  ".zqk/cli/specs/feed/watch_command.yaml",
				cmd:       NewWatchCmd(),
				mustFlags: []string{"no-daemon", "agent-id", "persona-ref", "auto-ack", "tcp"},
			},
			{
				specPath:  ".zqk/cli/specs/agent/feed/watch_command.yaml",
				cmd:       bldr_cli_cmd_v1.NewAgentFeedWatchCommandBuilder(),
				mustFlags: []string{"no-daemon", "agent-id", "persona-ref", "auto-ack", "tcp"},
			},
		}

		for _, tc := range cases {
			spec := readCLISpec(t, tc.specPath)
			specFlags := make(map[string]bool, len(spec.Flags))
			for _, f := range spec.Flags {
				specFlags[f.Name] = true
				assert.NotNil(t, tc.cmd.Flags().Lookup(f.Name), "%s flag --%s missing from built command", tc.specPath, f.Name)
			}
			for _, reqFlag := range tc.mustFlags {
				assert.True(t, specFlags[reqFlag], "%s missing required spec flag --%s", tc.specPath, reqFlag)
				assert.NotNil(t, tc.cmd.Flags().Lookup(reqFlag), "%s missing built flag --%s", tc.specPath, reqFlag)
			}
		}
	})

	t.Run("OperationalProof_TailFollowJSONLAndFilters", func(t *testing.T) {
		t.Run("missing_file_created_after_start_and_default_ack_suppression", func(t *testing.T) {
			root, provider := setupTailProject(t)
			feedPath := feedJSONLPathForRoot(t, root)

			ctx, cancel := stdctx.WithCancel(stdctx.Background())
			defer cancel()

			lines, done, ready := startStreamingFeedCmd(t, ctx, root, provider, "tail", "--follow", "-f", "jsonl")
			waitSignal(t, ready, "tail --follow ready")

			// Append acks (suppressed by default) followed by two real events.
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "ACK-K1", agentfeed.FeedEventTypeKernelAck, agentfeed.FeedKernelAgentID, "", "kernel ack"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "ACK-P1", agentfeed.FeedEventTypePeerAck, "peer-1", "tpm", "peer ack"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "LIVE-1", agentfeed.FeedEventTypeSteering, "tpm", "peer-1", "hello live 1"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "LIVE-2", agentfeed.FeedEventTypeChat, "peer-1", "tpm", "hello live 2"))

			var ev1, ev2 agentfeed.TailEvent
			require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines)), &ev1))
			require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines)), &ev2))
			assert.Equal(t, "LIVE-1", ev1.EventID)
			assert.Equal(t, agentfeed.FeedEventTypeSteering, ev1.EventType)
			assert.Equal(t, "tpm", ev1.AgentID)
			assert.Equal(t, "peer-1", ev1.ToAgentID)
			assert.Equal(t, "hello live 1", ev1.Message)
			assert.Equal(t, "LIVE-2", ev2.EventID)
			assert.Equal(t, agentfeed.FeedEventTypeChat, ev2.EventType)

			cancel()
			waitDoneNoErr(t, done)
		})

		t.Run("filtered_agent_to_agent_and_event_type", func(t *testing.T) {
			root, provider := setupTailProject(t)
			feedPath := feedJSONLPathForRoot(t, root)

			ctx, cancel := stdctx.WithCancel(stdctx.Background())
			defer cancel()

			lines, done, ready := startStreamingFeedCmd(
				t, ctx, root, provider,
				"tail", "--follow", "-f", "jsonl",
				"--agent-id", "tpm",
				"--to-agent-id", "peer-2",
				"--event-type", "steering",
			)
			waitSignal(t, ready, "filtered tail --follow ready")

			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "SKIP-TYPE", agentfeed.FeedEventTypeChat, "tpm", "peer-2", "wrong type"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "SKIP-TO", agentfeed.FeedEventTypeSteering, "tpm", "peer-1", "wrong recipient"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "SKIP-FROM", agentfeed.FeedEventTypeSteering, "other", "peer-2", "wrong sender"))
			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "MATCH-1", agentfeed.FeedEventTypeSteering, "tpm", "peer-2", "exact match"))

			var got agentfeed.TailEvent
			require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines)), &got))
			assert.Equal(t, "MATCH-1", got.EventID)

			cancel()
			waitDoneNoErr(t, done)
		})

		t.Run("include_acks_and_explicit_ack_event_type", func(t *testing.T) {
			root, provider := setupTailProject(t)
			feedPath := feedJSONLPathForRoot(t, root)

			ctx, cancel := stdctx.WithCancel(stdctx.Background())
			defer cancel()

			lines, done, ready := startStreamingFeedCmd(
				t, ctx, root, provider,
				"tail", "--follow", "--include-acks", "-f", "jsonl",
			)
			waitSignal(t, ready, "include-acks tail --follow ready")

			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "ACK-P2", agentfeed.FeedEventTypePeerAck, "peer-1", "tpm", "peer ack visible"))
			var got agentfeed.TailEvent
			require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines)), &got))
			assert.Equal(t, "ACK-P2", got.EventID)
			assert.Equal(t, agentfeed.FeedEventTypePeerAck, got.EventType)

			cancel()
			waitDoneNoErr(t, done)

			// Explicit --event-type peer_ack without --include-acks also streams peer_ack.
			ctx2, cancel2 := stdctx.WithCancel(stdctx.Background())
			defer cancel2()

			lines2, done2, ready2 := startStreamingFeedCmd(
				t, ctx2, root, provider,
				"tail", "--follow", "--event-type", "peer_ack", "-f", "jsonl",
			)
			waitSignal(t, ready2, "explicit peer_ack tail --follow ready")

			var backlogAck agentfeed.TailEvent
			require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines2)), &backlogAck))
			assert.Equal(t, "ACK-P2", backlogAck.EventID)

			cancel2()
			waitDoneNoErr(t, done2)
		})

		t.Run("human_readable_table_output", func(t *testing.T) {
			root, provider := setupTailProject(t)
			feedPath := feedJSONLPathForRoot(t, root)

			ctx, cancel := stdctx.WithCancel(stdctx.Background())
			defer cancel()

			lines, done, ready := startStreamingFeedCmd(t, ctx, root, provider, "tail", "--follow")
			waitSignal(t, ready, "human-readable tail --follow ready")

			appendFeedLine(t, feedPath, marshalFeedEventLine(t, "HUMAN-1", agentfeed.FeedEventTypeSteering, "tpm", "peer-1", "readable steer"))
			line := waitStreamLine(t, lines)
			assert.Contains(t, line, "[steering]")
			assert.Contains(t, line, "tpm -> peer-1")
			assert.Contains(t, line, "HUMAN-1")
			assert.Contains(t, line, "readable steer")

			cancel()
			waitDoneNoErr(t, done)
		})
	})

	t.Run("OperationalProof_WatchNoDaemonAutoAcksWithoutDaemon", func(t *testing.T) {
		root, provider := setupTailProject(t)
		feedPath := feedJSONLPathForRoot(t, root)
		const seatID = "worker-daemonless-01"
		const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"

		ctx, cancel := stdctx.WithCancel(stdctx.Background())
		defer cancel()

		// Deliberately point --tcp to an unreachable port to prove no daemon dial occurs.
		_, done, ready := startStreamingFeedCmd(
			t, ctx, root, provider,
			"watch", "--no-daemon",
			"--tcp", "127.0.0.1:1",
			"--agent-id", seatID,
			"--persona-ref", personaRef,
			"--auto-ack",
		)
		waitSignal(t, ready, "watch --no-daemon ready")

		// Append a directed steering event to the feed JSONL with no MCP daemon running.
		const targetEventID = "AFE-daemonless-steer-1"
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, targetEventID, agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "process this without daemon"))

		// Wait deterministically until daemonless watch processes and auto-acks the directed message.
		require.Eventually(t, func() bool {
			raw, err := fileutil.ReadFile(feedPath)
			if err != nil {
				return false
			}
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var ev map[string]any
				if json.Unmarshal([]byte(line), &ev) != nil {
					continue
				}
				if ev["event_type"] == agentfeed.FeedEventTypePeerAck &&
					ev[agentfeed.JSONFieldInReplyTo] == targetEventID &&
					ev[agentfeed.JSONFieldAgentID] == seatID {
					return true
				}
			}
			return false
		}, 5*time.Second, 25*time.Millisecond, "expected watch --no-daemon to auto-ack directed event")

		snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{AgentID: seatID, PersonaRef: personaRef}, 20)
		require.NoError(t, err)
		assert.Empty(t, snap.InboxUnacked, "directed message must be cleared from inbox after daemonless auto-ack")

		cancel()
		waitDoneNoErr(t, done)
	})

	t.Run("NegativeBoundary_CorruptOversizeAndFailClosedValidation", func(t *testing.T) {
		root, provider := setupTailProject(t)
		feedPath := feedJSONLPathForRoot(t, root)

		// Corrupt, oversize, and untimed lines never crash or stall follow mode.
		ctx, cancel := stdctx.WithCancel(stdctx.Background())
		defer cancel()

		lines, done, ready := startStreamingFeedCmd(t, ctx, root, provider, "tail", "--follow", "-f", "jsonl")
		waitSignal(t, ready, "negative boundary tail --follow ready")

		oversize := marshalFeedEventLine(t, "OVERSIZE-1", agentfeed.FeedEventTypeChat, "tpm", "peer", strings.Repeat("x", agentfeed.MaxCorrespondenceLineSize+64))
		appendFeedLine(t, feedPath, "{corrupt json\n")
		appendFeedLine(t, feedPath, oversize)
		appendFeedLine(t, feedPath, `{"event_id":"UNTIMED","event_type":"chat","agent_id":"tpm","timestamp":"not-a-timestamp"}`+"\n")
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, "VALID-AFTER-BAD", agentfeed.FeedEventTypeChat, "tpm", "peer", "survived bad lines"))

		var got agentfeed.TailEvent
		require.NoError(t, json.Unmarshal([]byte(waitStreamLine(t, lines)), &got))
		assert.Equal(t, "VALID-AFTER-BAD", got.EventID)

		cancel()
		waitDoneNoErr(t, done)

		// Invalid filters and unsupported follow formats fail closed immediately.
		invalidCases := []struct {
			name string
			args []string
			want string
		}{
			{"unsupported yaml in follow", []string{"tail", "--follow", "-f", "yaml"}, "not supported with --follow"},
			{"unsupported json in follow", []string{"tail", "--follow", "-f", "json"}, "not supported with --follow"},
			{"unknown event-type in follow", []string{"tail", "--follow", "--event-type", "bogus"}, "unknown event type"},
			{"negative limit in follow", []string{"tail", "--follow", "--limit", "-2"}, "out of range"},
			{"negative since in follow", []string{"tail", "--follow", "--since", "-5m"}, "since"},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := executeFeedCommand(t, root, provider, tc.args...)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.ErrorIs(t, err, agentfeed.ErrTailFilter)
			})
		}

		// watch --no-daemon without --agent-id fails closed.
		_, err := executeFeedCommand(t, root, provider, "watch", "--no-daemon")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--agent-id")
	})
}
