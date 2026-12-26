package system

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/objects"
)

func checkIntegrity(ctx *cli.Context, cmd *cobra.Command, _ *parser.ParsedObject, filePath, kind string) (issues []Issue, autoFixed []string) {
	autoFixed = []string{} // Initialize to empty slice (reserved for future use)

	_, kindDir := resolveKindDirectoryFromContext(ctx, kind)
	if kindDir == emptyValue {
		return issues, autoFixed
	}

	// Load HashRegistry (use system context when cmd has no context, e.g. in tests)
	parentCtx := cmd.Context()
	if parentCtx == nil {
		parentCtx = pkgctx.NewSystemContext()
	}
	registry := storage.NewHashRegistry(parentCtx, kind, kindDir)
	if err := registry.Load(); err != nil {
		// Registry doesn't exist yet - not an error, just no integrity check
		return issues, autoFixed
	}

	// Read file content
	content, err := fileutil.ReadFile(filePath)
	if err != nil {
		issues = append(issues, Issue{
			Tier:     1,
			Category: "integrity",
			Message:  fmt.Sprintf("Failed to read file: %v", err),
		})
		return issues, autoFixed
	}

	// Calculate hash
	hashStr := storage.CalculateSHA256Hash(content)

	// Get filename relative to kind directory
	filename := filepath.Base(filePath)

	// Check hash
	expectedHash := registry.GetHash(filename)
	if expectedHash == emptyValue {
		// No hash recorded - check if file has been unhashed for too long (>30 seconds)
		// This indicates direct file manipulation outside CLI context
		fileInfo, err := fileutil.Stat(filePath)
		var ageMessage string
		if err == nil {
			age := time.Since(fileInfo.ModTime())
			if age > 30*time.Second {
				ageMessage = fmt.Sprintf(" (file modified %v ago - indicates direct file manipulation outside CLI)", age.Round(time.Second))
			}
		}

		// Tier 4 (recommendation) so it does not count as a violation; auto-fix still applies
		message := "No integrity hash recorded for this file" + ageMessage
		issues = append(issues, Issue{
			Tier:        4,
			Category:    "integrity",
			Message:     message,
			AutoFixable: true,
		})
	} else if expectedHash != hashStr {
		// Hash mismatch - can be auto-fixed if --auto-fix is enabled
		// If --force is also set, it will create an audit event
		issues = append(issues, Issue{
			Tier:        1,
			Category:    "integrity",
			Message:     fmt.Sprintf("Hash mismatch detected - file may have been tampered with (expected: %s..., got: %s...). Use --auto-fix to regenerate hash", expectedHash[:16], hashStr[:16]),
			AutoFixable: true, // Can be auto-fixed with --auto-fix flag
		})
	}

	return issues, autoFixed
}

// checkIntegrityWithRegistry verifies file integrity using a pre-loaded HashRegistry (cached version)
//
//nolint:unused // Replaced by checkIntegrityWithRegistryAndContent - reserved for legacy compatibility
func checkIntegrityWithRegistry(ctx *cli.Context, obj *parser.ParsedObject, filePath, kind string, registry storage.HashRegistryProvider) (issues []Issue, autoFixed []string) {
	// Read file content
	content, err := fileutil.ReadFile(filePath)
	if err != nil {
		return []Issue{
			{
				Tier:     1,
				Category: "integrity",
				Message:  fmt.Sprintf("Failed to read file: %v", err),
			},
		}, nil
	}
	return checkIntegrityWithRegistryAndContent(ctx, obj, filePath, kind, content, registry, nil)
}

