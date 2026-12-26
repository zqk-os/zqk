package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/clihooks"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/outboundguard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
)

type preCommandHookOutput struct {
	Decision  string         `json:"decision"`
	Reason    string         `json:"reason,omitempty"`
	Overwrite map[string]any `json:"overwrite,omitempty"`
}

// preCommandDenyError implements interface{ ExitCode() int } so Claude Code PreToolUse
// hooks exit with code 2 to deny the shell command and surface stderr guidance.
type preCommandDenyError struct {
	message string
}

func (e *preCommandDenyError) Error() string { return e.message }
func (e *preCommandDenyError) ExitCode() int { return 2 }

type preCommandRouteFunc func(ctx context.Context, req *router.RouteRequest) (*router.RouteDecision, error)

type preCommandHookTrace struct {
	projectRoot  string
	resolvedRoot string
	cwd          string
	vendor       string
	toolName     string
	commandLine  string
	sessionID    string
	decision     string
	reason       string
}

func (t *preCommandHookTrace) record(start time.Time) {
	targetRoot := t.resolvedRoot
	if targetRoot == "" {
		targetRoot = strings.TrimSpace(t.projectRoot)
	}
	teeHookStreamEvent(targetRoot, observer.StreamEvent{
		StreamEventCommon: observer.StreamEventCommon{
			Hook:        observer.StreamHookPreCommand,
			Vendor:      t.vendor,
			ToolName:    t.toolName,
			Decision:    t.decision,
			Reason:      t.reason,
			CommandLine: t.commandLine,
		},
		SessionID:   t.sessionID,
		Cwd:         t.cwd,
		ProjectRoot: targetRoot,
	}, start)
}

type preCommandGuardAction int

const (
	preCommandGuardContinue preCommandGuardAction = iota
	preCommandGuardAllow
	preCommandGuardBlock
)

type preCommandGuardResult struct {
	action preCommandGuardAction
	reason string
}

func defaultPreCommandRoute(ctx context.Context, req *router.RouteRequest) (*router.RouteDecision, error) {
	gr := router.NewGradientRouter(nil, nil)
	return gr.Route(ctx, req)
}

