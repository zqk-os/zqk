package steer

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vector"
)

type errSteerYAMLMarshaler struct{}

func (errSteerYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("synthetic yaml marshal error")
}

func TestCoverageElevation_WriteStructuredAndMetabolizerCorruptRegistry(t *testing.T) {
	root := t.TempDir()
	reg := vector.NewRegistry(root, events.GetDefaultBus())
	if err := fileutil.EnsureDir(filepath.Dir(reg.RegistryPath())); err != nil {
		t.Fatalf("ensure vector registry dir: %v", err)
	}
	if err := fileutil.WriteFile(reg.RegistryPath(), []byte("{corrupt-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt registry: %v", err)
	}

	// Corrupt vector registry falls back cleanly to a fresh registry without error.
	if m := newSteerMetabolizer(root, true); m == nil {
		t.Fatal("expected non-nil metabolizer on corrupt vector registry")
	}

	cmd := &cobra.Command{Use: "steer"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	if handled, err := writeSteerStructured(cmd, "json", make(chan int)); !handled || err == nil {
		t.Fatalf("expected json marshal error, got handled=%v err=%v", handled, err)
	}
	if handled, err := writeSteerStructured(cmd, "yaml", errSteerYAMLMarshaler{}); !handled || err == nil {
		t.Fatalf("expected yaml marshal error, got handled=%v err=%v", handled, err)
	}
}

type steerFlagSpec struct {
	name string
	kind string
}

func newSteerFlagTestCmd(use, omit string, specs []steerFlagSpec) *cobra.Command {
	cmd := &cobra.Command{Use: use}
	for _, sp := range specs {
		if sp.name == omit {
			continue
		}
		switch sp.kind {
		case "bool":
			cmd.Flags().Bool(sp.name, false, "")
		case "int":
			cmd.Flags().Int(sp.name, 10, "")
		case "duration":
			cmd.Flags().Duration(sp.name, 0, "")
		default:
			cmd.Flags().String(sp.name, "", "")
		}
	}
	return cmd
}

func TestCoverageElevation_SteerFlagParseAndDefaultAgentBoundaries(t *testing.T) {
	t.Parallel()

	specs := []steerFlagSpec{
		{"dry-run", "bool"},
		{"format", "string"},
		{"agent-id", "string"},
		{"to-agent-id", "string"},
		{"no-wake", "bool"},
		{"message", "string"},
	}

	for _, sp := range specs {
		t.Run("missing_"+sp.name, func(t *testing.T) {
			_, err := parseSteerOptions(newSteerFlagTestCmd("steer", sp.name, specs), nil)
			if err == nil || !strings.Contains(err.Error(), "reading --"+sp.name+" flag") {
				t.Fatalf("expected flag error for --%s, got %v", sp.name, err)
			}
		})
	}

	// Blank --agent-id defaults to "human".
	cmdBlankAgent := newSteerFlagTestCmd("steer", "", specs)
	if err := cmdBlankAgent.Flags().Set("agent-id", "   "); err != nil {
		t.Fatalf("set agent-id: %v", err)
	}
	opts, err := parseSteerOptions(cmdBlankAgent, []string{"boost speed"})
	if err != nil {
		t.Fatalf("parseSteerOptions with blank agent-id failed: %v", err)
	}
	if opts.agentID != "human" {
		t.Fatalf("expected default agentID=human, got %q", opts.agentID)
	}

	// Bare commands fail closed on missing flags in reset/status.
	if err := runSteerReset(&cobra.Command{Use: "reset"}, nil); err == nil || !strings.Contains(err.Error(), "reading --format flag") {
		t.Fatalf("expected reset --format flag error, got %v", err)
	}
	if err := runSteerStatus(&cobra.Command{Use: "status"}, nil); err == nil || !strings.Contains(err.Error(), "reading --format flag") {
		t.Fatalf("expected status --format flag error, got %v", err)
	}
}

func TestCoverageElevation_HistoryFlagParseAndStatusRenderBoundaries(t *testing.T) {
	t.Parallel()

	specs := []steerFlagSpec{
		{"limit", "int"},
		{"since", "duration"},
		{"agent-id", "string"},
		{"to-agent-id", "string"},
		{"format", "string"},
	}

	for _, sp := range specs {
		t.Run("history_missing_"+sp.name, func(t *testing.T) {
			_, err := parseSteerHistoryOptions(newSteerFlagTestCmd("history", sp.name, specs))
			if err == nil || !strings.Contains(err.Error(), "reading --"+sp.name+" flag") {
				t.Fatalf("expected history flag error for --%s, got %v", sp.name, err)
			}
		})
	}

	// renderSteerStatusText with LastIntent populated and LastAppliedAt == nil.
	cmd := &cobra.Command{Use: "status"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	renderSteerStatusText(cmd, SteerStatusReport{
		LastIntent:   "focus reliability",
		AuditLogPath: "/tmp/audit.jsonl",
	})
	if !strings.Contains(buf.String(), `Last Intent: "focus reliability"`) {
		t.Fatalf("expected Last Intent without timestamp, got:\n%s", buf.String())
	}
}

func TestCoverageElevation_DryRunLiveAndResetFilesystemErrorPaths(t *testing.T) {
	// 1. Corrupt agent_chat_channel.json triggers buildFeedRoutePreview error in dry-run and live paths.
	corruptRoot := newSteerObsTestRoot(t)
	cfgPath := datacell.AgentChatChannelConfigPath(corruptRoot)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure agent-runtime dir: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("{bad-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt chat channel config: %v", err)
	}

	if _, err := execSteerCmdErr("--dry-run", "prioritize security"); err == nil || !strings.Contains(err.Error(), "reading agent chat channel config") {
		t.Fatalf("expected dry-run config read error, got %v", err)
	}
	if _, err := execSteerCmdErr("prioritize security"); err == nil || !strings.Contains(err.Error(), "reading agent chat channel config") {
		t.Fatalf("expected live config read error, got %v", err)
	}

	// 2. File blocker at .zqk/steer triggers Metabolize and Reset errors cross-OS (ENOTDIR).
	blockedRoot := newSteerObsTestRoot(t)
	steerParent := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(steerParent); err != nil {
		t.Fatalf("ensure .zqk dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(steerParent, "steer"), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write .zqk/steer blocker: %v", err)
	}
	if _, err := execSteerCmdErr("prioritize security"); err == nil || !strings.Contains(err.Error(), "applying steering") {
		t.Fatalf("expected metabolize error on .zqk/steer blocker, got %v", err)
	}
	if _, err := execSteerCmdErr("reset"); err == nil || !strings.Contains(err.Error(), "resetting steering offsets") {
		t.Fatalf("expected reset error on .zqk/steer blocker, got %v", err)
	}

	// 3. Directory at audit log path triggers executeFeedSteerAndWake error during live run.
	auditDirRoot := newSteerObsTestRoot(t)
	if err := fileutil.EnsureDir(steerpkg.AuditLogPath(auditDirRoot)); err != nil {
		t.Fatalf("mkdir audit log path blocker: %v", err)
	}
	if _, err := execSteerCmdErr("prioritize security"); err == nil {
		t.Fatal("expected executeFeedSteerAndWake audit write error when audit log path is a directory")
	}
}

func TestCoverageElevation_StatusHistoryAndFeedRouteErrorPaths(t *testing.T) {
	// 1. Corrupt state.json triggers buildSteerStatusReport + runSteerStatus error.
	badStateRoot := newSteerObsTestRoot(t)
	statePath := filepath.Join(badStateRoot, paths.ProjectDataDir, "steer", "state.json")
	if err := fileutil.EnsureDir(filepath.Dir(statePath)); err != nil {
		t.Fatalf("ensure steer dir: %v", err)
	}
	if err := fileutil.WriteFile(statePath, []byte("{invalid-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt state.json: %v", err)
	}
	if _, err := execSteerCmdErr("status"); err == nil || !strings.Contains(err.Error(), "loading steering state") {
		t.Fatalf("expected status load state error, got %v", err)
	}

	// 2. Directory at audit log path triggers status and history ReadAuditReceipts errors.
	badAuditRoot := newSteerObsTestRoot(t)
	if err := fileutil.EnsureDir(steerpkg.AuditLogPath(badAuditRoot)); err != nil {
		t.Fatalf("mkdir audit log blocker: %v", err)
	}
	if _, err := execSteerCmdErr("status"); err == nil || !strings.Contains(err.Error(), "reading steering audit receipts") {
		t.Fatalf("expected status audit receipts error, got %v", err)
	}
	if _, err := execSteerCmdErr("history"); err == nil || !strings.Contains(err.Error(), "reading steering audit receipts") {
		t.Fatalf("expected history audit receipts error, got %v", err)
	}

	// 3. executeFeedSteerAndWake direct error branches: disabled feed + directed target, and RouteToFeed error.
	_, _, err := executeFeedSteerAndWake(
		context.Background(),
		badAuditRoot,
		steerOptions{intentText: "harden tests", agentID: "seat-tpm", toAgentID: "seat-worker-1"},
		steerpkg.SteeringIntent{RawText: "harden tests"},
		SteerFeedRoute{FeedEnabled: false, DeliveryMode: datacell.DeliveryModeOff},
	)
	if err == nil || !strings.Contains(err.Error(), "agent chat feed is disabled") {
		t.Fatalf("expected disabled feed directed error, got %v", err)
	}

	enabledRoot, eventsPath := setupSteerFeedRoot(t, "feed-err-001")
	if err := fileutil.EnsureDir(eventsPath); err != nil {
		t.Fatalf("mkdir events path blocker: %v", err)
	}
	_, _, err = executeFeedSteerAndWake(
		context.Background(),
		enabledRoot,
		steerOptions{intentText: "harden tests", agentID: "seat-tpm", toAgentID: "seat-worker-1"},
		steerpkg.SteeringIntent{RawText: "harden tests"},
		SteerFeedRoute{FeedEnabled: true, DeliveryMode: datacell.DeliveryModeNotify},
	)
	if err == nil {
		t.Fatal("expected RouteToFeed error when feed events JSONL path is a directory")
	}
}
