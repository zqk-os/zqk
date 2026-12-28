package storage

import (
	"context"

	"github.com/zqk-os/zqk/pkg/objects"
)

const listDraftMarkerKey = "draft"

// markDraftPlaneOnlyInList stamps draft-plane-only objects so list output is
// consistent with get-by-id. Dual-plane CAS copies stay unmarked.
func (f *FileObjectStorage) markDraftPlaneOnlyInList(result *QueryResult) {
	if result == nil {
		return
	}
	for _, obj := range result.Objects {
		f.stampDraftPlaneMarker(obj)
	}
	if result.Groups == nil {
		return
	}
	for _, objs := range result.Groups {
		for _, obj := range objs {
			f.stampDraftPlaneMarker(obj)
		}
	}
}

func (f *FileObjectStorage) stampDraftPlaneMarker(obj map[string]any) {
	if obj == nil || !f.listedObjectIsDraftPlaneOnly(obj) {
		return
	}
	obj[listDraftMarkerKey] = true
}

// listedObjectIsDraftPlaneOnly is true when the id lives on the draft plane and
// is not in the CAS index. CAS-backed (including dual-plane) objects stay unmarked.
func (f *FileObjectStorage) listedObjectIsDraftPlaneOnly(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	id := objects.GetString(obj, objects.FieldKeyID)
	kind := objects.GetString(obj, objects.FieldKeyKind)
	if id == emptyValue || kind == emptyValue {
		return false
	}
	live := cachedLivePath(id)
	if live != emptyValue && !IsObjectDraftPlanePath(f.projectRoot, live) {
		return false
	}
	onDraft := (live != emptyValue && IsObjectDraftPlanePath(f.projectRoot, live)) || f.objectDraftPlaneExists(kind, id)
	if !onDraft {
		return false
	}
	return !casBackedObjectID(f.projectRoot, kind, id)
}

// includeDraftPlaneOnlyIDs adds IDs that exist only as draft-plane YAML so List
// stays consistent with Get. Dual-plane CAS copies are already in the CAS set.
func (f *FileObjectStorage) includeDraftPlaneOnlyIDs(kind string, idSet map[string]bool) {
	if idSet == nil || kind == emptyValue || f.projectRoot == emptyValue {
		return
	}
	ids, err := ListObjectDraftPlaneIDs(f.projectRoot, kind)
	if err != nil {
		return
	}
	for _, id := range ids {
		if id == emptyValue || casBackedObjectID(f.projectRoot, kind, id) {
			continue
		}
		idSet[id] = true
	}
}

func (f *FileObjectStorage) draftPlaneOnlyMatchingCount(ctx context.Context, filter ListFilter) int {
	if f == nil || filter.Kind == emptyValue || StreamStorageEnabledForKind(filter.Kind) {
		return 0
	}
	if !f.usesContentAddressableStorage(filter.Kind) {
		return 0
	}
	ids, err := ListObjectDraftPlaneIDs(f.projectRoot, filter.Kind)
	if err != nil || len(ids) == 0 {
		return 0
	}
	n := 0
	for _, id := range ids {
		if ctx != nil && ctx.Err() != nil {
			return n
		}
		if casBackedObjectID(f.projectRoot, filter.Kind, id) {
			continue
		}
		if len(filter.Filters) == 0 {
			n++
			continue
		}
		path := ObjectDraftPlanePath(f.projectRoot, filter.Kind, id)
		if f.evaluateCountFilterPath(ctx, path, filter) {
			n++
		}
	}
	return n
}

// omitDraftPlaneOnlyFromList is retained for tests that still exercise the
// previous drop helper; List now marks drafts instead of omitting them.
func (f *FileObjectStorage) omitDraftPlaneOnlyFromList(result *QueryResult) {
	if result == nil || len(result.Objects) == 0 {
		return
	}
	dropped := make(map[string]struct{})
	origN := len(result.Objects)
	kept := make([]map[string]any, 0, origN)
	for _, obj := range result.Objects {
		id := objects.GetString(obj, objects.FieldKeyID)
		if f.listedObjectIsDraftPlaneOnly(obj) {
			if id != emptyValue {
				dropped[id] = struct{}{}
			}
			continue
		}
		kept = append(kept, obj)
	}
	if len(dropped) == 0 {
		return
	}
	result.Objects = kept
	if result.Groups != nil {
		for g, objs := range result.Groups {
			gkept := make([]map[string]any, 0, len(objs))
			for _, obj := range objs {
				id := objects.GetString(obj, objects.FieldKeyID)
				if _, ok := dropped[id]; ok {
					continue
				}
				gkept = append(gkept, obj)
			}
			result.Groups[g] = gkept
		}
	}
	if result.Meta == nil {
		result.Meta = map[string]any{}
	}
	result.Meta[ConstStreamReturnedCount] = len(kept)
	droppedN := origN - len(kept)
	if v, ok := result.Meta["total_count"].(int); ok && v >= droppedN {
		result.Meta["total_count"] = v - droppedN
	}
}

// dropDraftPlaneOnlyIDs removes IDs that are not in the CAS index and exist
// only as draft-plane YAML. List candidate resolution now includes those IDs.
func (f *FileObjectStorage) dropDraftPlaneOnlyIDs(kind string, idSet, casIDs map[string]bool) {
	if len(idSet) == 0 {
		return
	}
	for id := range idSet {
		if casIDs[id] {
			continue
		}
		live := cachedLivePath(id)
		if live != emptyValue && IsObjectDraftPlanePath(f.projectRoot, live) {
			delete(idSet, id)
			continue
		}
		if f.objectDraftPlaneExists(kind, id) && !casBackedObjectID(f.projectRoot, kind, id) {
			delete(idSet, id)
		}
	}
}