// NewPreCommandHookCmd creates the CLI subcommand for pre-command interception.
func NewPreCommandHookCmd() *cobra.Command {
	var vendor string
	var projectRoot string
	var maxTokens int
	var format string
	var enforceOutboundGuard bool

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookPreCommandCommandBuilder(), &cobra.Command{
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			defer flushHookStreamTee()
			in, out := commandIO(cmd)
			errOut := cmd.ErrOrStderr()
			v, err := cmd.Flags().GetString("vendor")
			if err != nil || v == "" {
				v = vendor
			}
			pr, err := cmd.Flags().GetString("project-root")
			if err != nil || pr == "" {
				pr = projectRoot
			}
			enforceOG := enforceOutboundGuard
			if cmd.Flags().Changed("enforce-outbound-guard") {
				if val, err := cmd.Flags().GetBool("enforce-outbound-guard"); err == nil {
					enforceOG = val
				}
			}

			var opts []interceptor.Option
			effectiveMaxTokens := maxTokens
			if cmd.Flags().Changed("max-tokens") {
				if mt, err := cmd.Flags().GetInt("max-tokens"); err == nil && mt > 0 {
					opts = append(opts, interceptor.WithMaxTokens(mt))
					effectiveMaxTokens = mt
				}
			} else if maxTokens > 0 {
				opts = append(opts, interceptor.WithMaxTokens(maxTokens))
			}

			if cmd.Flags().Changed("format") {
				if fmtFlag, err := cmd.Flags().GetString("format"); err == nil && fmtFlag != "" {
					opts = append(opts, interceptor.WithFormat(fmtFlag))
				}
			} else if format != "" {
				opts = append(opts, interceptor.WithFormat(format))
			}

			if isClaudeCodePreCommandVendor(v) {
				return runClaudeCodePreCommandHookWithOpts(cmd.Context(), pr, effectiveMaxTokens, enforceOG, in, errOut, defaultPreCommandRoute)
			}
			if isCursorHookVendor(v) {
				return runCursorPreCommandHookWithOpts(cmd.Context(), pr, effectiveMaxTokens, enforceOG, in, out, errOut, defaultPreCommandRoute)
			}

			return runPreCommandHookWithOptions(cmd.Context(), nil, nil, pr, v, enforceOG, in, out, opts...)
		},
	})

	if f := cmd.Flags().Lookup("vendor"); f == nil {
		cmd.Flags().StringVar(&vendor, "vendor", "antigravity", "Target agent host vendor format (antigravity, claude_code, cursor, generic)")
	} else {
		f.Usage = "Target agent host vendor format (antigravity, claude_code, cursor, generic)"
	}
	if cmd.Flags().Lookup("project-root") == nil {
		cmd.Flags().StringVar(&projectRoot, "project-root", "", "Project root directory")
	}
	if cmd.Flags().Lookup("max-tokens") == nil {
		cmd.Flags().IntVar(&maxTokens, "max-tokens", 0, "Maximum token budget for rewritten code searches")
	}
	if cmd.Flags().Lookup("format") == nil {
		cmd.Flags().StringVarP(&format, "format", "f", "", "Output format for rewritten searches (lines, json, yaml)")
	}
	if cmd.Flags().Lookup("enforce-outbound-guard") == nil {
		cmd.Flags().BoolVar(&enforceOutboundGuard, "enforce-outbound-guard", false, "Enforce outbound content guard even if .zqk/config/outbound_denylist.yaml is absent (fail-closed on outbound calls)")
	}

	return cmd
}

func isClaudeCodePreCommandVendor(vendor string) bool {
	switch strings.ToLower(strings.TrimSpace(vendor)) {
	case "claude_code", "claude-code", "claude":
		return true
	default:
		return false
	}
}

func runCursorPreCommandHookWithOpts(
	ctx context.Context,
	projectRoot string,
	maxTokens int,
	enforceOutboundGuard bool,
	in io.Reader,
	out io.Writer,
	errOut io.Writer,
	routeFn preCommandRouteFunc,
) error {
	err := runPreCommandHookClaudeOrCursor(ctx, "cursor", projectRoot, maxTokens, enforceOutboundGuard, in, errOut, routeFn)
	if err != nil {
		if emitErr := emitCursorHookDecision(out, cursorPreToolUseOutput{
			Decision: "deny",
			Reason:   err.Error(),
		}); emitErr != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Failed to emit cursor pre-command deny decision").
				WithError(emitErr).
				Log()
		}
		return err
	}
	return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
}

func runClaudeCodePreCommandHook(
	ctx context.Context,
	projectRoot string,
	maxTokens int,
	in io.Reader,
	errOut io.Writer,
	routeFn preCommandRouteFunc,
) error {
	return runClaudeCodePreCommandHookWithOpts(ctx, projectRoot, maxTokens, false, in, errOut, routeFn)
}

func runClaudeCodePreCommandHookWithOpts(
	ctx context.Context,
	projectRoot string,
	maxTokens int,
	enforceOutboundGuard bool,
	in io.Reader,
	errOut io.Writer,
	routeFn preCommandRouteFunc,
) error {
	return runPreCommandHookClaudeOrCursor(ctx, "claude_code", projectRoot, maxTokens, enforceOutboundGuard, in, errOut, routeFn)
}

func recordPreCommandRouterDecision(resolvedRoot string, entry router.DecisionLogEntry) {
	if err := router.RecordDecision(resolvedRoot, entry); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Failed to record pre-command router decision").
			String("command_word", entry.CommandWord).
			WithError(err).
			Log()
	}
}

