// Extracted from stream_registry_persistent.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

type streamRegistryShardEntry struct {
	id  string
	loc string
}

func CompactStreamRegistryForKind(projectRoot, kind string) error {
	snap := loadStreamRegistrySnapshot(projectRoot, kind)
	if snap == nil {
		return nil
	}

	// Step 1.5: Merge older daily segment files and get new locations
	relocations, err := MergeDailySegmentsForKind(projectRoot, kind, snap)
	if err != nil {
		logger := logging.GetLoggerFromProfile("system")
		StorageLog(logger).Warn("Failed to merge daily stream segments during compaction").
			Kind(kind).
			WithError(err).
			Log()
	}

	// Step 2: Acquire the global lock to prevent concurrent appends, then refresh snapshot
	// to catch any delta appended while merging segments.
	streamRegistryMu.Lock()
	defer streamRegistryMu.Unlock()
	snap.refresh(projectRoot, kind)

	liveByShard := buildLiveEntriesByShard(snap, relocations)
	if err := writeCompactedShards(projectRoot, kind, liveByShard); err != nil {
		return err
	}
	if err := finalizeCompactionState(projectRoot, kind, relocations); err != nil {
		return err
	}

	// Under same lock: drop in-process snapshot; on-disk state was fully rewritten.
	delete(streamRegistryCache, streamRegistryCacheKey(projectRoot, kind))
	return nil
}

func buildLiveEntriesByShard(snap *streamRegistrySnapshot, relocations map[string]string) map[int][]streamRegistryShardEntry {
	locations := make(map[string]string)
	deleted := make(map[string]bool)
	snap.iterateLocs(func(id, loc string) {
		locations[id] = loc
	})
	snap.iterateDeleted(func(id string) {
		deleted[id] = true
	})

	liveByShard := make(map[int][]streamRegistryShardEntry)
	for id, loc := range locations {
		if deleted[id] {
			continue
		}
		if newLoc, ok := relocations[id]; ok {
			loc = newLoc
		}
		shard := streamRegistryShardIndex(id)
		liveByShard[shard] = append(liveByShard[shard], streamRegistryShardEntry{id: id, loc: loc})
	}
	return liveByShard
}

func streamRegistryShardIndex(id string) int {
	shard := 0
	for i := 0; i < len(id); i++ {
		shard += int(id[i])
	}
	return shard % ShardCount
}

func writeCompactedShards(projectRoot, kind string, liveByShard map[int][]streamRegistryShardEntry) error {
	basePrefix := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, streamRegistryPrefix)
	for i := 0; i < ShardCount; i++ {
		shardPath := fmt.Sprintf("%s%s_%02d%s", basePrefix, kind, i, streamRegistrySuffix)
		if err := writeSingleCompactedShard(shardPath, liveByShard[i]); err != nil {
			return err
		}
	}
	return nil
}

func writeSingleCompactedShard(shardPath string, live []streamRegistryShardEntry) error {
	tempShard := shardPath + ".tmp"
	if len(live) == 0 {
		if err := fileutil.WriteFile(tempShard, nil, paths.FilePerm600); err != nil {
			return errfmt.Newf(ConstStreamStreamRegistryCompactCreateTemp).Wrap(err)
		}
	} else {
		f, err := fileutil.OpenFile(tempShard, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_TRUNC, paths.FilePerm600)
		if err != nil {
			return errfmt.Newf(ConstStreamStreamRegistryCompactCreateTemp).Wrap(err)
		}
		for _, e := range live {
			line, marshalErr := json.Marshal(map[string]string{objects.FieldKeyID: e.id, "loc": e.loc})
			if marshalErr != nil {
				logging.LogSwallowedError(f.Close())
				logging.LogSwallowedError(fileutil.Remove(tempShard))
				return marshalErr
			}
			if _, writeErr := f.Write(append(line, '\n')); writeErr != nil {
				logging.LogSwallowedError(f.Close())
				logging.LogSwallowedError(fileutil.Remove(tempShard))
				return writeErr
			}
		}
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(fileutil.Remove(tempShard))
			return closeErr
		}
	}

	if err := fileutil.Rename(tempShard, shardPath); err != nil {
		logging.LogSwallowedError(fileutil.Remove(tempShard))
		return errfmt.Newf(ConstStreamStreamRegistryCompactRename).Wrap(err)
	}
	return nil
}

func finalizeCompactionState(projectRoot, kind string, relocations map[string]string) error {
	// Clear legacy unsharded registry file if it exists alongside sharded state.
	legacyPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, streamRegistryPrefix+kind+streamRegistrySuffix)
	if _, err := fileutil.Stat(legacyPath); err == nil {
		if truncErr := fileutil.Truncate(legacyPath, 0); truncErr != nil {
			logger := logging.GetLoggerFromProfile("system")
			StorageLog(logger).Warn("Failed to truncate legacy stream registry during compaction").
				Kind(kind).
				WithError(truncErr).
				Log()
		}
	}

	// Truncate deleted file (all those IDs are no longer in registry)
	deletedPath := streamDeletedPath(projectRoot, kind)
	if _, err := fileutil.Stat(deletedPath); err == nil {
		if truncErr := fileutil.Truncate(deletedPath, 0); truncErr != nil {
			return errfmt.Newf(ConstStreamStreamDeletedCompactRename).Wrap(truncErr)
		}
	}

	// Update high volume event cache with relocations
	if len(relocations) > 0 {
		if cache := GetGlobalHighVolumeEventCache(); cache != nil {
			for id, newLoc := range relocations {
				if entry, exists := cache.Get(id); exists {
					entry.FilePath = newLoc
					cache.Set(entry)
				}
			}
			if saveErr := cache.SaveCache(projectRoot); saveErr != nil {
				logging.LogSwallowedError(saveErr)
			}
		}
	}
	return nil
}

