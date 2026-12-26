// Extracted from reverse_reference_index.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func GetReferencedObjectIDs(obj map[string]any) []string {
	return extractReferenceIDsFromObject(obj)
}

// extractReferenceIDsFromObject extracts all referenced object IDs from an object
// Returns a slice of object IDs that this object references
func extractReferenceIDsFromObject(obj map[string]any) []string {
	if obj == nil {
		return nil
	}
	refFields := parser.NewYAMLParser().ExtractReferenceFields(obj)
	// Attribution / keystore identity fields (not *_ref suffix) — TRACK
	for _, fieldName := range []string{objects.FieldKeyCreatedBy, objects.FieldKeyUpdatedBy, objects.FieldKeyAccountID} {
		if v, ok := obj[fieldName]; ok && v != nil {
			refFields[fieldName] = v
		}
	}
	var refIDs []string
	for fieldName, refValue := range refFields {
		if refValue == nil {
			continue
		}
		// Skip leftover non-kernel *_ref names (git hashes, paths, tokens).
		if objects.IsLeftoverNonKernelRefField(fieldName) {
			continue
		}
		// Extract reference IDs from various formats
		switch v := refValue.(type) {
		case string:
			if v != emptyValue {
				refIDs = append(refIDs, extractObjectIDFromReference(v))
			}
		case []any:
			for _, item := range v {
				if str, ok := item.(string); ok && str != emptyValue {
					refIDs = append(refIDs, extractObjectIDFromReference(str))
				}
			}
		case []string:
			for _, str := range v {
				if str != emptyValue {
					refIDs = append(refIDs, extractObjectIDFromReference(str))
				}
			}
		}
	}
	// Remove duplicates and empty strings
	seen := make(map[string]bool)
	result := make([]string, 0, len(refIDs))
	for _, id := range refIDs {
		if id != emptyValue && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result
}

// extractObjectIDFromReference extracts the object ID from a reference string
// Handles various formats: "BLI-001", "backlog_item:BLI-001", "domain:process:backlog_item:BLI-001", "account:username"
func extractObjectIDFromReference(refStr string) string {
	if refStr == emptyValue {
		return ""
	}
	// Parse namespace format (e.g., "domain:process:backlog_item:BLI-002")
	parsed := validation.ParseNamespace(refStr)
	if parsed != nil && parsed.ObjectID != emptyValue {
		return parsed.ObjectID
	}
	// Handle "kind:id" format (e.g., "backlog_item:BLI-002")
	if strings.Contains(refStr, ":") {
		parts := strings.SplitN(refStr, ":", 2)
		if len(parts) == 2 {
			// Check if it's an account reference (keep full format)
			if parts[0] == objects.KindAccount {
				return refStr // Keep "account:username" format
			}
			return parts[1] // Return just the ID part
		}
		// Full namespace format (e.g., "domain:process:backlog_item:BLI-002")
		parts = strings.Split(refStr, ":")
		if len(parts) > 0 {
			return parts[len(parts)-1] // Last part is the ID
		}
	}
	// Simple format (e.g., "BLI-002")
	return refStr
}

func shouldIndexInReverseReferenceIndexForProject(projectRoot, objectID string, obj map[string]any) bool {
	if objectID == emptyValue || isEphemeralReverseRefPrefix(objectID) {
		return false
	}
	kind := emptyValue
	if obj != nil {
		kind = objects.GetString(obj, objects.FieldKeyKind)
	}
	if kind == emptyValue {
		kind = InferKindFromID(objectID)
	}
	if kind == emptyValue {
		return true
	}
	return !isExcludedReverseRefKind(projectRoot, kind)
}

func isEphemeralReverseRefPrefix(objectID string) bool {
	return strings.HasPrefix(objectID, "CHA-") ||
		strings.HasPrefix(objectID, "AUD-") ||
		strings.HasPrefix(objectID, "ATE-") ||
		strings.HasPrefix(objectID, "SHM-") ||
		strings.HasPrefix(objectID, "BAS-")
}

func isExcludedReverseRefKind(projectRoot, kind string) bool {
	switch kind {
	case objects.KindChangeJournalEntry,
		objects.KindAuditEvent,
		"agent_task_event",
		objects.KindSchedulerHealthMetric,
		objects.KindBaseMetric:
		return true
	}
	if objects.IsBypassKind(kind) {
		return true
	}
	if projectRoot != emptyValue {
		return StreamStorageEnabledForKindInProject(projectRoot, kind)
	}
	return StreamStorageEnabledForKind(kind)
}

func reverseReferenceIndicesForMutation(projectRoot string) ([]*ReverseReferenceIndex, bool) {
	var indices []*ReverseReferenceIndex
	if projectRoot != emptyValue {
		indices = append(indices, GetReverseReferenceIndexForProject(projectRoot))
	}
	boundRoot := reverseReferenceBoundProjectRoot()
	shouldUpdateGlobal := projectRoot == emptyValue || boundRoot == emptyValue || isProjectRootEquivalent(boundRoot, projectRoot)
	if shouldUpdateGlobal {
		indices = append(indices, GetGlobalReverseReferenceIndex())
	}
	shouldPersist := projectRoot == emptyValue || !isTestProjectRootUnbound(projectRoot)
	return indices, shouldPersist
}

// updateReverseReferenceIndexOnCreate updates the reverse reference index when an object is created
func updateReverseReferenceIndexOnCreate(objectID string, obj map[string]any) {
	updateReverseReferenceIndexOnCreateForProject(emptyValue, objectID, obj)
}

func updateReverseReferenceIndexOnCreateForProject(projectRoot, objectID string, obj map[string]any) {
	if !shouldIndexInReverseReferenceIndexForProject(projectRoot, objectID, obj) || obj == nil {
		return
	}
	indices, shouldPersist, refIDs := prepareReverseReferenceIndexMutation(projectRoot, obj)
	for _, index := range indices {
		for _, refID := range refIDs {
			if refID != emptyValue {
				index.AddReference(objectID, refID)
			}
		}
	}
	if shouldPersist {
		afterReverseReferenceIndexMutationForProject(projectRoot)
	}
}

// prepareReverseReferenceIndexMutation selects the indexes affected by a mutation,
// ensures any persisted on-disk snapshot is loaded before mutating, and extracts the object's reference IDs.
func prepareReverseReferenceIndexMutation(projectRoot string, obj map[string]any) ([]*ReverseReferenceIndex, bool, []string) {
	indices, shouldPersist := reverseReferenceIndicesForMutation(projectRoot)
	loadReverseReferenceIndicesBeforeMutation(indices, projectRoot)
	return indices, shouldPersist, extractReferenceIDsFromObject(obj)
}

func loadReverseReferenceIndicesBeforeMutation(indices []*ReverseReferenceIndex, projectRoot string) {
	loadRoot := resolveReverseReferenceProjectRoot(projectRoot)
	for _, index := range indices {
		if index == nil {
			continue
		}
		if loadRoot != emptyValue {
			reloadReverseReferenceIndexIfDiskChanged(index, loadRoot)
		} else {
			index.loadDeferredReverseReferenceIndex()
		}
	}
}

// updateReverseReferenceIndexOnUpdate updates the reverse reference index when an object is updated
func updateReverseReferenceIndexOnUpdate(objectID string, oldObj, newObj map[string]any) {
	updateReverseReferenceIndexOnUpdateForProject(emptyValue, objectID, oldObj, newObj)
}

func updateReverseReferenceIndexOnUpdateForProject(projectRoot, objectID string, oldObj, newObj map[string]any) {
	if !shouldIndexInReverseReferenceIndexForProject(projectRoot, objectID, newObj) {
		return
	}
	indices, shouldPersist := reverseReferenceIndicesForMutation(projectRoot)
	loadReverseReferenceIndicesBeforeMutation(indices, projectRoot)
	var oldRefIDs []string
	if oldObj != nil {
		oldRefIDs = extractReferenceIDsFromObject(oldObj)
	}
	var newRefIDs []string
	if newObj != nil {
		newRefIDs = extractReferenceIDsFromObject(newObj)
	}
	for _, index := range indices {
		index.UpdateReferences(objectID, oldRefIDs, newRefIDs)
	}
	if shouldPersist {
		afterReverseReferenceIndexMutationForProject(projectRoot)
	}
}

// updateReverseReferenceIndexOnDelete updates the reverse reference index when an object is deleted
func updateReverseReferenceIndexOnDelete(objectID string) {
	updateReverseReferenceIndexOnDeleteForProject(emptyValue, objectID)
}

func updateReverseReferenceIndexOnDeleteForProject(projectRoot, objectID string) {
	if objectID == emptyValue {
		return
	}
	indices, shouldPersist := reverseReferenceIndicesForMutation(projectRoot)
	loadReverseReferenceIndicesBeforeMutation(indices, projectRoot)
	for _, index := range indices {
		index.RemoveObject(objectID)
	}
	if shouldPersist {
		afterReverseReferenceIndexMutationForProject(projectRoot)
	}
}

func updateReverseReferenceIndexOnIDChangeForProject(projectRoot, oldID, newID string, obj map[string]any) {
	if oldID == emptyValue || newID == emptyValue || oldID == newID {
		return
	}
	if !shouldIndexInReverseReferenceIndexForProject(projectRoot, newID, obj) {
		return
	}
	indices, shouldPersist, refIDs := prepareReverseReferenceIndexMutation(projectRoot, obj)
	for _, index := range indices {
		// Remove old ID from all dependent lists
		index.RemoveObject(oldID)
		// Add new ID with same references
		for _, refID := range refIDs {
			if refID != emptyValue {
				index.AddReference(newID, refID)
			}
		}
	}
	if shouldPersist {
		afterReverseReferenceIndexMutationForProject(projectRoot)
	}
}