func recordPreCommandComplianceEvent(resolvedRoot string, event interceptor.ComplianceEvent) {
	if err := interceptor.RecordComplianceEvent(resolvedRoot, event); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Failed to record pre-command compliance event").
			String("tool", event.Tool).
			WithError(err).
			Log()
	}
}

func recordPreCommandZgrepCompliant(resolvedRoot, commandLine string) {
	recordPreCommandRouterDecision(resolvedRoot, router.DecisionLogEntry{
		CommandWord: router.ExtractCommandWord(commandLine),
		Action:      router.ActionPassthrough,
		TargetTool:  "zgrep",
		Reason:      "zgrep_compliant",
	})
	recordPreCommandComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 "zgrep",
		Compliant:            true,
		CommandLine:          commandLine,
		EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
	})
}

func evaluatePreCommandHookGuards(raw map[string]any, trace *preCommandHookTrace, enforceOutboundGuard bool) preCommandGuardResult {
	var guardActive bool
	trace.sessionID, trace.cwd, trace.resolvedRoot, trace.toolName, guardActive = loadPreCommandHookContext(raw, trace.projectRoot, enforceOutboundGuard)
	if guardActive && isWebTool(trace.toolName) {
		urlStr := extractStringCandidate(raw, "url", "URL", "href")
		payloadStr := extractStringCandidate(raw, "query", "prompt", "q", "search_query")
		res := outboundguard.EvaluateWebTool(trace.toolName, urlStr, payloadStr, trace.resolvedRoot, nil, true)
		if !res.Allowed {
			return preCommandGuardResult{action: preCommandGuardBlock, reason: outboundguard.FormatBlockMessage(res)}
		}
		return preCommandGuardResult{action: preCommandGuardAllow}
	}

	if trace.toolName != "" && !isCommandTool(trace.toolName) {
		return preCommandGuardResult{action: preCommandGuardAllow}
	}

	trace.commandLine = extractCommandLine(raw)
	if strings.TrimSpace(trace.commandLine) == "" {
		return preCommandGuardResult{action: preCommandGuardAllow}
	}

	if trace.resolvedRoot != "" {
		if shellTargets := extractShellWriteTargets(trace.commandLine); len(shellTargets) > 0 {
			hookSessionID := mapString(raw, "session_id")
			toolInput := mapSubMap(raw, "tool_input")
			baseDir := trace.cwd
			if baseDir == "" {
				baseDir = trace.resolvedRoot
			}
			if denied, denyReason := evaluateProtectedWriteTargets(trace.resolvedRoot, baseDir, hookSessionID, toolInput, shellTargets); denied {
				return preCommandGuardResult{action: preCommandGuardBlock, reason: denyReason}
			}
		}
	}

	if guardActive {
		res := outboundguard.EvaluateCommand(outboundguard.EvaluationRequest{
			CommandLine: trace.commandLine,
			Cwd:         trace.cwd,
			ProjectRoot: trace.resolvedRoot,
			RecordAudit: true,
		})
		if !res.Allowed {
			return preCommandGuardResult{action: preCommandGuardBlock, reason: outboundguard.FormatBlockMessage(res)}
		}
	}

	if trace.resolvedRoot != "" {
		prof := clihooks.NewProfile(trace.resolvedRoot)
		if profErr := prof.Load(); profErr == nil && !prof.IsEnabled(clihooks.HookAgentSearchInterceptor) {
			return preCommandGuardResult{action: preCommandGuardAllow}
		}
	}

	if interceptor.DetectZgrepCompliant(trace.commandLine) {
		recordPreCommandZgrepCompliant(trace.resolvedRoot, trace.commandLine)
		return preCommandGuardResult{action: preCommandGuardAllow}
	}

	return preCommandGuardResult{action: preCommandGuardContinue}
}

