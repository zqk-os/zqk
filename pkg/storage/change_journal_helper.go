package storage

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	bldraudit "github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

var (
	changeJournalEntriesCreatedTotal atomic.Int64
	changeJournalEntriesFailedTotal  atomic.Int64
)

// GetChangeJournalHelperStats returns lifetime counters for created and failed change journal entries.
func GetChangeJournalHelperStats() (created, failed int64) {
	return changeJournalEntriesCreatedTotal.Load(), changeJournalEntriesFailedTotal.Load()
}

const (
	changeJournalKind            = MetricKindChangeJournalEntry
	changeJournalStatusCompleted = "completed"

	changeJournalFieldTitle = "title"

	logKeyChangeJournalID = "journal_id"
)

func normalizeChangeJournalTitle(title string) string {
	return strings.TrimSpace(title)
}

// ChangeJournalEventCallback is a callback for emitting events via coordinator
// This avoids import cycles by using dependency injection
type ChangeJournalEventCallback func(
	ctx context.Context,
	projectRoot string,
	storage ObjectStorageProvider,
	operationID string,
	operationType string,
	status string,
	changeType string,
	objectRef string,
	kind string,
	objectID string,
	duration time.Duration,
	err error,
)

var (
	globalChangeJournalEventCallback atomic.Pointer[ChangeJournalEventCallback]
)

// SetChangeJournalEventCallback sets the global callback for emitting events via coordinator
// This should be called during system initialization to wire up coordinator integration
func SetChangeJournalEventCallback(callback ChangeJournalEventCallback) {
	if callback == nil {
		globalChangeJournalEventCallback.Store(nil)
		return
	}
	cb := callback
	globalChangeJournalEventCallback.Store(&cb)
}

// getChangeJournalEventCallback returns the global event callback (if set)
func getChangeJournalEventCallback() ChangeJournalEventCallback {
	ptr := globalChangeJournalEventCallback.Load()
	if ptr == nil {
		return nil
	}
	return *ptr
}

// ChangeJournalEntryOptions contains options for creating a change journal entry
type ChangeJournalEntryOptions struct {
	ChangeType      string         // Required: change type (create, update, delete, move, persona_change)
	ObjectRef       string         // Required: object reference (format: "kind:id")
	DiffSummary     string         // Required: human-readable summary of changes
	ChangedPaths    []string       // Optional: flattened dotted paths (e.g. meta.tags, status) for analytics and compaction
	Title           string         // Optional: title (defaults to "{ChangeType}: {ObjectRef}")
	PreviousState   map[string]any // Optional: previous state for rollback (required for update/delete)
	CreatedAt       string         // Optional: custom created_at timestamp (defaults to now)
	CreatedBy       string         // Optional: custom created_by (defaults to secCtx.AccountID or "system")
	AccountID       string         // Optional: active account ID
	Roles           []string       // Optional: active roles
	PersonaID       string         // Optional: active persona ID
	AgentID         string         // Optional: active agent ID
	SessionID       string         // Optional: active kernel zqk_session ID
	HostSessionID   string         // Optional: active host session ID
	ParentSessionID string         // Optional: parent zqk_session ID (for subagents)
	OldPersonaID    string         // Optional: previous persona ID (for persona_change entries)
	NewPersonaID    string         // Optional: new persona ID (for persona_change entries)
}

