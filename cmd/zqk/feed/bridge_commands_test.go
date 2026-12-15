package feed

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
)

func withIsolatedBridgeEnv(t *testing.T, vals map[string]string) {
	t.Helper()
	prev := bridgeEnvProvider
	bridgeEnvProvider = mapEnv(vals)
	t.Cleanup(func() { bridgeEnvProvider = prev })
}

func TestBuildCommandDispatcherFromEnv(t *testing.T) {
	t.Parallel()

	// 1. Empty env -> disabled (nil, zero, nil).
	disp, summary, err := buildCommandDispatcherFromEnv("", mapEnv(map[string]string{}))
	if err != nil || disp != nil || summary.ApproverCount != 0 || summary.OperatorCount != 0 {
		t.Fatalf("empty env: disp=%v summary=%+v err=%v", disp, summary, err)
	}

	// 2. Configured approver + command allowlists (global + channel-scoped + duplicate dedup).
	disp, summary, err = buildCommandDispatcherFromEnv("", mapEnv(map[string]string{
		envBridgeApproverAllowlist: "slack:U_APPROVER, +15551234567, slack:U_APPROVER",
		envBridgeCommandAllowlist:  "slack:U_VIEWER, generic:bot_1",
	}))
	if err != nil {
		t.Fatalf("configured command env: %v", err)
	}
	if disp == nil || summary.ApproverCount != 2 || summary.OperatorCount != 2 {
		t.Fatalf("unexpected dispatcher/summary: disp=%v summary=%+v", disp, summary)
	}

	ctx := context.Background()

	// Read-only commands succeed for configured operator.
	for _, body := range []string{"/status", "/whats-next", "/help"} {
		res, dErr := disp.Dispatch(ctx, bridge.CommandRequest{
			Channel:  bridge.ChannelSlack,
			SenderID: "U_VIEWER",
			Body:     body,
			Verified: true,
		})
		if dErr != nil || res.Denied || strings.TrimSpace(res.ReplyText) == "" {
			t.Fatalf("command %s for U_VIEWER: res=%+v err=%v", body, res, dErr)
		}
	}

	// Privileged commands succeed for configured approver.
	for _, body := range []string{
		"/approve BLI-10 looks good",
		"/reject BLI-11 missing test",
		"/pause maintenance window",
		"/resume ready to continue",
	} {
		res, dErr := disp.Dispatch(ctx, bridge.CommandRequest{
			Channel:  bridge.ChannelSlack,
			SenderID: "U_APPROVER",
			Body:     body,
			Verified: true,
		})
		if dErr != nil || res.Denied || strings.TrimSpace(res.ReplyText) == "" {
			t.Fatalf("privileged command %s for U_APPROVER: res=%+v err=%v", body, res, dErr)
		}
	}

	// Privileged command denied fail-closed for read-only viewer.
	denyRes, denyErr := disp.Dispatch(ctx, bridge.CommandRequest{
		Channel:  bridge.ChannelSlack,
		SenderID: "U_VIEWER",
		Body:     "/approve BLI-99 nope",
		Verified: true,
	})
	if denyErr == nil || !denyRes.Denied || denyRes.DenialCode != bridge.DenialUnauthorized {
		t.Fatalf("expected unauthorized denial for U_VIEWER: res=%+v err=%v", denyRes, denyErr)
	}

	// 3. Empty approver allowlist + non-empty command allowlist -> fail-closed on privileged commands.
	dispNoApprovers, summaryNoApp, err := buildCommandDispatcherFromEnv("", mapEnv(map[string]string{
		envBridgeCommandAllowlist: "slack:U_VIEWER",
	}))
	if err != nil {
		t.Fatalf("command-only env: %v", err)
	}
	if dispNoApprovers == nil || summaryNoApp.ApproverCount != 0 || summaryNoApp.OperatorCount != 1 {
		t.Fatalf("unexpected command-only summary: %+v", summaryNoApp)
	}
	resFailClosed, fcErr := dispNoApprovers.Dispatch(ctx, bridge.CommandRequest{
		Channel:  bridge.ChannelSlack,
		SenderID: "U_VIEWER",
		Body:     "/pause",
		Verified: true,
	})
	if fcErr == nil || !resFailClosed.Denied || resFailClosed.DenialCode != bridge.DenialUnauthorized {
		t.Fatalf("expected fail-closed denial with empty approver list: res=%+v err=%v", resFailClosed, fcErr)
	}

	// 4. Wildcards and malformed channel entries fail closed.
	for _, bad := range []string{"*", "slack:*", "slack:"} {
		if _, _, err := buildCommandDispatcherFromEnv("", mapEnv(map[string]string{
			envBridgeApproverAllowlist: bad,
		})); err == nil {
			t.Fatalf("expected error for bad approver allowlist %q", bad)
		}
		if _, _, err := buildCommandDispatcherFromEnv("", mapEnv(map[string]string{
			envBridgeCommandAllowlist: bad,
		})); err == nil {
			t.Fatalf("expected error for bad command allowlist %q", bad)
		}
	}
}