func runPreCommandHookClaudeOrCursor(
	ctx context.Context,
	hookVendor string,
	projectRoot string,
	maxTokens int,
	enforceOutboundGuard bool,
	in io.Reader,
	errOut io.Writer,
	routeFn preCommandRouteFunc,
) error {
	start := time.Now()
	trace := &preCommandHookTrace{
		projectRoot: projectRoot,
		vendor:      hookVendor,
		decision:    "allow",
	}
	defer trace.record(start)

	if errOut == nil {
		errOut = io.Discard
	}
	if routeFn == nil {
		routeFn = defaultPreCommandRoute
	}

	inputBytes, err := safeDrainInput(in)
	if err != nil {
		fmt.Fprintf(errOut, "pre-command hook failing open: failed to read stdin: %v\n", err)
		return nil
	}
	if len(strings.TrimSpace(string(inputBytes))) == 0 {
		return nil
	}

	var raw map[string]any
	if err := json.Unmarshal(inputBytes, &raw); err != nil {
		fmt.Fprintf(errOut, "pre-command hook failing open: invalid PreToolUse JSON: %v\n", err)
		return nil
	}

	guardRes := evaluatePreCommandHookGuards(raw, trace, enforceOutboundGuard)
	switch guardRes.action {
	case preCommandGuardAllow:
		return nil
	case preCommandGuardBlock:
		trace.decision = "deny"
		trace.reason = guardRes.reason
		fmt.Fprintln(errOut, guardRes.reason)
		return &preCommandDenyError{message: guardRes.reason}
	}

	return routeClaudeOrCursorPreCommand(ctx, raw, trace, maxTokens, errOut, routeFn)
}

func routeClaudeOrCursorPreCommand(
	ctx context.Context,
	raw map[string]any,
	trace *preCommandHookTrace,
	maxTokens int,
	errOut io.Writer,
	routeFn preCommandRouteFunc,
) error {
	cmdWord := router.ExtractCommandWord(trace.commandLine)
	budget := maxTokens
	if payloadTokens := extractMaxTokens(raw); payloadTokens > 0 {
		budget = payloadTokens
	}

	decisionResp, routeErr := routeFn(ctx, &router.RouteRequest{
		CommandLine: trace.commandLine,
		ToolName:    trace.toolName,
		Cwd:         trace.cwd,
		ProjectRoot: trace.resolvedRoot,
		TokenBudget: budget,
	})
	if routeErr != nil || decisionResp == nil {
		if routeErr != nil {
			fmt.Fprintf(errOut, "pre-command hook failing open: router unavailable: %v\n", routeErr)
		} else {
			fmt.Fprintf(errOut, "pre-command hook failing open: router returned empty decision\n")
		}
		return nil
	}

	recordPreCommandRouterDecision(trace.resolvedRoot, router.DecisionLogEntry{
		CommandWord: cmdWord,
		Action:      decisionResp.Action,
		TargetTool:  decisionResp.TargetTool,
		Reason:      decisionResp.Reason,
	})

	if decisionResp.Action == router.ActionIntercept || decisionResp.Intercepted {
		recordPreCommandComplianceEvent(trace.resolvedRoot, interceptor.ComplianceEvent{
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 cmdWord,
			Compliant:            false,
			CommandLine:          trace.commandLine,
			RewrittenCommand:     decisionResp.RewrittenCommand,
			SteeringNudge:        interceptor.FormatSteeringNudge(decisionResp.RewrittenCommand),
			EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
		})
		msg := paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"Blocked raw search command (%s): use token-budgeted trigram search instead -> %s",
			cmdWord, decisionResp.RewrittenCommand,
		))
		trace.decision = "deny"
		trace.reason = msg
		fmt.Fprintln(errOut, msg)
		return &preCommandDenyError{message: msg}
	}

	return nil
}

// runPreCommandHookWithDeps processes the hook input payload, invokes the interceptor, and writes the decision JSON.
func runPreCommandHookWithDeps(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, in io.Reader, out io.Writer, opts ...interceptor.Option) error {
	return runPreCommandHookWithOptions(ctx, sec, sp, projectRoot, vendor, false, in, out, opts...)
}

