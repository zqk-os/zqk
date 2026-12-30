// Package zqksession manages persisted ZQK session lifecycle state.
package zqksession

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	enumzqksession "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/zqk_session"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/storage"
	idgen "github.com/zqk-os/zqk/pkg/storage/id_generation"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	EmptyValue = ""

	SessionTypeCLI         = "cli"
	SessionTypeAgentWorker = "agent_worker"
	StatusActive           = "active"
	StatusCompleted        = "completed"
	StatusError            = "error"
	ExecutorTypeAgentX     = "agentx"

	agentSeatsStateFile  = "agent_seats.json"
	maxSeatSlugLen       = 24
	sessionLockFile      = "session.lock"
	lastSessionTouchFile = "last_session_touch"
	zqkSessionPrefix     = "ZQK"
	sessionConfigKey     = "session"
	idleTimeoutConfigKey = "idle_timeout"
)

const (
	sessionTouchThrottleWindow = 5 * time.Second
	defaultIdleTimeout         = 24 * time.Hour
)

var sessionFileLockTimeout = 30 * time.Second

// sessionStorageSecCtx returns a SecurityContext authorized for zqk_session storage I/O.
// always carry the permissions needed for session lifecycle writes.
func sessionStorageSecCtx(ctx context.Context) *pkgctx.SecurityContext {
	if sec := pkgctx.GetSecurityContext(ctx); sec != nil {
		if err := storage.CheckPermission(sec, "write", objects.KindZqkSession); err == nil {
			return sec
		}
	}
	return pkgctx.NewSystemSecurityContext()
}

// resolveSessionAgentBinding returns active agent_id, persona_ref, parent_session_ref, and host_session_id.
func resolveSessionAgentBinding(ctx context.Context) (agentID, personaRef, parentSessionRef, hostSessionID string) {
	agentID = strings.TrimSpace(zqkenv.AgentID().Get())
	if sec := pkgctx.GetSecurityContext(ctx); sec != nil && strings.TrimSpace(sec.PersonaID) != EmptyValue {
		personaRef = strings.TrimSpace(sec.PersonaID)
	}
	if personaRef == EmptyValue {
		personaRef = strings.TrimSpace(zqkenv.Persona().Get())
	}
	parentSessionRef = pkgctx.GetParentSessionID(ctx)
	if parentSessionRef == EmptyValue {
		parentSessionRef = strings.TrimSpace(zqkenv.ParentSessionID().Get())
	}
	hostSessionID = pkgctx.GetHostSessionID(ctx)
	if hostSessionID == EmptyValue {
		hostSessionID = zqkenv.ResolveHostSessionID()
	}
	return agentID, personaRef, parentSessionRef, hostSessionID
}

// IsAgentProcess reports whether the current process is an agent host or subagent session
// rather than a shared human CLI terminal session.
func IsAgentProcess(ctx context.Context) bool {
	agentID, _, parentSessionRef, hostSessionID := resolveSessionAgentBinding(ctx)
	return agentID != EmptyValue || parentSessionRef != EmptyValue || hostSessionID != EmptyValue
}

// StartCLISession creates an active CLI or agent_worker session and returns its ID.
func StartCLISession(
	ctx context.Context,
	projectRoot, title, accountID string,
	sp storage.ObjectStorageProvider,
) string {
	agentID, personaRef, parentSessionRef, hostSessionID := resolveSessionAgentBinding(ctx)
	sessionType := enumzqksession.SessionTypeCli
	if agentID != EmptyValue || parentSessionRef != EmptyValue || hostSessionID != EmptyValue {
		sessionType = enumzqksession.SessionTypeAgentWorker
	}
	var configure func(instance_builders.InstanceBuilder)
	if agentID != EmptyValue || personaRef != EmptyValue || parentSessionRef != EmptyValue || hostSessionID != EmptyValue {
		configure = func(b instance_builders.InstanceBuilder) {
			if agentID != EmptyValue {
				b.SetField(objects.FieldKeyAgentID, agentID)
			}
			if personaRef != EmptyValue {
				b.SetField(objects.FieldKeyPersonaRef, personaRef)
			}
			if parentSessionRef != EmptyValue {
				b.SetField(objects.FieldKeyParentSessionRef, parentSessionRef)
			}
			if hostSessionID != EmptyValue {
				b.SetField(objects.FieldKeyHostSessionID, hostSessionID)
			}
		}
	}
	if sessionType == enumzqksession.SessionTypeAgentWorker {
		accountID = resolveAgentWorkerAccountID(projectRoot, accountID, agentID)
	}
	sessionID, err := createSession(
		ctx,
		projectRoot,
		title,
		accountID,
		sessionType,
		sp,
		configure,
	)
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		logging.Fluent(logger).Warn("Failed to create zqk_session object").WithError(err).Log()
		return EmptyValue
	}
	return sessionID
}

