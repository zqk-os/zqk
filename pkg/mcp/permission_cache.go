package mcp

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// PermissionCache manages user permissions based on object specifications
// Provides activation/deactivation of user access and permission caching
// Optimized for performance with pre-computed privilege tag checks
type PermissionCache struct {
	specLoader      SpecLoader                  // Interface to avoid import cycle
	userPermissions map[string]*UserPermissions // accountID -> permissions
	userStatus      map[string]bool             // accountID -> active (true) or inactive (false)
	// Privilege tag cache: objectID -> []privilege tags (fast lookup)
	privilegeTags map[string][]string // objectID -> privilege tags
	// Pre-computed access cache: (accountID, objectID) -> hasAccess (bool)
	// This is the fast path - checked before any spec loading
	accessCache        map[string]bool // key: accountID:objectID -> hasAccess
	cacheHits          atomic.Int64    // Lifetime cache hit count
	cacheMisses        atomic.Int64    // Lifetime cache miss count
	invalidationsTotal atomic.Int64    // Lifetime cache invalidations count
	mu                 sync.RWMutex
	lastValidated      time.Time
	logger             Logger
	eventEmitter       *EventEmitter            // Optional event emitter for permission events
	mcpContext         *pkgctx.MCPServerContext // MCP server context for checking serving state
}

// GetPermissionCacheStats returns lifetime counters for access cache hits, misses, and invalidations.
func (pc *PermissionCache) GetPermissionCacheStats() (hits, misses, invalidations int64) {
	if pc == nil {
		return 0, 0, 0
	}
	return pc.cacheHits.Load(), pc.cacheMisses.Load(), pc.invalidationsTotal.Load()
}

// UserPermissions represents cached permissions for a user
type UserPermissions struct {
	AccountID   string
	Roles       []string
	Permissions []string
	FieldAccess map[string]map[string]*FieldAccessRules // kind -> field -> access rules
	// Pre-computed privilege tag permissions for fast checking
	PrivilegeTagPerms map[string]bool // privilege tag -> has access
	Active            bool
	LastUpdated       time.Time
}

// FieldAccessRules represents access rules for a specific field
type FieldAccessRules struct {
	ReadRoles      []string
	ReadPerms      []string
	WriteRoles     []string
	WritePerms     []string
	IsSensitive    bool
	RequiresAccess []string
}

// NewPermissionCache creates a new permission cache manager
func NewPermissionCache(specLoader SpecLoader) *PermissionCache {
	return &PermissionCache{
		specLoader:      specLoader,
		userPermissions: make(map[string]*UserPermissions),
		userStatus:      make(map[string]bool),
		privilegeTags:   make(map[string][]string),
		accessCache:     make(map[string]bool),
		lastValidated:   time.Time{},
		logger:          nil, // Can be set via SetLogger to avoid import cycle
	}
}

// SetLogger sets the logger for debug output
// This allows the logger to be injected from outside to avoid import cycles
func (pc *PermissionCache) SetLogger(logger Logger) {
	pc.logger = logger
}

// SetEventEmitter sets the event emitter for permission events
func (pc *PermissionCache) SetEventEmitter(emitter *EventEmitter) {
	pc.eventEmitter = emitter
}

// SetMCPServerContext sets the MCP server context for checking serving state
// This allows dependency injection instead of global access
func (pc *PermissionCache) SetMCPServerContext(ctx *pkgctx.MCPServerContext) {
	pc.mcpContext = ctx
}

// GetEventEmitter returns the event emitter if set
func (pc *PermissionCache) GetEventEmitter() *EventEmitter {
	return pc.eventEmitter
}

func (pc *PermissionCache) withLock(lockName string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		&pc.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (pc *PermissionCache) withRLock(lockName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		&pc.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (pc *PermissionCache) ensureUserActiveStatus(accountID string) (bool, error) {
	var active bool
	err := concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheBuildCheck, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			var ok bool
			active, ok = pc.userStatus[accountID]
			if !ok {
				active = true
				pc.userStatus[accountID] = true
			}
			return nil
		},
	)
	return active, err
}

func (pc *PermissionCache) cacheInactiveUserPermissions(secCtx *pkgctx.SecurityContext) error {
	return concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheBuildInactive, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			pc.userPermissions[secCtx.AccountID] = &UserPermissions{
				AccountID:         secCtx.AccountID,
				Roles:             secCtx.Roles,
				Permissions:       secCtx.Permissions,
				FieldAccess:       make(map[string]map[string]*FieldAccessRules),
				PrivilegeTagPerms: make(map[string]bool),
				Active:            false,
				LastUpdated:       time.Now(),
			}
			return nil
		},
	)
}

