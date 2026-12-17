// Package storage provides a unified storage abstraction layer for zqk,
// supporting both file-based and graph-based storage backends through a
// common interface.
//
// This file contains shared utilities used by both FileObjectStorage and
// GraphObjectStorage to ensure consistent behavior across backends.
package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// ClampInt clamps val to the [minVal, maxVal] range.
func ClampInt(val, minVal, maxVal int) int {
	return min(max(val, minVal), maxVal)
}

// ParseTimeWindowRFC3339 parses windowStart and windowEnd as RFC3339 times.
// Returns false if either string fails to parse.
func ParseTimeWindowRFC3339(windowStart, windowEnd string) (time.Time, time.Time, bool) {
	startTime, err1 := time.Parse(time.RFC3339, windowStart)
	endTime, err2 := time.Parse(time.RFC3339, windowEnd)
	if err1 != nil || err2 != nil {
		return time.Time{}, time.Time{}, false
	}
	return startTime, endTime, true
}

// ============================================================================
// Shared Permission Checking
// ============================================================================

// CheckPermission checks if the security context has permission for the operation.
// This is a shared utility used by both file and graph storage backends.
//
// Permission format: "operation:kind" (e.g., "read:backlog_item", "write:*")
// Special handling:
//   - System account always has access
//   - Admin role has all permissions
//   - Wildcard permissions (e.g., "read:*") grant access to all kinds
//
// Returns ErrPermissionDenied if permission is denied, nil otherwise.
func CheckPermission(secCtx *pkgctx.SecurityContext, operation, kind string) error {
	if secCtx == nil {
		return ErrPermissionDenied
	}
	// System account always has access (including retired "system" / "account:system" aliases).
	if pkgctx.IsSystemAccount(secCtx.AccountID) {
		return nil
	}

	// Check for wildcard permissions
	for _, perm := range secCtx.Permissions {
		if perm == fmt.Sprintf("%s:*", operation) {
			return nil
		}
		if perm == fmt.Sprintf("%s:%s", operation, kind) {
			return nil
		}
		// delete:core → delete of kernel-critical kinds only (reason-code waived separately).
		// TRACK: follow-up in kernel backlog
		if operation == OpDelete && perm == pkgctx.PermissionDeleteCore && isCoreKernelKind(kind) {
			return nil
		}
	}

	// Check roles (admin has all permissions)
	if slices.Contains(secCtx.Roles, "admin") {
		return nil
	}

	return ErrPermissionDenied
}

// CheckPermissionWithKindSpecialCases checks permission with special handling for specific kinds.
// This extends CheckPermission with kind-specific logic (e.g., keystore_entry).
//
// For keystore_entry:
//   - Read access is always allowed (filtering happens in Read/List methods)
//   - Write access requires admin or ownership (checked in Update/Delete methods)
func CheckPermissionWithKindSpecialCases(secCtx *pkgctx.SecurityContext, operation, kind string) error {
	// First check standard permissions
	if err := CheckPermission(secCtx, operation, kind); err == nil {
		return nil
	}

	// Special handling for keystore_entry
	if kind == objects.KindKeystoreEntry {
		if operation == "read" {
			// Read access is allowed - filtering by account_id happens in Read/List
			return nil
		}
		// Write operations require admin or ownership (checked in Update/Delete)
		// For now, allow if admin, otherwise check in Update/Delete
		if slices.Contains(secCtx.Roles, "admin") {
			return nil
		}
		// Non-admin write access will be checked in Update/Delete by verifying account_id
		return nil
	}

	return ErrPermissionDenied
}

// ============================================================================
// Shared Metadata Management
// ============================================================================