// StartAgentProcessSession explicitly creates a dedicated agent_worker zqk_session for an agent process or subagent.
func StartAgentProcessSession(
	ctx context.Context,
	projectRoot, title, accountID, agentID, personaRef, parentSessionRef, hostSessionID string,
	sp storage.ObjectStorageProvider,
) (string, error) {
	configure := func(b instance_builders.InstanceBuilder) {
		if strings.TrimSpace(agentID) != EmptyValue {
			b.SetField(objects.FieldKeyAgentID, strings.TrimSpace(agentID))
		}
		if strings.TrimSpace(personaRef) != EmptyValue {
			b.SetField(objects.FieldKeyPersonaRef, strings.TrimSpace(personaRef))
		}
		if strings.TrimSpace(parentSessionRef) != EmptyValue {
			b.SetField(objects.FieldKeyParentSessionRef, strings.TrimSpace(parentSessionRef))
		}
		if strings.TrimSpace(hostSessionID) != EmptyValue {
			b.SetField(objects.FieldKeyHostSessionID, strings.TrimSpace(hostSessionID))
		}
	}
	accountID = resolveAgentWorkerAccountID(projectRoot, accountID, agentID)
	return createSession(ctx, projectRoot, title, accountID, enumzqksession.SessionTypeAgentWorker, sp, configure)
}

type persistedAgentSeatsState struct {
	Seats []struct {
		SeatName  string `json:"seat_name"`
		AccountID string `json:"account_id"`
	} `json:"seats"`
}

// NormalizeSeatSlug normalizes an agent seat name into a bounded lowercase slug.
func NormalizeSeatSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else if c == ' ' || c == '.' || c == '/' {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if len(slug) > maxSeatSlugLen {
		slug = slug[:maxSeatSlugLen]
	}
	return slug
}

// resolveAgentWorkerAccountID resolves a provisioned non-system per-seat account from
// .zqk/state/agent_seats.json whenever an agent_worker session would otherwise default
// to ACC-SYSTEM (or blank). Explicit non-system accounts are preserved verbatim.
func resolveAgentWorkerAccountID(projectRoot, accountID, agentID string) string {
	trimmedAcc := strings.TrimSpace(accountID)
	if trimmedAcc != EmptyValue && trimmedAcc != pkgctx.SystemAccountID {
		return trimmedAcc
	}
	if strings.TrimSpace(projectRoot) == EmptyValue {
		return trimmedAcc
	}
	statePath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, agentSeatsStateFile)
	data, err := fileutil.ReadFile(statePath)
	if err != nil {
		return trimmedAcc
	}
	var state persistedAgentSeatsState
	if err := json.Unmarshal(data, &state); err != nil || len(state.Seats) == 0 {
		return trimmedAcc
	}
	wantedSlug := NormalizeSeatSlug(agentID)
	if wantedSlug != EmptyValue {
		for _, seat := range state.Seats {
			acc := strings.TrimSpace(seat.AccountID)
			if acc == EmptyValue || acc == pkgctx.SystemAccountID {
				continue
			}
			if NormalizeSeatSlug(seat.SeatName) == wantedSlug {
				return acc
			}
		}
	}
	for _, seat := range state.Seats {
		if acc := strings.TrimSpace(seat.AccountID); acc != EmptyValue && acc != pkgctx.SystemAccountID {
			return acc
		}
	}
	return trimmedAcc
}