// checkIntegrityWithRegistryAndContent verifies file integrity using pre-read content (optimized version)
// This function is called LAST in the check sequence to ensure all edits have completed and hashes have been computed
// CRITICAL: All kinds now use CAS - HashRegistry is deprecated. This function now uses CAS index exclusively.
// When storageProvider is non-nil and is *storage.FileObjectStorage, uses cached CAS (one index per kind) to avoid
// loading the full index per validation and OOM (see daemon memory sampling: loadLocked + json.Unmarshal hot path).
func checkIntegrityWithRegistryAndContent(ctx *cli.Context, obj *parser.ParsedObject, filePath, kind string, content []byte, _ storage.HashRegistryProvider, storageProvider storage.ObjectStorageProvider) (issues []Issue, autoFixed []string) {
	if ctx != nil {
		root := ProjectRootOrResolve(ctx.ProjectRoot)
		if storage.IsObjectDraftPlanePath(root, filePath) {
			// Draft-plane YAML is id-keyed and intentionally absent from the CAS index.
			return issues, autoFixed
		}
	}
	if streamIssues, handled := wave5CheckStreamRecordIntegrityIfApplicable(ctx, obj, filePath, kind, content, storageProvider); handled {
		return streamIssues, autoFixed
	}

	hashStr := storage.CalculateSHA256Hash(content)
	fileHashFromName := wave5ExtractCASFilenameHash(filepath.Base(filePath))

	_, kindDir := resolveKindDirectoryFromContext(ctx, kind)
	if kindDir == emptyValue {
		issues = append(issues, Issue{
			Tier:     1,
			Category: "integrity",
			Message:  fmt.Sprintf("Cannot check integrity: unknown kind '%s' for file %s", kind, filePath),
		})
		return issues, autoFixed
	}

	cas := wave5ResolveCachedOrFreshCAS(storageProvider, kindDir, kind)
	objectID := wave5ResolveIntegrityObjectID(obj, content)
	if objectID == emptyValue {
		issues = append(issues, Issue{
			Tier:     1,
			Category: "integrity",
			Message:  fmt.Sprintf("Cannot check integrity: object ID not found in file %s", filePath),
		})
		return issues, autoFixed
	}

	expectedHash, err := cas.GetHashForID(objectID)
	if err != nil {
		return wave5CheckMissingCASIndexEntry(filePath, fileHashFromName, hashStr, cas, objectID)
	}

	if fileHashFromName != emptyValue {
		return wave5CheckHashNamedCASIntegrity(ctx, obj, filePath, kind, kindDir, objectID, fileHashFromName, hashStr, expectedHash, content, cas, storageProvider), autoFixed
	}

	// Legacy/non-hash filename: we cannot reliably infer tampering from filename alone.
	if expectedHash != hashStr {
		issues = append(issues, Issue{
			Tier:        4,
			Category:    "integrity",
			Message:     fmt.Sprintf("CAS index out of sync for object %s: index hash %s... != file content hash %s.... This is usually internal index drift or legacy (non-CAS) file state, not a definitive tampering signal.", objectID, expectedHash[:16], hashStr[:16]),
			AutoFixable: true,
		})
	} else if ctx != nil {
		issues = append(issues, checkLifecycleWALConsistencyWithProvider(ProjectRootOrResolve(ctx.ProjectRoot), obj, kind, objectID, kindDir, filePath, content, cas, storageProvider)...)
	}

	return issues, autoFixed
}

func wave5CheckStreamRecordIntegrityIfApplicable(ctx *cli.Context, obj *parser.ParsedObject, filePath, kind string, content []byte, storageProvider storage.ObjectStorageProvider) ([]Issue, bool) {
	// Stream records are not CAS entries. Their integrity is the stream entry
	// hash, and lifecycle consistency is still checked against the journal.
	normalizedPath := "/" + strings.TrimPrefix(filepath.ToSlash(filePath), "/")
	streamSegment := strings.Contains(filePath, "::") && strings.Contains(normalizedPath, "/"+paths.ProjectDataDir+"/streams/")
	if !streamSegment && !storage.IsStreamCurrentPath(emptyValue, filePath) {
		return nil, false
	}
	var issues []Issue
	if streamSegment {
		issues = append(issues, checkStreamRecordIntegrity(kind, filePath, readStreamRecordContent(filePath, content))...)
	}
	if ctx != nil {
		objectID := emptyValue
		if obj != nil {
			objectID = obj.ID
		}
		_, kindDir := resolveKindDirectoryFromContext(ctx, kind)
		issues = append(issues, checkLifecycleWALConsistencyWithProvider(ProjectRootOrResolve(ctx.ProjectRoot), obj, kind, objectID, kindDir, filePath, content, nil, storageProvider)...)
	}
	return issues, true
}

