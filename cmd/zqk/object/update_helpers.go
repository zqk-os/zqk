package object

import (
	"bytes"
	stdcontext "context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

var sha256Hex64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// readOptionalFlag safely reads a registered cobra flag without swallowing read errors.
// Returns the zero value when cmd, its FlagSet, or the named flag is not registered.
func readOptionalFlag[T any](cmd *cobra.Command, name string, getter func(*pflag.FlagSet, string) (T, error)) T {
	var zero T
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return zero
	}
	v, err := getter(cmd.Flags(), name)
	if err != nil {
		logging.LogSwallowedError(err)
		return zero
	}
	return v
}

// buildUpdatesFromFieldFlags builds updates map from --field flags using internal/cli FieldParser.
// Supports append operations (field+=value) when current object is available.
// BLI-854: Supports dotted field names (e.g. meta.tags) by expanding into nested maps.
// Optimized: only checks for append operations if currentObj is provided (avoids redundant checks).
func buildUpdatesFromFieldFlags(cmd *cobra.Command, proc *cli.Processor, currentObj map[string]any) (map[string]any, error) {
	fields := readOptionalFlag(cmd, "field", (*pflag.FlagSet).GetStringArray)
	if len(fields) == 0 {
		return nil, nil
	}
	fp := cli.NewFieldParser(proc.Logger())
	var raw map[string]any
	var err error
	if currentObj != nil {
		hasAppend := false
		for _, fieldStr := range fields {
			if strings.Contains(fieldStr, "+=") {
				hasAppend = true
				break
			}
		}
		if hasAppend {
			raw, err = fp.ParseFieldFlagsWithAppend(fields, currentObj)
		} else {
			raw, err = fp.ParseFieldFlags(fields)
		}
	} else {
		raw, err = fp.ParseFieldFlags(fields)
	}
	if err != nil {
		return nil, err
	}
	return expandDottedFieldKeys(raw), nil
}

// expandDottedFieldKeys converts dotted keys (e.g. "meta.tags") into nested maps (BLI-854).
// Values from ParseFieldValue may be strings, numbers, slices, or maps; they are set as-is at the path.
func expandDottedFieldKeys(updates map[string]any) map[string]any {
	out := make(map[string]any)
	maps.Copy(out, updates)
	for key, value := range updates {
		if !strings.Contains(key, ".") {
			continue
		}
		delete(out, key)
		parts := strings.Split(key, ".")
		setNestedMap(out, parts, value)
	}
	return out
}

func setNestedMap(m map[string]any, path []string, value any) {
	if len(path) == 0 {
		return
	}
	if len(path) == 1 {
		m[path[0]] = value
		return
	}
	head, rest := path[0], path[1:]
	existing, ok := m[head]
	if !ok {
		existing = make(map[string]any)
		m[head] = existing
	}
	sub, ok := existing.(map[string]any)
	if !ok {
		sub = make(map[string]any)
		m[head] = sub
	}
	setNestedMap(sub, rest, value)
}

// validateFileHash validates the hash of a file if it appears to be a hash-based filename
// (content-addressable storage). Returns an error if the file has a hash mismatch.
// This enables early failure with clear error messages (BLI-914).
func validateFileHash(filePath string) error {
	filename := filepath.Base(filePath)

	// Check if filename looks like a hash-based filename (64 hex chars + .yaml = 69 chars)
	if len(filename) < 69 || !strings.HasSuffix(filename, ".yaml") {
		// Not a hash-based filename, skip validation
		return nil
	}

	// Extract hash from filename (remove .yaml extension)
	filenameHash := filename[:len(filename)-5]

	// Validate it's a valid hex string (64 hex characters)
	if !sha256Hex64Re.MatchString(filenameHash) {
		// Not a valid hash format, skip validation
		return nil
	}

	// Read file content
	fileData, err := fileutil.ReadFile(filePath)
	if err != nil {
		return errfmt.Newf("failed to read file").Wrap(err)
	}

	// Calculate actual content hash
	actualHash := storage.CalculateSHA256Hash(fileData)

	// Compare hash in filename with actual content hash
	if filenameHash != actualHash {
		return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("file provided via --file has hash mismatch: filename has %s, content has %s (file may be corrupted). Use 'zqk utility fix-hashes --force <file>' to fix", filenameHash, actualHash)))
	}

	return nil
}