func runPreCommandHookWithOptions(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, enforceOutboundGuard bool, in io.Reader, out io.Writer, opts ...interceptor.Option) error {
	_ = sec
	_ = sp

	start := time.Now()
	trace := &preCommandHookTrace{
		projectRoot: projectRoot,
		vendor:      vendor,
		decision:    "allow",
	}
	defer trace.record(start)

	emit := func(dec, rsn string, overwrite map[string]any) error {
		trace.decision = dec
		trace.reason = rsn
		return emitPreCommandDecision(out, dec, rsn, overwrite)
	}

	inputBytes, err := safeDrainInput(in)
	if err != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return emit("allow", "", nil)
	}

	var raw map[string]any
	if err := json.Unmarshal(inputBytes, &raw); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("pre-command hook failed to parse input JSON").WithError(err).Log()
		return emit("allow", "", nil)
	}

	guardRes := evaluatePreCommandHookGuards(raw, trace, enforceOutboundGuard)
	switch guardRes.action {
	case preCommandGuardAllow:
		return emit("allow", "", nil)
	case preCommandGuardBlock:
		return emit("block", guardRes.reason, nil)
	}

	return interceptPreCommandWithOptions(ctx, raw, trace, projectRoot, emit, opts...)
}

func interceptPreCommandWithOptions(
	ctx context.Context,
	raw map[string]any,
	trace *preCommandHookTrace,
	projectRoot string,
	emit func(dec, rsn string, overwrite map[string]any) error,
	opts ...interceptor.Option,
) error {
	// Combine explicit options with any payload-specified settings
	effectiveOpts := make([]interceptor.Option, len(opts))
	copy(effectiveOpts, opts)

	if payloadTokens := extractMaxTokens(raw); payloadTokens > 0 {
		effectiveOpts = append(effectiveOpts, interceptor.WithMaxTokens(payloadTokens))
	}
	if payloadFormat := extractFormat(raw); payloadFormat != "" {
		effectiveOpts = append(effectiveOpts, interceptor.WithFormat(payloadFormat))
	}

	res, err := interceptor.Intercept(ctx, interceptor.InterceptRequest{
		CommandLine: trace.commandLine,
		Cwd:         trace.cwd,
		ProjectRoot: projectRoot,
	}, effectiveOpts...)
	cmdWord := router.ExtractCommandWord(trace.commandLine)
	if err != nil || res == nil || !res.Intercepted {
		fallbackReason := router.ReasonPassthroughFallback
		if res != nil && res.Reason != "" {
			fallbackReason = res.Reason
		}
		recordPreCommandRouterDecision(trace.resolvedRoot, router.DecisionLogEntry{
			CommandWord: cmdWord,
			Action:      router.ActionFallback,
			TargetTool:  "system",
			Reason:      fallbackReason,
		})
		if isRawFind, nudge := interceptor.DetectRawFindNonCompliance(trace.commandLine, trace.resolvedRoot); isRawFind {
			recordPreCommandComplianceEvent(trace.resolvedRoot, interceptor.ComplianceEvent{
				Kind:          interceptor.ComplianceKindRawFindNudge,
				Tool:          "find",
				Compliant:     false,
				CommandLine:   trace.commandLine,
				SteeringNudge: nudge,
			})
			return emit("allow", nudge, nil)
		}
		return emit("allow", "", nil)
	}

	overwrite := map[string]any{
		"CommandLine": res.RewrittenCommand,
	}

	interceptReason := res.Reason
	if interceptReason == "" || interceptReason == interceptor.ReasonRewritten {
		interceptReason = paths.RewriteCanonicalCLIInvocations("Intercepted search: redirected to token-budgeted zqk grep trigram engine")
	}

	recordPreCommandRouterDecision(trace.resolvedRoot, router.DecisionLogEntry{
		CommandWord: cmdWord,
		Action:      router.ActionIntercept,
		TargetTool:  paths.CLIUsage("grep"),
		Reason:      router.ReasonSpecializedToolSelected,
	})
	recordPreCommandComplianceEvent(trace.resolvedRoot, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
		Tool:                 "grep",
		Compliant:            false,
		CommandLine:          trace.commandLine,
		RewrittenCommand:     res.RewrittenCommand,
		SteeringNudge:        interceptor.FormatSteeringNudge(res.RewrittenCommand),
		EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
	})

	return emit("allow", interceptReason, overwrite)
}

