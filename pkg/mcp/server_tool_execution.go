package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

func (s *Server) withToolExecRLock(mu *sync.RWMutex, lockName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

// isToolInActiveRegistry reports whether the requested tool name matches an entry
// in the server's active enabled tool registry (s.tools), safely synchronized with toolsMu.
func (s *Server) isToolInActiveRegistry(name, toolSuffix string) bool {
	var enabled bool
	s.withToolExecRLock(&s.toolsMu, LockNameMcpServerCheckToolEnabled, func() {
		if _, ok := s.tools[name]; ok {
			enabled = true
			return
		}
		if toolSuffix != "" && toolSuffix != name {
			if _, ok := s.tools[toolSuffix]; ok {
				enabled = true
				return
			}
		}
		// Allow unprefixed built-in invocations (e.g. "system_status") only when the
		// corresponding canonical brand-prefixed tool (e.g. "zqk_system_status") is enabled.
		prefixed := GetToolName(toolSuffix)
		if name == toolSuffix || name == prefixed {
			if _, ok := s.tools[prefixed]; ok {
				enabled = true
				return
			}
		}
		// Built-in legacy aliases must map to an actually enabled canonical tool.
		if canonical, isAlias := legacyToolAliases[name]; isAlias {
			if _, ok := s.tools[GetToolName(canonical)]; ok {
				enabled = true
			} else if _, ok := s.tools[canonical]; ok {
				enabled = true
			}
		}
	})
	return enabled
}

var legacyToolAliases = map[string]string{
	"echo":                 "test_echo",
	"mcp_get_metrics":      "get_metrics",
	"mcp_get_tool_metrics": "get_tool_metrics",
}

// checkToolEnabled enforces fail-closed active tool profile and allowlist filtering
// on tools/call before any built-in, custom, or CLI tool dispatch occurs.
func (s *Server) checkToolEnabled(rawName, name, toolSuffix string) error {
	if !s.initialized.Load() && !s.toolProfileApplied.Load() && !s.toolsAllowlistApplied.Load() {
		return nil
	}

	if s.isToolInActiveRegistry(name, toolSuffix) {
		return nil
	}

	profile := s.GetToolProfile()
	if s.toolsAllowlistApplied.Load() && (!s.toolProfileApplied.Load() || IsToolAllowedInProfile(name, profile)) {
		return &JSONRPCError{
			Code:    MethodNotFound,
			Message: fmt.Sprintf("tool %q is not enabled by active MCP tool allowlist", rawName),
		}
	}
	return &JSONRPCError{
		Code:    MethodNotFound,
		Message: fmt.Sprintf("tool %q is not enabled in MCP tool profile %q", rawName, profile),
	}
}

type builtInToolDispatcher func(ctx context.Context, s *Server, name string, args map[string]any) (any, error)

var builtInToolDispatchers = map[string]builtInToolDispatcher{
	"query_zparql": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleQueryZPARQL(ctx, s, args)
	},
	"mutate_zql": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleMutateZQL(ctx, s, args)
	},
	"graph_traversal": func(ctx context.Context, _ *Server, _ string, args map[string]any) (any, error) {
		return HandleGraphTraversal(ctx, args)
	},
	"resolve_references": func(ctx context.Context, _ *Server, _ string, args map[string]any) (any, error) {
		return HandleResolveReferences(ctx, args)
	},
	"state_aware_query": func(ctx context.Context, _ *Server, _ string, args map[string]any) (any, error) {
		return HandleStateAwareQuery(ctx, args)
	},
	"test_echo": func(ctx context.Context, _ *Server, _ string, args map[string]any) (any, error) {
		return HandleEcho(ctx, args)
	},
	"chat_send": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleChatInject(ctx, s, args, s.GetProjectRoot())
	},
	"ide_bridge_request": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleIdeBridgeRequest(ctx, s, args, s.GetProjectRoot())
	},
	"execute_bash": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return s.handleAgentExecuteBashTool(ctx, args)
	},
	"read_file": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return s.handleAgentReadFileTool(ctx, args)
	},
	"write_file": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		if err := s.requireSandboxWritePermission(ctx, "write_file"); err != nil {
			return nil, err
		}
		return s.handleAgentWriteFileTool(ctx, args)
	},
	"read_code": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return s.handleAgentReadCodeTool(ctx, args)
	},
	"observer_search": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return s.handleObserverSearchTool(ctx, args)
	},
	"write_code": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		if err := s.requireSandboxWritePermission(ctx, "write_code"); err != nil {
			return nil, err
		}
		return s.handleAgentWriteCodeTool(ctx, args)
	},
	"trigger_verification": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return s.handleAgentTriggerVerificationTool(ctx, args)
	},
	"object_list": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleObjectList(ctx, s, args)
	},
	"object_get": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleObjectGet(ctx, s, args)
	},
	"object_count": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleObjectCount(ctx, s, args)
	},
	"system_status": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleSystemStatus(ctx, s, args)
	},
	"system_check": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleSystemCheck(ctx, s, args)
	},
	"get_current_priority_plan": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleGetCurrentPriorityPlan(ctx, s, args)
	},
	"get_priority_plan_items": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleGetPriorityPlanItems(ctx, s, args)
	},
	"get_current_backlog_item": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleGetCurrentBacklogItem(ctx, s, args)
	},
	"get_next_backlog_item": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleGetNextBacklogItem(ctx, s, args)
	},
	"create_object_interactive": func(ctx context.Context, s *Server, _ string, args map[string]any) (any, error) {
		return HandleCreateObjectInteractive(ctx, s, args)
	},
	"get_metrics": func(ctx context.Context, s *Server, name string, args map[string]any) (any, error) {
		return s.dispatchRegisteredMetricsTool(
			ctx, name, LockNameMcpServerGetMetricsHandler,
			[]string{GetToolName("get_metrics"), "mcp_get_metrics", "get_metrics"},
			"metrics tool handler not found for: %s", args,
		)
	},
	"get_tool_metrics": func(ctx context.Context, s *Server, name string, args map[string]any) (any, error) {
		return s.dispatchRegisteredMetricsTool(
			ctx, name, LockNameMcpServerGetToolMetricsHandler,
			[]string{GetToolName("get_tool_metrics"), "mcp_get_tool_metrics", "get_tool_metrics"},
			"tool metrics handler not found for: %s", args,
		)
	},
}