// loadUpdatesFromFile loads updates from a file using internal/cli DataLoader.
// If the file appears to be a hash-based filename (content-addressable storage),
// validates the hash before processing (BLI-914).
func loadUpdatesFromFile(cmd *cobra.Command, proc *cli.Processor) (map[string]any, error) {
	filePath := readOptionalFlag(cmd, "file", (*pflag.FlagSet).GetString)
	if filePath == emptyValue {
		return nil, nil
	}

	// Validate file hash if it's a hash-based filename (BLI-914)
	if err := validateFileHash(filePath); err != nil {
		logging.FluentEvent(proc.Logger()).Error("File hash validation failed", err).
			File(filePath).
			Log()
		return nil, errfmt.Newf("file hash validation failed").Wrap(err)
	}

	return cli.NewDataLoader(proc.Logger()).LoadUpdatesFromFile(filePath)
}

// extractObjectIDFromUpdateFile extracts a top-level "id" field from the --file payload
// when positional object IDs are omitted on `object update --file x.yaml`.
func extractObjectIDFromUpdateFile(cmd *cobra.Command, proc *cli.Processor) (string, error) {
	fileUpdates, err := loadUpdatesFromFile(cmd, proc)
	if err != nil || fileUpdates == nil {
		return "", err
	}
	if idVal, ok := fileUpdates[objects.FieldKeyID].(string); ok {
		return strings.TrimSpace(idVal), nil
	}
	return "", nil
}

// loadUpdatesFromData loads updates from inline data using internal/cli DataLoader.
func loadUpdatesFromData(cmd *cobra.Command, proc *cli.Processor) (map[string]any, error) {
	dataStr := readOptionalFlag(cmd, "data", (*pflag.FlagSet).GetString)
	if dataStr == emptyValue {
		return nil, nil
	}
	return cli.NewDataLoader(proc.Logger()).LoadUpdatesFromData(dataStr)
}

// loadUpdatesFromStdin loads updates from stdin using internal/cli DataLoader.
func loadUpdatesFromStdin(proc *cli.Processor) (map[string]any, error) {
	dl := cli.NewDataLoader(proc.Logger())
	data, _, err := dl.LoadFromStdin()
	return data, err
}

// stringSliceToAny converts []string to []any for storage/update compatibility.
func stringSliceToAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// parseRefFlag parses a field=id string for reference operations.
func parseRefFlag(s string) (field, refVal string, err error) {
	for _, sep := range []string{"=", ":"} {
		if i := strings.Index(s, sep); i > 0 {
			field = strings.TrimSpace(s[:i])
			refVal = strings.TrimSpace(s[i+len(sep):])
			if field != emptyValue && refVal != emptyValue {
				return field, refVal, nil
			}
		}
	}
	return "", "", errfmt.Errorf("invalid format: use field=id (e.g. milestone_refs=MIL-001)")
}

func refIDFromRef(refVal string) string {
	parsed := validation.ParseNamespace(refVal)
	if parsed != nil && parsed.ObjectID != emptyValue {
		return parsed.ObjectID
	}
	return refVal
}

func currentRefFieldValue(field string, overrides, baseUpdates, currentObj map[string]any) (isSlice bool, single string, slice []string) {
	v := overrides[field]
	if v == nil && baseUpdates != nil {
		v = baseUpdates[field]
	}
	if v == nil {
		v = currentObj[field]
	}
	if v == nil {
		return strings.HasSuffix(field, "_refs"), "", nil
	}
	switch v := v.(type) {
	case string:
		return false, v, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, a := range v {
			if s, ok := a.(string); ok {
				out = append(out, s)
			}
		}
		return true, "", out
	}
	return strings.HasSuffix(field, "_refs"), "", nil
}

func validateAddRefRelatedObject(cmd *cobra.Command, proc *cli.Processor, currentObj, baseUpdates, refUpdates map[string]any, objectID, refVal string, relaxed bool) error {
	sourceID := objects.GetString(currentObj, objects.FieldKeyID)
	if sourceID != emptyValue && objectID == sourceID {
		return errfmt.Errorf("cannot reference self (%s)", sourceID)
	}
	targetObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), objectID)
	if err != nil {
		if relaxed {
			return nil
		}
		return errfmt.Errorf("reference target does not exist: %s (resolved id: %s)", refVal, objectID)
	}
	mergedUpdates := maps.Clone(baseUpdates)
	if mergedUpdates == nil {
		mergedUpdates = make(map[string]any)
	}
	maps.Copy(mergedUpdates, refUpdates)
	return validateRelatedObjectRef(cmd, proc, sourceID, currentObj, mergedUpdates, objectID, targetObj)
}