// UpdatePersona updates persona_ref on an active zqk_session while leaving account_id and session ID unchanged.
// Returns the previous persona_ref (empty if none was set) and the session object map.
func UpdatePersona(
	ctx context.Context,
	projectRoot, sessionID, newPersonaID, accountID string,
	sp storage.ObjectStorageProvider,
) (oldPersona string, sessionObj map[string]any, err error) {
	if projectRoot == EmptyValue || sessionID == EmptyValue || sp == nil {
		return EmptyValue, nil, fmt.Errorf("project root, session ID, and storage provider are required")
	}
	existing, err := sp.Read(ctx, sessionStorageSecCtx(ctx), sessionID)
	if err != nil {
		return EmptyValue, nil, fmt.Errorf("read zqk_session %s: %w", sessionID, err)
	}
	oldPersona = objects.GetString(existing, objects.FieldKeyPersonaRef)
	if accountID == EmptyValue {
		accountID = objects.GetString(existing, objects.FieldKeyAccountID)
	}
	if accountID == EmptyValue {
		accountID = pkgctx.SystemAccountID
	}
	updates := map[string]any{
		objects.FieldKeyPersonaRef: strings.TrimSpace(newPersonaID),
	}
	updateSecCtx := sessionStorageSecCtx(ctx)
	if accountID != EmptyValue {
		updateSecCtx = pkgctx.NewSecurityContext(accountID, updateSecCtx.Roles, updateSecCtx.Permissions)
	}
	if err := sp.Update(ctx, updateSecCtx, sessionID, updates); err != nil {
		return oldPersona, existing, fmt.Errorf("update zqk_session %s persona: %w", sessionID, err)
	}
	updated, readErr := sp.Read(ctx, sessionStorageSecCtx(ctx), sessionID)
	if readErr != nil {
		existing[objects.FieldKeyPersonaRef] = strings.TrimSpace(newPersonaID)
		logging.LogSwallowedError(readErr)
		return oldPersona, existing, nil
	}
	return oldPersona, updated, nil
}

// HydrateIdentityFromSession enriches an IdentityRecord with fields stored on the active zqk_session object.
func HydrateIdentityFromSession(
	ctx context.Context,
	sessionID string,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
) pkgctx.IdentityRecord {
	rec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	if sessionID != EmptyValue && rec.SessionID == EmptyValue {
		rec.SessionID = sessionID
	}
	if sp == nil || rec.SessionID == EmptyValue {
		return rec
	}
	existing, err := sp.Read(ctx, sessionStorageSecCtx(ctx), rec.SessionID)
	if err != nil || existing == nil {
		return rec
	}
	if acc := objects.GetString(existing, objects.FieldKeyAccountID); acc != EmptyValue && (rec.AccountID == EmptyValue || rec.AccountID == pkgctx.SystemAccountID) {
		rec.AccountID = acc
	}
	if per := objects.GetString(existing, objects.FieldKeyPersonaRef); per != EmptyValue {
		rec.PersonaID = per
	}
	if agent := objects.GetString(existing, objects.FieldKeyAgentID); agent != EmptyValue && rec.AgentID == EmptyValue {
		rec.AgentID = agent
	}
	if host := objects.GetString(existing, objects.FieldKeyHostSessionID); host != EmptyValue && rec.HostSessionID == EmptyValue {
		rec.HostSessionID = host
	}
	if parent := objects.GetString(existing, objects.FieldKeyParentSessionRef); parent != EmptyValue && rec.ParentSessionID == EmptyValue {
		rec.ParentSessionID = parent
	}
	if st := objects.GetString(existing, objects.FieldKeySessionType); st == SessionTypeAgentWorker {
		rec.IsAgentSession = true
	}
	return rec
}