func (s *Server) requireSandboxWritePermission(ctx context.Context, toolName string) error {
	if reqSecCtx := s.effectiveSecurityContext(ctx); reqSecCtx != nil && !hasAnyWritePermission(reqSecCtx) {
		return NewPermissionDeniedError(toolName, "write operation requires write permissions (write:* or write:<kind>)")
	}
	return nil
}

func (s *Server) dispatchRegisteredMetricsTool(
	ctx context.Context,
	name, lockName string,
	candidates []string,
	notFoundFmt string,
	args map[string]any,
) (any, error) {
	var handler ToolHandler
	s.withToolExecRLock(&s.toolsMu, lockName, func() {
		for _, toolName := range candidates {
			if tool, exists := s.tools[toolName]; exists && tool.Handler != nil {
				handler = tool.Handler
				return
			}
		}
	})
	if handler != nil {
		return handler(ctx, args)
	}
	return nil, errfmt.Errorf(notFoundFmt, name)
}

func (s *Server) lookupCustomToolHandler(name, toolSuffix string) ToolHandler {
	var customHandler ToolHandler
	candidates := []string{name, toolSuffix, GetToolName(toolSuffix)}
	s.withToolExecRLock(&s.toolsMu, "mcp_server_custom_tool_handler", func() {
		for _, candidate := range candidates {
			if tool, exists := s.tools[candidate]; exists && tool.Handler != nil {
				customHandler = tool.Handler
				return
			}
		}
	})
	return customHandler
}

func (s *Server) resolveCLIToolCommandPath(name string) (string, bool) {
	if commandPath, ok := strings.CutPrefix(name, s.cliToolPrefix); ok {
		return strings.ReplaceAll(commandPath, "_", " "), true
	}
	if commandPath, ok := strings.CutPrefix(name, GetToolPrefix()); ok {
		return strings.ReplaceAll(commandPath, "_", " "), true
	}
	return "", false
}

