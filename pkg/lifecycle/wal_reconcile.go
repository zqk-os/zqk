package lifecycle

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// WALMismatchMessagePrefix is the canonical message prefix emitted by system check
	// when an active CAS object's status diverges from its latest journaled lifecycle WAL status.
	WALMismatchMessagePrefix = "Lifecycle WAL mismatch detected for object "

	// WALReconcileActorDefault is the default actor recorded in audited reconciliation WAL entries.
	WALReconcileActorDefault = "system-check-auto-remedy"

	// WALReconcileReasonDefault is the default reason recorded in audited reconciliation WAL entries.
	WALReconcileReasonDefault = "cas_wal_reconciliation"

	// WALReconcileScopeKeyReconciled marks an appended WAL entry as an audited reconciliation record.
	WALReconcileScopeKeyReconciled     = "reconciled"
	WALReconcileScopeKeyActor          = "actor"
	WALReconcileScopeKeyReason         = "reason"
	WALReconcileScopeKeyCASMTime       = "cas_mtime"
	WALReconcileScopeKeyWALTimestamp   = "wal_ts"
	WALReconcileScopeKeyPreviousWALSeq = "previous_wal_seq"
	// WALReconcileScopeKeyCASMTimeOrder records whether CAS mtime was strictly newer
	// than the prior WAL timestamp ("newer") or a lawful historical repair with
	// CAS mtime not newer ("not_newer").
	WALReconcileScopeKeyCASMTimeOrder = "cas_mtime_order"
	WALReconcileCASMTimeOrderNewer    = "newer"
	WALReconcileCASMTimeOrderNotNewer = "not_newer"
)

// WALReconcileEligibility captures the result of evaluating whether a CAS-vs-WAL
// lifecycle status mismatch may be safely reconciled by appending an audited WAL entry.
type WALReconcileEligibility struct {
	Eligible         bool
	AlreadySynced    bool
	Reason           string
	CASStatus        string
	WALStatus        string
	CASModTime       time.Time
	WALTimestamp     time.Time
	WALSeq           int64
	ResolvedFilePath string
}

// WALReconcileRequest describes an audited reconciliation request for one object.
type WALReconcileRequest struct {
	Kind     string
	ObjectID string
	FilePath string
	Actor    string
	Reason   string
}

// WALReconcileResult summarizes the outcome of reconciling an object's lifecycle WAL
// entry from its current valid CAS state.
type WALReconcileResult struct {
	Reconciled     bool
	AlreadySynced  bool
	Kind           string
	ObjectID       string
	FromStatus     string
	ToStatus       string
	Seq            int64
	PreviousWALSeq int64
	CASModTime     time.Time
	WALTimestamp   time.Time
	Actor          string
	Reason         string
}

// CanReconcileWALMismatch determines whether an object's CAS-vs-WAL lifecycle mismatch
// satisfies all safety preconditions for audited append-only WAL reconciliation:
//  1. The CAS file exists, parses as valid YAML, and matches (objectID, kind).
//  2. If the CAS file is hash-addressed (<64-hex>.yaml), its content SHA-256 matches
//     its filename hash and (when a CAS index is present) matches the active index hash.
//  3. The CAS status is non-empty and a valid lifecycle status for the object's kind.
//  4. A lifecycle WAL status_transition exists for (kind, objectID) with a different status.
//  5. WAL→CAS is a lawful lifecycle transition for the kind (illegal jumps are refused).
//     CAS mtime newer than wal_ts is preferred evidence, but a verified lawful forward
//     transition may still reconcile historical mismatches where cas_mtime <= wal_ts
//     (clock skew or an illegally journaled reverse WAL entry after a valid CAS state).
func CanReconcileWALMismatch(projectRoot, kind, objectID, filePath string) (WALReconcileEligibility, error) {
	projectRoot = strings.TrimSpace(projectRoot)
	kind = strings.TrimSpace(kind)
	objectID = strings.TrimSpace(objectID)
	filePath = strings.TrimSpace(filePath)

	if projectRoot == emptyValue || kind == emptyValue || objectID == emptyValue {
		return WALReconcileEligibility{Reason: "project root, kind, and object ID are required"}, nil
	}

	resolvedPath := filePath
	if resolvedPath != emptyValue && !filepath.IsAbs(resolvedPath) {
		resolvedPath = filepath.Join(projectRoot, resolvedPath)
	}
	if resolvedPath == emptyValue {
		return WALReconcileEligibility{Reason: "active CAS file path is required"}, nil
	}

	content, casModTime, reject := loadAndVerifyReconcileCASFile(resolvedPath, kind, objectID)
	if reject != nil {
		return *reject, nil
	}

	casStatus, reject := parseAndValidateReconcileCASStatus(projectRoot, resolvedPath, kind, objectID, content, casModTime)
	if reject != nil {
		return *reject, nil
	}

	return evaluateWALTransitionEligibility(projectRoot, resolvedPath, kind, objectID, casStatus, casModTime)
}

