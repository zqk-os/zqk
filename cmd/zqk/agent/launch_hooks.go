package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
)

// launchHookVendor selects the vendor-neutral output shape of the shared hook handlers.
const launchHookVendor = vendorregistry.VendorGeneric

const (
	launchHostToolShell = "Bash"
	launchHostToolWrite = "Write"
)

// launchHooks runs the same pre-command, pre-edit, session-start, pre-subagent and
// stop/CAP continuation handlers that Claude Code, Cursor and Grok Build invoke, but
// in-process around the launched model's tool loop.
type launchHooks struct {
	sec              *pkgctx.SecurityContext
	sp               storage.ObjectStorageProvider
	projectRoot      string
	workDir          string
	sessionID        string
	seatID           string
	personaRef       string
	maxContinuations int
}

type launchToolScreen struct {
	call   llm.ToolCall
	hook   string
	denied string
	note   string
}

// launchHostTool maps an MCP tool to the host tool name and input key the shared
// hooks understand; tools that neither run shell commands nor write files map to "".
func launchHostTool(name string) (hostTool, argKey, inputKey string) {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(n, swarm.ExecuteBashToolSuffix):
		return launchHostToolShell, "command", "command"
	case swarm.IsMutationEvidenceTool(n):
		return launchHostToolWrite, objects.FieldKeyPath, "file_path"
	}
	return "", "", ""
}

// invokeLaunchHook feeds payload to a hook handler and decodes its JSON decision
// into target. An empty decision leaves target untouched.
func invokeLaunchHook(run func(in io.Reader, out io.Writer) error, payload any, target any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := run(bytes.NewReader(raw), &out); err != nil {
		return err
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil
	}
	return json.Unmarshal(out.Bytes(), target)
}

// screen applies pre-command (block, search rewrite, steering) to shell calls and
// pre-edit (protected paths, credentials) to shell and write calls. Anything the
// hooks cannot evaluate is denied.
func (h *launchHooks) screen(ctx context.Context, call llm.ToolCall) launchToolScreen {
	res := launchToolScreen{call: call}
	hostTool, argKey, inputKey := launchHostTool(call.Name)
	if hostTool == "" {
		return res
	}
	args := map[string]any{}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		res.hook, res.denied = "pre-tool", "malformed tool arguments (fail-closed)"
		return res
	}
	input := claudeCodeHookInput{
		SessionID:     h.sessionID,
		HookEventName: "PreToolUse",
		ToolName:      hostTool,
		ToolInput:     map[string]any{inputKey: objects.GetString(args, argKey)},
		Cwd:           h.workDir,
		AgentID:       h.seatID,
	}
	if hostTool == launchHostToolShell && !h.screenCommand(ctx, &res, args, input) {
		return res
	}
	var edit claudeCodePreEditDenyOutput
	err := invokeLaunchHook(func(in io.Reader, out io.Writer) error {
		return runPreEditHookWithDeps(h.projectRoot, launchHookVendor, in, out)
	}, input, &edit)
	switch {
	case err != nil:
		res.hook, res.denied = "pre-edit", "hook evaluation failed: "+err.Error()+" (fail-closed)"
	case edit.HookSpecificOutput.PermissionDecision == "deny":
		res.hook, res.denied = "pre-edit", edit.HookSpecificOutput.PermissionDecisionReason
	}
	return res
}

// screenCommand runs pre-command and applies its rewrite; it reports false when the call is denied.
func (h *launchHooks) screenCommand(ctx context.Context, res *launchToolScreen, args map[string]any, input claudeCodeHookInput) bool {
	var decision preCommandHookOutput
	err := invokeLaunchHook(func(in io.Reader, out io.Writer) error {
		return runPreCommandHookWithDeps(ctx, h.sec, h.sp, h.projectRoot, launchHookVendor, in, out)
	}, input, &decision)
	switch {
	case err != nil:
		res.hook, res.denied = "pre-command", "hook evaluation failed: "+err.Error()+" (fail-closed)"
		return false
	case decision.Decision == "block":
		res.hook, res.denied = "pre-command", decision.Reason
		return false
	}
	if rewritten := strings.TrimSpace(objects.GetString(decision.Overwrite, "CommandLine")); rewritten != "" {
		args["command"] = rewritten
		input.ToolInput["command"] = rewritten
		raw, marshalErr := json.Marshal(args)
		if marshalErr != nil {
			res.hook, res.denied = "pre-command", "cannot apply command rewrite (fail-closed)"
			return false
		}
		res.call.Arguments = string(raw)
	}
	if reason := strings.TrimSpace(decision.Reason); reason != "" {
		res.note = brand.ExecutableName() + " pre-command hook: " + reason
	}
	return true
}

// continuationVerifier is the stop/CAP hook: when the model stops calling tools the
// continuation handler decides, within its per-seat budget, whether to keep going.
func (h *launchHooks) continuationVerifier() swarm.CompletionVerifier {
	return func(ctx context.Context, _ []swarm.ToolCallRecord) (string, error) {
		var decision continuationHookOutput
		err := invokeLaunchHook(func(in io.Reader, out io.Writer) error {
			return runContinuationHookWithOptions(ctx, h.sec, h.sp, continuationHookOptions{
				ProjectRoot:      h.projectRoot,
				Vendor:           launchHookVendor,
				MarkerPath:       filepath.Join(h.projectRoot, paths.ProjectDataDir, paths.StateDir, defaultMarkerFilename),
				AgentID:          h.seatID,
				PersonaRef:       h.personaRef,
				MaxContinuations: h.maxContinuations,
			}, in, out)
		}, continuationHookInput{HookEventName: "Stop", SessionID: h.sessionID}, &decision)
		if err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
				Warn("agent launch continuation hook failed; letting the run stop").WithError(err).Log()
			return "", nil
		}
		if decision.Decision != decisionContinue {
			return "", nil
		}
		if reason := strings.TrimSpace(decision.Reason); reason != "" {
			return reason, nil
		}
		return "The kernel still has work for this seat: pick up the next in-progress item and keep going.", nil
	}
}

// sessionStartContext is the session-start hook brief, used as standing system context.
func (h *launchHooks) sessionStartContext(ctx context.Context) string {
	var out bytes.Buffer
	if err := runSessionStartHookWithDeps(ctx, h.sec, h.sp, h.projectRoot, launchHookVendor, strings.NewReader(""), &out); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("agent launch session-start hook failed").WithError(err).Log()
		return ""
	}
	return out.String()
}

// launchGuardedExecutor screens every tool call through launchHooks. A denial is
// returned as a tool error, so the model sees the reason and the engine's
// ToolDenialGuard stops the run after repeated denials.
type launchGuardedExecutor struct {
	inner   swarm.Executor
	hooks   *launchHooks
	denials atomic.Int64
}

func (g *launchGuardedExecutor) GetTools(ctx context.Context) ([]llm.ToolDefinition, error) {
	return g.inner.GetTools(ctx)
}

func (g *launchGuardedExecutor) Close() error { return g.inner.Close() }

func (g *launchGuardedExecutor) ExecuteToolCall(ctx context.Context, call llm.ToolCall) (string, error) {
	screened := g.hooks.screen(ctx, call)
	if screened.denied != "" {
		g.denials.Add(1)
		return "", errfmt.Errorf("ALLOWLIST DENY by the %s %s hook: %s", brand.ExecutableName(), screened.hook, screened.denied)
	}
	out, err := g.inner.ExecuteToolCall(ctx, screened.call)
	if err == nil && screened.note != "" {
		out += "\n\n" + screened.note
	}
	return out, err
}