// MergeDailySegmentsForKind merges daily process-specific segment files (e.g. YYYY-MM-DD_pidXXXXX_stream.json)
// into unified YYYY-MM-DD_stream.json files. It only keeps records that are live according to the registry snapshot.
// Today's live-PID shards are left in place (writers still append); dead-PID shards from today are merged.
// It returns a map from ID to new location format (path::offset) for all updated entries.
// TRACK: follow-up in kernel backlog
func MergeDailySegmentsForKind(projectRoot, kind string, snap *streamRegistrySnapshot) (map[string]string, error) {
	dir, err := GetStreamSegmentDir(projectRoot, kind)
	if err != nil {
		return nil, err
	}
	filesByDate, err := collectStreamFilesByDate(dir)
	if err != nil || filesByDate == nil {
		return nil, err
	}

	relocations := make(map[string]string)
	todayBase := zqktime.NowLayoutUTC(zqktime.LayoutDate)
	for date, files := range filesByDate {
		mergeFiles, skip := streamMergeFilesForDate(date, todayBase, files)
		if skip {
			continue
		}
		if err := mergeDateSegmentFiles(dir, kind, date, mergeFiles, snap, relocations); err != nil {
			return nil, err
		}
	}

	return relocations, nil
}

func collectStreamFilesByDate(dir string) (map[string][]string, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	filesByDate := make(map[string][]string)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, streamFileSuffix) && !strings.HasSuffix(name, legacyStreamFileSuffix) {
			continue
		}
		if len(name) < 10 {
			continue
		}
		datePrefix := name[:10]
		if datePrefix[4] != '-' || datePrefix[7] != '-' {
			continue
		}
		filesByDate[datePrefix] = append(filesByDate[datePrefix], filepath.Join(dir, name))
	}
	return filesByDate, nil
}

func mergeDateSegmentFiles(dir, kind, date string, mergeFiles []string, snap *streamRegistrySnapshot, relocations map[string]string) error {
	unifiedPath := filepath.Join(dir, fmt.Sprintf("%s%s", date, streamFileSuffix))
	tempPath := unifiedPath + ".tmp"
	fOut, err := fileutil.OpenSecureTrunc(tempPath)
	if err != nil {
		return err
	}

	liveCount := 0
	var currentOffset int64
	var mergeErr error

	mu := streamMutexForKind(kind)
	mu.Lock()
	for _, file := range mergeFiles {
		liveCount, currentOffset, mergeErr = appendLiveLinesFromSegmentFile(file, unifiedPath, fOut, snap, relocations, currentOffset, liveCount)
		if mergeErr != nil {
			break
		}
	}
	mu.Unlock()

	if closeErr := fOut.Close(); closeErr != nil {
		if mergeErr == nil {
			mergeErr = closeErr
		} else {
			logging.LogSwallowedError(closeErr)
		}
	}
	if mergeErr != nil {
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		return mergeErr
	}

	return finalizeMergedDateOutput(unifiedPath, tempPath, mergeFiles, liveCount)
}

func appendLiveLinesFromSegmentFile(
	file, unifiedPath string,
	fOut *fileutil.File,
	snap *streamRegistrySnapshot,
	relocations map[string]string,
	currentOffset int64,
	liveCount int,
) (int, int64, error) {
	fIn, err := fileutil.OpenRead(file)
	if err != nil {
		return liveCount, currentOffset, nil
	}
	defer func() {
		if closeErr := fIn.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	sc := bufio.NewScanner(fIn)
	buf := make([]byte, 0, DefaultStreamScanBufferSize)
	sc.Buffer(buf, DefaultStreamScanBufferSize)
	for sc.Scan() {
		line := sc.Bytes()
		id := parseSegmentLineIDFast(line)
		if id == "" || !isStreamRecordLive(snap, id) {
			continue
		}
		writeLine := append(line, '\n')
		if _, writeErr := fOut.Write(writeLine); writeErr != nil {
			return liveCount, currentOffset, writeErr
		}
		relocations[id] = FormatStreamLocation(unifiedPath, currentOffset)
		currentOffset += int64(len(writeLine))
		liveCount++
	}
	return liveCount, currentOffset, nil
}

func isStreamRecordLive(snap *streamRegistrySnapshot, id string) bool {
	isLive := false
	snap.mu.RLock()
	if _, ok := snap.locations[id]; ok && !snap.deleted[id] {
		isLive = true
	}
	snap.mu.RUnlock()
	return isLive
}

func finalizeMergedDateOutput(unifiedPath, tempPath string, mergeFiles []string, liveCount int) error {
	if liveCount == 0 {
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		for _, file := range mergeFiles {
			logging.LogSwallowedError(fileutil.RemoveFile(file))
			removeStreamChainTip(file)
		}
		return nil
	}
	if err := fileutil.RenameFile(tempPath, unifiedPath); err != nil {
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		return err
	}
	for _, file := range mergeFiles {
		if filepath.Clean(file) != filepath.Clean(unifiedPath) {
			logging.LogSwallowedError(fileutil.RemoveFile(file))
			removeStreamChainTip(file)
		}
	}
	return nil
}