func (pc *PermissionCache) buildFieldAccessRules() map[string]map[string]*FieldAccessRules {
	fieldAccess := make(map[string]map[string]*FieldAccessRules)
	commonKinds := []string{
		objects.KindBacklogItem, objects.KindRequirement, objects.KindDecision, objects.KindMilestone,
		objects.KindGoal, objects.KindWorkstream, objects.KindPolicy, objects.KindRule,
	}

	// Try to load specs, but don't fail if they're not found (for testing)
	for _, kind := range commonKinds {
		spec, err := pc.specLoader.LoadSpecWithInheritance(kind + ".yaml")
		if err != nil {
			continue
		}

		kindFieldAccess := make(map[string]*FieldAccessRules)
		for fieldName, fieldDef := range spec.GetResolvedFields() {
			fieldMap, ok := fieldDef.(map[string]any)
			if !ok {
				continue
			}
			if rules := extractFieldAccessRules(fieldMap); rules != nil {
				kindFieldAccess[fieldName] = rules
			}
		}

		if len(kindFieldAccess) > 0 {
			fieldAccess[kind] = kindFieldAccess
		}
	}
	return fieldAccess
}

func buildPrivilegeTagPermissions(permissions []string) map[string]bool {
	privilegeTagPerms := make(map[string]bool)
	accessPerms := extractAccessPermissions(permissions)

	for _, perm := range accessPerms {
		if perm == "access:*" {
			privilegeTagPerms["*"] = true
			return privilegeTagPerms
		}
	}

	for _, perm := range accessPerms {
		if tag, ok := strings.CutPrefix(perm, "access:"); ok {
			privilegeTagPerms[tag] = true
		}
	}
	return privilegeTagPerms
}

func (pc *PermissionCache) storeActiveUserPermissions(
	secCtx *pkgctx.SecurityContext,
	fieldAccess map[string]map[string]*FieldAccessRules,
	privilegeTagPerms map[string]bool,
) error {
	return concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheBuildUpdate, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			pc.userPermissions[secCtx.AccountID] = &UserPermissions{
				AccountID:         secCtx.AccountID,
				Roles:             secCtx.Roles,
				Permissions:       secCtx.Permissions,
				FieldAccess:       fieldAccess,
				PrivilegeTagPerms: privilegeTagPerms,
				Active:            true,
				LastUpdated:       time.Now(),
			}
			pc.userStatus[secCtx.AccountID] = true
			pc.lastValidated = time.Now()
			return nil
		},
	)
}

// BuildPermissionCache builds the permission cache for a user based on their security context
// This analyzes all object specs and extracts field-level access rules
func (pc *PermissionCache) BuildPermissionCache(secCtx *pkgctx.SecurityContext) error {
	if pc == nil {
		return errfmt.Errorf("permission cache is required")
	}
	if secCtx == nil {
		return errfmt.Errorf("security context is required")
	}
	if pc.specLoader == nil {
		return errfmt.Errorf("spec loader is required")
	}

	active, err := pc.ensureUserActiveStatus(secCtx.AccountID)
	if err != nil {
		return err
	}
	if !active {
		return pc.cacheInactiveUserPermissions(secCtx)
	}

	fieldAccess := pc.buildFieldAccessRules()
	privilegeTagPerms := buildPrivilegeTagPermissions(secCtx.Permissions)
	return pc.storeActiveUserPermissions(secCtx, fieldAccess, privilegeTagPerms)
}

// GetUserPermissions returns cached permissions for a user
func (pc *PermissionCache) GetUserPermissions(accountID string) (*UserPermissions, bool) {
	var perms *UserPermissions
	var exists bool
	pc.withRLock(LockNamePermissionCacheGetUserPermissions, func() {
		perms, exists = pc.userPermissions[accountID]
	})
	return perms, exists
}

// IsUserActive checks if a user is active
func (pc *PermissionCache) IsUserActive(accountID string) bool {
	var active bool
	var exists bool
	pc.withRLock(LockNamePermissionCacheIsUserActive, func() {
		active, exists = pc.userStatus[accountID]
	})
	if !exists {
		return true
	}
	return active
}

// ActivateUser activates a user, allowing them to access the system
func (pc *PermissionCache) ActivateUser(accountID string) error {
	var eventEmitter *EventEmitter
	if err := concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheActivateUser, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			pc.userStatus[accountID] = true
			if perms, ok := pc.userPermissions[accountID]; ok {
				perms.Active = true
				perms.LastUpdated = time.Now()
			}
			eventEmitter = pc.eventEmitter
			return nil
		},
	); err != nil {
		return err
	}

	// Emit user activated event (outside lock to avoid deadlock)
	if eventEmitter != nil {
		eventEmitter.Emit(&Event{
			Type:    EventTypeUserActivated,
			Message: fmt.Sprintf("User activated: %s", accountID),
			Fields: map[string]any{
				"user": accountID,
			},
			Severity: "info",
		})
	}

	return nil
}

