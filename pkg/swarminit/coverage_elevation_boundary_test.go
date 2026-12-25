package swarminit

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

func TestDiscoverLSHTTP_BoundaryAndPortSelection(t *testing.T) {
	if got := DiscoverLSHTTP(context.Background(), "", 0); got != "" {
		t.Fatalf("pid=0: got %q, want empty", got)
	}
	if got := DiscoverLSHTTP(context.Background(), "", -1); got != "" {
		t.Fatalf("pid=-1: got %q, want empty", got)
	}
	// Passing nil context exercises the nil-context guard; pid<=0 exits immediately.
	//nolint:staticcheck // SA1012: intentionally testing nil context fallback branch
	if got := DiscoverLSHTTP(nil, "", 0); got != "" {
		t.Fatalf("nil ctx pid=0: got %q, want empty", got)
	}

	// Empty PATH forces LookPath("lsof") error fallback to /usr/sbin/lsof.
	t.Setenv("PATH", "")
	if got := DiscoverLSHTTP(context.Background(), "", 99999999); got != "" {
		t.Fatalf("missing lsof / impossible pid: got %q, want empty", got)
	}

	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	// lsof exits non-zero -> returns empty string.
	writeExecutableScript(t, binDir, "lsof", "exit 1")
	if got := DiscoverLSHTTP(context.Background(), "", 4242); got != "" {
		t.Fatalf("lsof exit 1: got %q, want empty", got)
	}

	// lsof outputs only non-loopback, short (<9 fields), and trailing-colon lines -> no ports extracted.
	writeExecutableScript(t, binDir, "lsof", `printf '%s\n' \
  'COMMAND PID USER FD TYPE DEVICE SIZE/OFF NODE NAME' \
  'agy 4242 user 3u IPv4 0x1 0t0 TCP *:9000 (LISTEN)' \
  'short 127.0.0.1:41000' \
  'agy 4242 user 4u IPv4 0x2 0t0 TCP 127.0.0.1: (LISTEN)' \
  'agy 4242 user 5u IPv4 0x3 0t0 TCP localhost: (LISTEN)'`)
	if got := DiscoverLSHTTP(context.Background(), "", 4242); got != "" {
		t.Fatalf("no valid loopback ports: got %q, want empty", got)
	}

	// lsof outputs duplicate loopback + localhost ports; empty agentapiBin returns last port.
	writeExecutableScript(t, binDir, "lsof", `printf '%s\n' \
  'COMMAND PID USER FD TYPE DEVICE SIZE/OFF NODE NAME' \
  'agy 4242 user 3u IPv4 0x1 0t0 TCP 127.0.0.1:41001 (LISTEN)' \
  'agy 4242 user 4u IPv4 0x2 0t0 TCP 127.0.0.1:41001 (LISTEN)' \
  'agy 4242 user 5u IPv4 0x3 0t0 TCP localhost:41002 (LISTEN)' \
  'agy 4242 user 6u IPv4 0x4 0t0 TCP 127.0.0.1:41003 (LISTEN)'`)
	if got := DiscoverLSHTTP(context.Background(), "   ", 4242); got != "127.0.0.1:41003" {
		t.Fatalf("empty agentapiBin: got %q, want 127.0.0.1:41003", got)
	}

	// agentapi probes ports: skips gRPC server preface & connection reset, picks JSON '{' response.
	agentAPIBin := writeExecutableScript(t, binDir, "fake-agentapi", `case "$ANTIGRAVITY_LS_ADDRESS" in
  127.0.0.1:41001)
    echo "error reading server preface" >&2
    exit 1
    ;;
  127.0.0.1:41002)
    echo "connection reset by peer"
    exit 1
    ;;
  127.0.0.1:41003)
    echo '{"conversation_id":"00000000-0000-0000-0000-000000000000"}'
    exit 0
    ;;
esac
exit 1`)
	if got := DiscoverLSHTTP(context.Background(), agentAPIBin, 4242); got != "127.0.0.1:41003" {
		t.Fatalf("probe JSON selection: got %q, want 127.0.0.1:41003", got)
	}

	// When no port returns JSON '{' (and none match skip errors), falls back to last discovered port.
	plainBin := writeExecutableScript(t, binDir, "fake-agentapi-plain", `echo "plain-ok"
exit 0`)
	if got := DiscoverLSHTTP(context.Background(), plainBin, 4242); got != "127.0.0.1:41003" {
		t.Fatalf("probe fallback last port: got %q, want 127.0.0.1:41003", got)
	}
}