func wave5ExtractCASFilenameHash(filename string) string {
	if !fileutil.IsYAMLPath(strings.ToLower(filename)) {
		return ""
	}
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	if len(base) != 64 {
		return ""
	}
	for _, c := range base {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return ""
		}
	}
	return strings.ToLower(base)
}

func wave5ResolveCachedOrFreshCAS(storageProvider storage.ObjectStorageProvider, kindDir, kind string) wave5CASClient {
	if fileStorage := extractFileStorage(storageProvider); fileStorage != nil {
		if c, err := fileStorage.GetContentAddressableStorage(kind); err == nil && c != nil {
			return c
		}
	}
	cas := storage.OpenContentAddressableStorage(kindDir, kind)
	if cas == nil {
		return nil
	}
	return cas
}

func wave5ResolveIntegrityObjectID(obj *parser.ParsedObject, content []byte) string {
	if obj != nil && obj.ID != emptyValue {
		return obj.ID
	}
	id, extractedKind := objects.ExtractIDAndKindFromYAMLPrefix(content)
	_ = extractedKind
	return id
}

func wave5CheckMissingCASIndexEntry(filePath, fileHashFromName, hashStr string, cas wave5CASIndexHealer, objectID string) (issues []Issue, autoFixed []string) {
	if fileHashFromName != emptyValue && hashStr == fileHashFromName {
		// In-memory + write queue only — never sync SetMapping/Save on the validation hot path
		// (file lock budget is 5s, same as per-object validation timeout).
		cas.HealIndexMappingAsync(objectID, fileHashFromName)
		autoFixed = append(autoFixed, "Silently auto-healed CAS index lag")
		return issues, autoFixed
	}

	var ageMessage string
	if fileInfo, statErr := fileutil.Stat(filePath); statErr == nil {
		if age := time.Since(fileInfo.ModTime()); age > 30*time.Second {
			ageMessage = fmt.Sprintf(" (file modified %v ago - indicates direct file manipulation outside CLI)", age.Round(time.Second))
		}
	}

	// Tier 4 (recommendation) so it does not count as a violation; auto-fix still applies.
	issues = append(issues, Issue{
		Tier:        4,
		Category:    "integrity",
		Message:     "No integrity hash recorded for this file (object not in CAS index)" + ageMessage,
		AutoFixable: true,
	})
	return issues, autoFixed
}

func wave5CheckHashNamedCASIntegrity(ctx *cli.Context, obj *parser.ParsedObject, filePath, kind, kindDir, objectID, fileHashFromName, hashStr, expectedHash string, content []byte, cas wave5CASRefresher, storageProvider storage.ObjectStorageProvider) []Issue {
	if hashStr != fileHashFromName {
		return []Issue{{
			Tier:        1,
			Category:    "integrity",
			Message:     fmt.Sprintf("Hash mismatch detected (CAS file corruption detected): filename hash %s... does not match file content hash %s... for object %s. Use --auto-fix to regenerate.", fileHashFromName[:16], hashStr[:16], objectID),
			AutoFixable: true,
		}}
	}

	if !strings.EqualFold(expectedHash, fileHashFromName) {
		if casHashFileExists(kindDir, expectedHash) {
			return []Issue{{
				Tier:     4,
				Category: "integrity",
				Message: fmt.Sprintf(
					"Stale CAS version detected for object %s: current index hash %s... differs from this file hash %s.... This is expected when old CAS versions are retained; run %s system cleanup-duplicates %s --hash-duplicates to quarantine old versions.",
					objectID, expectedHash[:16], fileHashFromName[:16], paths.CLICommandName, kind,
				),
				AutoFixable: true,
			}}
		}
		return []Issue{{
			Tier:        4,
			Category:    "integrity",
			Message:     fmt.Sprintf("CAS index out of sync for object %s: index hash %s... != file hash %s.... Indexed hash file is missing; this is an internal indexing/state issue, not external tampering.", objectID, expectedHash[:16], fileHashFromName[:16]),
			AutoFixable: true,
		}}
	}

	if ctx != nil {
		// Active indexed CAS object: cross-check current status against the append-only
		// lifecycle WAL so a consistent local rewrite (edit + rename to new hash + index patch)
		// cannot smuggle an unjournaled status or illegal lifecycle jump past system check.
		return checkLifecycleWALConsistencyWithProvider(ProjectRootOrResolve(ctx.ProjectRoot), obj, kind, objectID, kindDir, filePath, content, cas, storageProvider)
	}
	return nil
}