func createSession(
	ctx context.Context,
	projectRoot, title, accountID string,
	sessionType enumzqksession.SessionType,
	sp storage.ObjectStorageProvider,
	configure func(instance_builders.InstanceBuilder),
) (string, error) {
	if projectRoot == EmptyValue {
		return EmptyValue, fmt.Errorf("project root is required")
	}
	if sp == nil {
		return EmptyValue, fmt.Errorf("storage provider is required")
	}
	if accountID == EmptyValue {
		accountID = pkgctx.SystemAccountID
	}

	sessionsDir := datacell.StreamCurrentKindDir(projectRoot, objects.KindZqkSession)
	if err := fileutil.MkdirAll(sessionsDir, paths.DirPerm755); err != nil {
		return EmptyValue, fmt.Errorf("create session directory: %w", err)
	}

	casProvider := storage.GetCASIDProvider(sp, objects.KindZqkSession)
	gen := idgen.GetBatchIDGeneratorWithCAS(ctx, sessionsDir, objects.KindZqkSession, zqkSessionPrefix, 3, 1, casProvider)

	namespaceID := validation.GetNamespaceRegistry().GetNamespaceForKind(objects.KindZqkSession)
	const maxCreateAttempts = 10
	var lastErr error
	for attempt := 0; attempt < maxCreateAttempts; attempt++ {
		sessionID, err := gen.GenerateNextID()
		if err != nil {
			lastErr = err
			if isTransientSessionCreateErr(err) && attempt+1 < maxCreateAttempts {
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return EmptyValue, fmt.Errorf("generate session ID: %w", err)
		}

		builder := instance_builders.NewForKind(objects.KindZqkSession, objects.DefaultSchemaVersion)
		builder.SetID(sessionID).SetStatus(StatusActive).SetField(objects.FieldKeyNamespaceID, namespaceID)
		builder.SetField(objects.FieldKeyAccountID, accountID)
		builder.SetField(objects.FieldKeyCreatedBy, accountID).SetField(objects.FieldKeyUpdatedBy, accountID)
		builder.SetField(objects.FieldKeySessionType, string(sessionType))
		if title != EmptyValue {
			builder.SetField(objects.FieldKeyTitle, title)
		}
		if configure != nil {
			configure(builder)
		}

		instance, err := builder.Build()
		if err != nil {
			return EmptyValue, fmt.Errorf("build zqk_session: %w", err)
		}
		createCtx := pkgctx.WithPromoteOnCreate(ctx)
		if err := sp.Create(createCtx, sessionStorageSecCtx(ctx), instance); err != nil {
			lastErr = err
			if isTransientSessionCreateErr(err) && attempt+1 < maxCreateAttempts {
				if !strings.Contains(err.Error(), "already exists") {
					time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				}
				continue
			}
			return EmptyValue, fmt.Errorf("create zqk_session: %w", err)
		}
		return sessionID, nil
	}
	return EmptyValue, fmt.Errorf("create zqk_session: %w", lastErr)
}

func isTransientSessionCreateErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "retryable") ||
		strings.Contains(msg, "timeout waiting for file lock") ||
		strings.Contains(msg, "temporarily unavailable")
}

// End updates a session to the supplied lifecycle status.
//
// The update carries only the status. updated_at and updated_by are
// system-computed provenance fields: storage rejects an update that supplies
// a different value for either of them ("manual mutation of system provenance
// field(s) is restricted") and stamps both itself on every successful update.
// Supplying updated_at here made the status change fail whenever the current
// second differed from the stored updated_at, and the discarded error left the
// ended session stored as active, so its token kept authenticating.
//
// accountID is recorded as updated_by through the security context of the
// write, which keeps the existing attribution without placing updated_by in
// the update map.
//
// End returns the storage error when the status update fails, and an error
// when a required argument is missing, so callers can observe a session that
// was not ended. Existing callers may ignore the returned error.
func End(
	ctx context.Context,
	projectRoot, sessionID, status, accountID string,
	sp storage.ObjectStorageProvider,
) error {
	if projectRoot == EmptyValue || sessionID == EmptyValue || status == EmptyValue || sp == nil {
		return fmt.Errorf("end zqk_session: project root, session ID, status, and storage provider are required")
	}
	if accountID == EmptyValue {
		accountID = pkgctx.SystemAccountID
	}
	updateSecCtx := sessionStorageSecCtx(ctx)
	updateSecCtx = pkgctx.NewSecurityContext(accountID, updateSecCtx.Roles, updateSecCtx.Permissions)
	updates := map[string]any{
		objects.FieldKeyStatus: status,
	}
	if err := sp.Update(ctx, updateSecCtx, sessionID, updates); err != nil {
		return fmt.Errorf("end zqk_session %s: %w", sessionID, err)
	}
	return nil
}