// EnsureObjectMetadata ensures required metadata fields are set on an object.
// This is a shared utility used by both file and graph storage backends.
//
// Sets:
//   - created_at, created_by (if isCreate is true and not already set)
//   - updated_at, updated_by (always set)
//   - namespace_id (derived from object ID if not already set)
//
// The namespace_id is derived from the object ID to enable namespace-aware operations
// while maintaining backward compatibility with legacy IDs.
//
// idValidator can be nil - if provided, it's used to infer kind from ID for namespace lookup.
// On create, ctx may carry WithPromoteOnCreate so a valid shovel-ready status skips draft-first coerce.
func EnsureObjectMetadata(ctx context.Context, obj map[string]any, secCtx *pkgctx.SecurityContext, isCreate bool, idValidator IDValidatorProvider) {
	now := zqktime.NowRFC3339UTC()

	var accountID string
	if secCtx != nil {
		accountID = secCtx.AccountID
	}
	actor := pkgctx.ActorIDForAttribution(accountID)

	if isCreate {
		if !pkgctx.IsLifecycleBreakGlass(ctx) && (secCtx == nil || !pkgctx.IsSystemAccount(secCtx.AccountID)) {
			obj[objects.FieldKeyCreatedAt] = now
			obj[objects.FieldKeyCreatedBy] = actor
			delete(obj, "cas_address")
			delete(obj, "hash")
		} else {
			if _, ok := obj[objects.FieldKeyCreatedAt]; !ok {
				obj[objects.FieldKeyCreatedAt] = now
			}
			if existing, ok := obj[objects.FieldKeyCreatedBy].(string); !ok || existing == emptyValue {
				obj[objects.FieldKeyCreatedBy] = actor
			} else {
				obj[objects.FieldKeyCreatedBy] = pkgctx.ActorIDForAttribution(existing)
			}
		}
		// Ensure create status is a valid lifecycle origin (or another valid status).
		// Missing or invalid status → lifecycle origin. Avoids stranded objects
		// (promote requires a known status) without CLI hard-reject friction.
		// WithPromoteOnCreate, non-CLI, or bypass kinds keep a valid non-preliminary status (skip draft plane).
		ensureCreateLifecycleStatus(ctx, obj, pkgctx.GetPromoteOnCreate(ctx))

		// On create, preserve caller-supplied updated_at/updated_by for break-glass or system
		// fixtures/migrations; always stamp for standard accounts.
		if !pkgctx.IsLifecycleBreakGlass(ctx) && (secCtx == nil || !pkgctx.IsSystemAccount(secCtx.AccountID)) {
			obj[objects.FieldKeyUpdatedAt] = now
			obj[objects.FieldKeyUpdatedBy] = actor
			delete(obj, "cas_address")
			delete(obj, "hash")
		} else {
			if !hasNonEmptyMetadataValue(obj, objects.FieldKeyUpdatedAt) {
				obj[objects.FieldKeyUpdatedAt] = now
			}
			if existing, ok := obj[objects.FieldKeyUpdatedBy].(string); !ok || existing == emptyValue {
				obj[objects.FieldKeyUpdatedBy] = actor
			} else {
				obj[objects.FieldKeyUpdatedBy] = pkgctx.ActorIDForAttribution(existing)
			}
		}

		ensureCreateProvenance(ctx, obj, secCtx, actor, now)
	} else {
		// On update, always bump updated_at and updated_by for every mutation (including system/CLI
		// accounts) so recency checks (e.g. CAP stage gates, optimistic locking) observe the write.
		// Explicit break-glass overrides of updated_at/updated_by are applied by callers immediately after.
		obj[objects.FieldKeyUpdatedAt] = now
		obj[objects.FieldKeyUpdatedBy] = actor
		if !pkgctx.IsLifecycleBreakGlass(ctx) && (secCtx == nil || !pkgctx.IsSystemAccount(secCtx.AccountID)) {
			delete(obj, "cas_address")
			delete(obj, "hash")
		}
		ensureUpdateProvenance(ctx, obj, secCtx, actor, now)
	}

	// Inject version_context defaulting to 'default' if missing (Ontology Layer Scoping)
	if _, hasVersion := obj[ConstVersionContext]; !hasVersion {
		obj[ConstVersionContext] = "default"
	}

	// Normalize or set namespace_id so it always matches the validation pattern.
	// Invalid values (e.g. "cli" from operation_type) cause "namespace_id does not match pattern" on create.
	kind, _ := obj[objects.FieldKeyKind].(string)
	if ns := objects.GetString(obj, objects.FieldKeyNamespaceID); ns != emptyValue {
		config := validation.GetGlobalNamespacesConfig()
		if config != nil {
			pattern := config.GetNamespaceValidationPattern()
			if pattern != emptyValue {
				if re, err := validation.GetCachedRegexp(pattern); err == nil && !re.MatchString(ns) {
					// Present but invalid — replace with default for this kind
					if kind != emptyValue {
						registry := validation.GetNamespaceRegistry()
						if defaultNS := registry.GetNamespaceForKind(kind); defaultNS != emptyValue {
							obj[objects.FieldKeyNamespaceID] = defaultNS
						}
					}
				}
			}
		}
	}

	// Derive namespace from object ID if not already set
	// This enables namespace-aware operations while maintaining backward compatibility
	if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
		if _, hasNamespace := obj[objects.FieldKeyNamespaceID]; !hasNamespace {
			parsed := validation.ParseNamespace(id)
			if parsed != nil && parsed.NamespaceID != emptyValue {
				// Object has a namespaced ID, store the namespace
				obj[objects.FieldKeyNamespaceID] = parsed.NamespaceID
			} else if idValidator != nil {
				// Legacy format (no namespace) - look up default namespace for this kind
				if kind == emptyValue {
					// Try to infer kind from ID
					kind = idValidator.InferKindFromID(id)
				}
				if kind != emptyValue {
					registry := validation.GetNamespaceRegistry()
					namespaceID := registry.GetNamespaceForKind(kind)
					if namespaceID != emptyValue {
						obj[objects.FieldKeyNamespaceID] = namespaceID
					}
				}
			}
		}
	}
}

// IDValidatorProvider provides ID validation capabilities without importing specific storage types
// This allows the shared metadata function to work with both file and graph storage
type IDValidatorProvider interface {
	InferKindFromID(id string) string
}