func applyAddRefUpdates(cmd *cobra.Command, proc *cli.Processor, addRefs []string, currentObj, baseUpdates, refUpdates map[string]any) error {
	relaxed := readOptionalFlag(cmd, "relaxed", (*pflag.FlagSet).GetBool)
	for _, s := range addRefs {
		field, refVal, err := parseRefFlag(s)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
			return errfmt.Errorf("--add-ref field must be a reference field (*_ref or *_refs): %s", field)
		}
		objectID := refIDFromRef(refVal)
		if !relaxed {
			exists, err := proc.Storage().Exists(proc.OperationContext(), proc.SecurityContext(), objectID)
			if err != nil {
				return errfmt.Errorf("failed to check if reference target exists %q: %w", objectID, err)
			}
			if !exists {
				return errfmt.Errorf("reference target does not exist: %s (resolved id: %s)", refVal, objectID)
			}
		}
		if field == objects.FieldKeyRelatedObjectRefs {
			if err := validateAddRefRelatedObject(cmd, proc, currentObj, baseUpdates, refUpdates, objectID, refVal, relaxed); err != nil {
				return err
			}
		}
		isSlice, _, slice := currentRefFieldValue(field, refUpdates, baseUpdates, currentObj)
		if isSlice {
			seen := make(map[string]bool, len(slice))
			for _, r := range slice {
				seen[r] = true
			}
			if !seen[refVal] {
				slice = append(slice, refVal)
			}
			refUpdates[field] = stringSliceToAny(slice)
		} else {
			refUpdates[field] = refVal
		}
	}
	return nil
}

func applyRemoveRefUpdates(removeRefs []string, currentObj, baseUpdates, refUpdates map[string]any) error {
	for _, s := range removeRefs {
		field, refVal, err := parseRefFlag(s)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
			return errfmt.Errorf("--remove-ref field must be a reference field (*_ref or *_refs): %s", field)
		}
		isSlice, single, slice := currentRefFieldValue(field, refUpdates, baseUpdates, currentObj)
		if isSlice {
			newSlice := make([]string, 0, len(slice))
			refID := refIDFromRef(refVal)
			for _, r := range slice {
				if r != refVal && refIDFromRef(r) != refID {
					newSlice = append(newSlice, r)
				}
			}
			refUpdates[field] = stringSliceToAny(newSlice)
		} else if single == refVal || refIDFromRef(single) == refIDFromRef(refVal) {
			refUpdates[field] = ""
		}
	}
	return nil
}

// buildRefUpdatesFromAddRemoveFlags builds updates for reference fields from --add-ref and --remove-ref (BLI-853).
// Validates that add-ref targets exist. Returns nil, nil if no add-ref/remove-ref flags.
func buildRefUpdatesFromAddRemoveFlags(cmd *cobra.Command, proc *cli.Processor, currentObj map[string]any, baseUpdates map[string]any) (map[string]any, error) {
	addRefs := readOptionalFlag(cmd, "add-ref", (*pflag.FlagSet).GetStringArray)
	removeRefs := readOptionalFlag(cmd, "remove-ref", (*pflag.FlagSet).GetStringArray)
	if len(addRefs) == 0 && len(removeRefs) == 0 {
		return nil, nil
	}
	if currentObj == nil {
		return nil, errfmt.Errorf("current object is required for --add-ref and --remove-ref (object not found or --force)")
	}

	refUpdates := make(map[string]any)
	if err := applyAddRefUpdates(cmd, proc, addRefs, currentObj, baseUpdates, refUpdates); err != nil {
		return nil, err
	}
	if err := applyRemoveRefUpdates(removeRefs, currentObj, baseUpdates, refUpdates); err != nil {
		return nil, err
	}
	return refUpdates, nil
}

// applyUnsetFieldFlags merges --unset-field into updates using storage.FieldUnset (removes keys on persist).
// Skips immutable/control field names.
func applyUnsetFieldFlags(cmd *cobra.Command, updates map[string]any) {
	unsetFields := readOptionalFlag(cmd, "unset-field", (*pflag.FlagSet).GetStringArray)
	for _, fn := range unsetFields {
		fn = strings.TrimSpace(fn)
		if fn == emptyValue {
			continue
		}
		switch fn {
		case "id", "kind", "created_at", "created_by", "expected_updated_at":
			continue
		}
		updates[fn] = storage.FieldUnset
	}
}

