package automation

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

func buildLintBypassAuditOptions(projectRoot, gitUser, gitEmail, commitMessage string, stagedFiles []string) *storage.AuditEventOptions {
	actor := gitUser
	if actor == emptyValue {
		actor = "unknown"
	}
	if gitEmail != emptyValue {
		actor = fmt.Sprintf("%s <%s>", actor, gitEmail)
	}

	operation := "Lint checks bypassed with --no-verify flag"
	if commitMessage != emptyValue {
		// Truncate commit message safely along UTF-8 rune boundaries
		msgPreview := truncateUTF8(commitMessage, 100)
		if utf8.RuneCountInString(commitMessage) > 100 {
			msgPreview += "..."
		}
		operation = fmt.Sprintf("Lint checks bypassed: %s", msgPreview)
	}

	metadata := map[string]any{
		automationAuditKeySource:      automationSourceGitHook,
		automationAuditKeyProjectRoot: projectRoot,
		"git_user":                    gitUser,
		"git_email":                   gitEmail,
		"commit_message":              commitMessage,
		"staged_files":                stagedFiles,
		"file_count":                  len(stagedFiles),
	}

	return &storage.AuditEventOptions{
		EventType:  automationAuditCodeQualityBypass,
		Operation:  operation,
		TargetKind: automationTargetKindLint,
		Severity:   automationSeverityMedium, // Medium severity - code quality concern
		Metadata:   metadata,
		CreatedBy:  actor, // Git user info as actor
	}
}

// emitLintBypassAuditEventViaCoordinator emits lint bypass audit events via the coordination system
// This replaces direct CreateLintBypassAuditEvent calls
func emitLintBypassAuditEventViaCoordinator(
	ctx context.Context,
	projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	gitUser, gitEmail, commitMessage string,
	stagedFiles []string,
	profile string, // CLI context profile for logging format
) {
	if projectRoot == emptyValue || projectRoot == "." {
		// Best effort - skip if no project root
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	options := buildLintBypassAuditOptions(projectRoot, gitUser, gitEmail, commitMessage, stagedFiles)

	ctx, coordinator, auditMetadata := cli.InitAuditCoordination(ctx, projectRoot, storageProvider, profile, options.Metadata)
	if coordinator == nil {
		return
	}
	auditMetadata[automationAuditKeyEventType] = options.EventType
	auditMetadata[automationAuditKeyOperation] = options.Operation
	auditMetadata[automationAuditKeySeverity] = options.Severity
	auditMetadata[automationAuditKeyTargetKind] = options.TargetKind
	if options.TargetID != emptyValue {
		auditMetadata[automationAuditKeyTargetID] = options.TargetID
	}
	if options.TargetPath != emptyValue {
		auditMetadata[automationAuditKeyTargetPath] = options.TargetPath
	}

	// Create event data
	eventData := &coordination.EventData{
		LoggingFields: nil, // Lint bypass events don't need logging fields
		AuditMetadata: auditMetadata,
		MetricsData:   nil, // Lint bypass events don't create metrics
	}

	// Determine status based on event type
	status := automationStatusComplete

	// Create operation ID from event type (UTF-8 rune-safe truncation)
	operationID := truncateUTF8(
		fmt.Sprintf("lint_bypass_%s", strings.Join(stagedFiles[:minInt(3, len(stagedFiles))], "_")),
		50,
	)

	// Create event context (only audit channel enabled)
	eventCtx := coordination.NewEventContext(operationID, automationEventTypeLintBypass, status).
		WithEventData(eventData).
		WithContext(ctx).
		WithChannels(false, true, false, false) // Only audit, no logging/metrics/operational

	// Emit via coordinator (async, non-blocking)
	lintBypassEmitWg.Add(1)
	goroutinelabels.NewGoroutine("lint_bypass_event_emitter", "emitting lint bypass event").
		StartSimple(func() {
			defer lintBypassEmitWg.Done()
			if err := coordinator.Emit(ctx, eventCtx); err != nil {
				logger := logging.GetLoggerFromProfile(profile)
				logging.Fluent(logger).Debug("failed to emit lint bypass audit event").WithError(err).Log()
			}
		})
}

var lintBypassEmitWg sync.WaitGroup

// waitForLintBypassEmissions waits for all async lint-bypass coordinator emissions to finish.
func waitForLintBypassEmissions() {
	lintBypassEmitWg.Wait()
}

// truncateUTF8 truncates s to at most maxRunes Unicode code points without splitting multi-byte runes.
func truncateUTF8(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := 0
	for idx := range s {
		if runes == maxRunes {
			return s[:idx]
		}
		runes++
	}
	return s
}

// minInt returns the minimum of two integers
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
