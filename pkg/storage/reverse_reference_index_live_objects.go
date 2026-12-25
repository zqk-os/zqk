package storage

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/migration/scanner"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// collectLiveReverseReferenceObjectIDs returns object IDs that currently exist on
// disk under the process directory, the draft plane, and stream storage.
func collectLiveReverseReferenceObjectIDs(projectRoot, processDir string) map[string]struct{} {
	live := make(map[string]struct{})
	if processDir != emptyValue {
		collectYAMLObjectIDs(processDir, live)
	}
	if projectRoot == emptyValue {
		return live
	}
	draftRoot := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ObjectDraftsDir)
	collectYAMLObjectIDs(draftRoot, live)
	collectStreamObjectIDs(filepath.Join(projectRoot, paths.ProjectDataDir, "streams"), live)
	return live
}

func collectYAMLObjectIDs(root string, live map[string]struct{}) {
	if _, err := fileutil.ReadDir(root); err != nil {
		return
	}
	scanYAMLObjectIDs(root, live)
}

func scanYAMLObjectIDs(dir string, live map[string]struct{}) {
	files, err := scanner.NewYAMLScanner(dir).Scan()
	if err != nil {
		return
	}
	for _, file := range files {
		id := file.ObjectID
		data, readErr := fileutil.ReadFile(file.Path)
		if readErr == nil {
			var obj map[string]any
			if yaml.Unmarshal(data, &obj) == nil {
				if fileID := objects.GetString(obj, objects.FieldKeyID); fileID != emptyValue {
					id = fileID
				}
			}
		}
		if id == emptyValue {
			continue
		}
		live[id] = struct{}{}
		live[extractObjectIDFromReference(id)] = struct{}{}
	}
}

func collectStreamObjectIDs(streamRoot string, live map[string]struct{}) {
	kindDirs, err := fileutil.ReadDir(streamRoot)
	if err != nil {
		return
	}
	for _, kindDir := range kindDirs {
		if !kindDir.IsDir() {
			continue
		}
		dir := filepath.Join(streamRoot, kindDir.Name())
		files, readErr := fileutil.ReadDir(dir)
		if readErr != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
				continue
			}
			data, readErr := fileutil.ReadFile(filepath.Join(dir, file.Name()))
			if readErr != nil {
				continue
			}
			collectJSONObjectIDs(data, live)
		}
	}
}

func collectJSONObjectIDs(data []byte, live map[string]struct{}) {
	record := func(raw []byte) {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil {
			return
		}
		if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
			live[id] = struct{}{}
		}
	}
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if json.Unmarshal(data, &items) == nil {
			for _, item := range items {
				record(item)
			}
		}
		return
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == emptyValue {
			continue
		}
		record([]byte(line))
	}
}

func reverseReferenceIDMissing(id string, live map[string]struct{}) bool {
	if id == emptyValue {
		return false
	}
	if _, ok := live[id]; ok {
		return false
	}
	normalized := extractObjectIDFromReference(id)
	if _, ok := live[normalized]; ok {
		return false
	}
	kind := InferKindFromID(id)
	if kind == emptyValue {
		// Values that are not kernel object IDs are not treated as deleted objects.
		return false
	}
	if StreamStorageEnabledForKind(kind) {
		// Stream history can retain records, and absence from YAML is not proof of deletion.
		return false
	}
	return true
}

// pruneReverseReferenceEntriesForMissingObjects removes reverse-index keys and
// dependents that identify kernel objects which no longer exist.
func pruneReverseReferenceEntriesForMissingObjects(reverse, forward map[string][]string, live map[string]struct{}) {
	for referencedID, deps := range reverse {
		if reverseReferenceIDMissing(referencedID, live) {
			delete(reverse, referencedID)
			continue
		}
		kept := make([]string, 0, len(deps))
		for _, dep := range deps {
			if reverseReferenceIDMissing(dep, live) {
				continue
			}
			kept = append(kept, dep)
		}
		if len(kept) == 0 {
			delete(reverse, referencedID)
		} else {
			reverse[referencedID] = kept
		}
	}
	for objectID, refs := range forward {
		if reverseReferenceIDMissing(objectID, live) {
			delete(forward, objectID)
			continue
		}
		kept := make([]string, 0, len(refs))
		for _, ref := range refs {
			if reverseReferenceIDMissing(ref, live) {
				continue
			}
			kept = append(kept, ref)
		}
		if len(kept) == 0 {
			delete(forward, objectID)
		} else {
			forward[objectID] = kept
		}
	}
}
