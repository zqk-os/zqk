package rootruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	// ProfileHuman is the default human-readable logging/output profile.
	ProfileHuman = "human"
	// ProfileMCP is the JSON-RPC safe MCP logging/output profile.
	ProfileMCP = "mcp"
	// ProfileSystem is the structured system logging profile.
	ProfileSystem = "system"
	// ProfileAIAgent is the JSONL agent logging/output profile.
	ProfileAIAgent = "ai-agent"
	// ProfileDebug is the verbose compact debugging profile.
	ProfileDebug = "debug"

	nonBlockingWarningExitCode = 3
)

// ExitCodeFromError maps a command error to a process exit code.
func ExitCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	var exitCoder interface{ ExitCode() int }
	if errors.As(err, &exitCoder) {
		return exitCoder.ExitCode()
	}
	return 1
}

// IsTimeoutHookSyntheticError reports whether err was synthesized by the timeout
// hook when a command deadline expired or was interrupted before Cobra printed it.
func IsTimeoutHookSyntheticError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "command timed out") ||
		strings.Contains(msg, "command context cancelled") ||
		strings.Contains(msg, "command interrupted")
}

// IsNonBlockingWarningError reports whether err represents exit code 3 advisory findings.
func IsNonBlockingWarningError(err error) bool {
	if err == nil {
		return false
	}
	var exitCoder interface{ ExitCode() int }
	return errors.As(err, &exitCoder) && exitCoder.ExitCode() == nonBlockingWarningExitCode
}

// IsExpectedObjectNotFound reports whether err is a benign object/auth miss rather than a crash.
func IsExpectedObjectNotFound(err error) bool {
	if storage.IsExpectedObjectGetMiss(err) {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Recycle/MCP bootstrap: IDE reconnects as ACC-system or with no token.
	return strings.Contains(msg, "account acc-system not found") ||
		strings.Contains(msg, "missing token in")
}

// IsInformationalCommandError reports whether err is a client/routing/syntax error.
func IsInformationalCommandError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "semantic routing failed") ||
		strings.Contains(msg, "could not semantically resolve") ||
		strings.Contains(msg, "unknown command") ||
		strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "flag provided but not defined")
}

// ResolveErrorLoggingProfile selects the logging profile used when reporting execution errors.
// MCP subprocess mode always forces ProfileMCP so errors go to stderr and never pollute JSON-RPC stdout.
func ResolveErrorLoggingProfile(contextFlag, mcpAccountID, defaultProfile string) string {
	profile := strings.TrimSpace(defaultProfile)
	if profile == "" {
		profile = ProfileHuman
	}
	if trimmed := strings.TrimSpace(contextFlag); trimmed != "" {
		profile = trimmed
	}
	if strings.TrimSpace(mcpAccountID) != "" {
		profile = ProfileMCP
	}
	return profile
}

// ReportExecutionError classifies and emits a command failure via the structured logger and stderr.
func ReportExecutionError(err error, profile string, stderr io.Writer) {
	if err == nil {
		return
	}
	if strings.TrimSpace(profile) == "" {
		profile = ProfileHuman
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	// Help/version skips file-logging init; Fluent may have no sink. Always emit via
	// a stderr logger so agents/operators see the failure instead of a silent exit 1.
	bgCtx := context.Background() // Background: root logger formatter
	stderrLogger := logging.NewLogger(stderr, logging.ErrorLevel, logging.NewTextFormatter(bgCtx))
	logger := logging.GetLoggerFromProfile(profile)

	switch {
	case IsExpectedObjectNotFound(err):
		logging.Fluent(stderrLogger).Warn("Expected client miss").WithError(err).Log()
	case IsNonBlockingWarningError(err):
		logging.Fluent(logger).Info("Command completed with non-blocking warnings").WithError(err).Log()
	case IsInformationalCommandError(err):
		infoStderr := logging.NewLogger(stderr, logging.InfoLevel, logging.NewTextFormatter(bgCtx))
		logging.Fluent(infoStderr).Info("Command execution unfulfilled").WithError(err).Log()
		logging.Fluent(logger).Info("Command execution unfulfilled").WithError(err).Log()
	default:
		if profile != ProfileHuman {
			logging.Fluent(stderrLogger).Error("ZQK_EXECUTION_ERR", err).Log()
		} else if IsTimeoutHookSyntheticError(err) {
			if _, werr := fmt.Fprintf(stderr, "Error: %v\n", err); werr != nil {
				logging.LogSwallowedError(werr)
			}
		}
		logging.Fluent(logger).Error("Command execution failed", err).Log()
	}
}