// applyAutoStatusFlag sets updates[status] to the next lifecycle-valid status when --auto-status is set.
// It is a no-op when --auto-status is false or status is already explicitly provided.
func applyAutoStatusFlag(cmd *cobra.Command, currentObj map[string]any, updates map[string]any) error {
	return cli.ApplyAutoStatusFlag(cmd, currentObj, updates)
}

// deriveNextLifecycleStatus returns the next progress-only lifecycle status.
func deriveNextLifecycleStatus(currentObj map[string]any) (string, error) {
	kind, _ := currentObj[objects.FieldKeyKind].(string)
	currentStatus, _ := currentObj[objects.FieldKeyStatus].(string)
	return objects.NextProgressLifecycleStatus(kind, currentStatus)
}

// buildUpdatesMap builds the complete updates map from all sources
// Uses shared utility but adds object-specific file hash validation
// currentObj is required for append operations (field+=value)
func buildUpdatesMap(cmd *cobra.Command, proc *cli.Processor, currentObj map[string]any) (map[string]any, error) {
	updates := make(map[string]any)

	// 1. Load from file (with hash validation), data, or stdin
	fileUpdates, err := loadUpdatesFromFile(cmd, proc)
	if err != nil {
		return nil, err
	}
	if fileUpdates != nil {
		maps.Copy(updates, fileUpdates)
	} else {
		dataUpdates, err := loadUpdatesFromData(cmd, proc)
		if err != nil {
			return nil, err
		}
		if dataUpdates != nil {
			maps.Copy(updates, dataUpdates)
		} else {
			// Try stdin only if no other update flags are set
			fields := readOptionalFlag(cmd, "field", (*pflag.FlagSet).GetStringArray)
			unsetFields := readOptionalFlag(cmd, "unset-field", (*pflag.FlagSet).GetStringArray)
			autoStatus := readOptionalFlag(cmd, "auto-status", (*pflag.FlagSet).GetBool)
			addRefs := readOptionalFlag(cmd, "add-ref", (*pflag.FlagSet).GetStringArray)
			removeRefs := readOptionalFlag(cmd, "remove-ref", (*pflag.FlagSet).GetStringArray)
			if len(fields) == 0 && len(unsetFields) == 0 && !autoStatus && len(addRefs) == 0 && len(removeRefs) == 0 {
				stdinUpdates, err := loadUpdatesFromStdin(proc)
				if err != nil {
					return nil, err
				}
				maps.Copy(updates, stdinUpdates)
			}
		}
	}

	// 2. Reference add/remove (BLI-853) — apply next so it overrides file/data but --field can still override
	refUpdates, err := buildRefUpdatesFromAddRemoveFlags(cmd, proc, currentObj, updates)
	if err != nil {
		return nil, err
	}
	maps.Copy(updates, refUpdates)

	// 3. Build from --field flags (pass current object for append operations)
	fieldUpdates, err := buildUpdatesFromFieldFlags(cmd, proc, currentObj)
	if err != nil {
		return nil, err
	}
	// Deep-ish merge for fieldUpdates to handle nested maps (e.g. meta.tags)
	for k, v := range fieldUpdates {
		if vMap, ok := v.(map[string]any); ok {
			if existingMap, ok := updates[k].(map[string]any); ok {
				for subK, subV := range vMap {
					existingMap[subK] = subV
				}
				continue
			}
		}
		updates[k] = v
	}

	// 4. Apply auto-status
	if err := applyAutoStatusFlag(cmd, currentObj, updates); err != nil {
		return nil, err
	}

	// 5. Apply unset fields (removes keys)
	applyUnsetFieldFlags(cmd, updates)

	// Drop get-time hydration keys so CAS stays sealed.
	objectget.StripReferenceResolverOverlayFields(updates)

	if len(updates) == 0 {
		return nil, errfmt.Errorf("no updates provided (use --file, --data, --field, --add-ref/--remove-ref, --unset-field, --auto-status, or pipe from stdin)")
	}

	return updates, nil
}

// addOptimisticLocking adds optimistic locking if provided
func addOptimisticLocking(cmd *cobra.Command, updates map[string]any) {
	expectedUpdatedAt := readOptionalFlag(cmd, "expected-updated-at", (*pflag.FlagSet).GetString)
	if expectedUpdatedAt != emptyValue {
		updates["expected_updated_at"] = expectedUpdatedAt
	}
}