func (s *Server) validateCLIToolAccess(ctx context.Context, commandPath string, args map[string]any) error {
	cfg := s.GetConfig()
	reqSecCtx := s.effectiveSecurityContext(ctx)
	if cfg != nil {
		var reqSecCtxAny any
		if reqSecCtx != nil {
			reqSecCtxAny = reqSecCtx
		}
		if allowed, reason := isCommandAllowed(commandPath, cfg, reqSecCtxAny); !allowed {
			return NewPermissionDeniedError(commandPath, reason)
		}
		if writeAllowed, writeReason := isWriteOperationAllowed(commandPath, cfg, reqSecCtxAny); !writeAllowed {
			return NewPermissionDeniedError(commandPath, writeReason)
		}
	}
	if (cfg == nil || cfg.MCPServer.Security.RequireWritePermission) &&
		reqSecCtx != nil &&
		isLikelyWriteOperation(commandPath) &&
		!hasAnyWritePermission(reqSecCtx) {
		return NewPermissionDeniedError(commandPath, "write operation requires write permissions (write:* or write:<kind>)")
	}

	format := objects.GetString(args, objects.FieldKeyFormat)
	if format == emptyValue {
		format = "json"
	}
	if allowed, reason := s.CheckFormatPermission(ctx, format); !allowed {
		return NewErrorResponseBuilder(InvalidFormat, "Format not allowed").
			WithData("format", format).
			WithData("reason", reason).
			WithData("allowed_formats", s.effectiveAllowedFormats(ctx)).
			WithData("command", commandPath).
			Build()
	}
	return nil
}

func prepareCLIToolCommandPathArg(commandPath string, args map[string]any) {
	existingPath := objects.GetString(args, "_command_path")
	if existingPath == emptyValue {
		args["_command_path"] = GetCommandPath(commandPath)
		return
	}
	normalizedExisting := NormalizeCommandPath(existingPath)
	normalizedCommand := NormalizeCommandPath(commandPath)
	if !strings.HasPrefix(normalizedExisting, normalizedCommand) {
		args["_command_path"] = GetCommandPath(commandPath)
	}
}

func (s *Server) buildCLIToolExecContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		execCtx, cancel := context.WithCancel(ctx)
		cancel()
		return execCtx, cancel
	}
	base := pkgctx.NewSystemContext()
	if shutdown := s.GetShutdownContext(); shutdown != nil {
		base = shutdown
	}
	execCtx, cancel := context.WithTimeout(base, MaxToolCallDuration)
	if cs := getMCPConnectionState(ctx); cs != nil {
		execCtx = withMCPConnectionState(execCtx, cs)
	}
	if reqSecCtx := s.effectiveSecurityContext(ctx); reqSecCtx != nil {
		execCtx = pkgctx.WithSecurityContext(execCtx, reqSecCtx)
	}
	return execCtx, cancel
}

func (s *Server) resolveToolErrorClientID() string {
	clientID := s.getClientIDWithRole()
	if clientID != emptyValue {
		return clientID
	}
	s.withToolExecRLock(&s.clientIDMu, LockNameMcpServerGetClientIdError, func() {
		clientID = s.clientID
	})
	return clientID
}

func (s *Server) reportCLIToolOutcome(name, commandPath string, err error) {
	if err == nil {
		if logErr := s.SendLogInfo(fmt.Sprintf("Command completed: %s", commandPath), map[string]any{
			"tool":                    name,
			objects.FieldKeyCommand:   commandPath,
			objects.FieldKeyOperation: "cli_command",
		}); logErr != nil {
			logging.LogSwallowedError(logErr)
		}
		return
	}

	if s.isCriticalError(err) {
		clientID := s.resolveToolErrorClientID()
		if sendErr := s.SendCriticalError(
			err,
			"error",
			"tool_execution",
			fmt.Sprintf("Tool execution failed: %s", name),
			[]string{
				"Check the command syntax and parameters",
				"Verify you have the necessary permissions for this operation",
				"Review system logs for detailed error information",
				"Check system health using zqk_system_status",
			},
			map[string]any{
				"tool":                    name,
				objects.FieldKeyCommand:   commandPath,
				objects.FieldKeyOperation: "cli_command",
			},
			clientID,
			false,
		); sendErr != nil {
			logging.LogSwallowedError(sendErr)
		}
	}

	if logErr := s.SendLogError(fmt.Sprintf("Command failed: %s", commandPath), map[string]any{
		"tool":                    name,
		objects.FieldKeyCommand:   commandPath,
		"error":                   err.Error(),
		objects.FieldKeyOperation: "cli_command",
	}); logErr != nil {
		logging.LogSwallowedError(logErr)
	}
}

