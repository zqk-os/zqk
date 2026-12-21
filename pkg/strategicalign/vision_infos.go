package strategicalign

import "github.com/zqk-os/zqk/pkg/objects"

// VisionInfos converts listed vision objects into vision identifiers and statuses.
// When absent is true, the object loader is not called and no visions are returned.
func VisionInfos(absent bool, objectsFn func() []map[string]any) []VisionInfo {
	var visions []VisionInfo
	if !absent {
		for _, obj := range objectsFn() {
			id, _ := obj[objects.FieldKeyID].(string)
			st, _ := obj[objects.FieldKeyStatus].(string)
			visions = append(visions, VisionInfo{ID: id, Status: st})
		}
	}
	return visions
}