// readStreamRecordContent returns the stored stream record at the location
// "<segmentPath>::<offset>". Integrity checking otherwise rereads the location
// as a filename, which fails, and the content it already holds may have decoded
// stream timestamps. The entry hash covers the stored bytes.
func readStreamRecordContent(filePath string, fallback []byte) []byte {
	segmentPath, offset, ok := storage.StreamPathAndOffset(filePath)
	if !ok {
		return fallback
	}
	f, err := fileutil.Open(segmentPath)
	if err != nil {
		return fallback
	}
	defer func() { logging.LogSwallowedError(f.Close()) }()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return fallback
	}
	var raw json.RawMessage
	if err := json.NewDecoder(f).Decode(&raw); err != nil {
		return fallback
	}
	return raw
}

// checkStreamRecordIntegrity verifies that a stream record still matches the
// entry_hash stored with it. A changed record is reported as tampering.
func checkStreamRecordIntegrity(kind, filePath string, content []byte) []Issue {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var record map[string]any
	if err := decoder.Decode(&record); err != nil || record == nil {
		return []Issue{{
			Tier:     1,
			Category: categoryIntegrity,
			Message:  fmt.Sprintf("Stream record for %s at %s is not a valid JSON object", kind, filePath),
		}}
	}
	objectID, _ := record[objects.FieldKeyID].(string)
	stored, _ := record[storage.StreamFieldEntryHash].(string)
	if strings.TrimSpace(stored) == emptyValue {
		return []Issue{{
			Tier:     1,
			Category: categoryIntegrity,
			Message:  fmt.Sprintf("Stream record %s (%s) is missing entry_hash", objectID, kind),
		}}
	}
	computed, err := storage.ComputeStreamEntryHash(record)
	if err != nil {
		return []Issue{{
			Tier:     1,
			Category: categoryIntegrity,
			Message:  fmt.Sprintf("Stream record %s (%s): failed to compute entry_hash: %v", objectID, kind, err),
		}}
	}
	if computed != strings.TrimSpace(stored) {
		return []Issue{{
			Tier:     1,
			Category: categoryIntegrity,
			Message:  fmt.Sprintf("Stream entry_hash mismatch for %s (%s): stored %s does not match computed %s (entry tampered)", objectID, kind, stored, computed),
		}}
	}
	return nil
}

type wave5CASRefresher interface {
	RefreshIfStale() bool
}

type wave5CASIndexHealer interface {
	HealIndexMappingAsync(objectID, hash string, bucketKey ...string)
}

type wave5CASClient interface {
	GetHashForID(objectID string) (string, error)
	HealIndexMappingAsync(objectID, hash string, bucketKey ...string)
	RefreshIfStale() bool
}

// checkLifecycleWALConsistency verifies that an active CAS object's status matches the latest
// status_transition recorded for (kind, objectID) in .zqk/wal/lifecycle_events.wal.
func checkLifecycleWALConsistency(projectRoot string, obj *parser.ParsedObject, kind, objectID, kindDir, filePath string, content []byte, cas wave5CASRefresher) []Issue {
	return checkLifecycleWALConsistencyWithProvider(projectRoot, obj, kind, objectID, kindDir, filePath, content, cas, nil)
}