func loadAndVerifyReconcileCASFile(resolvedPath, kind, objectID string) ([]byte, time.Time, *WALReconcileEligibility) {
	info, err := fileutil.Stat(resolvedPath)
	if err != nil {
		return nil, time.Time{}, &WALReconcileEligibility{
			Reason:           fmt.Sprintf("CAS file unavailable: %v", err),
			ResolvedFilePath: resolvedPath,
		}
	}
	if info.IsDir() {
		return nil, time.Time{}, &WALReconcileEligibility{
			Reason:           "CAS path points to a directory, not an object file",
			ResolvedFilePath: resolvedPath,
		}
	}
	casModTime := info.ModTime().UTC()

	content, err := fileutil.ReadFile(resolvedPath)
	if err != nil {
		return nil, time.Time{}, &WALReconcileEligibility{
			Reason:           fmt.Sprintf("failed to read CAS file: %v", err),
			ResolvedFilePath: resolvedPath,
		}
	}
	if len(content) == 0 {
		return nil, time.Time{}, &WALReconcileEligibility{
			Reason:           "CAS file is empty",
			ResolvedFilePath: resolvedPath,
		}
	}

	// Verify content-hash integrity for hash-addressed CAS blobs and active CAS index alignment.
	contentHash := storage.CalculateSHA256Hash(content)
	fileHashFromName := extractHexHashFromFilename(filepath.Base(resolvedPath))
	if fileHashFromName != emptyValue && !strings.EqualFold(contentHash, fileHashFromName) {
		return nil, time.Time{}, &WALReconcileEligibility{
			Reason:           "CAS file content hash does not match filename hash (corrupted or tampered blob)",
			ResolvedFilePath: resolvedPath,
		}
	}
	if casDir := findCASIndexDir(resolvedPath, kind); casDir != emptyValue {
		cas := storage.OpenContentAddressableStorage(casDir, kind)
		indexedHash, idxErr := cas.GetHashForID(objectID)
		if idxErr != nil || strings.TrimSpace(indexedHash) == emptyValue {
			logging.LogSwallowedError(idxErr)
			return nil, time.Time{}, &WALReconcileEligibility{
				Reason:           "object is not mapped in the active CAS index",
				ResolvedFilePath: resolvedPath,
			}
		}
		if !strings.EqualFold(indexedHash, contentHash) {
			return nil, time.Time{}, &WALReconcileEligibility{
				Reason:           "CAS file hash does not match active CAS index hash (stale or corrupted blob)",
				ResolvedFilePath: resolvedPath,
			}
		}
	}
	return content, casModTime, nil
}

func parseAndValidateReconcileCASStatus(
	projectRoot, resolvedPath, kind, objectID string,
	content []byte,
	casModTime time.Time,
) (string, *WALReconcileEligibility) {
	// Parse YAML strictly and verify identity fields to reject corrupted objects.
	var doc map[string]any
	if err := yaml.Unmarshal(content, &doc); err != nil || len(doc) == 0 {
		logging.LogSwallowedError(err)
		return emptyValue, &WALReconcileEligibility{
			Reason:           "CAS file is not valid YAML",
			ResolvedFilePath: resolvedPath,
		}
	}

	yamlID, _ := doc[objects.FieldKeyID].(string)
	if strings.TrimSpace(yamlID) != objectID {
		return emptyValue, &WALReconcileEligibility{
			Reason:           fmt.Sprintf("CAS object id %q does not match expected id %q", strings.TrimSpace(yamlID), objectID),
			ResolvedFilePath: resolvedPath,
		}
	}
	if yamlKind := strings.TrimSpace(objects.GetString(doc, objects.FieldKeyKind)); yamlKind != emptyValue {
		if !strings.EqualFold(yamlKind, kind) {
			return emptyValue, &WALReconcileEligibility{
				Reason:           fmt.Sprintf("CAS object kind %q does not match expected kind %q", yamlKind, kind),
				ResolvedFilePath: resolvedPath,
			}
		}
	}

	rawStatus, ok := doc[objects.FieldKeyStatus].(string)
	casStatus := strings.TrimSpace(rawStatus)
	if !ok || casStatus == emptyValue {
		return emptyValue, &WALReconcileEligibility{
			Reason:           "CAS object has missing or non-string status",
			ResolvedFilePath: resolvedPath,
		}
	}

	validStatus, err := isValidSchemaStatusForKind(projectRoot, kind, casStatus)
	if err != nil {
		return emptyValue, &WALReconcileEligibility{
			Reason:           fmt.Sprintf("unable to verify schema lifecycle for kind %q: %v", kind, err),
			CASStatus:        casStatus,
			CASModTime:       casModTime,
			ResolvedFilePath: resolvedPath,
		}
	}
	if !validStatus {
		return emptyValue, &WALReconcileEligibility{
			Reason:           fmt.Sprintf("CAS status %q is not a valid schema status for kind %q", casStatus, kind),
			CASStatus:        casStatus,
			CASModTime:       casModTime,
			ResolvedFilePath: resolvedPath,
		}
	}
	return casStatus, nil
}

