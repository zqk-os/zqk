package storage

import (
	"context"
	"fmt"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	// ProgressEventEmitter is an interface for emitting progress events through coordinator
	// This allows coordinator integration without creating import cycles
)

type ProgressEventEmitter interface {
	EmitProgress(ctx context.Context, operationID, operationType string, progress, total int, message string, fields map[string]any, emitAudit bool) error
	EmitStatusChange(ctx context.Context, operationID, operationType, oldStatus, newStatus, message string, fields map[string]any) error
	EmitError(ctx context.Context, operationID, operationType string, err error, message string, fields map[string]any) error
	EmitCompletion(ctx context.Context, operationID, operationType string, duration time.Duration, message string, fields map[string]any) error
}

// CLINotifier implements OperationNotifier for CLI output
// Requires a ProgressEventEmitter for unified observability through coordinator
type CLINotifier struct {
	verbose        bool
	quiet          bool
	mu             sync.RWMutex
	logger         *logging.EventLogger
	progressLogger logging.ProgressLogger
	progress       map[string]*ProgressTracker
	eventEmitter   ProgressEventEmitter // Required event emitter for coordinator integration
	profile        string               // CLI profile for coordinator events
}

// ProgressTracker tracks progress for an operation
type ProgressTracker struct {
	OperationID string
	ObjectID    string
	Type        OperationType
	Progress    int
	Message     string
	LastUpdate  time.Time
}

// NewCLINotifier creates a new CLI notifier
// eventEmitter is required - all progress events are emitted through it via coordinator
func NewCLINotifier(verbose, quiet bool, eventEmitter ProgressEventEmitter) (*CLINotifier, error) {
	if eventEmitter == nil {
		return nil, fmt.Errorf("%s", ConstMiscClinotifierRequiresAProgresseventemitter)
	}
	// Use system context for CLI notifier initialization
	ctx := pkgctx.NewSystemContext()
	eventLogger := logging.NewEventLogger(ctx)

	// Get the underlying logger to create a progress logger
	// Determine formatter based on context/profile
	var progressFormatter logging.ProgressFormatter
	var profile string
	loggingCtx := pkgctx.GetLoggingContext(ctx)
	if loggingCtx != nil {
		profile = string(loggingCtx.Profile)
		switch loggingCtx.Profile {
		case pkgctx.ProfileMCP, pkgctx.ProfileAIAgent:
			// Use JSON formatter for MCP/AI agent profiles (structured output)
			progressFormatter = logging.NewJSONProgressFormatter()
		case pkgctx.ProfileDebug:
			// Use compact formatter for debug profile
			progressFormatter = logging.NewCompactProgressFormatter()
		default:
			// Use text formatter for human profile (default)
			progressFormatter = logging.NewTextProgressFormatter()
		}
	} else {
		// Default to text formatter if no context
		progressFormatter = logging.NewTextProgressFormatter()
		profile = string(pkgctx.ProfileHuman)
		loggingCtx = pkgctx.NewLoggingContext(pkgctx.ProfileHuman)
	}

	// Get logger from context to create progress logger
	// Use ctx from NewCLINotifier for formatter context propagation
	baseLogger := logging.GetLoggerFromLoggingContext(ctx, loggingCtx)
	if baseLogger == nil {
		// Fallback to default logger
		baseLogger = logging.GetLoggerFromLoggingContext(ctx,
			pkgctx.NewLoggingContext(pkgctx.ProfileHuman))
	}

	progressLogger := logging.NewProgressLogger(baseLogger, progressFormatter)

	return &CLINotifier{
		verbose:        verbose,
		quiet:          quiet,
		logger:         eventLogger,
		progressLogger: progressLogger,
		progress:       make(map[string]*ProgressTracker),
		eventEmitter:   eventEmitter,
		profile:        profile,
	}, nil
}

