package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// handleToolsCall handles the tools/call method
func (s *Server) handleToolsCall(ctx context.Context, _ string, params json.RawMessage) (any, error) {
	if !s.initialized.Load() {
		return nil, &JSONRPCError{
			Code:    NotInitialized,
			Message: "Not initialized",
		}
	}

	// Ensure tool execution cannot hang: use bounded context when request has no deadline
	ctx = EnsureContext(ctx)
	if ctx.Err() != nil {
		s.traceLogf("[MCP_ERROR] tools/call request ctx already done before exec: err=%v", ctx.Err())
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, MaxToolCallDuration)
		defer cancel()
	}

	var toolParams ToolCallParams
	if err := json.Unmarshal(params, &toolParams); err != nil {
		return nil, &JSONRPCError{
			Code:    ParseError,
			Message: "Parse error",
		}
	}

	clientTag := emptyValue
	if clientIDWithRole := s.getClientIDWithRole(); clientIDWithRole != emptyValue {
		clientTag = fmt.Sprintf(" client_id=%s", clientIDWithRole)
	}
	if s.getTraceWriter() != nil {
		s.traceLogf("[MCP_TRACE] → Tool call started: tool=%s%s", toolParams.Name, clientTag)
	}

	startTime := time.Now()
	result, err := s.handleToolCallWithContext(ctx, toolParams.Name, toolParams.Arguments)
	duration := time.Since(startTime)

	s.recordToolsCallEvent(toolParams.Name, duration, err)
	s.logToolsCallOutcome(toolParams.Name, duration, clientTag, err)

	if err != nil {
		return s.buildToolsCallErrorResponse(err, result)
	}

	resultJSON, err := json.Marshal(result)
	if err != nil {
		return nil, &JSONRPCError{
			Code:    InternalError,
			Message: fmt.Sprintf("failed to marshal result: %v", err),
		}
	}

	formatHint := emptyValue
	isError := false
	if resultMap, ok := result.(map[string]any); ok {
		if format := objects.GetString(resultMap, objects.FieldKeyFormat); format != emptyValue {
			formatHint = format
		}
		if success, hasSuccess := resultMap["success"].(bool); hasSuccess && !success {
			isError = true
		}
	}

	return ToolCallResult{
		Content: s.buildToolCallContent(string(resultJSON), formatHint),
		IsError: isError,
	}, nil
}

func (s *Server) recordToolsCallEvent(toolName string, duration time.Duration, err error) {
	eventCtx := s.getClientEventContext()
	fields := map[string]any{
		"tool":     toolName,
		"duration": duration.String(),
		"success":  err == nil,
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	eventCtx.RecordEvent("tools_call", fields)
}

func (s *Server) logToolsCallOutcome(toolName string, duration time.Duration, clientTag string, err error) {
	if err == nil {
		s.traceLogf("[MCP_TRACE] ← Tool call completed: tool=%s, duration=%v%s", toolName, duration, clientTag)
		return
	}
	errorStr := err.Error()
	isAuthError := strings.Contains(errorStr, "Command not allowed") ||
		strings.Contains(errorStr, "Write operation not allowed") ||
		strings.Contains(errorStr, "Format not allowed") ||
		strings.Contains(errorStr, "is not enabled in MCP tool profile") ||
		strings.Contains(errorStr, "is not enabled by active MCP tool allowlist")
	if isAuthError {
		s.traceLogf("[MCP_DEBUG] → Tool call denied: tool=%s, duration=%v, reason=%v%s", toolName, duration, err, clientTag)
		return
	}
	if s.getTraceWriter() != nil {
		s.traceLogf("[MCP_ERROR] "+strutil.GlyphFailure+" Tool call failed: tool=%s, duration=%v, error=%v%s", toolName, duration, err, clientTag)
	}
}

func (s *Server) buildToolsCallErrorResponse(err error, result any) (any, error) {
	elicitationError := &ElicitationError{}
	if errors.As(err, &elicitationError) {
		return nil, err
	}

	var jsonrpcErr *JSONRPCError
	if errors.As(err, &jsonrpcErr) && jsonrpcErr.Code == MethodNotFound {
		return nil, jsonrpcErr
	}

	if resultMap, ok := result.(map[string]any); ok {
		errorText := formatToolsCallError(err)
		if execErr := objects.GetString(resultMap, "execution_error"); execErr != emptyValue {
			errorText = execErr
		}

		var details []string
		for _, key := range []string{"stderr", "stdout", "parse_error"} {
			if val := objects.GetString(resultMap, key); val != emptyValue {
				details = append(details, fmt.Sprintf("%s: %s", key, val))
			}
		}
		if len(details) > 0 {
			errorText = fmt.Sprintf("%s\n%s", errorText, strings.Join(details, "\n"))
		}

		return ToolCallResult{
			Content: s.buildToolCallContent(errorText, objects.GetString(resultMap, objects.FieldKeyFormat)),
			IsError: true,
		}, nil
	}

	return ToolCallResult{
		Content: s.buildToolCallContent(formatToolsCallError(err), emptyValue),
		IsError: true,
	}, nil
}

// formatToolsCallError formats tool errors while preserving JSON-RPC Data fields
// (such as operation and reason on -32002 PermissionDenied) so callers see actionable detail.
func formatToolsCallError(err error) string {
	base := fmt.Sprintf("Error: %v", err)
	var jsonrpcErr *JSONRPCError
	if !errors.As(err, &jsonrpcErr) || jsonrpcErr == nil {
		return base
	}
	dataMap, ok := jsonrpcErr.Data.(map[string]any)
	if !ok || len(dataMap) == 0 {
		return base
	}
	op := strings.TrimSpace(objects.GetString(dataMap, objects.FieldKeyOperation))
	reason := strings.TrimSpace(objects.GetString(dataMap, "reason"))
	switch {
	case op != emptyValue && reason != emptyValue:
		return fmt.Sprintf("%s (operation=%s: %s)", base, op, reason)
	case reason != emptyValue:
		return fmt.Sprintf("%s (%s)", base, reason)
	case op != emptyValue:
		return fmt.Sprintf("%s (operation=%s)", base, op)
	default:
		return base
	}
}