func TestNewConversationProbe_DiscoversLSFromPID(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)

	writeExecutableScript(t, binDir, "lsof", `printf '%s\n' \
  'COMMAND PID USER FD TYPE DEVICE SIZE/OFF NODE NAME' \
  'agy 4343 user 3u IPv4 0x1 0t0 TCP 127.0.0.1:43001 (LISTEN)'`)
	agentAPIBin := writeExecutableScript(t, binDir, "fake-agentapi", `if [ "$ANTIGRAVITY_LS_ADDRESS" = "127.0.0.1:43001" ]; then
  echo '{"ok":true}'
  exit 0
fi
echo "trajectory not found" >&2
exit 1`)

	probe := NewConversationProbe(agentAPIBin, "")
	err := probe(context.Background(), "seat-1", agentfeed.PeerSeatRecord{
		PID:          4343,
		Conversation: "conv-discovered-1",
	})
	if err != nil {
		t.Fatalf("expected PID discovery probe to pass, got: %v", err)
	}
}

func TestExecSeatWorkers_AliveHeartbeatAndFailClosed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const seatLive = "seat-live-hb"
	const seatStale = "seat-stale-hb"

	if _, err := agentfeed.WriteSeatWorkerAlive(root, seatLive, "sess-1", time.Now().UTC()); err != nil {
		t.Fatalf("WriteSeatWorkerAlive: %v", err)
	}

	env := &Env{
		ProjectRoot: root,
		LoadSeats: func(string) (agentfeed.PeerSeatsFile, error) {
			return agentfeed.PeerSeatsFile{
				Seats: map[string]agentfeed.PeerSeatRecord{
					seatLive: {Wake: agentfeed.WakeMembraneAgentAPI},
				},
			}, nil
		},
	}
	res, err := execSeatWorkers(context.Background(), env, Stage{
		Pass: map[string]any{"heartbeat_required": true, "heartbeat_max_age": "5m"},
	})
	if err != nil || !res.OK {
		t.Fatalf("expected live seat heartbeat to pass, got res=%+v err=%v", res, err)
	}

	// Without installer and without heartbeat, fail closed when heartbeat_required defaults true.
	envStale := &Env{
		ProjectRoot: root,
		LoadSeats: func(string) (agentfeed.PeerSeatsFile, error) {
			return agentfeed.PeerSeatsFile{
				Seats: map[string]agentfeed.PeerSeatRecord{
					seatStale: {Wake: agentfeed.WakeMembraneMCP},
				},
			}, nil
		},
	}
	resStale, errStale := execSeatWorkers(context.Background(), envStale, Stage{})
	if errStale == nil || resStale.OK {
		t.Fatalf("expected stale heartbeat fail-closed error, got res=%+v err=%v", resStale, errStale)
	}
	if !strings.Contains(errStale.Error(), seatStale) {
		t.Fatalf("expected seat id %q in error, got %q", seatStale, errStale.Error())
	}
}

func TestExecCommsCheck_InvalidSeatsListFallback(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var steered []string
	env := &Env{
		ProjectRoot: root,
		LoadSeats: func(string) (agentfeed.PeerSeatsFile, error) {
			return agentfeed.PeerSeatsFile{
				Seats: map[string]agentfeed.PeerSeatRecord{
					"peer-agy": {Wake: agentfeed.WakeMembraneAgentAPI},
				},
			}, nil
		},
		Steer: func(_ context.Context, to, msg string, _ bool) (SteerOutcome, error) {
			steered = append(steered, to)
			return SteerOutcome{ToAgentID: to, EventID: "EV-1", AwaitID: "AW-1", Message: msg}, nil
		},
	}
	res, err := execCommsCheck(context.Background(), env, Stage{
		Config: map[string]any{"seats": "not-a-list"},
	})
	if err != nil || !res.OK {
		t.Fatalf("expected fallback to agentapi seats, got res=%+v err=%v", res, err)
	}
	if len(steered) != 1 || steered[0] != "peer-agy" {
		t.Fatalf("steered=%v, want [peer-agy]", steered)
	}
}