func evaluateWALTransitionEligibility(
	projectRoot, resolvedPath, kind, objectID, casStatus string,
	casModTime time.Time,
) (WALReconcileEligibility, error) {
	// Re-read the WAL fresh before checking mismatch & timestamp ordering.
	InvalidateWALStatusCache(projectRoot)
	walState, found, err := LookupLatestWALState(projectRoot, kind, objectID)
	if err != nil {
		return WALReconcileEligibility{}, errfmt.Newf("lookup latest WAL state for %s (%s)", objectID, kind).Wrap(err)
	}
	if !found || strings.TrimSpace(walState.Status) == emptyValue {
		return WALReconcileEligibility{
			Reason:           "no lifecycle WAL entry found for object",
			CASStatus:        casStatus,
			CASModTime:       casModTime,
			ResolvedFilePath: resolvedPath,
		}, nil
	}

	if strings.EqualFold(casStatus, walState.Status) {
		return WALReconcileEligibility{
			Eligible:         false,
			AlreadySynced:    true,
			Reason:           "CAS status already matches latest WAL status",
			CASStatus:        casStatus,
			WALStatus:        walState.Status,
			CASModTime:       casModTime,
			WALTimestamp:     walState.Timestamp.UTC(),
			WALSeq:           walState.Seq,
			ResolvedFilePath: resolvedPath,
		}, nil
	}

	if walState.Timestamp.IsZero() {
		return WALReconcileEligibility{
			Reason:           "latest WAL entry has unknown timestamp",
			CASStatus:        casStatus,
			WALStatus:        walState.Status,
			CASModTime:       casModTime,
			WALSeq:           walState.Seq,
			ResolvedFilePath: resolvedPath,
		}, nil
	}

	lawful, transErr := isLawfulLifecycleTransition(projectRoot, kind, walState.Status, casStatus)
	if transErr != nil {
		return WALReconcileEligibility{
			Reason: fmt.Sprintf(
				"unable to verify lifecycle transition %s -> %s for kind %q: %v",
				walState.Status, casStatus, kind, transErr,
			),
			CASStatus:        casStatus,
			WALStatus:        walState.Status,
			CASModTime:       casModTime,
			WALTimestamp:     walState.Timestamp.UTC(),
			WALSeq:           walState.Seq,
			ResolvedFilePath: resolvedPath,
		}, nil
	}
	if !lawful {
		return WALReconcileEligibility{
			Reason: fmt.Sprintf(
				"CAS status %q is not a lawful lifecycle transition from WAL status %q for kind %q (illegal jump refused)",
				casStatus, walState.Status, kind,
			),
			CASStatus:        casStatus,
			WALStatus:        walState.Status,
			CASModTime:       casModTime,
			WALTimestamp:     walState.Timestamp.UTC(),
			WALSeq:           walState.Seq,
			ResolvedFilePath: resolvedPath,
		}, nil
	}

	return WALReconcileEligibility{
		Eligible:         true,
		CASStatus:        casStatus,
		WALStatus:        walState.Status,
		CASModTime:       casModTime,
		WALTimestamp:     walState.Timestamp.UTC(),
		WALSeq:           walState.Seq,
		ResolvedFilePath: resolvedPath,
	}, nil
}