// Touch refreshes a session's updated timestamp and optional title.
//
// The update omits updated_at and updated_by. Those provenance fields are
// system-computed, and storage rejects an update that supplies a different
// value for either of them. Storage stamps updated_at on every successful
// update, which keeps the idle-timeout clock current. accountID is recorded
// as updated_by through the security context of the write.
//
// When the call supplies no title and no agent binding, the update rewrites
// the session's current title, or its current status when it has no title, so
// the write is not an empty update and still refreshes updated_at. Rewriting
// the current values leaves the stored session content unchanged.
//
// Touch returns the error from reading or updating the session, and logs it,
// so a failed activity refresh is observable. It returns an error when a
// required argument is missing. Existing callers may ignore the returned error.
func Touch(
	ctx context.Context,
	projectRoot, sessionID, title, accountID string,
	sp storage.ObjectStorageProvider,
) error {
	if projectRoot == EmptyValue || sessionID == EmptyValue || sp == nil {
		return fmt.Errorf("touch zqk_session: project root, session ID, and storage provider are required")
	}
	if accountID == EmptyValue {
		accountID = pkgctx.SystemAccountID
	}
	updates := map[string]any{}
	if title != EmptyValue {
		updates[objects.FieldKeyTitle] = title
	}
	if agentID, personaRef, parentSessionRef, hostSessionID := resolveSessionAgentBinding(ctx); agentID != EmptyValue || personaRef != EmptyValue || parentSessionRef != EmptyValue || hostSessionID != EmptyValue {
		if agentID != EmptyValue {
			updates[objects.FieldKeyAgentID] = agentID
		}
		if personaRef != EmptyValue {
			updates[objects.FieldKeyPersonaRef] = personaRef
		}
		if parentSessionRef != EmptyValue {
			updates[objects.FieldKeyParentSessionRef] = parentSessionRef
		}
		if hostSessionID != EmptyValue {
			updates[objects.FieldKeyHostSessionID] = hostSessionID
		}
	}
	if len(updates) == 0 {
		existing, err := sp.Read(ctx, sessionStorageSecCtx(ctx), sessionID)
		if err != nil {
			touchErr := fmt.Errorf("touch zqk_session %s: read session: %w", sessionID, err)
			logging.LogSwallowedError(touchErr)
			return touchErr
		}
		if existing == nil {
			touchErr := fmt.Errorf("touch zqk_session %s: session not found", sessionID)
			logging.LogSwallowedError(touchErr)
			return touchErr
		}
		currentTitle := objects.GetString(existing, objects.FieldKeyTitle)
		currentStatus := objects.GetString(existing, objects.FieldKeyStatus)
		switch {
		case currentTitle != EmptyValue:
			updates[objects.FieldKeyTitle] = currentTitle
		case currentStatus != EmptyValue:
			updates[objects.FieldKeyStatus] = currentStatus
		default:
			touchErr := fmt.Errorf("touch zqk_session %s: session has no title or status to refresh", sessionID)
			logging.LogSwallowedError(touchErr)
			return touchErr
		}
	}
	updateSecCtx := sessionStorageSecCtx(ctx)
	updateSecCtx = pkgctx.NewSecurityContext(accountID, updateSecCtx.Roles, updateSecCtx.Permissions)
	if err := sp.Update(ctx, updateSecCtx, sessionID, updates); err != nil {
		touchErr := fmt.Errorf("touch zqk_session %s: %w", sessionID, err)
		logging.LogSwallowedError(touchErr)
		return touchErr
	}
	return nil
}