func TestExecOrchestratePlan_BoundaryErrorsAndPersonaLookup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Missing steer hook fails closed.
	envNoSteer := &Env{ProjectRoot: root, PlanID: "PRI-BOUNDARY-1"}
	if _, err := execOrchestratePlan(context.Background(), envNoSteer, Stage{
		Config: map[string]any{"to_agent_id": "seat-a"},
	}); err == nil || !strings.Contains(err.Error(), "steer hook required") {
		t.Fatalf("expected steer hook error, got %v", err)
	}

	// Missing to_agent_id (and persona_ref resolving empty) fails closed.
	envNoTarget := &Env{
		ProjectRoot: root,
		PlanID:      "PRI-BOUNDARY-1",
		Steer: func(context.Context, string, string, bool) (SteerOutcome, error) {
			return SteerOutcome{}, nil
		},
	}
	if _, err := execOrchestratePlan(context.Background(), envNoTarget, Stage{
		Config: map[string]any{"persona_ref": "PER-UNSEATED"},
	}); err == nil || !strings.Contains(err.Error(), "to_agent_id required") {
		t.Fatalf("expected to_agent_id required error, got %v", err)
	}

	// Steer hook error propagates.
	envSteerFail := &Env{
		ProjectRoot: root,
		PlanID:      "PRI-BOUNDARY-1",
		Steer: func(context.Context, string, string, bool) (SteerOutcome, error) {
			return SteerOutcome{}, errfmt.Errorf("steer failed")
		},
	}
	if _, err := execOrchestratePlan(context.Background(), envSteerFail, Stage{
		Config: map[string]any{"to_agent_id": "seat-a"},
	}); err == nil || !strings.Contains(err.Error(), "steer failed") {
		t.Fatalf("expected steer failure propagation, got %v", err)
	}
}

func TestRunAndWriteArtifact_ErrorAndHumanGateBoundaries(t *testing.T) {
	t.Parallel()

	// writeArtifact nil / blank root no-op.
	if err := writeArtifact(t.TempDir(), nil); err != nil {
		t.Fatalf("writeArtifact nil art: %v", err)
	}
	if err := writeArtifact("   ", &Artifact{RunID: "SWI-EMPTY"}); err != nil {
		t.Fatalf("writeArtifact empty root: %v", err)
	}

	// Blocked .zqk directory (regular file) causes writeArtifact, finalizeAndLogArtifact, and Run to hit mkdir error.
	blockedRoot := t.TempDir()
	blocker := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.WriteFile(blocker, []byte("file-blocks-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	artBlocked := Artifact{RunID: "SWI-BLOCKED", StartedAt: "2026-12-25T10:00:00Z"}
	if err := writeArtifact(blockedRoot, &artBlocked); err == nil {
		t.Fatal("expected writeArtifact error when .zqk is a regular file")
	}

	envBlocked := &Env{
		ProjectRoot: blockedRoot,
		DryRun:      true,
		GetObject: func(_ context.Context, id string) (map[string]any, error) {
			if id == "PIP-BLOCK" {
				return map[string]any{
					objects.FieldKeyID: "PIP-BLOCK",
					objects.FieldKeyStages: []any{
						map[string]any{objects.FieldKeyID: "cp", stageKeyExecutor: ExecutorControlPlane},
					},
				}, nil
			}
			return nil, errfmt.Errorf("not found: %s", id)
		},
	}
	finalizeAndLogArtifact(envBlocked, &artBlocked)
	if artBlocked.FinishedAt == "" {
		t.Fatal("expected finalizeAndLogArtifact to populate FinishedAt even on write failure")
	}
	if _, err := Run(context.Background(), Options{PipelineID: "PIP-BLOCK", Env: envBlocked}); err == nil {
		t.Fatal("expected Run to return writeArtifact error on blocked .zqk")
	}

	// Non-optional chat_bootstrap with AllowChat=false triggers handleStageSkip human_gate branch.
	gateRoot := t.TempDir()
	envGate := &Env{
		ProjectRoot: gateRoot,
		AllowChat:   false,
		GetObject: func(_ context.Context, id string) (map[string]any, error) {
			if id == "PIP-GATE" {
				return map[string]any{
					objects.FieldKeyID: "PIP-GATE",
					objects.FieldKeyStages: []any{
						map[string]any{
							objects.FieldKeyID: "chat",
							stageKeyExecutor:   ExecutorChatBootstrap,
							stageKeyOptional:   false,
						},
					},
				}, nil
			}
			return nil, errfmt.Errorf("not found: %s", id)
		},
	}
	artGate, err := Run(context.Background(), Options{PipelineID: "PIP-GATE", Env: envGate})
	if err != nil {
		t.Fatalf("expected human gate to return nil error, got %v", err)
	}
	if artGate.OK || artGate.HumanGate != "chat" {
		t.Fatalf("expected OK=false HumanGate=chat, got %+v", artGate)
	}
	if len(artGate.Stages) != 1 || artGate.Stages[0].Status != stageStatusGate {
		t.Fatalf("expected stage status %q, got %+v", stageStatusGate, artGate.Stages)
	}
}