func (s *Server) emitCLIToolCompletionEvent(name string, err error) {
	if s.eventEmitter == nil {
		return
	}
	eventType := EventTypeToolCompleted
	statusLabel := "completed"
	severity := "info"
	errMsg := ""
	if err != nil {
		eventType = EventTypeToolFailed
		statusLabel = "failed"
		severity = "error"
		errMsg = err.Error()
	}
	s.eventEmitter.Emit(&Event{
		Type:    eventType,
		Message: fmt.Sprintf("Tool execution %s: %s", statusLabel, name),
		Fields: map[string]any{
			"tool":  name,
			"error": errMsg,
		},
		Severity: severity,
	})
}

func (s *Server) executeCLIToolCall(ctx context.Context, name, commandPath string, args map[string]any) (any, error) {
	if err := s.validateCLIToolAccess(ctx, commandPath, args); err != nil {
		return nil, err
	}
	prepareCLIToolCommandPathArg(commandPath, args)

	if logErr := s.SendLogInfo(fmt.Sprintf("Executing command: %s", commandPath), map[string]any{
		"tool":                    name,
		objects.FieldKeyCommand:   commandPath,
		objects.FieldKeyOperation: "cli_command",
	}); logErr != nil {
		logging.LogSwallowedError(logErr)
	}

	execCtx, cancel := s.buildCLIToolExecContext(ctx)
	defer cancel()

	result, err := s.executeCLICommandWithContext(execCtx, args)
	s.reportCLIToolOutcome(name, commandPath, err)
	s.emitCLIToolCompletionEvent(name, err)
	return result, err
}

func (s *Server) suggestSimilarToolNames(name string) []string {
	var suggestions []string
	s.withToolExecRLock(&s.toolsMu, "mcp_server_suggest_tools", func() {
		for registeredName := range s.tools {
			if strings.Contains(registeredName, name) || strings.Contains(name, registeredName) {
				suggestions = append(suggestions, registeredName)
			}
		}
	})
	return suggestions
}

// handleToolCallWithContext handles a tool call with context for cancellation
func (s *Server) handleToolCallWithContext(ctx context.Context, rawName string, args map[string]any) (any, error) {
	ctx = EnsureContext(ctx)

	name := strings.ReplaceAll(rawName, " ", "_")
	toolPrefix := GetToolPrefix()
	toolSuffix := strings.TrimPrefix(name, toolPrefix)

	if err := s.checkToolEnabled(rawName, name, toolSuffix); err != nil {
		return nil, err
	}

	if s.eventEmitter != nil {
		s.eventEmitter.Emit(&Event{
			Type:     EventTypeToolStarted,
			Message:  fmt.Sprintf("Tool execution started: %s", name),
			Fields:   map[string]any{"tool": name},
			Severity: "info",
		})
	}

	canonical := toolSuffix
	if aliasTarget, ok := legacyToolAliases[name]; ok {
		canonical = aliasTarget
	}
	if dispatcher, ok := builtInToolDispatchers[canonical]; ok {
		return dispatcher(ctx, s, name, args)
	}

	if customHandler := s.lookupCustomToolHandler(name, toolSuffix); customHandler != nil {
		return customHandler(ctx, args)
	}

	if commandPath, isCLITool := s.resolveCLIToolCommandPath(name); isCLITool {
		return s.executeCLIToolCall(ctx, name, commandPath, args)
	}

	if suggestions := s.suggestSimilarToolNames(name); len(suggestions) > 0 {
		return nil, errfmt.Errorf("Tool '%s' not found. Did you mean: %s? Use exact names.", rawName, strings.Join(suggestions, ", "))
	}
	return nil, errfmt.Errorf("Tool '%s' not found.", rawName)
}

// executeCLICommandWithContext executes a CLI command via MCP bridge with context.
func (s *Server) executeCLICommandWithContext(ctx context.Context, args map[string]any) (any, error) {
	secCtx := s.effectiveSecurityContext(ctx)
	return executeCLICommandWithContextForServer(ctx, args, secCtx, s.GetProjectRoot(), s.GetPermissionCache(), s)
}

// BootstrapCLITools bootstraps CLI tools during initialization.
// This is called automatically if rootCommand and secCtx are set.
// Can also be called manually before Serve() to pre-register tools.
func (s *Server) BootstrapCLITools() error {
	return bootstrapCLIToolsForServerWithConfig(s, s.GetRootCommand(), s.GetSecurityContext(), s.GetProjectRoot(), s.GetConfig())
}
