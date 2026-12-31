package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/when"
)

type fileObjectUpdatePrep struct {
	ctx                     context.Context
	secCtx                  *pkgctx.SecurityContext
	id                      string
	updates                 map[string]any
	kind                    string
	existing                map[string]any
	previousStateForJournal map[string]any
	spec                    *objects.Spec
	newID                   string
	idUpdated               bool
	expectedUpdatedAt       string
	isBuiltIn               bool
	hasAdminRole            bool
	oldState                string
	newState                string
	effectiveUpdates        map[string]any
	runtimeDeltaOnly        bool
}

// tdeInboxFilePath builds a traversal-safe UTC-timestamped TDE override filename under .zqk/inbox/human.
func tdeInboxFilePath(projectRoot, id string, now time.Time) (string, bool) {
	root := strings.TrimSpace(projectRoot)
	cleanID := strings.TrimSpace(id)
	if root == "" || cleanID == "" || cleanID == "." || cleanID == ".." {
		return "", false
	}
	if strings.ContainsAny(cleanID, `/\`) || strings.Contains(cleanID, "..") || filepath.Base(cleanID) != cleanID {
		return "", false
	}
	inboxPath := filepath.Join(root, paths.ProjectDataDir, paths.InboxSubdir, "human")
	filename := "tde_" + cleanID + "_" + now.UTC().Format("20060102150405") + ".json"
	return filepath.Join(inboxPath, filename), true
}

func (f *FileObjectStorage) loadExistingObjectForUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, updates map[string]any) (map[string]any, error) {
	// For keystore_entry, we need to read with system context to get all fields
	// (including credential_hash which is required for validation).
	var existing map[string]any
	var err error
	keystoreDir := objects.GetDirectoryFromKind(objects.KindKeystoreEntry)
	when.When(func() bool {
		return keystoreDir != emptyValue && objects.GetDirectoryFromKind(kind) == keystoreDir && secCtx != nil && secCtx.AccountID != pkgctx.SystemAccountID
	}).Then(func() {
		systemCtx := pkgctx.NewSystemSecurityContext()
		existing, err = f.readWithDryRunOverlay(ctx, systemCtx, id)
	}).OrElse(func() {
		existing, err = f.readWithDryRunOverlay(ctx, secCtx, id)
	}).Run()
	if err == nil {
		return existing, nil
	}
	if !crud.LiveCASBlobUnreadable(err) {
		return nil, err
	}
	// Unparseable live blob (committed conflict markers, truncated YAML):
	// merge-with-current is impossible. Treat the update map as the full replacement
	// when it carries the same id (repair-yaml / --file rewrite).
	if strings.TrimSpace(objects.GetString(updates, objects.FieldKeyID)) != id {
		return nil, err
	}
	replaced := maps.Clone(updates)
	if replaced == nil {
		replaced = make(map[string]any)
	}
	return replaced, nil
}

func validateKeystoreUpdatePermissions(secCtx *pkgctx.SecurityContext, kind string, existing, updates map[string]any) error {
	keystoreDir := objects.GetDirectoryFromKind(objects.KindKeystoreEntry)
	if keystoreDir == emptyValue || objects.GetDirectoryFromKind(kind) != keystoreDir {
		return nil
	}
	entryAccountID := objects.GetString(existing, objects.FieldKeyAccountID)
	if !slices.Contains(secCtx.Roles, "admin") && entryAccountID != secCtx.AccountID {
		return errfmt.Errorf(ErrMsgPermUpdateKeystore)
	}
	// Prevent non-system users from updating credential_hash or salt.
	if secCtx != nil && secCtx.AccountID != pkgctx.SystemAccountID {
		if _, hasHash := updates[objects.FieldKeyCredentialHash]; hasHash {
			return errfmt.Errorf(ErrMsgPermUpdateCredHash)
		}
		if _, hasSalt := updates[objects.FieldKeySalt]; hasSalt {
			return errfmt.Errorf(ErrMsgPermUpdateSalt)
		}
	}
	return nil
}

func (f *FileObjectStorage) resolveLifecycleLoader() *objects.LifecycleLoader {
	if loader := f.GetLifecycleLoader(); loader != nil {
		return loader
	}
	return objects.GetGlobalLifecycleLoader()
}

func (f *FileObjectStorage) validateAndApplyLifecycleTransitionForUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, kind, id string, existing, updates map[string]any) error {
	s := objects.GetString(updates, objects.FieldKeyStatus)
	if s == emptyValue {
		return nil
	}
	canonical, canonErr := canonicalizePersistedLifecycleStatus(f.GetLifecycleLoader(), kind, s)
	if canonErr != nil {
		return canonErr
	}
	updates[objects.FieldKeyStatus] = canonical

	existingStatus := objects.GetString(existing, objects.FieldKeyStatus)
	loader := f.resolveLifecycleLoader()
	if existingStatus != "" {
		if canonExisting, err := canonicalizePersistedLifecycleStatus(f.GetLifecycleLoader(), kind, existingStatus); err == nil {
			existingStatus = canonExisting
		}
	} else if loader != nil {
		if origin, err := loader.GetOriginStatus(kind); err == nil {
			existingStatus = origin
		}
	}

	if existingStatus != "" && canonical != existingStatus && !pkgctx.HasLifecycleBreakGlass(ctx) && loader != nil {
		valid, transErr := loader.IsValidTransition(kind, existingStatus, canonical)
		if transErr != nil || !valid {
			allowedTargets, allowedErr := loader.GetAllowedTransitions(kind, existingStatus)
			allowedDesc := "no allowed transition targets (terminal status)"
			if allowedErr == nil && len(allowedTargets) > 0 {
				allowedDesc = fmt.Sprintf("allowed transition target(s): [%s]", strings.Join(allowedTargets, ", "))
			}
			return errfmt.Errorf("illegal lifecycle status transition for %s %q: cannot transition from %q to %q (current status is %q; %s)", kind, id, existingStatus, canonical, existingStatus, allowedDesc)
		}
	}
	return checkVerificationOutcomeAuthority(kind, secCtx, canonical)
}

func applyOccupiableAndTDEGuards(projectRoot string, secCtx *pkgctx.SecurityContext, kind, id string, existing, updates map[string]any) {
	hasOccupiable, traitErr := objects.KindHasTrait(kind, objects.TraitOccupiable)
	if traitErr != nil {
		logging.LogSwallowedError(traitErr)
	}
	if hasOccupiable && objects.GetString(updates, objects.FieldKeyStatus) == objects.ObjectStatusInProgress {
		claimedBy := objects.GetString(updates, objects.FieldKeyClaimedBy)
		if claimedBy == "" {
			claimedBy = objects.GetString(existing, objects.FieldKeyClaimedBy)
		}
		claimedAt := objects.GetString(updates, objects.FieldKeyClaimedAt)
		if claimedAt == "" {
			claimedAt = objects.GetString(existing, objects.FieldKeyClaimedAt)
		}
		if claimedBy != "" && claimedAt == "" {
			updates[objects.FieldKeyClaimedAt] = time.Now().UTC().Format(time.RFC3339)
		}
	}

	statusVal := objects.GetString(updates, objects.FieldKeyStatus)
	if statusVal == "" || (kind != "test_case" && kind != "criteria" && kind != "convergence_session") {
		return
	}
	if !objects.GetGlobalStatusChecker().IsTerminal(kind, statusVal) || statusVal == "archived" {
		return
	}
	if secCtx != nil && (slices.Contains(secCtx.Roles, "scheduler") || secCtx.AccountID == pkgctx.SystemAccountID) {
		return
	}

	switch kind {
	case "criteria":
		updates[objects.FieldKeyStatus] = "awaiting_verification"
	case "convergence_session", "test_case":
		if cur := objects.GetString(existing, objects.FieldKeyStatus); cur != "" {
			updates[objects.FieldKeyStatus] = cur
		} else {
			updates[objects.FieldKeyStatus] = objects.ObjectStatusDraft
		}
	default:
		updates[objects.FieldKeyStatus] = "pending_verification"
	}
	if tdePath, ok := tdeInboxFilePath(projectRoot, id, time.Now().UTC()); ok {
		writeTDEStatusOverrideFile(tdePath, id, statusVal)
	}
}

func writeTDEStatusOverrideFile(tdePath, id, statusVal string) {
	tdePayload := map[string]string{
		"id":               id,
		"action":           "status_override",
		"requested_status": statusVal,
	}
	if dirErr := fileutil.EnsureDir(filepath.Dir(tdePath)); dirErr != nil {
		logging.LogSwallowedError(dirErr)
		return
	}
	tdeData, marshalErr := json.Marshal(tdePayload)
	if marshalErr != nil {
		logging.LogSwallowedError(marshalErr)
		return
	}
	if writeErr := fileutil.WriteFileAtomic(tdePath, tdeData, paths.FilePerm644); writeErr != nil {
		logging.LogSwallowedError(writeErr)
	}
}

func validateOptimisticLockAndProvenance(ctx context.Context, existing, updates map[string]any) (string, error) {
	var expectedUpdatedAt string
	if _, hasExpected := updates[FieldKeyExpectedUpdatedAt]; hasExpected {
		expectedUpdatedAt = objects.GetString(updates, FieldKeyExpectedUpdatedAt)
		delete(updates, FieldKeyExpectedUpdatedAt)
		if expectedUpdatedAt != "" {
			if objects.GetString(existing, objects.FieldKeyUpdatedAt) != expectedUpdatedAt {
				return "", ErrVersionConflict
			}
		}
	}

	if !pkgctx.HasLifecycleBreakGlass(ctx) {
		provenanceFields := []string{
			objects.FieldKeyCreatedAt,
			objects.FieldKeyCreatedBy,
			objects.FieldKeyUpdatedAt,
			objects.FieldKeyUpdatedBy,
			"cas_address",
			"hash",
		}
		var violating []string
		for _, field := range provenanceFields {
			if newVal, has := updates[field]; has {
				if existingVal, exists := existing[field]; exists && reflect.DeepEqual(newVal, existingVal) {
					delete(updates, field)
					continue
				}
				violating = append(violating, field)
			}
		}
		if len(violating) > 0 {
			return "", errfmt.Errorf("manual mutation of system provenance field(s) [%s] is restricted; provenance fields are system-computed and immutable", strings.Join(violating, ", "))
		}
	}
	return expectedUpdatedAt, nil
}

func (f *FileObjectStorage) validateNewObjectIDForUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, kind, id string, updates map[string]any) (string, bool, error) {
	newID := objects.GetString(updates, objects.FieldKeyID)
	if newID == "" || newID == id {
		return "", false, nil
	}
	if err := f.idValidator.LoadPatterns(); err != nil {
		return "", false, errfmt.Newf(ErrMsgLoadIDPatterns).Wrap(err)
	}
	valid, err := f.idValidator.ValidateID(newID, kind)
	if err != nil {
		return "", false, errfmt.Newf(ErrMsgValidateNewID).Wrap(err)
	}
	if !valid {
		return "", false, formatInvalidIDFormatError(f.idValidator, kind, newID)
	}
	_, err = f.Read(ctx, secCtx, newID)
	if err == nil {
		return "", false, errfmt.Errorf(ErrMsgObjectExistsFmt, newID)
	}
	errStr := err.Error()
	if !errors.Is(err, ErrObjectNotFound) && !strings.Contains(errStr, "not found") && !strings.Contains(errStr, "ID not found") {
		return "", false, errfmt.Newf(ErrMsgCheckNewIDExists).Wrap(err)
	}
	return newID, true, nil
}

func (f *FileObjectStorage) prepareFileObjectUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) (*fileObjectUpdatePrep, error) {
	if err := f.idValidator.LoadPatterns(); err != nil {
		return nil, errfmt.Newf(ErrMsgLoadIDPatterns).Wrap(err)
	}
	kind := f.idValidator.InferKindFromID(id)
	if kind == emptyValue {
		return nil, errfmt.Errorf(ErrMsgInferKindFailed, id)
	}

	existing, err := f.loadExistingObjectForUpdate(ctx, secCtx, id, kind, updates)
	if err != nil {
		return nil, err
	}
	existing[objects.FieldKeyKind] = kind

	previousStateForJournal := make(map[string]any)
	maps.Copy(previousStateForJournal, existing)

	if err := f.checkForBlockingIssuesBeforeWrite(ctx, OpUpdate, kind, id); err != nil {
		return nil, err
	}
	if err := f.checkPermission(secCtx, "write", kind); err != nil {
		return nil, err
	}
	if err := validateKeystoreUpdatePermissions(secCtx, kind, existing, updates); err != nil {
		return nil, err
	}
	if err := f.validateAndApplyLifecycleTransitionForUpdate(ctx, secCtx, kind, id, existing, updates); err != nil {
		return nil, err
	}

	applyOccupiableAndTDEGuards(f.projectRoot, secCtx, kind, id, existing, updates)

	expectedUpdatedAt, err := validateOptimisticLockAndProvenance(ctx, existing, updates)
	if err != nil {
		return nil, err
	}

	isBuiltIn := IsBuiltIn(existing)
	hasAdminRole := slices.Contains(secCtx.Roles, "admin")
	spec := f.loadSpecForKind(kind)
	objects.CoerceUpdateFields(kind, updates)
	if err := objects.ValidateObjectFieldRestrictions(spec, kind, updates); err != nil {
		return nil, errfmt.Errorf("validation failed: %w", err)
	}

	newID, idUpdated, err := f.validateNewObjectIDForUpdate(ctx, secCtx, kind, id, updates)
	if err != nil {
		return nil, err
	}

	return &fileObjectUpdatePrep{
		ctx:                     ctx,
		secCtx:                  secCtx,
		id:                      id,
		updates:                 updates,
		kind:                    kind,
		existing:                existing,
		previousStateForJournal: previousStateForJournal,
		spec:                    spec,
		newID:                   newID,
		idUpdated:               idUpdated,
		expectedUpdatedAt:       expectedUpdatedAt,
		isBuiltIn:               isBuiltIn,
		hasAdminRole:            hasAdminRole,
	}, nil
}