// NotifyProgress sends a progress update
// Also emits progress event through coordinator if available
func (n *CLINotifier) NotifyProgress(op *Operation, progress int, message string) error {
	if n.quiet {
		return nil
	}

	var tracker *ProgressTracker
	runStorageLock(&n.mu, locknames.LockNameCliNotifierProgress, func() {
		var exists bool
		tracker, exists = n.progress[op.ID]
		if !exists {
			tracker = &ProgressTracker{
				OperationID: op.ID,
				ObjectID:    op.ObjectID,
				Type:        op.Type,
			}
			n.progress[op.ID] = tracker
		}
		tracker.Progress = progress
		tracker.Message = message
		tracker.LastUpdate = time.Now()
	})

	// Use progress logger instead of direct fmt.Fprintf
	// This ensures compliance with POL-CODE-007 (All Output Through Logging Framework)
	n.progressLogger.Progress(op.ID, progress, message,
		logging.ObjectIDField(op.ObjectID),
		logging.String(ConstMiscOperationType, string(op.Type)))

	// Determine if this is a milestone (25%, 50%, 75%, 100%)
	emitAudit := progress == 25 || progress == 50 || progress == 75 || progress == 100
	n.emitOperationEvent(op, func(ctx context.Context, fields map[string]any) error {
		return n.eventEmitter.EmitProgress(ctx, op.ID, string(op.Type), progress, 100, message, fields, emitAudit)
	})

	return nil
}

// NotifyStatus sends a status change notification.
// Also emits status change event through coordinator if available.
func (n *CLINotifier) NotifyStatus(op *Operation, oldStatus, newStatus OperationStatus) error {
	if n.quiet {
		return nil
	}

	// Use progress logger instead of direct fmt.Fprintf
	// This ensures compliance with POL-CODE-007 (All Output Through Logging Framework)
	n.progressLogger.Status(op.ID, string(oldStatus), string(newStatus),
		logging.ObjectIDField(op.ObjectID),
		logging.String(ConstMiscOperationType, string(op.Type)))

	n.emitOperationEvent(op, func(ctx context.Context, fields map[string]any) error {
		return n.eventEmitter.EmitStatusChange(ctx, op.ID, string(op.Type), string(oldStatus), string(newStatus), "", fields)
	})

	return nil
}

// NotifyError sends an error notification.
// Also emits error event through coordinator if available.
func (n *CLINotifier) NotifyError(op *Operation, err error) error {
	if n.quiet {
		return nil
	}

	// Use event logger for errors (errors should be logged, not just progress)
	// This ensures compliance with POL-CODE-007 (All Output Through Logging Framework)
	StorageLog(n.logger.Logger()).Error(LogEventStorageCLINotifierOperationFailedErr, err).
		String("operation_id", op.ID).
		ObjectID(op.ObjectID).
		String(ConstMiscOperationType, string(op.Type)).
		Log()

	n.emitOperationEvent(op, func(ctx context.Context, fields map[string]any) error {
		return n.eventEmitter.EmitError(ctx, op.ID, string(op.Type), err, ConstMiscOperationFailed, fields)
	})

	return nil
}

// NotifyCompletion sends a completion notification.
// Also emits completion event through coordinator if available.
func (n *CLINotifier) NotifyCompletion(op *Operation) error {
	if n.quiet {
		return nil
	}

	var duration time.Duration
	runStorageLock(&n.mu, locknames.LockNameCliNotifierComplete, func() {
		if tracker, exists := n.progress[op.ID]; exists {
			duration = time.Since(tracker.LastUpdate)
			delete(n.progress, op.ID)
		}
	})

	// Use progress logger for completion (100% progress)
	// This ensures compliance with POL-CODE-007 (All Output Through Logging Framework)
	n.progressLogger.Progress(op.ID, 100, "Completed",
		logging.ObjectIDField(op.ObjectID),
		logging.String(ConstMiscOperationType, string(op.Type)))

	n.emitOperationEvent(op, func(ctx context.Context, fields map[string]any) error {
		return n.eventEmitter.EmitCompletion(ctx, op.ID, string(op.Type), duration, ConstMiscOperationCompleted, fields)
	})

	return nil
}

func (n *CLINotifier) emitOperationEvent(op *Operation, emit func(ctx context.Context, fields map[string]any) error) {
	ctx := pkgctx.NewSystemContext()
	fields := map[string]any{
		"object_id":            op.ObjectID,
		ConstMiscOperationType: string(op.Type),
	}
	if err := emit(ctx, fields); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

// GetProgress returns current progress for all operations.
func (n *CLINotifier) GetProgress() map[string]*ProgressTracker {
	var result map[string]*ProgressTracker
	runStorageRLock(&n.mu, locknames.LockNameCliNotifierGetProgress, func() {
		result = make(map[string]*ProgressTracker, len(n.progress))
		for k, v := range n.progress {
			result[k] = v
		}
	})
	return result
}