// IDValidatorAdapter adapts *validation.IDValidator to IDValidatorProvider interface
type IDValidatorAdapter struct {
	IDValidator *validation.IDValidator
}

// InferKindFromID implements IDValidatorProvider interface
func (a *IDValidatorAdapter) InferKindFromID(id string) string {
	if a.IDValidator == nil {
		return ""
	}
	return a.IDValidator.InferKindFromID(id)
}

// ValidateIDFormatStrict loads patterns for kind and strictly validates id against kind format rules.
func ValidateIDFormatStrict(v *validation.IDValidator, id, kind string) error {
	if v == nil {
		return nil
	}
	if err := v.EnsurePatternForKind(kind); err != nil {
		return errfmt.Newf(ErrMsgLoadIDPatternsValidation).Wrap(err)
	}
	valid, err := v.ValidateID(id, kind)
	if err != nil {
		return errfmt.Newf(ErrMsgValidateID).Wrap(err)
	}
	if !valid {
		return formatInvalidIDFormatError(v, kind, id)
	}
	return nil
}

// formatInvalidIDFormatError formats an invalid ID error that names the
// accepted prefix(es) for kind when known, so callers do not have to guess.
func formatInvalidIDFormatError(v *validation.IDValidator, kind, id string) error {
	if v != nil {
		prefixes := v.GetValidPrefixes(kind)
		if len(prefixes) == 1 {
			return errfmt.Errorf(ErrMsgInvalidIDFormatExpected, kind, id, prefixes[0]+"<suffix>")
		}
		if len(prefixes) > 1 {
			return errfmt.Errorf(ErrMsgInvalidIDFormatExpected, kind, id, strings.Join(prefixes, ", "))
		}
	}
	return errfmt.Errorf(ErrMsgInvalidIDFormat, kind, id)
}

// ensureCreateProvenance populates the common provenance block on newly created objects
// with the full active identity record (account, roles, persona, agent, kernel session, host session, parent session).
func ensureCreateProvenance(ctx context.Context, obj map[string]any, secCtx *pkgctx.SecurityContext, defaultActor, defaultTimestamp string) {
	if obj == nil {
		return
	}
	if existing, ok := obj[objects.FieldKeyProvenance].(map[string]any); ok && len(existing) > 0 {
		return
	}

	actor := objects.GetString(obj, objects.FieldKeyCreatedBy)
	if actor == emptyValue {
		actor = defaultActor
	}
	createdAt := objects.GetString(obj, objects.FieldKeyCreatedAt)
	if createdAt == emptyValue {
		createdAt = defaultTimestamp
	}

	rec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	if rec.AccountID == emptyValue {
		rec.AccountID = actor
	}

	prov := map[string]any{
		"actor":      actor,
		"account_id": rec.AccountID,
		"created_at": createdAt,
	}
	if len(rec.Roles) > 0 {
		prov["roles"] = rec.Roles
	}
	if rec.SessionID != emptyValue {
		prov["session_id"] = rec.SessionID
	}
	if rec.HostSessionID != emptyValue {
		prov["host_session_id"] = rec.HostSessionID
	}
	if rec.ParentSessionID != emptyValue {
		prov["parent_session_id"] = rec.ParentSessionID
	}
	if rec.PersonaID != emptyValue {
		prov["persona_id"] = rec.PersonaID
	}
	if rec.AgentID != emptyValue {
		prov["agent_id"] = rec.AgentID
	}
	obj[objects.FieldKeyProvenance] = prov
}

// ensureUpdateProvenance records the mutating identity on update while preserving creation provenance.
func ensureUpdateProvenance(ctx context.Context, obj map[string]any, secCtx *pkgctx.SecurityContext, defaultActor, now string) {
	if obj == nil {
		return
	}
	existing, ok := obj[objects.FieldKeyProvenance].(map[string]any)
	if !ok || len(existing) == 0 {
		ensureCreateProvenance(ctx, obj, secCtx, defaultActor, now)
		return
	}
	rec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	if rec.AccountID == emptyValue {
		rec.AccountID = defaultActor
	}
	lastMod := map[string]any{
		"actor":      defaultActor,
		"account_id": rec.AccountID,
		"updated_at": now,
	}
	if len(rec.Roles) > 0 {
		lastMod["roles"] = rec.Roles
	}
	if rec.SessionID != emptyValue {
		lastMod["session_id"] = rec.SessionID
	}
	if rec.HostSessionID != emptyValue {
		lastMod["host_session_id"] = rec.HostSessionID
	}
	if rec.ParentSessionID != emptyValue {
		lastMod["parent_session_id"] = rec.ParentSessionID
	}
	if rec.PersonaID != emptyValue {
		lastMod["persona_id"] = rec.PersonaID
	}
	if rec.AgentID != emptyValue {
		lastMod["agent_id"] = rec.AgentID
	}
	existing["last_modified_by"] = lastMod
}