// handleUpdateDryRun handles dry-run mode for single object update using internal/cli DryRunHandler.
func handleUpdateDryRun(cmd *cobra.Command, id string, current map[string]any, updates map[string]any, proc *cli.Processor) (bool, error) {
	dr := cli.NewDryRunHandler(proc.Logger())
	handled, result, err := dr.HandleUpdateDryRunResult(cmd, id, current, updates)
	return processDryRunResult(cmd, handled, result, err)
}

// buildUpdateCacheContext builds the cache context for an update operation
func buildUpdateCacheContext(proc *cli.Processor, id string, updates map[string]any, objKind string) stdcontext.Context {
	// Check if ID is being changed
	if newID := objects.GetString(updates, objects.FieldKeyID); newID != emptyValue && newID != id {
		// ID change - need to invalidate old and update new
		return pkgctx.WithCacheIDChange(proc.OperationContext(), id, newID, objKind, "")
	}
	// Normal update - just update cache
	return pkgctx.WithCacheUpdate(proc.OperationContext(), id, objKind, "")
}

// buildUpdateAllFilters builds filters from --filter flags
func buildUpdateAllFilters(cmd *cobra.Command, proc *cli.Processor) (map[string]any, error) {
	filters := make(map[string]any)
	filterStrs := readOptionalFlag(cmd, "filter", (*pflag.FlagSet).GetStringArray)
	for _, filterStr := range filterStrs {
		fieldName, filterValue, err := ParseFilterString(filterStr)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Failed to parse filter", err).
				String("filter", filterStr).
				Log()
			return nil, errfmt.Errorf("failed to parse filter %s: %w", filterStr, err)
		}
		filters[fieldName] = filterValue
	}
	return filters, nil
}

// buildObjectUpdates builds object-specific updates including missing fields
func buildObjectUpdates(obj map[string]any, kind string, baseUpdates map[string]any, addMissingFields bool, proc *cli.Processor) map[string]any {
	objUpdates := make(map[string]any)
	maps.Copy(objUpdates, baseUpdates)

	if addMissingFields {
		missingFields := getMissingFields(obj, kind, proc)
		for k, v := range missingFields {
			if _, exists := objUpdates[k]; !exists {
				objUpdates[k] = v
			}
		}
	}

	return objUpdates
}

// getMissingFields identifies and adds missing fields based on object spec
// Currently focuses on namespace_id which is automatically derived
func getMissingFields(obj map[string]any, kind string, _ *cli.Processor) map[string]any {
	missing := make(map[string]any)

	// Check for namespace_id - this is the main field we want to backfill
	if _, hasNamespace := obj[objects.FieldKeyNamespaceID]; !hasNamespace {
		// This will be set by ensureObjectMetadata, but we can derive it here too
		id, _ := obj[objects.FieldKeyID].(string)
		if id != emptyValue {
			// Use the same logic as ensureObjectMetadata
			parsed := validation.ParseNamespace(id)
			when.When(func() bool { return parsed != nil && parsed.NamespaceID != emptyValue }).Then(func() {
				missing[objects.FieldKeyNamespaceID] = parsed.NamespaceID
			}).OrElse(func() {
				registry := validation.GetNamespaceRegistry()
				missing[objects.FieldKeyNamespaceID] = registry.GetNamespaceForKind(kind)
			}).Run()
		}
	}

	return missing
}

// countObjectsToUpdate counts how many objects will actually be updated
func countObjectsToUpdate(result *storage.QueryResult, kind string, baseUpdates map[string]any, addMissingFields bool, proc *cli.Processor) int {
	count := 0
	for _, obj := range result.Objects {
		objID, _ := obj[objects.FieldKeyID].(string)
		if objID == emptyValue {
			continue
		}
		objUpdates := buildObjectUpdates(obj, kind, baseUpdates, addMissingFields, proc)
		if len(objUpdates) > 0 {
			count++
		}
	}
	return count
}

// shouldUseBulkInvalidation determines if bulk cache invalidation should be used
func shouldUseBulkInvalidation(objectsToUpdate int, totalObjects int, dryRun bool) bool {
	const cacheInvalidationThreshold = 0.30 // 30% threshold
	if dryRun {
		return false
	}
	if totalObjects == 0 {
		return false
	}
	updateRatio := float64(objectsToUpdate) / float64(totalObjects)
	return updateRatio > cacheInvalidationThreshold
}