func closeFileLock(c io.Closer) {
	if c == nil {
		return
	}
	if err := c.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func shouldRefreshSessionTouch(data []byte, readErr error) bool {
	if readErr != nil {
		return true
	}
	lastValue := strings.TrimSpace(string(data))
	if lastValue == EmptyValue {
		return true
	}
	last, parseErr := time.Parse(time.RFC3339, lastValue)
	if parseErr != nil {
		return true
	}
	return time.Since(last) >= sessionTouchThrottleWindow
}

// TouchIfNotThrottled touches a session at most once per throttle window.
//
// TouchIfNotThrottled returns the error from Touch when the session is
// refreshed, so a failed activity refresh is observable to callers.
func TouchIfNotThrottled(
	ctx context.Context,
	projectRoot, sessionID, title, accountID string,
	sp storage.ObjectStorageProvider,
) error {
	if projectRoot == EmptyValue || sessionID == EmptyValue || sp == nil {
		return fmt.Errorf("touch zqk_session: project root, session ID, and storage provider are required")
	}
	fl, err := storage.NewFileLock(sessionLockPath(projectRoot))
	if err != nil {
		return Touch(ctx, projectRoot, sessionID, title, accountID, sp)
	}
	defer closeFileLock(fl)

	var shouldTouch bool
	if lockErr := fl.WithLock(func() error {
		touchPath := lastSessionTouchPath(projectRoot)
		data, readErr := fileutil.ReadFile(touchPath)
		shouldTouch = shouldRefreshSessionTouch(data, readErr)
		if !shouldTouch {
			return nil
		}
		if mkErr := fileutil.MkdirAll(filepath.Dir(touchPath), paths.DirPerm755); mkErr != nil {
			return mkErr
		}
		return fileutil.WriteSecureFile(touchPath, []byte(zqktime.NowRFC3339UTC()+"\n"))
	}); lockErr != nil {
		logging.LogSwallowedError(lockErr)
	}
	if shouldTouch {
		return Touch(ctx, projectRoot, sessionID, title, accountID, sp)
	}
	return nil
}

func sessionStateDir(projectRoot string) string {
	return paths.ResolvePathFromCacheOrConstant(
		projectRoot,
		"state",
		filepath.Join(paths.ProjectDataDir, paths.StateDir),
	)
}

func sessionStatePath(projectRoot string) string {
	return paths.SessionStatePath(projectRoot)
}

// persistedIDs is keyed by project root (one live CLI session file per project).
var persistedIDs stampmemo.Table[string]

func sessionLockPath(projectRoot string) string {
	return filepath.Join(sessionStateDir(projectRoot), sessionLockFile)
}

func lastSessionTouchPath(projectRoot string) string {
	return filepath.Join(sessionStateDir(projectRoot), lastSessionTouchFile)
}

func readSessionFileUnderLock(projectRoot string) string {
	if projectRoot == EmptyValue {
		return EmptyValue
	}
	id, err := persistedIDs.Load(projectRoot, stampmemo.Of(sessionStatePath(projectRoot)), func() (string, error) {
		fl, err := storage.NewFileLock(sessionLockPath(projectRoot))
		if err != nil {
			return EmptyValue, err
		}
		defer closeFileLock(fl)
		var sessionID string
		lockErr := fl.WithLockTimeout(sessionFileLockTimeout, func() error {
			data, err := fileutil.ReadFile(sessionStatePath(projectRoot))
			if err != nil {
				return err
			}
			sessionID = strings.TrimSpace(string(data))
			return nil
		})
		if lockErr != nil && !fileutil.IsNotExist(lockErr) {
			return EmptyValue, lockErr
		}
		return sessionID, nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
		return EmptyValue
	}
	return id
}

func withSessionFileLock(projectRoot string, fn func() error) error {
	dir := sessionStateDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return err
	}
	fl, err := storage.NewFileLock(sessionLockPath(projectRoot))
	if err != nil {
		return err
	}
	defer closeFileLock(fl)
	return fl.WithLockTimeout(sessionFileLockTimeout, fn)
}

func writeSessionFileUnderLock(projectRoot, sessionID string) bool {
	if projectRoot == EmptyValue || sessionID == EmptyValue {
		return false
	}
	lockErr := withSessionFileLock(projectRoot, func() error {
		return fileutil.WriteSecureFile(sessionStatePath(projectRoot), []byte(sessionID+"\n"))
	})
	if lockErr == nil {
		persistedIDs.Delete(projectRoot)
	}
	return lockErr == nil
}

func clearSessionFileUnderLock(projectRoot string) {
	if projectRoot == EmptyValue {
		return
	}
	fl, err := storage.NewFileLock(sessionLockPath(projectRoot))
	if err != nil {
		logging.LogSwallowedError(err)
		return
	}
	defer closeFileLock(fl)
	if lockErr := fl.WithLockTimeout(sessionFileLockTimeout, func() error {
		if rmErr := fileutil.Remove(sessionStatePath(projectRoot)); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			return rmErr
		}
		return nil
	}); lockErr != nil {
		logging.LogSwallowedError(lockErr)
	}
	persistedIDs.Delete(projectRoot)
}

// GetCurrentID returns the environment session ID, or the persisted session ID.
func GetCurrentID(projectRoot string) string {
	if sessionID := strings.TrimSpace(zqkenv.SessionID().Get()); sessionID != EmptyValue {
		return sessionID
	}
	return readSessionFileUnderLock(projectRoot)
}

// ReadPersistedID returns only the persisted session ID.
func ReadPersistedID(projectRoot string) string {
	return readSessionFileUnderLock(projectRoot)
}