// ReconcileWALFromCAS appends an audited status_transition entry to the append-only
// lifecycle WAL to bring the journal in sync with a verified, newer CAS object.
// Existing WAL entries are never modified or deleted.
func ReconcileWALFromCAS(projectRoot string, req WALReconcileRequest) (*WALReconcileResult, error) {
	elig, err := CanReconcileWALMismatch(projectRoot, req.Kind, req.ObjectID, req.FilePath)
	if err != nil {
		return nil, err
	}
	if elig.AlreadySynced {
		return &WALReconcileResult{
			Reconciled:     false,
			AlreadySynced:  true,
			Kind:           strings.TrimSpace(req.Kind),
			ObjectID:       strings.TrimSpace(req.ObjectID),
			FromStatus:     elig.WALStatus,
			ToStatus:       elig.CASStatus,
			PreviousWALSeq: elig.WALSeq,
			CASModTime:     elig.CASModTime,
			WALTimestamp:   elig.WALTimestamp,
		}, nil
	}
	if !elig.Eligible {
		return nil, errfmt.Errorf("refusing WAL reconciliation for %s (%s): %s", req.ObjectID, req.Kind, elig.Reason)
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == emptyValue {
		actor = WALReconcileActorDefault
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == emptyValue {
		reason = WALReconcileReasonDefault
	}

	wal, err := GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return nil, errfmt.Newf("open lifecycle WAL for reconciliation").Wrap(err)
	}

	mtimeOrder := WALReconcileCASMTimeOrderNotNewer
	if elig.CASModTime.After(elig.WALTimestamp) {
		mtimeOrder = WALReconcileCASMTimeOrderNewer
	}

	ev := &LifecycleEvent{
		EventType:  EventTypeStatusTransition,
		Kind:       strings.TrimSpace(req.Kind),
		ID:         strings.TrimSpace(req.ObjectID),
		FromStatus: elig.WALStatus,
		ToStatus:   elig.CASStatus,
		Scope: map[string]string{
			WALReconcileScopeKeyReconciled:     "true",
			WALReconcileScopeKeyActor:          actor,
			WALReconcileScopeKeyReason:         reason,
			WALReconcileScopeKeyCASMTime:       elig.CASModTime.UTC().Format(time.RFC3339),
			WALReconcileScopeKeyWALTimestamp:   elig.WALTimestamp.UTC().Format(time.RFC3339),
			WALReconcileScopeKeyPreviousWALSeq: strconv.FormatInt(elig.WALSeq, 10),
			WALReconcileScopeKeyCASMTimeOrder:  mtimeOrder,
		},
	}

	if err := wal.Append(ev); err != nil {
		return nil, errfmt.Newf("append lifecycle WAL reconciliation entry").Wrap(err)
	}
	if err := wal.Sync(); err != nil {
		return nil, errfmt.Newf("sync lifecycle WAL after reconciliation").Wrap(err)
	}

	InvalidateWALStatusCache(projectRoot)
	var newSeq int64
	if st, found, lookupErr := LookupLatestWALState(projectRoot, req.Kind, req.ObjectID); lookupErr == nil && found {
		newSeq = st.Seq
	}

	return &WALReconcileResult{
		Reconciled:     true,
		AlreadySynced:  false,
		Kind:           strings.TrimSpace(req.Kind),
		ObjectID:       strings.TrimSpace(req.ObjectID),
		FromStatus:     elig.WALStatus,
		ToStatus:       elig.CASStatus,
		Seq:            newSeq,
		PreviousWALSeq: elig.WALSeq,
		CASModTime:     elig.CASModTime,
		WALTimestamp:   elig.WALTimestamp,
		Actor:          actor,
		Reason:         reason,
	}, nil
}

func isValidSchemaStatusForKind(projectRoot, kind, status string) (bool, error) {
	return lifecycleLoaderForProject(projectRoot).IsValidStatus(kind, status)
}

func isLawfulLifecycleTransition(projectRoot, kind, fromStatus, toStatus string) (bool, error) {
	return lifecycleLoaderForProject(projectRoot).IsValidTransition(kind, fromStatus, toStatus)
}

func lifecycleLoaderForProject(projectRoot string) *objects.LifecycleLoader {
	if projectRoot != emptyValue {
		lcDir := filepath.Join(projectRoot, paths.ProjectDataDir, "specs", "lifecycles")
		if info, err := fileutil.Stat(lcDir); err == nil && info.IsDir() {
			return objects.NewLifecycleLoader(lcDir)
		}
	}
	return objects.GetGlobalLifecycleLoader()
}

func extractHexHashFromFilename(filename string) string {
	if !fileutil.IsYAMLPath(strings.ToLower(filename)) {
		return emptyValue
	}
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	if len(base) != 64 {
		return emptyValue
	}
	for _, c := range base {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return emptyValue
		}
	}
	return strings.ToLower(base)
}

func findCASIndexDir(resolvedPath, kind string) string {
	indexName := "." + kind + ".index"
	dir := filepath.Dir(resolvedPath)
	if _, err := fileutil.Stat(filepath.Join(dir, indexName)); err == nil {
		return dir
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if _, err := fileutil.Stat(filepath.Join(parent, indexName)); err == nil {
			return parent
		}
	}
	return emptyValue
}