// performBulkCacheInvalidation performs bulk cache invalidation for a kind
func performBulkCacheInvalidation(kind string, proc *cli.Processor) {
	logging.FluentEvent(proc.Logger()).Info("Bulk update detected - invalidating cache for entire kind").
		Kind(kind).
		Log()

	// Invalidate the entire kind's cache
	objectidcache.InvalidateObjectIDCacheKind(kind)

	// Rebuild cache in background (skip untracked background goroutine under go test to
	// avoid racing with t.TempDir() teardown or global object ID cache assertions).
	projectRoot := proc.ProjectRoot()
	if projectRoot != emptyValue && !testing.Testing() {
		logger := proc.Logger()
		goroutinelabels.NewGoroutine("object_id_cache_rebuilder", fmt.Sprintf("rebuilding object ID cache for %s", kind)).
			StartSimple(func() {
				cache := objectidcache.GetGlobalObjectIDCache()
				err := cache.BuildCache(pkgctx.NewSystemContext(), projectRoot, false)
				when.When(func() bool { return err != nil }).Then(func() {
					logging.FluentEvent(logger).Warn("Failed to rebuild cache in background").
						Kind(kind).
						WithError(err).
						Log()
				}).OrElse(func() {
					logging.FluentEvent(logger).Debug("Cache rebuilt in background").
						Kind(kind).
						Log()
				}).Run()
			})
	}
}

// formatUpdateAllResults formats the results of a bulk update operation
func formatUpdateAllResults(kind string, successCount int, errorCount int, errors []string, dryRun bool) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Update complete for kind %s:\n", kind)
	fmt.Fprintf(&buf, "  Success: %d\n", successCount)
	if errorCount > 0 {
		fmt.Fprintf(&buf, "  Errors: %d\n", errorCount)
		for _, errMsg := range errors {
			fmt.Fprintf(&buf, "    - %s\n", errMsg)
		}
	}
	if dryRun {
		buf.WriteString("  (Dry-run mode - no changes made)\n")
	}
	return buf.Bytes()
}

// statusValuesEqual compares a current status value and an incoming update value
// after string trimming so full-object YAML round-trips with unchanged status are no-ops.
func statusValuesEqual(cur, upd any) bool {
	curStr, curOK := cur.(string)
	updStr, updOK := upd.(string)
	if !curOK || !updOK {
		return false
	}
	return strings.TrimSpace(curStr) == strings.TrimSpace(updStr)
}

// normalizeRefFieldValue normalizes a *_ref or *_refs value into a slice of trimmed
// strings. Nil, empty string, and empty slices all normalize to an empty slice so
// `milestone_refs: []` in YAML matches an omitted or nil field in storage.
func normalizeRefFieldValue(v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	switch val := v.(type) {
	case string:
		s := strings.TrimSpace(val)
		if s == emptyValue {
			return nil, true
		}
		return []string{s}, true
	case []string:
		if len(val) == 0 {
			return nil, true
		}
		out := make([]string, 0, len(val))
		for _, item := range val {
			out = append(out, strings.TrimSpace(item))
		}
		return out, true
	case []any:
		if len(val) == 0 {
			return nil, true
		}
		out := make([]string, 0, len(val))
		for _, item := range val {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, strings.TrimSpace(s))
		}
		return out, true
	default:
		return nil, false
	}
}

// refFieldValuesEqual returns true when cur and upd represent the exact same
// reference field value (normalizing nil/empty slices and []any vs []string).
func refFieldValuesEqual(cur, upd any) bool {
	if storage.IsFieldUnset(upd) {
		return false
	}
	curNorm, curOK := normalizeRefFieldValue(cur)
	updNorm, updOK := normalizeRefFieldValue(upd)
	if !curOK || !updOK {
		return false
	}
	if len(curNorm) != len(updNorm) {
		return false
	}
	for i := range curNorm {
		if curNorm[i] != updNorm[i] {
			return false
		}
	}
	return true
}

