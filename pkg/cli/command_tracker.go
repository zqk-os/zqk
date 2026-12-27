package cli

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectrecord"
)

// cmdExecTrackerKey is the context key for CommandExecutionTracker (empty struct; avoids string-key collisions).
type cmdExecTrackerKey struct{}

// CommandExecutionTracker tracks command execution with complete traceability
type CommandExecutionTracker struct {
	mu sync.RWMutex

	// Command information
	Command       string
	NormalizedCmd string
	Args          []string
	Flags         map[string]any

	// Execution context
	PriorityPlan string
	Workstream   string
	Milestone    string

	// Actor information
	ActorID    string
	ActorRoles []string

	// Timing
	StartTime time.Time
	EndTime   time.Time

	// State changes
	ObjectsCreated []string
	ObjectsUpdated []string
	ObjectsDeleted []string

	// Outcome
	Success    bool
	Advisory   bool
	ExitCode   int
	ErrorClass string
	Error      string
	TimedOut   bool
}

// NewCommandExecutionTracker creates a new command execution tracker
func NewCommandExecutionTracker() *CommandExecutionTracker {
	return &CommandExecutionTracker{
		StartTime:      time.Now(),
		Flags:          make(map[string]any),
		ObjectsCreated: []string{},
		ObjectsUpdated: []string{},
		ObjectsDeleted: []string{},
	}
}

func runInSystemLock(mu sync.Locker, operation string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		mu,
		operation,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func runInSystemRLock(mu *sync.RWMutex, operation string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		mu,
		operation,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

// SetCommand sets the command information
func (t *CommandExecutionTracker) SetCommand(command string, args []string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetCommand, func() {
		t.Command = command
		t.Args = slices.Clone(args)
	})
}

// SetNormalizedCommand sets the normalized command
func (t *CommandExecutionTracker) SetNormalizedCommand(normalizedCmd string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetNormalized, func() {
		t.NormalizedCmd = normalizedCmd
	})
}

// SetContext sets the execution context
func (t *CommandExecutionTracker) SetContext(priorityPlan, workstream, milestone string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetContext, func() {
		t.PriorityPlan = priorityPlan
		t.Workstream = workstream
		t.Milestone = milestone
	})
}

// SetActor sets the actor information
func (t *CommandExecutionTracker) SetActor(actorID string, roles []string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetActor, func() {
		t.ActorID = actorID
		t.ActorRoles = slices.Clone(roles)
	})
}

// SetFlags sets the command flags
func (t *CommandExecutionTracker) SetFlags(flags map[string]any) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetFlags, func() {
		t.Flags = maps.Clone(flags)
	})
}

// RecordObjectCreated records an object creation
func (t *CommandExecutionTracker) RecordObjectCreated(objectID string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerRecordCreated, func() {
		t.ObjectsCreated = append(t.ObjectsCreated, objectID)
	})
}

// RecordObjectUpdated records an object update
func (t *CommandExecutionTracker) RecordObjectUpdated(objectID string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerRecordUpdated, func() {
		t.ObjectsUpdated = append(t.ObjectsUpdated, objectID)
	})
}

// RecordObjectDeleted records an object deletion
func (t *CommandExecutionTracker) RecordObjectDeleted(objectID string) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerRecordDeleted, func() {
		t.ObjectsDeleted = append(t.ObjectsDeleted, objectID)
	})
}

// SetOutcome sets the command execution outcome
func (t *CommandExecutionTracker) SetOutcome(success bool, exitCode int, err error, timedOut bool) {
	if t == nil {
		return
	}
	runInSystemLock(&t.mu, LockNameCommandTrackerSetOutcome, func() {
		t.EndTime = time.Now()
		t.Success = success
		t.Advisory = IsAdvisoryExit(err, exitCode, timedOut)
		t.ExitCode = exitCode
		t.ErrorClass = ClassifyCommandError(err, exitCode, timedOut)
		if err != nil {
			t.Error = err.Error()
		}
		t.TimedOut = timedOut
	})
}