// DeactivateUser deactivates a user, preventing them from accessing the system
func (pc *PermissionCache) DeactivateUser(accountID string) error {
	var eventEmitter *EventEmitter
	if err := concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheDeactivateUser, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			pc.userStatus[accountID] = false
			if perms, ok := pc.userPermissions[accountID]; ok {
				perms.Active = false
				perms.LastUpdated = time.Now()
			}
			eventEmitter = pc.eventEmitter
			return nil
		},
	); err != nil {
		return err
	}

	// Emit user deactivated event (outside lock to avoid deadlock)
	if eventEmitter != nil {
		eventEmitter.Emit(&Event{
			Type:    EventTypeUserDeactivated,
			Message: fmt.Sprintf("User deactivated: %s", accountID),
			Fields: map[string]any{
				"user": accountID,
			},
			Severity: "warn",
		})
	}

	return nil
}

// RefreshUserPermissions rebuilds the permission cache for a user
// Useful when specs change or user roles/permissions are updated
func (pc *PermissionCache) RefreshUserPermissions(secCtx *pkgctx.SecurityContext) error {
	if err := concurrency.RunInLockWithLogger(
		&pc.mu, LockNamePermissionCacheRefreshRemove, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			delete(pc.userPermissions, secCtx.AccountID)
			return nil
		},
	); err != nil {
		return err
	}

	return pc.BuildPermissionCache(secCtx)
}

// ClearCache clears all permission caches
func (pc *PermissionCache) ClearCache() {
	pc.withLock(LockNamePermissionCacheClear, func() {
		pc.userPermissions = make(map[string]*UserPermissions)
		pc.accessCache = make(map[string]bool)
		pc.privilegeTags = make(map[string][]string)
		pc.lastValidated = time.Time{}
	})
}

func (pc *PermissionCache) isUserExplicitlyDeactivated(accountID string) bool {
	var active bool
	var exists bool
	pc.withRLock(LockNamePermissionCacheCheckAccessActive, func() {
		active, exists = pc.userStatus[accountID]
	})
	return exists && !active
}

func (pc *PermissionCache) lookupAccessCache(cacheKey string) (bool, bool) {
	var cached bool
	var found bool
	pc.withRLock(LockNamePermissionCacheCheckAccessCache, func() {
		cached, found = pc.accessCache[cacheKey]
	})
	return cached, found
}

func (pc *PermissionCache) storeAccessCache(lockName, cacheKey string, hasAccess bool) {
	pc.withLock(lockName, func() {
		pc.accessCache[cacheKey] = hasAccess
	})
}

func (pc *PermissionCache) evaluatePrivilegeTagAccess(
	objID, cacheKey string,
	privilegeTags []string,
	userPerms *UserPermissions,
) bool {
	if userPerms.PrivilegeTagPerms["*"] {
		pc.storeAccessCache(LockNamePermissionCacheCheckAccessCacheWildcard, cacheKey, true)
		return true
	}

	hasAccess := false
	for _, tag := range privilegeTags {
		if userPerms.PrivilegeTagPerms[tag] {
			hasAccess = true
			break
		}
	}

	pc.withLock(LockNamePermissionCacheCheckAccessCacheResult, func() {
		pc.accessCache[cacheKey] = hasAccess
		pc.privilegeTags[objID] = privilegeTags
	})
	return hasAccess
}

// HasObjectAccessFast performs fast privilege tag-based access check
// This is the first check that should happen before any spec loading
// Returns (hasAccess, shouldCheckSpec)
// If hasAccess is false, deny immediately (fast path)
// If hasAccess is true and shouldCheckSpec is true, continue to spec-based checks
func (pc *PermissionCache) HasObjectAccessFast(obj map[string]any, secCtx *pkgctx.SecurityContext) (hasAccess, shouldCheckSpec bool) {
	if secCtx == nil {
		return false, false
	}

	if pc.isUserExplicitlyDeactivated(secCtx.AccountID) {
		return false, false
	}

	objID, ok := obj[objects.FieldKeyID].(string)
	if !ok {
		return true, true
	}

	cacheKey := fmt.Sprintf("%s:%s", secCtx.AccountID, objID)
	if cached, found := pc.lookupAccessCache(cacheKey); found {
		pc.cacheHits.Add(1)
		return cached, cached
	}

	pc.cacheMisses.Add(1)

	privilegeTags := extractPrivilegeTags(obj)
	if len(privilegeTags) == 0 {
		pc.storeAccessCache(LockNamePermissionCacheCheckAccessCacheNoTags, cacheKey, true)
		return true, true
	}

	var userPerms *UserPermissions
	var hasUserPerms bool
	pc.withRLock(LockNamePermissionCacheCheckAccessGetPerms, func() {
		userPerms, hasUserPerms = pc.userPermissions[secCtx.AccountID]
	})
	if !hasUserPerms {
		return false, false
	}

	allowed := pc.evaluatePrivilegeTagAccess(objID, cacheKey, privilegeTags, userPerms)
	return allowed, allowed
}