// provenanceFieldValuesEqual returns true when cur and upd represent the same
// system-managed provenance value (handling time.Time vs RFC3339 strings from YAML).
func provenanceFieldValuesEqual(cur, upd any) bool {
	if cur == nil && upd == nil {
		return true
	}
	if cur == nil || upd == nil || storage.IsFieldUnset(upd) {
		return false
	}
	toString := func(v any) (string, *time.Time) {
		switch tv := v.(type) {
		case time.Time:
			u := tv.UTC()
			return u.Format(time.RFC3339Nano), &u
		case string:
			s := strings.TrimSpace(tv)
			if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
				u := parsed.UTC()
				return s, &u
			}
			if parsed, err := time.Parse(time.RFC3339, s); err == nil {
				u := parsed.UTC()
				return s, &u
			}
			return s, nil
		default:
			return strings.TrimSpace(fmt.Sprint(v)), nil
		}
	}
	curStr, curTime := toString(cur)
	updStr, updTime := toString(upd)
	if curTime != nil && updTime != nil {
		return curTime.Equal(*updTime)
	}
	return curStr == updStr
}

// guardManualStatusUpdate refuses --field status= unless promote/demote/park or an
// audited override. Multi-ID and --all must use this same door as single-ID update.
// When current is provided and updates["status"] is unchanged, the no-op field is
// stripped so full-object YAML round-trips succeed (#1335).
func guardManualStatusUpdate(cmd *cobra.Command, proc *cli.Processor, id, objKind string, current, updates map[string]any) error {
	statusVal, hasStatus := updates[objects.FieldKeyStatus]
	if !hasStatus {
		return nil
	}
	if current != nil && statusValuesEqual(current[objects.FieldKeyStatus], statusVal) {
		delete(updates, objects.FieldKeyStatus)
		return nil
	}
	force := readOptionalFlag(cmd, "force", (*pflag.FlagSet).GetBool)
	if objKind == objects.KindBacklogItem && statusVal == objects.ObjectStatusInProgress && proc != nil && !force {
		if pErr := enforceActivePlanMembership(proc.OperationContext(), proc.SecurityContext(), proc.Storage(), id); pErr != nil {
			return cli.Guard(cmd).Require(false, pErr.Error()).Return()
		}
		if pErr := enforcePriorityOrder(proc.OperationContext(), proc.SecurityContext(), proc.Storage(), id); pErr != nil {
			return cli.Guard(cmd).Require(false, pErr.Error()).Return()
		}
	}
	return refuseManualStatusUnlessOverride(cmd, proc, id, objKind)
}

func refuseManualStatusUnlessOverride(cmd *cobra.Command, proc *cli.Processor, id, objKind string) error {
	if readOptionalFlag(cmd, "auto-status", (*pflag.FlagSet).GetBool) {
		return nil
	}
	if !readOptionalFlag(cmd, "override", (*pflag.FlagSet).GetBool) {
		exe := brand.ExecutableName()
		return cli.Guard(cmd).Require(false, fmt.Sprintf("manual status updates are restricted to preserve lifecycle integrity. --file accepts partial patches or unchanged fields, while changing 'status' must use '%s object promote|demote|park|activate|deactivate <id>' to move through the lifecycle state machine. Human interactive TTY snap-remedy (--override) is blocked for non-TTY/agent shells; there --override --reason-code records technical debt and the change is not applied", exe)).Return()
	}
	return enforceGuardOverrideFromFlags(cmd, proc, clipkg.OverrideRequest{
		TargetID: id, TargetKind: objKind, Guard: "manual status update guard",
		Fields: []string{objects.FieldKeyStatus}, Lifecycle: true,
	}, "")
}