// CreateChangeJournalEntryWithBuilder creates a change journal entry using instance builder and storageProvider.Create()
// This ensures CAS routing and provides consistency with other system object creation
// storageProvider can be any backend (file, graph, etc.) - backend-agnostic
// If storageProvider is nil, creates one from storageFactory
func CreateChangeJournalEntryWithBuilder(
	ctx context.Context,
	projectRoot string,
	secCtx *pkgctx.SecurityContext,
	storageProvider ObjectStorageProvider,
	options *ChangeJournalEntryOptions,
) error {
	if projectRoot == emptyValue {
		return nil // Best effort - can't create without project root
	}

	// Get storage provider - use provided one, or create from factory
	if storageProvider == nil {
		storageFactory, err := NewStorageFactory(ctx, projectRoot)
		if err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Warn(LogEventStorageChangeJournalHelperFactoryFailedWarn).
				WithError(err).
				Log()
			return nil // Best effort
		}
		storageProvider = storageFactory.GetStorage()
		if storageProvider == nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Warn(LogEventStorageChangeJournalHelperNilProviderWarn).Log()
			return nil // Best effort
		}
	}

	now := time.Now().UTC()

	// Generate change journal entry ID. When stream storage is enabled, sequence numbers are allocated
	// from the state cache without touching .zqk/process/change_journal.
	var journalID string
	var err error
	if projectRoot != emptyValue && StreamStorageEnabledForKind(objects.KindChangeJournalEntry) {
		cache := getChangeJournalIDCache(ctx, projectRoot)
		journalID, err = cache.nextID(ctx)
	} else {
		month := now.Format("2006-01")
		processDir := paths.ResolvePath(projectRoot, ConstAuditPrefixProcess)
		journalDir := filepath.Join(processDir, ConstAuditChangeJournal, month)
		if err := fileutil.MkdirAll(journalDir, paths.DirPerm755); err != nil {
			changeJournalEntriesFailedTotal.Add(1)
			logging.LogSwallowedError(err)
			return nil // Best effort
		}
		journalID, err = findNextChangeJournalID(ctx, projectRoot, journalDir)
	}
	if err != nil {
		changeJournalEntriesFailedTotal.Add(1)
		logging.LogSwallowedError(err)
		return nil // Best effort
	}

	// Get actor from security context or options
	actor := options.CreatedBy
	if actor == emptyValue && secCtx != nil {
		actor = secCtx.AccountID
	}
	if actor == emptyValue {
		actor = pkgctx.SystemAccountID
	} else {
		actor = pkgctx.ActorIDForAttribution(actor)
	}

	// Get timestamp (RFC3339 so instance validation pattern matches)
	createdAt := options.CreatedAt
	when.When(func() bool { return createdAt == emptyValue }).Then(func() {
		createdAt = now.Format(time.RFC3339)
	}).OrElseWhen(func() bool { _, err := time.Parse(time.RFC3339, createdAt); return err == nil }).Then(func() {
		ts, parseErr := time.Parse(time.RFC3339, createdAt)
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
		}
		createdAt = zqktime.FormatRFC3339UTC(ts)
	}).OrElseWhen(func() bool { _, err := time.Parse(time.RFC3339Nano, createdAt); return err == nil }).Then(func() {
		ts, parseErr := time.Parse(time.RFC3339Nano, createdAt)
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
		}
		createdAt = zqktime.FormatRFC3339UTC(ts)
	}).OrElse(func() {
		createdAt = now.Format(time.RFC3339)
	}).Run()

	// Build title if not provided
	title := options.Title
	if title == emptyValue {
		title = options.ChangeType + ": " + options.ObjectRef
	}
	title = normalizeChangeJournalTitle(title)

	// Get instance builder schema version from registry
	// NOTE: We create a fresh builder instance for each use to avoid concurrent map writes.
	// Builders from the registry are singleton instances with stateful fields maps that are not thread-safe.
	// CreateChangeJournalEntryWithBuilder can be called concurrently from multiple object update operations.
	schemaVersion, err := instance_builders.SchemaVersionForKind(changeJournalKind)
	if err != nil {
		changeJournalEntriesFailedTotal.Add(1)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageChangeJournalHelperBuilderUnavailableWarn).
			String("journal_id", journalID).
			WithError(err).
			Log()
		return nil // Best effort
	}
	schemaVersion = objects.ValidSchemaVersion(schemaVersion)

	builder := instance_builders.NewForKind(changeJournalKind, schemaVersion)

	builder.SetID(journalID).
		SetStatus(changeJournalStatusCompleted).
		SetField(bldraudit.FieldOriginSystem, validation.DefaultOriginSystem).
		SetField(bldraudit.FieldOriginProject, validation.DefaultOriginProject)
	builder.SetField(objects.FieldKeyChangeType, options.ChangeType).
		SetField(objects.FieldKeyObjectRef, options.ObjectRef).
		SetField(objects.FieldKeyDiffSummary, options.DiffSummary).
		SetField(changeJournalFieldTitle, title)
	if len(options.ChangedPaths) > 0 {
		builder.SetField(objects.FieldKeyChangedPaths, options.ChangedPaths)
	}

	// Set timestamps
	builder.SetField(bldraudit.FieldCreatedAt, createdAt).
		SetField(bldraudit.FieldCreatedBy, actor).
		SetField(bldraudit.FieldUpdatedAt, createdAt).
		SetField(bldraudit.FieldUpdatedBy, actor)

	// Set previous state if provided (for rollback capability)
	if options.PreviousState != nil {
		// Create a copy to avoid modifying the original
		previousStateCopy := make(map[string]any, len(options.PreviousState))
		maps.Copy(previousStateCopy, options.PreviousState)
		builder.SetField(objects.FieldKeyPreviousState, previousStateCopy)
	}

	// Build the instance
	instance, err := builder.Build()
	if err != nil {
		changeJournalEntriesFailedTotal.Add(1)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageChangeJournalHelperBuildFailedWarn).
			String(logKeyChangeJournalID, journalID).
			WithError(err).
			Log()
		return nil // Best effort
	}

	// Stamp full identity record onto change journal entry
	rec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	if options.AccountID != emptyValue {
		rec.AccountID = options.AccountID
	} else if rec.AccountID == emptyValue {
		rec.AccountID = actor
	}
	if len(options.Roles) > 0 {
		rec.Roles = append([]string(nil), options.Roles...)
	}
	if options.PersonaID != emptyValue {
		rec.PersonaID = options.PersonaID
	}
	if options.AgentID != emptyValue {
		rec.AgentID = options.AgentID
	}
	if options.SessionID != emptyValue {
		rec.SessionID = options.SessionID
	}
	if options.HostSessionID != emptyValue {
		rec.HostSessionID = options.HostSessionID
	}
	if options.ParentSessionID != emptyValue {
		rec.ParentSessionID = options.ParentSessionID
	}
	instance[objects.FieldKeyAccountID] = rec.AccountID
	if len(rec.Roles) > 0 {
		instance[objects.FieldKeyRoles] = rec.Roles
	}
	if rec.PersonaID != emptyValue {
		instance[objects.FieldKeyPersonaID] = rec.PersonaID
	}
	if rec.AgentID != emptyValue {
		instance[objects.FieldKeyAgentID] = rec.AgentID
	}
	if rec.SessionID != emptyValue {
		instance[objects.FieldKeySessionID] = rec.SessionID
	}
	if rec.HostSessionID != emptyValue {
		instance[objects.FieldKeyHostSessionID] = rec.HostSessionID
	}
	if rec.ParentSessionID != emptyValue {
		instance[objects.FieldKeyParentSessionID] = rec.ParentSessionID
	}
	if options.OldPersonaID != emptyValue {
		instance[objects.FieldKeyOldPersonaID] = options.OldPersonaID
	}
	if options.NewPersonaID != emptyValue {
		instance[objects.FieldKeyNewPersonaID] = options.NewPersonaID
	}

	// Parse object ref to extract kind and ID
	kind, objectID := parseObjectRef(options.ObjectRef)

	// Emit change journal creation event via coordinator
	startTime := time.Now()
	status := "complete"

	// Use storageProvider.Create() which routes through CAS automatically (backend-agnostic)
	if createErr := storageProvider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, instance); createErr != nil {
		changeJournalEntriesFailedTotal.Add(1)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageChangeJournalHelperCreateFailedWarn).
			String(logKeyChangeJournalID, journalID).
			WithError(createErr).
			Log()
		status = "error"
		// Emit error event
		emitChangeJournalEvent(ctx, projectRoot, storageProvider, journalID, options.ChangeType, status, kind, objectID, time.Since(startTime), createErr)
		return nil // Best effort - don't fail caller
	}

	changeJournalEntriesCreatedTotal.Add(1)

	// Emit success event
	emitChangeJournalEvent(ctx, projectRoot, storageProvider, journalID, options.ChangeType, status, kind, objectID, time.Since(startTime), nil)

	return nil
}

// parseObjectRef parses an object reference (format: "kind:id") into kind and ID
func parseObjectRef(objectRef string) (kind, id string) {
	parts := strings.SplitN(objectRef, ":", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", objectRef // Fallback: treat entire string as ID
}

// emitChangeJournalEvent emits a change journal entry creation event via coordinator
func emitChangeJournalEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider ObjectStorageProvider,
	operationID string,
	changeType string,
	status string,
	kind string,
	objectID string,
	duration time.Duration,
	err error,
) {
	callback := getChangeJournalEventCallback()
	if callback == nil || projectRoot == emptyValue || storageProvider == nil {
		// Coordinator not available - skip
		return
	}

	objectRef := kind + ":" + objectID
	if kind == emptyValue {
		objectRef = objectID
	}

	// Emit via coordinator (async, non-blocking)
	goroutinelabels.NewGoroutine(ConstAuditChangeJournalCoordinatorEvent, fmt.Sprintf(ConstAuditEmittingChangeJournalEvent, changeType)).
		StartSimple(func() {
			callback(
				ctx,
				projectRoot,
				storageProvider,
				operationID,
				objects.KindChangeJournalEntry,
				status,
				changeType,
				objectRef,
				kind,
				objectID,
				duration,
				err,
			)
		})
}
