package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// isCriticalError checks if an error is critical based on error codes
// This is more reliable than string matching and can be configured externally
// Checks JSONRPCError codes first, then falls back to configurable critical error codes
func (s *Server) isCriticalError(err error) bool {
	if err == nil {
		return false
	}

	// Check if it's a JSONRPCError and use its code

	// Check if error wraps a JSONRPCError (common pattern)
	var jsonrpcErr *JSONRPCError
	if errors.As(err, &jsonrpcErr) {
		return s.isCriticalErrorCode(jsonrpcErr.Code)
	}

	// For non-JSONRPCError errors, we can't determine criticality from code
	// Return false to avoid false positives (string matching was too broad)
	return false
}

// isCriticalErrorCode checks if an error code is considered critical
// Uses the structured error code system from error_codes.go
func (s *Server) isCriticalErrorCode(code int) bool {
	// First check if config has custom critical error codes
	criticalCodes := s.getCriticalErrorCodes()
	if len(criticalCodes) > 0 {
		for _, criticalCode := range criticalCodes {
			if code == criticalCode {
				return true
			}
		}
		return false
	}

	// Use the structured error code system's criticality determination
	return IsCriticalErrorCode(code)
}

// getCriticalErrorCodes returns the list of critical error codes from config
// This allows external configuration of which error codes are considered critical
func (s *Server) getCriticalErrorCodes() []int {
	cfg := s.GetConfig()
	if cfg == nil || len(cfg.MCPServer.ErrorHandling.CriticalErrorCodes) == 0 {
		return nil // Use defaults
	}
	return cfg.MCPServer.ErrorHandling.CriticalErrorCodes
}

func criticalErrorLogLevel(severity string) LogLevel {
	switch strings.ToLower(severity) {
	case "warning":
		return LogLevelWarn
	case "fatal", "critical", "error":
		return LogLevelError
	default:
		return LogLevelError
	}
}

func (s *Server) persistCriticalErrorTracker(err error) {
	if s.initCtx == nil || s.initCtx.ProjectRoot == "" {
		return
	}
	trackerPath := filepath.Join(s.initCtx.ProjectRoot, paths.ProjectDataDir, paths.StateDir, "cap_failure_tracker.json")
	if dirErr := fileutil.EnsureDir(filepath.Dir(trackerPath)); dirErr != nil {
		logging.LogSwallowedError(dirErr)
		return
	}

	var tracker struct {
		ConsecutiveFailures int    `json:"consecutive_failures"`
		LastFailure         string `json:"last_failure"`
		LastStage           string `json:"last_stage"`
		LastError           string `json:"last_error"`
		AgentEscalations    int    `json:"agent_escalations"`
		LastAgentEscalation string `json:"last_agent_escalation,omitempty"`
		LastHumanEscalation string `json:"last_human_escalation,omitempty"`
	}

	if data, readErr := fileutil.ReadFile(trackerPath); readErr == nil {
		if unmarshalErr := json.Unmarshal(data, &tracker); unmarshalErr != nil {
			logging.LogSwallowedError(unmarshalErr)
		}
	}

	tracker.ConsecutiveFailures++
	tracker.LastFailure = time.Now().UTC().Format(time.RFC3339)
	tracker.LastStage = "mcp_server"
	tracker.LastError = err.Error()

	if data, marshalErr := json.MarshalIndent(tracker, "", "  "); marshalErr == nil {
		if writeErr := fileutil.WriteSecureFile(trackerPath, data); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}
}

func formatCriticalErrorNotification(err error, category, message string, instructions []string) string {
	var fullMessage strings.Builder
	fmt.Fprintf(&fullMessage, strutil.GlyphWarning+" %s Error: %s\n\n", strings.ToUpper(category), message)
	fmt.Fprintf(&fullMessage, "Error details: %s\n\n", err.Error())

	if len(instructions) > 0 {
		fullMessage.WriteString("To resolve this issue:\n")
		for i, instruction := range instructions {
			fmt.Fprintf(&fullMessage, "%d. %s\n", i+1, instruction)
		}
		fullMessage.WriteString("\n")
	}

	fullMessage.WriteString("The server will continue operating, but some operations may be limited.")
	return fullMessage.String()
}

// SendCriticalError sends a critical error notification with helpful instructions
// This provides better user experience by sending actionable error messages via notifications
// instead of just failing silently or with cryptic error codes
// severity: "error", "warning", "critical", "fatal"
// category: e.g., "authentication", "authorization", "storage", "configuration", "tool_execution"
// clientID: optional client ID to route notification to specific client (empty string = use current/default client)
// suppressNotification: if true, only logs the error without sending a notification message
//
//	This is useful for errors that occur during initialization or in contexts where
//	notifications aren't appropriate (e.g., expected validation errors)
func (s *Server) SendCriticalError(err error, severity, category, message string, instructions []string, fields map[string]any, clientID string, suppressNotification bool) error {
	if err == nil {
		return nil
	}

	// Build fields for logging (always log, even if notification is suppressed)
	logFields := make(map[string]any)
	maps.Copy(logFields, fields)
	logFields[objects.FieldKeyCategory] = category
	logFields[objects.FieldKeySeverity] = severity
	logFields["error"] = err.Error()
	if clientID != emptyValue {
		logFields[objects.FieldKeyClientID] = clientID
	}

	// Always send log message (logging is context-independent)
	if logErr := s.SendLogMessage(criticalErrorLogLevel(severity), fmt.Sprintf("%s error: %s", category, err.Error()), logFields); logErr != nil {
		logging.LogSwallowedError(logErr)
	}

	// Check if we should send notification message
	// Suppress if explicitly requested or if context doesn't allow notifications
	if suppressNotification || !s.canSendNotifications() {
		return nil
	}

	// Persist critical error to cap_failure_tracker.json for failure observability
	s.persistCriticalErrorTracker(err)

	fullMessage := formatCriticalErrorNotification(err, category, message, instructions)

	// Send notification message to specific client or default to current connection
	messageType := fmt.Sprintf("%s_error", category)
	priority := severity
	if priority == emptyValue {
		priority = "high"
	}

	var notifyErr error
	if clientID != emptyValue {
		notifyErr = s.SendMessageToClientByID(clientID, fullMessage, messageType, priority)
	} else {
		notifyErr = s.SendMessageToClient(fullMessage, messageType, priority)
	}
	if notifyErr != nil {
		logging.LogSwallowedError(notifyErr)
	}

	return nil
}