// guardManualRefFieldUpdates refuses direct mutation of *_ref and *_refs fields via --field,
// requiring first-class 'object ref add/remove' commands or audited break-glass --override.
// When current is provided and a reference field's value is unchanged, it is stripped from
// updates so full-object YAML round-trips succeed (#1335).
func guardManualRefFieldUpdates(cmd *cobra.Command, proc *cli.Processor, id, objKind string, current, updates map[string]any) error {
	var refFields []string
	for k := range updates {
		if strings.HasSuffix(k, "_ref") || strings.HasSuffix(k, "_refs") {
			if current != nil && refFieldValuesEqual(current[k], updates[k]) {
				delete(updates, k)
				continue
			}
			refFields = append(refFields, k)
		}
	}
	if len(refFields) == 0 {
		return nil
	}

	// Legacy flags --add-ref and --remove-ref explicitly manipulate ref fields
	allowedRefFields := make(map[string]bool)
	for _, flagName := range []string{"add-ref", "remove-ref"} {
		for _, s := range readOptionalFlag(cmd, flagName, (*pflag.FlagSet).GetStringArray) {
			if f, _, err := parseRefFlag(s); err == nil {
				allowedRefFields[f] = true
			}
		}
	}
	for _, f := range readOptionalFlag(cmd, "unset-field", (*pflag.FlagSet).GetStringArray) {
		allowedRefFields[f] = true
	}

	var violatingFields []string
	for _, f := range refFields {
		if !allowedRefFields[f] {
			violatingFields = append(violatingFields, f)
		}
	}
	if len(violatingFields) == 0 {
		return nil
	}
	sort.Strings(violatingFields)

	if !readOptionalFlag(cmd, "override", (*pflag.FlagSet).GetBool) {
		exe := brand.ExecutableName()
		return cli.Guard(cmd).Require(false, fmt.Sprintf("⚡️ AGENT POISON PILL: Direct mutation of reference field(s) %v is prohibited to preserve graph integrity. --file accepts partial patches or unchanged fields, while mutating reference fields must use '%s object ref add <id> <target_id>' or '%s object ref remove <id> <target_id>' instead. Human override requires --override --reason-code=<reason>.", violatingFields, exe, exe)).Return()
	}
	return enforceGuardOverrideFromFlags(cmd, proc, clipkg.OverrideRequest{
		TargetID: id, TargetKind: objKind, Guard: "reference field guard", Fields: violatingFields,
	}, "--reason-code is required when using --override on reference fields")
}

// guardManualSystemProvenanceFields refuses direct manual modification of system-managed provenance
// fields (created_at, created_by, updated_at, updated_by, cas_address, hash) unless override or break-glass is armed.
// When current is provided and a provenance field is unchanged, it is stripped so full-object YAML round-trips succeed (#1335).
func guardManualSystemProvenanceFields(cmd *cobra.Command, proc *cli.Processor, id, objKind string, current, updates map[string]any) error {
	provenanceFields := []string{"created_at", "created_by", "updated_at", "updated_by", "cas_address", "hash"}
	var violating []string
	for _, f := range provenanceFields {
		if val, has := updates[f]; has {
			if current != nil && provenanceFieldValuesEqual(current[f], val) {
				delete(updates, f)
				continue
			}
			violating = append(violating, f)
		}
	}
	if len(violating) == 0 {
		return nil
	}
	if readOptionalFlag(cmd, "override", (*pflag.FlagSet).GetBool) {
		return enforceGuardOverrideFromFlags(cmd, proc, clipkg.OverrideRequest{
			TargetID: id, TargetKind: objKind, Guard: "system provenance field guard", Fields: violating,
		}, "--reason-code is required when using --override to mutate system provenance fields")
	}
	if proc != nil && pkgctx.IsLifecycleBreakGlass(proc.OperationContext()) {
		return nil
	}
	return cli.Guard(cmd).Require(false, fmt.Sprintf("manual mutation of system provenance field(s) [%s] is restricted; provenance fields are computed exclusively by storage infrastructure. Use --override with --reason-code for emergency human administration", strings.Join(violating, ", "))).Return()
}

// withUpdateBreakGlass arms DECIDE break_glass for --force/--override. Critical kinds
// require --reason-code.
func withUpdateBreakGlass(cmd *cobra.Command, ctx stdcontext.Context, objKind string) (stdcontext.Context, error) {
	force := readOptionalFlag(cmd, "force", (*pflag.FlagSet).GetBool)
	override := readOptionalFlag(cmd, "override", (*pflag.FlagSet).GetBool)
	if !force && !override {
		return ctx, nil
	}
	reasonCode := readOptionalFlag(cmd, "reason-code", (*pflag.FlagSet).GetString)
	if kernelcas.IsCriticalKind(objKind) && reasonCode == emptyValue {
		return ctx, errfmt.Errorf("--reason-code is required when using --force/--override on critical kinds (Kernel Mutation Pipeline break_glass)")
	}
	if reasonCode == emptyValue {
		reasonCode = "cli object update --force/--override"
	}
	opCtx := pkgctx.WithLifecycleBreakGlassWindow(ctx, reasonCode, 15*time.Minute)
	if storage.IsCoreKernelKind(objKind) {
		coreCtx, coreErr := withCoreDeleteReasonFromFlags(cmd, opCtx)
		if coreErr != nil {
			return ctx, coreErr
		}
		opCtx = coreCtx
	}
	return opCtx, nil
}