// ToCommandMetric converts the tracker to a CommandMetric
func (t *CommandExecutionTracker) ToCommandMetric() *CommandMetric {
	if t == nil {
		return nil
	}
	var objectsCreated, objectsUpdated, objectsDeleted, actorRoles []string
	var command, normalizedCmd, priorityPlan, workstream, milestone, actorID, errorStr, errorClass string
	var success, advisory bool
	var exitCode int
	var timedOut bool
	var startTime, endTime time.Time
	var args []string
	var flags map[string]any
	runInSystemRLock(&t.mu, LockNameCommandTrackerToMetric, func() {
		// Copy slices to avoid race conditions
		objectsCreated = make([]string, len(t.ObjectsCreated))
		copy(objectsCreated, t.ObjectsCreated)
		objectsUpdated = make([]string, len(t.ObjectsUpdated))
		copy(objectsUpdated, t.ObjectsUpdated)
		objectsDeleted = make([]string, len(t.ObjectsDeleted))
		copy(objectsDeleted, t.ObjectsDeleted)
		actorRoles = make([]string, len(t.ActorRoles))
		copy(actorRoles, t.ActorRoles)
		command = t.Command
		normalizedCmd = t.NormalizedCmd
		priorityPlan = t.PriorityPlan
		workstream = t.Workstream
		milestone = t.Milestone
		actorID = t.ActorID
		success = t.Success
		advisory = t.Advisory
		exitCode = t.ExitCode
		errorClass = t.ErrorClass
		errorStr = t.Error
		timedOut = t.TimedOut
		startTime = t.StartTime
		endTime = t.EndTime
		args = slices.Clone(t.Args)
		flags = maps.Clone(t.Flags)
	})

	return &CommandMetric{
		Command:        command,
		NormalizedCmd:  normalizedCmd,
		Duration:       endTime.Sub(startTime),
		StartTime:      startTime,
		EndTime:        endTime,
		Success:        success,
		Advisory:       advisory,
		ExitCode:       exitCode,
		ErrorClass:     errorClass,
		Error:          errorStr,
		TimedOut:       timedOut,
		Timestamp:      startTime,
		Args:           args,
		Flags:          flags,
		PriorityPlan:   priorityPlan,
		Workstream:     workstream,
		Milestone:      milestone,
		ActorID:        actorID,
		ActorRoles:     actorRoles,
		ObjectsCreated: objectsCreated,
		ObjectsUpdated: objectsUpdated,
		ObjectsDeleted: objectsDeleted,
	}
}

// ExtractFlagsFromCommand extracts flags from a cobra command
func ExtractFlagsFromCommand(cmd *cobra.Command) map[string]any {
	flags := make(map[string]any)
	if cmd == nil || cmd.Flags() == nil {
		return flags
	}

	// Get all flags
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if flag == nil || flag.Value == nil {
			return
		}
		if flag.Changed {
			switch flag.Value.Type() {
			case "string":
				if val, err := cmd.Flags().GetString(flag.Name); err == nil {
					flags[flag.Name] = val
				}
			case "bool":
				if val, err := cmd.Flags().GetBool(flag.Name); err == nil {
					flags[flag.Name] = val
				}
			case "int":
				if val, err := cmd.Flags().GetInt(flag.Name); err == nil {
					flags[flag.Name] = val
				}
			case "stringSlice":
				if val, err := cmd.Flags().GetStringSlice(flag.Name); err == nil {
					flags[flag.Name] = val
				}
			case "duration":
				// Duration flags need special handling
				if val, err := cmd.Flags().GetDuration(flag.Name); err == nil {
					flags[flag.Name] = val
				}
			default:
				// For unknown types, just record that the flag was set
				flags[flag.Name] = true
			}
		}
	})

	return flags
}

// GetTrackerFromContext gets the command execution tracker from context
func GetTrackerFromContext(ctx context.Context) *CommandExecutionTracker {
	if ctx == nil {
		return nil
	}
	if tracker, ok := ctx.Value(cmdExecTrackerKey{}).(*CommandExecutionTracker); ok {
		return tracker
	}
	return nil
}

// WithTracker adds a command execution tracker to context
func WithTracker(ctx context.Context, tracker *CommandExecutionTracker) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tracker == nil {
		return ctx
	}
	ctx = context.WithValue(ctx, cmdExecTrackerKey{}, tracker)
	return objectrecord.WithRecorder(ctx, tracker)
}

// NormalizeCommand normalizes a command for metrics tracking
// This is a public wrapper around the internal normalization logic
func NormalizeCommand(command string, args []string) string {
	hook := GetTimeoutHook()
	return hook.normalizeCommand(command, args)
}