// WritePersistedID writes the CLI reuse session ID unless that would clobber another account's active session.
func WritePersistedID(
	ctx context.Context,
	projectRoot, sessionID, accountID string,
	sp storage.ObjectStorageProvider,
) bool {
	if projectRoot == EmptyValue || sessionID == EmptyValue || sp == nil {
		return false
	}
	wrote := false
	lockErr := withSessionFileLock(projectRoot, func() error {
		data, readErr := fileutil.ReadFile(sessionStatePath(projectRoot))
		if readErr == nil {
			existingID := strings.TrimSpace(string(data))
			if existingID != EmptyValue && existingID != sessionID {
				existing, err := sp.Read(ctx, sessionStorageSecCtx(ctx), existingID)
				if err == nil {
					if status, _ := existing[objects.FieldKeyStatus].(string); status == StatusActive {
						if ownerID, _ := existing[objects.FieldKeyAccountID].(string); ownerID != EmptyValue && ownerID != accountID {
							return nil
						}
					}
				}
			}
		} else if !fileutil.IsNotExist(readErr) {
			return readErr
		}
		if writeErr := fileutil.WriteSecureFile(sessionStatePath(projectRoot), []byte(sessionID+"\n")); writeErr != nil {
			return writeErr
		}
		wrote = true
		return nil
	})
	if lockErr != nil {
		logging.LogSwallowedError(lockErr)
		return false
	}
	if wrote {
		persistedIDs.Delete(projectRoot)
	}
	return wrote
}

// ClearPersisted removes the CLI reuse session state.
func ClearPersisted(projectRoot string) {
	clearSessionFileUnderLock(projectRoot)
}

var idleTimeouts stampmemo.Table[time.Duration] // keyed by projectRoot; stamp is project YAML

// GetIdleTimeout reads the configured session idle timeout.
func GetIdleTimeout(projectRoot string) time.Duration {
	files := paths.ProjectYAMLConfigPaths(projectRoot)
	d, err := idleTimeouts.Load(projectRoot, stampmemo.OfAll(files...), func() (time.Duration, error) {
		return readIdleTimeout(files), nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
		return defaultIdleTimeout
	}
	if d <= 0 {
		return defaultIdleTimeout
	}
	return d
}

func readIdleTimeout(files []string) time.Duration {
	for _, path := range files {
		data, err := fileutil.ReadFile(path)
		if err != nil {
			continue
		}
		var cfg map[string]any
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			continue
		}
		session, _ := cfg[sessionConfigKey].(map[string]any)
		idleTimeout, _ := session[idleTimeoutConfigKey].(string)
		if idleTimeout == EmptyValue {
			continue
		}
		duration, err := time.ParseDuration(idleTimeout)
		if err == nil && duration > 0 {
			return duration
		}
	}
	return defaultIdleTimeout
}

// TryReuse returns an active, account-owned CLI session when it has not expired.
func TryReuse(
	ctx context.Context,
	projectRoot, title, accountID string,
	sp storage.ObjectStorageProvider,
) (string, bool) {
	if projectRoot == EmptyValue || sp == nil {
		return EmptyValue, false
	}
	if accountID == EmptyValue {
		accountID = pkgctx.SystemAccountID
	}
	sessionID := strings.TrimSpace(zqkenv.SessionID().Get())
	if sessionID == EmptyValue {
		// Agent processes and subagents get their own zqk_session instead of sharing the human state file.
		if IsAgentProcess(ctx) {
			return EmptyValue, false
		}
		sessionID = readSessionFileUnderLock(projectRoot)
	}
	if sessionID == EmptyValue {
		return EmptyValue, false
	}
	existing, err := sp.Read(ctx, sessionStorageSecCtx(ctx), sessionID)
	if err != nil {
		return EmptyValue, false
	}
	if status, _ := existing[objects.FieldKeyStatus].(string); status != StatusActive {
		return EmptyValue, false
	}
	if ownerID, _ := existing[objects.FieldKeyAccountID].(string); ownerID != EmptyValue && ownerID != accountID {
		return EmptyValue, false
	}
	if idleTimeout := GetIdleTimeout(projectRoot); idleTimeout > 0 {
		updatedAtValue, _ := existing[objects.FieldKeyUpdatedAt].(string)
		if updatedAtValue != EmptyValue {
			updatedAt, parseErr := time.Parse(time.RFC3339, updatedAtValue)
			if parseErr == nil && time.Since(updatedAt) > idleTimeout {
				if endErr := End(ctx, projectRoot, sessionID, StatusCompleted, accountID, sp); endErr != nil {
					logging.LogSwallowedError(fmt.Errorf("end idle zqk_session %s: %w", sessionID, endErr))
				}
				clearSessionFileUnderLock(projectRoot)
				return EmptyValue, false
			}
		}
	}
	return sessionID, true
}