func extractHookSessionID(raw map[string]any) string {
	if s := strings.TrimSpace(mapString(raw, "session_id")); s != "" {
		return s
	}
	return strings.TrimSpace(mapString(raw, "conversation_id"))
}

func resolveHookCwdAndRoot(raw map[string]any, projectRoot string) (string, string) {
	cwd := extractCwd(raw, projectRoot)
	resolvedRoot := strings.TrimSpace(projectRoot)
	if resolvedRoot == "" && cwd != "" {
		resolvedRoot = paths.ResolveProjectRoot(cwd)
	}
	if resolvedRoot == "" {
		resolvedRoot = paths.ResolveProjectRoot(".")
	}
	return cwd, resolvedRoot
}

// mapField safely extracts a typed field from a map, returning the zero value when absent or mismatched.
func mapField[T any](m map[string]any, key string) T {
	var zero T
	if m == nil {
		return zero
	}
	v, ok := m[key].(T)
	if !ok {
		return zero
	}
	return v
}

// mapString safely extracts a string field from a map.
func mapString(m map[string]any, key string) string {
	return mapField[string](m, key)
}

// mapSubMap safely extracts a nested map[string]any from a map.
func mapSubMap(m map[string]any, key string) map[string]any {
	return mapField[map[string]any](m, key)
}

// mapFirstStringSliceElement safely extracts the first string from a slice field in a map.
func mapFirstStringSliceElement(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch items := m[key].(type) {
	case []any:
		if len(items) > 0 {
			if s, ok := items[0].(string); ok {
				return strings.TrimSpace(s)
			}
		}
	case []string:
		if len(items) > 0 {
			return strings.TrimSpace(items[0])
		}
	}
	return ""
}

// extractToolName locates the tool name in standard and nested payload structures.
func extractToolName(raw map[string]any) string {
	for _, key := range []string{"tool_name", "toolName", "tool"} {
		if val := mapString(raw, key); val != "" {
			return val
		}
	}
	if tc := mapSubMap(raw, "toolCall"); tc != nil {
		if name := mapString(tc, "name"); name != "" {
			return name
		}
	}
	return ""
}

// isCommandTool checks if the tool is responsible for executing shell commands.
func isCommandTool(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "command") ||
		strings.Contains(lower, "bash") ||
		strings.Contains(lower, "sh") ||
		strings.Contains(lower, "terminal") ||
		strings.Contains(lower, "exec") ||
		strings.Contains(lower, "run")
}

// isWebTool checks if the tool performs outbound web search or URL fetch operations.
func isWebTool(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	return lower == "websearch" ||
		lower == "webfetch" ||
		strings.Contains(lower, "web_search") ||
		strings.Contains(lower, "web_fetch") ||
		strings.Contains(lower, "search_web") ||
		strings.Contains(lower, "fetch_url")
}

// extractStringCandidate inspects top-level and nested tool arguments for the first non-empty value matching any of the candidate keys.
func extractStringCandidate(raw map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(mapString(raw, k)); s != "" {
			return s
		}
	}

	containers := []map[string]any{
		mapSubMap(raw, "tool_input"),
		mapSubMap(raw, "tool_args"),
		mapSubMap(mapSubMap(raw, "toolCall"), "args"),
		mapSubMap(raw, "args"),
	}

	for _, container := range containers {
		if container == nil {
			continue
		}
		for _, k := range keys {
			if s := strings.TrimSpace(mapString(container, k)); s != "" {
				return s
			}
		}
	}

	return ""
}