// InvalidateObjectAccess invalidates cached access for an object
// Call this when an object's privilege tags change
func (pc *PermissionCache) InvalidateObjectAccess(objID string) {
	pc.invalidationsTotal.Add(1)
	pc.withLock(LockNamePermissionCacheInvalidateObject, func() {
		suffix := ":" + objID
		for key := range pc.accessCache {
			if strings.HasSuffix(key, suffix) {
				delete(pc.accessCache, key)
			}
		}
		delete(pc.privilegeTags, objID)
	})
}

// InvalidateUserCache invalidates all cached access for a user
// Call this when user's roles/permissions change
func (pc *PermissionCache) InvalidateUserCache(accountID string) {
	pc.invalidationsTotal.Add(1)
	pc.withLock(LockNamePermissionCacheInvalidateUser, func() {
		prefix := accountID + ":"
		for key := range pc.accessCache {
			if strings.HasPrefix(key, prefix) {
				delete(pc.accessCache, key)
			}
		}
		delete(pc.userPermissions, accountID)
	})
}

// extractPrivilegeTags extracts privilege tags from an object
// extractPrivilegeTags is a convenience wrapper around ExtractPrivilegeTags.
// Kept for backward compatibility with existing code.
func extractPrivilegeTags(obj map[string]any) []string {
	return ExtractPrivilegeTags(obj)
}

// extractAccessPermissions is a convenience wrapper around ExtractAccessPermissions.
// Kept for backward compatibility with existing code.
func extractAccessPermissions(permissions []string) []string {
	return ExtractAccessPermissions(permissions)
}

// GetSpecLoader returns the underlying spec loader
// Implements PermissionCache interface
func (pc *PermissionCache) GetSpecLoader() any {
	return pc.specLoader
}

// GetSpecLoaderTyped returns the spec loader as SpecLoader interface
func (pc *PermissionCache) GetSpecLoaderTyped() SpecLoader {
	return pc.specLoader
}

// extractFieldAccessRules extracts access rules from a field definition
func extractFieldAccessRules(fieldMap map[string]any) *FieldAccessRules {
	rules := &FieldAccessRules{}

	// Extract from access metadata
	if accessMeta, ok := fieldMap["access"].(map[string]any); ok {
		// Read access
		if readMeta, ok := accessMeta["read"].(map[string]any); ok {
			if roles, ok := readMeta[objects.FieldKeyRoles].([]any); ok {
				rules.ReadRoles = make([]string, len(roles))
				for i, r := range roles {
					if role, ok := r.(string); ok {
						rules.ReadRoles[i] = role
					}
				}
			}
			if perms, ok := readMeta[objects.FieldKeyPermissions].([]any); ok {
				rules.ReadPerms = make([]string, len(perms))
				for i, p := range perms {
					if perm, ok := p.(string); ok {
						rules.ReadPerms[i] = perm
					}
				}
			}
		}

		// Write access
		if writeMeta, ok := accessMeta["write"].(map[string]any); ok {
			if roles, ok := writeMeta[objects.FieldKeyRoles].([]any); ok {
				rules.WriteRoles = make([]string, len(roles))
				for i, r := range roles {
					if role, ok := r.(string); ok {
						rules.WriteRoles[i] = role
					}
				}
			}
			if perms, ok := writeMeta[objects.FieldKeyPermissions].([]any); ok {
				rules.WritePerms = make([]string, len(perms))
				for i, p := range perms {
					if perm, ok := p.(string); ok {
						rules.WritePerms[i] = perm
					}
				}
			}
		}

		// Additional access requirements
		if requires, ok := accessMeta["requires"].([]any); ok {
			rules.RequiresAccess = make([]string, len(requires))
			for i, r := range requires {
				if req, ok := r.(string); ok {
					rules.RequiresAccess[i] = req
				}
			}
		}
	}

	// Extract sensitivity from checklist
	if checklist, ok := fieldMap["checklist"].(map[string]any); ok {
		if security, ok := checklist["security"].(string); ok {
			securityLower := strings.ToLower(security)
			if strings.Contains(securityLower, "sensitive") ||
				strings.Contains(securityLower, "confidential") {
				rules.IsSensitive = true
			}
		}
	}

	// Only return rules if there are any restrictions
	if len(rules.ReadRoles) == 0 && len(rules.ReadPerms) == 0 &&
		len(rules.WriteRoles) == 0 && len(rules.WritePerms) == 0 &&
		!rules.IsSensitive && len(rules.RequiresAccess) == 0 {
		return nil // No restrictions
	}

	return rules
}