// checkLifecycleWALConsistencyWithProvider verifies that an active CAS object's status matches
// the latest status_transition recorded for (kind, objectID) in .zqk/wal/lifecycle_events.wal.
// On an apparent mismatch, it invalidates the WAL cache and performs a fresh direct read of the
// object from disk CAS / storage (bypassing stale in-memory CAS indexes and stale object-id-cache
// paths) before declaring a Layer 0 blocker (#2762, #2912). When the fresh read resolves the
// mismatch, the stale cache entry is healed so subsequent checks do not hit it again.
func checkLifecycleWALConsistencyWithProvider(projectRoot string, obj *parser.ParsedObject, kind, objectID, kindDir, filePath string, content []byte, cas wave5CASRefresher, storageProvider storage.ObjectStorageProvider) []Issue {
	if projectRoot == emptyValue || kind == emptyValue || objectID == emptyValue {
		return nil
	}
	walState, found, err := lifecycle.LookupLatestWALState(projectRoot, kind, objectID)
	if err != nil || !found || strings.TrimSpace(walState.Status) == emptyValue {
		return nil
	}

	casStatus := extractCASObjectStatus(obj, content)
	runtimeStatus := emptyValue
	if storage.RuntimeDeltaEnabledForKind(projectRoot, kind) && !storage.StreamStorageEnabledForKind(kind) {
		if current := storage.ReadRuntimeDeltaCurrentState(projectRoot, kind, objectID); current != nil {
			if status, ok := current[objects.FieldKeyStatus].(string); ok {
				runtimeStatus = strings.TrimSpace(status)
			}
		}
	}
	// Runtime-delta current state is merged into reads, lists, and queries, so
	// it is the current lifecycle status when present.
	if runtimeStatus != emptyValue {
		casStatus = runtimeStatus
	}
	if casStatus == emptyValue || strings.EqualFold(casStatus, walState.Status) {
		return nil
	}

	// Re-read both the active CAS object (bypassing cached CAS/object-id-cache state) and the
	// WAL once before declaring a Layer 0 blocker so stale caches or transient races self-clear.
	lifecycle.InvalidateWALStatusCache(projectRoot)
	freshWALState, freshFound, freshErr := lifecycle.LookupLatestWALState(projectRoot, kind, objectID)
	if freshErr != nil || !freshFound || strings.TrimSpace(freshWALState.Status) == emptyValue {
		return nil
	}

	freshPath, resolvedFromFreshCAS := resolveFreshActiveCASFilePath(kindDir, kind, filePath, objectID)
	freshCASStatus := casStatus
	var casModTime time.Time
	if freshPath != emptyValue {
		if info, statErr := fileutil.Stat(freshPath); statErr == nil {
			casModTime = info.ModTime().UTC()
		}
		if freshBytes, readErr := fileutil.ReadFile(freshPath); readErr == nil && len(freshBytes) > 0 {
			if extracted := strings.TrimSpace(objects.ExtractProperty(freshBytes, objects.FieldKeyStatus)); extracted != emptyValue {
				freshCASStatus = extracted
			}
		}
	}

	if !resolvedFromFreshCAS && storageProvider != nil && (freshCASStatus == emptyValue || !strings.EqualFold(freshCASStatus, freshWALState.Status)) {
		if freshObj, readErr := storageProvider.Read(pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), objectID); readErr == nil && freshObj != nil {
			if s := strings.TrimSpace(objects.GetString(freshObj, objects.FieldKeyStatus)); s != emptyValue {
				freshCASStatus = s
			}
		}
	}

	// Keep the runtime-delta status as the current status after the fresh CAS
	// read, because that read returns the base blob without the runtime overlay.
	if runtimeStatus != emptyValue {
		freshCASStatus = runtimeStatus
	}
	if freshCASStatus == emptyValue || strings.EqualFold(freshCASStatus, freshWALState.Status) {
		healStaleWALCacheEntry(projectRoot, kind, objectID, filePath, freshPath, cas)
		return nil
	}

	walTS := "unknown"
	if !freshWALState.Timestamp.IsZero() {
		walTS = freshWALState.Timestamp.UTC().Format(time.RFC3339)
	}
	casMTime := "unknown"
	if !casModTime.IsZero() {
		casMTime = casModTime.UTC().Format(time.RFC3339)
	}

	return []Issue{
		{
			Tier:     1,
			Category: "integrity",
			Message: fmt.Sprintf(
				lifecycle.WALMismatchMessagePrefix+"%s (kind: %s): CAS status %q (cas_mtime=%s) does not match latest journaled WAL status %q (wal_ts=%s) (possible unjournaled CAS rewrite or illegal lifecycle jump)",
				objectID, kind, freshCASStatus, casMTime, freshWALState.Status, walTS,
			),
			AutoFixable: false,
		},
	}
}

