package crud

import (
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	casStorageProvider          = filecas.NewContentAddressableStorage
	casStorageWithIndexProvider = filecas.NewContentAddressableStorageWithIndex
)

type ContentAddressableStorage = filecas.ContentAddressableStorage

type IDIndex = filecas.IDIndex

type IndexWriteQueue = filecas.IndexWriteQueue

func RemoveOrphanCASFilesForObjectID(objectID, kindDir string) {
	if objectID == "" || kindDir == "" {
		return
	}
	RemoveOrphanCASFilesForObjectIDs(map[string]struct{}{objectID: {}}, kindDir)
}

func RemoveOrphanCASFilesForObjectIDs(want map[string]struct{}, kindDir string) {
	if len(want) == 0 || kindDir == "" {
		return
	}
	removeMatchesInDir := func(dir string) {
		entries, readErr := fileutil.ReadDir(dir)
		if readErr != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !filecas.CasHashFilenameRe.MatchString(name) {
				continue
			}
			path := filepath.Join(dir, name)
			id := filecas.CasHashFilePeekObjectID(path)
			if id == "" {
				continue
			}
			if _, ok := want[id]; !ok {
				continue
			}
			logging.LogSwallowedError(fileutil.Remove(path))
		}
	}
	removeMatchesInDir(kindDir)
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		removeMatchesInDir(filepath.Join(kindDir, e.Name()))
	}
}

func NewContentAddressableStorage(kindDir, kind string, writeQueue ...IndexWriteQueue) *ContentAddressableStorage {
	var q []filecas.IndexWriteQueue
	q = append(q, writeQueue...)
	return casStorageProvider(kindDir, kind, q...)
}

func NewContentAddressableStorageWithIndex(idx *IDIndex) *ContentAddressableStorage {
	return casStorageWithIndexProvider(idx)
}

func SetSkipIndexUpdateWait(skip bool) {
	filecas.SetSkipIndexUpdateWait(skip)
}

func AcquireSkipIndexUpdateWait() func() {
	return filecas.AcquireSkipIndexUpdateWait()
}