func TestFeedBridgeCommandsCLI_JSONTableAndRedaction(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// Verify wiring on NewFeedCmd -> bridge -> commands.
	feedCmd := NewFeedCmd()
	found := false
	for _, c := range feedCmd.Commands() {
		if c.Name() == bridgeCmdName {
			for _, sc := range c.Commands() {
				if sc.Name() == bridgeCommandsCmdName {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("NewFeedCmd missing bridge commands subcommand")
	}

	// 1. Configured approvers: output shows count (2), never leaks raw sender IDs/tokens.
	const (
		secretApprover1 = "slack:U_SECRET_APPROVER_001"
		secretApprover2 = "+15559876543"
		secretOperator  = "generic:secret_op_token_999"
	)
	withIsolatedBridgeEnv(t, map[string]string{
		envBridgeApproverAllowlist: secretApprover1 + ", " + secretApprover2,
		envBridgeCommandAllowlist:  secretOperator,
	})

	out, err := executeFeedCommand(t, root, provider, "bridge", "commands", "-f", "json")
	if err != nil {
		t.Fatalf("bridge commands json err = %v (out=%s)", err, out)
	}
	for _, raw := range []string{"U_SECRET_APPROVER_001", "+15559876543", "secret_op_token_999"} {
		if strings.Contains(out, raw) {
			t.Fatalf("raw allowlist value %q leaked in bridge commands output: %s", raw, out)
		}
	}

	var parsed struct {
		Status                  string                    `json:"status"`
		CommandCount            int                       `json:"command_count"`
		ConfiguredApproverCount int                       `json:"configured_approver_count"`
		ConfiguredOperatorCount int                       `json:"configured_operator_count"`
		ApproverGateFailClosed  bool                      `json:"approver_gate_fail_closed"`
		CredentialsRedacted     bool                      `json:"credentials_redacted"`
		Commands                []bridgeCommandDescriptor `json:"commands"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal bridge commands JSON: %v (out=%s)", err, out)
	}
	if parsed.CommandCount != 7 || len(parsed.Commands) != 7 ||
		parsed.ConfiguredApproverCount != 2 || parsed.ConfiguredOperatorCount != 1 ||
		parsed.ApproverGateFailClosed || !parsed.CredentialsRedacted {
		t.Fatalf("unexpected bridge commands payload: %+v", parsed)
	}

	// Verify read-only vs approver classification.
	authByCmd := make(map[string]string, len(parsed.Commands))
	for _, c := range parsed.Commands {
		authByCmd[c.Command] = c.AuthLevel
	}
	if authByCmd["/status"] != bridgeAuthReadOnly ||
		authByCmd["/whats-next"] != bridgeAuthReadOnly ||
		authByCmd["/help"] != bridgeAuthReadOnly ||
		authByCmd["/approve"] != bridgeAuthApprover ||
		authByCmd["/reject"] != bridgeAuthApprover ||
		authByCmd["/pause"] != bridgeAuthApprover ||
		authByCmd["/resume"] != bridgeAuthApprover {
		t.Fatalf("unexpected command auth levels: %+v", authByCmd)
	}

	// 2. Table format renders cleanly.
	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "commands", "-f", "table")
	if err != nil {
		t.Fatalf("bridge commands table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}

	// 3. Empty env -> approver_gate_fail_closed=true and count=0.
	withIsolatedBridgeEnv(t, map[string]string{})
	emptyOut, err := executeFeedCommand(t, root, provider, "bridge", "commands", "-f", "json")
	if err != nil {
		t.Fatalf("bridge commands empty env err = %v", err)
	}
	var emptyParsed map[string]any
	if err := json.Unmarshal([]byte(emptyOut), &emptyParsed); err != nil {
		t.Fatalf("unmarshal empty env JSON: %v", err)
	}
	if emptyParsed["configured_approver_count"] != float64(0) || emptyParsed["approver_gate_fail_closed"] != true {
		t.Fatalf("expected fail-closed empty approver gate: %+v", emptyParsed)
	}

	// 4. Malformed wildcard env -> reports approver_config_error cleanly with count=0.
	withIsolatedBridgeEnv(t, map[string]string{
		envBridgeApproverAllowlist: "*",
	})
	errOut, err := executeFeedCommand(t, root, provider, "bridge", "commands", "-f", "json")
	if err != nil {
		t.Fatalf("bridge commands bad env err = %v", err)
	}
	var errParsed map[string]any
	if err := json.Unmarshal([]byte(errOut), &errParsed); err != nil {
		t.Fatalf("unmarshal bad env JSON: %v", err)
	}
	if errParsed["configured_approver_count"] != float64(0) || errParsed["approver_config_error"] == nil {
		t.Fatalf("expected approver_config_error on wildcard: %+v", errParsed)
	}
}
