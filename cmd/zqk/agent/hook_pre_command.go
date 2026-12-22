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
		_ = emitCursorHookDecision(out, cursorPreToolUseOutput{
			Decision: "deny",
			Reason:   err.Error(),
		})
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
	var (
		resolvedRoot string
		cwd          string
		toolName     string
		commandLine  string
		sessionID    string
		decision     = "allow"
		reason       string
	)
	defer func() {
		targetRoot := resolvedRoot
		if targetRoot == "" {
			targetRoot = strings.TrimSpace(projectRoot)
		}
		teeHookStreamEvent(targetRoot, observer.StreamEvent{
			StreamEventCommon: observer.StreamEventCommon{
				Hook:        observer.StreamHookPreCommand,
				Vendor:      hookVendor,
				ToolName:    toolName,
				Decision:    decision,
				Reason:      reason,
				CommandLine: commandLine,
			},
			SessionID:   sessionID,
			Cwd:         cwd,
			ProjectRoot: targetRoot,
		}, start)
	}()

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

	sessionID, cwd, resolvedRoot, toolName, guardActive := loadPreCommandHookContext(raw, projectRoot, enforceOutboundGuard)

	if guardActive && isWebTool(toolName) {
		urlStr := extractStringCandidate(raw, "url", "URL", "href")
		payloadStr := extractStringCandidate(raw, "query", "prompt", "q", "search_query")
		res := outboundguard.EvaluateWebTool(toolName, urlStr, payloadStr, resolvedRoot, nil, true)
		if !res.Allowed {
			msg := outboundguard.FormatBlockMessage(res)
			decision = "deny"
			reason = msg
			fmt.Fprintln(errOut, msg)
			return &preCommandDenyError{message: msg}
		}
		return nil
	}

	if toolName != "" && !isCommandTool(toolName) {
		return nil
	}

	commandLine = extractCommandLine(raw)
	if strings.TrimSpace(commandLine) == "" {
		return nil
	}

	if resolvedRoot != "" {
		if shellTargets := extractShellWriteTargets(commandLine); len(shellTargets) > 0 {
			hookSessionID, _ := raw["session_id"].(string)
			toolInput, _ := raw["tool_input"].(map[string]any)
			baseDir := cwd
			if baseDir == "" {
				baseDir = resolvedRoot
			}
			if denied, denyReason := evaluateProtectedWriteTargets(resolvedRoot, baseDir, hookSessionID, toolInput, shellTargets); denied {
				decision = "deny"
				reason = denyReason
				fmt.Fprintln(errOut, denyReason)
				return &preCommandDenyError{message: denyReason}
			}
		}
	}

	if guardActive {
		res := outboundguard.EvaluateCommand(outboundguard.EvaluationRequest{
			CommandLine: commandLine,
			Cwd:         cwd,
			ProjectRoot: resolvedRoot,
			RecordAudit: true,
		})
		if !res.Allowed {
			msg := outboundguard.FormatBlockMessage(res)
			decision = "deny"
			reason = msg
			fmt.Fprintln(errOut, msg)
			return &preCommandDenyError{message: msg}
		}
	}

	if resolvedRoot != "" {
		prof := clihooks.NewProfile(resolvedRoot)
		if profErr := prof.Load(); profErr == nil && !prof.IsEnabled(clihooks.HookAgentSearchInterceptor) {
			return nil
		}
	}

	cmdWord := router.ExtractCommandWord(commandLine)

	if interceptor.DetectZgrepCompliant(commandLine) {
		_ = router.RecordDecision(resolvedRoot, router.DecisionLogEntry{
			CommandWord: cmdWord,
			Action:      router.ActionPassthrough,
			TargetTool:  "zgrep",
			Reason:      "zgrep_compliant",
		})
		_ = interceptor.RecordComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			CommandLine:          commandLine,
			EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
		})
		return nil
	}

	budget := maxTokens
	if payloadTokens := extractMaxTokens(raw); payloadTokens > 0 {
		budget = payloadTokens
	}

	decisionResp, routeErr := routeFn(ctx, &router.RouteRequest{
		CommandLine: commandLine,
		ToolName:    toolName,
		Cwd:         cwd,
		ProjectRoot: resolvedRoot,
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

	_ = router.RecordDecision(resolvedRoot, router.DecisionLogEntry{
		CommandWord: cmdWord,
		Action:      decisionResp.Action,
		TargetTool:  decisionResp.TargetTool,
		Reason:      decisionResp.Reason,
	})

	if decisionResp.Action == router.ActionIntercept || decisionResp.Intercepted {
		_ = interceptor.RecordComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 cmdWord,
			Compliant:            false,
			CommandLine:          commandLine,
			RewrittenCommand:     decisionResp.RewrittenCommand,
			SteeringNudge:        interceptor.FormatSteeringNudge(decisionResp.RewrittenCommand),
			EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
		})
		msg := paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"Blocked raw search command (%s): use token-budgeted trigram search instead -> %s",
			cmdWord, decisionResp.RewrittenCommand,
		))
		decision = "deny"
		reason = msg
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
	var (
		resolvedRoot string
		cwd          string
		toolName     string
		commandLine  string
		sessionID    string
		decision     = "allow"
		reason       string
	)
	defer func() {
		targetRoot := resolvedRoot
		if targetRoot == "" {
			targetRoot = strings.TrimSpace(projectRoot)
		}
		teeHookStreamEvent(targetRoot, observer.StreamEvent{
			StreamEventCommon: observer.StreamEventCommon{
				Hook:        observer.StreamHookPreCommand,
				Vendor:      vendor,
				ToolName:    toolName,
				Decision:    decision,
				Reason:      reason,
				CommandLine: commandLine,
			},
			SessionID:   sessionID,
			Cwd:         cwd,
			ProjectRoot: targetRoot,
		}, start)
	}()

	emit := func(dec, rsn string, overwrite map[string]any) error {
		decision = dec
		reason = rsn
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

	sessionID, cwd, resolvedRoot, toolName, guardActive := loadPreCommandHookContext(raw, projectRoot, enforceOutboundGuard)

	if guardActive && isWebTool(toolName) {
		urlStr := extractStringCandidate(raw, "url", "URL", "href")
		payloadStr := extractStringCandidate(raw, "query", "prompt", "q", "search_query")
		res := outboundguard.EvaluateWebTool(toolName, urlStr, payloadStr, resolvedRoot, nil, true)
		if !res.Allowed {
			return emit("block", outboundguard.FormatBlockMessage(res), nil)
		}
		return emit("allow", "", nil)
	}

	if toolName != "" && !isCommandTool(toolName) {
		return emit("allow", "", nil)
	}

	commandLine = extractCommandLine(raw)
	if strings.TrimSpace(commandLine) == "" {
		return emit("allow", "", nil)
	}

	if resolvedRoot != "" {
		if shellTargets := extractShellWriteTargets(commandLine); len(shellTargets) > 0 {
			hookSessionID, _ := raw["session_id"].(string)
			toolInput, _ := raw["tool_input"].(map[string]any)
			baseDir := cwd
			if baseDir == "" {
				baseDir = resolvedRoot
			}
			if denied, denyReason := evaluateProtectedWriteTargets(resolvedRoot, baseDir, hookSessionID, toolInput, shellTargets); denied {
				return emit("block", denyReason, nil)
			}
		}
	}

	if guardActive {
		res := outboundguard.EvaluateCommand(outboundguard.EvaluationRequest{
			CommandLine: commandLine,
			Cwd:         cwd,
			ProjectRoot: resolvedRoot,
			RecordAudit: true,
		})
		if !res.Allowed {
			return emit("block", outboundguard.FormatBlockMessage(res), nil)
		}
	}

	if resolvedRoot != "" {
		prof := clihooks.NewProfile(resolvedRoot)
		if err := prof.Load(); err == nil {
			if !prof.IsEnabled(clihooks.HookAgentSearchInterceptor) {
				return emit("allow", "", nil)
			}
		}
	}

	if interceptor.DetectZgrepCompliant(commandLine) {
		_ = router.RecordDecision(resolvedRoot, router.DecisionLogEntry{
			CommandWord: router.ExtractCommandWord(commandLine),
			Action:      router.ActionPassthrough,
			TargetTool:  "zgrep",
			Reason:      "zgrep_compliant",
		})
		_ = interceptor.RecordComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			CommandLine:          commandLine,
			EstimatedTokensSaved: interceptor.DefaultEstimatedRawSearchTokens - interceptor.DefaultBudgetedSearchTokens,
		})
		return emit("allow", "", nil)
	}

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
		CommandLine: commandLine,
		Cwd:         cwd,
		ProjectRoot: projectRoot,
	}, effectiveOpts...)
	cmdWord := router.ExtractCommandWord(commandLine)
	if err != nil || res == nil || !res.Intercepted {
		fallbackReason := router.ReasonPassthroughFallback
		if res != nil && res.Reason != "" {
			fallbackReason = res.Reason
		}
		_ = router.RecordDecision(resolvedRoot, router.DecisionLogEntry{
			CommandWord: cmdWord,
			Action:      router.ActionFallback,
			TargetTool:  "system",
			Reason:      fallbackReason,
		})
		if isRawFind, nudge := interceptor.DetectRawFindNonCompliance(commandLine, resolvedRoot); isRawFind {
			_ = interceptor.RecordComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
				Kind:          interceptor.ComplianceKindRawFindNudge,
				Tool:          "find",
				Compliant:     false,
				CommandLine:   commandLine,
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

	_ = router.RecordDecision(resolvedRoot, router.DecisionLogEntry{
		CommandWord: cmdWord,
		Action:      router.ActionIntercept,
		TargetTool:  paths.CLIUsage("grep"),
		Reason:      router.ReasonSpecializedToolSelected,
	})
	_ = interceptor.RecordComplianceEvent(resolvedRoot, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
		Tool:                 "grep",
		Compliant:            false,
		CommandLine:          commandLine,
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