func healStaleWALCacheEntry(projectRoot, kind, objectID, staleFilePath, freshFilePath string, cas wave5CASRefresher) {
	if cas != nil {
		cas.RefreshIfStale()
	}
	if kind != emptyValue {
		storage.InvalidateListCacheForKind(kind)
		if storage.IsHighVolumeKindForCache(kind) {
			if hvCache := storage.GetGlobalHighVolumeEventCache(); hvCache != nil && projectRoot != emptyValue {
				hvCache.InvalidateForProject(projectRoot)
			}
		}
	}
	if objectID == emptyValue {
		return
	}
	if !storage.IsHighVolumeKindForCache(kind) && freshFilePath != emptyValue && filepath.Clean(freshFilePath) != filepath.Clean(staleFilePath) {
		logging.LogSwallowedError(UpdateObjectIDCache(objectID, kind, freshFilePath))
		return
	}
	InvalidateObjectIDCache(objectID)
}

func extractCASObjectStatus(obj *parser.ParsedObject, content []byte) string {
	casStatus := ""
	if obj != nil {
		casStatus = strings.TrimSpace(obj.Status)
		if casStatus == emptyValue && obj.Properties != nil {
			if s, ok := obj.Properties[objects.FieldKeyStatus].(string); ok {
				casStatus = strings.TrimSpace(s)
			}
		}
	}
	if casStatus == emptyValue && len(content) > 0 {
		casStatus = strings.TrimSpace(objects.ExtractProperty(content, objects.FieldKeyStatus))
	}
	return casStatus
}

// resolveFreshActiveCASFilePath performs a fresh direct lookup against the on-disk CAS index
// (bypassing any stale in-memory ContentAddressableStorage or object-id-cache path) and falls
// back to fallbackPath when the directory is not CAS-indexed.
func resolveFreshActiveCASFilePath(kindDir, kind, fallbackPath, objectID string) (string, bool) {
	if kindDir != emptyValue && kind != emptyValue && objectID != emptyValue {
		freshCAS := storage.OpenContentAddressableStorage(kindDir, kind)
		if freshCAS != nil {
			if p, err := freshCAS.GetFilePathForID(objectID); err == nil && p != emptyValue {
				return p, true
			}
			if latestHash, err := freshCAS.GetHashForID(objectID); err == nil && latestHash != emptyValue {
				if p := findCASHashFilePath(kindDir, latestHash); p != emptyValue {
					return p, true
				}
			}
		}
	}
	return fallbackPath, false
}

func findCASHashFilePath(kindDir, hash string) string {
	if kindDir == emptyValue || hash == emptyValue {
		return emptyValue
	}
	base := filepath.Join(kindDir, hash+".yaml")
	if _, err := fileutil.Stat(base); err == nil {
		return base
	}
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return emptyValue
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p := filepath.Join(kindDir, entry.Name(), hash+".yaml")
		if _, err := fileutil.Stat(p); err == nil {
			return p
		}
	}
	return emptyValue
}
func casHashFileExists(kindDir, hash string) bool {
	if kindDir == emptyValue || hash == emptyValue {
		return false
	}
	base := filepath.Join(kindDir, hash+".yaml")
	if _, err := fileutil.Stat(base); err == nil {
		return true
	}
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p := filepath.Join(kindDir, entry.Name(), hash+".yaml")
		if _, err := fileutil.Stat(p); err == nil {
			return true
		}
	}
	return false
}