// extractCommandLine inspects top-level and nested tool arguments for the command string.
func extractCommandLine(raw map[string]any) string {
	return extractStringCandidate(raw, "command_line", "CommandLine", "command", "cmd")
}

// extractCwd extracts working directory from payload or falls back to project root or current working dir.
func extractCwd(raw map[string]any, projectRoot string) string {
	cwdKeys := []string{"cwd", "Cwd", "working_directory", "workingDirectory"}

	// Top level
	for _, k := range cwdKeys {
		if s := strings.TrimSpace(mapString(raw, k)); s != "" {
			return s
		}
	}

	// In workspacePaths / workspace_roots
	if s := mapFirstStringSliceElement(raw, "workspacePaths"); s != "" {
		return s
	}
	if s := mapFirstStringSliceElement(raw, "workspace_roots"); s != "" {
		return s
	}

	// In tool_input, tool_args and args
	containers := []map[string]any{
		mapSubMap(raw, "tool_input"),
		mapSubMap(raw, "tool_args"),
		mapSubMap(raw, "args"),
	}

	for _, container := range containers {
		if container == nil {
			continue
		}
		for _, k := range cwdKeys {
			if s := strings.TrimSpace(mapString(container, k)); s != "" {
				return s
			}
		}
	}

	if projectRoot != "" {
		return projectRoot
	}

	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// extractMaxTokens inspects top-level and nested tool arguments for max token budget.
func extractMaxTokens(raw map[string]any) int {
	keys := []string{"max_tokens", "maxTokens", "token_budget", "tokenBudget"}
	for _, k := range keys {
		if val, ok := raw[k]; ok {
			switch v := val.(type) {
			case float64:
				if v > 0 {
					return int(v)
				}
			case int:
				if v > 0 {
					return v
				}
			case string:
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					return n
				}
			}
		}
	}

	containers := []map[string]any{
		mapSubMap(raw, "tool_input"),
		mapSubMap(raw, "tool_args"),
		mapSubMap(mapSubMap(raw, "toolCall"), "args"),
		mapSubMap(raw, "args"),
	}
	for _, container := range containers {
		if container == nil {
			continue
		}
		for _, k := range keys {
			if val, ok := container[k]; ok {
				switch v := val.(type) {
				case float64:
					if v > 0 {
						return int(v)
					}
				case int:
					if v > 0 {
						return v
					}
				case string:
					if n, err := strconv.Atoi(v); err == nil && n > 0 {
						return n
					}
				}
			}
		}
	}
	return 0
}

// extractFormat inspects top-level and nested tool arguments for output format.
func extractFormat(raw map[string]any) string {
	return extractStringCandidate(raw, "format", "output_format", "outputFormat")
}

// emitPreCommandDecision writes the formatted JSON response to out.
func emitPreCommandDecision(out io.Writer, decision, reason string, overwrite map[string]any) error {
	output := preCommandHookOutput{
		Decision:  decision,
		Reason:    reason,
		Overwrite: overwrite,
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(output)
}

// loadPreCommandHookContext extracts the session, working directory, project root,
// tool name, and outbound-guard state shared by pre-command hook handlers.
func loadPreCommandHookContext(raw map[string]any, projectRoot string, enforceOutboundGuard bool) (sessionID, cwd, resolvedRoot, toolName string, guardActive bool) {
	sessionID = extractHookSessionID(raw)
	cwd, resolvedRoot = resolveHookCwdAndRoot(raw, projectRoot)
	toolName = extractToolName(raw)
	guardActive = enforceOutboundGuard || outboundguard.DenylistExists(resolvedRoot)
	return sessionID, cwd, resolvedRoot, toolName, guardActive
}
