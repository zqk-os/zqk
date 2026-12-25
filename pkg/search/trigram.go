package search

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// TrigramIndexFormatVersion is the serialized cache schema version.
	// Bumping this invalidates legacy on-disk caches automatically.
	TrigramIndexFormatVersion = 2

	// trigramRacyWindow is the mtime window within which a file modified near the
	// index build timestamp is re-hashed to catch same-size, same-tick edits.
	trigramRacyWindow = 2 * time.Second

	trigramWorkerCount            = 8
	trigramResultsBufSize         = 64
	trigramFileChanBufSize        = 128
	trigramBuildWaitTimeout       = 60 * time.Second
	trigramInvalidDocID     int32 = -1
	trigramCacheFilePerm          = 0o644
)

func hashFileContent(data []byte) uint64 {
	h := fnv.New64a()
	if _, err := h.Write(data); err != nil {
		logging.LogSwallowedError(err)
	}
	return h.Sum64()
}

// PackTrigram converts 3 bytes into a single uint32 for fast hashing and comparison.
func PackTrigram(b0, b1, b2 byte) uint32 {
	return (uint32(b0) << 16) | (uint32(b1) << 8) | uint32(b2)
}

func toLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// ExtractTrigrams extracts all unique 3-byte sequences from a byte slice.
func ExtractTrigrams(data []byte, caseInsensitive bool) map[uint32]struct{} {
	trigrams := make(map[uint32]struct{})
	n := len(data)
	if n < 3 {
		return trigrams
	}

	if caseInsensitive {
		for i := 0; i <= n-3; i++ {
			b0 := toLowerByte(data[i])
			b1 := toLowerByte(data[i+1])
			b2 := toLowerByte(data[i+2])
			trigrams[PackTrigram(b0, b1, b2)] = struct{}{}
		}
	} else {
		for i := 0; i <= n-3; i++ {
			trigrams[PackTrigram(data[i], data[i+1], data[i+2])] = struct{}{}
		}
	}
	return trigrams
}

// ExtractQueryTrigrams extracts trigrams from a string query.
func ExtractQueryTrigrams(query string, caseInsensitive bool) []uint32 {
	if caseInsensitive {
		query = strings.ToLower(query)
	}
	data := []byte(query)
	n := len(data)
	if n < 3 {
		return nil
	}

	seen := make(map[uint32]struct{})
	var result []uint32
	for i := 0; i <= n-3; i++ {
		tg := PackTrigram(data[i], data[i+1], data[i+2])
		if _, ok := seen[tg]; !ok {
			seen[tg] = struct{}{}
			result = append(result, tg)
		}
	}
	return result
}

// IndexedFileMeta stores lightweight filesystem metadata and a content hash
// used to detect added, modified, or deleted files during incremental refresh.
type IndexedFileMeta struct {
	ModTimeUnixNano int64
	Size            int64
	ContentHash     uint64
}

// TrigramIndex stores an inverted index mapping trigrams to candidate document IDs.
type TrigramIndex struct {
	mu              sync.RWMutex
	version         int
	builtAtUnixNano int64
	files           []string
	fileMeta        []IndexedFileMeta
	postings        map[uint32][]int32
}

// NewTrigramIndex constructs an empty TrigramIndex.
func NewTrigramIndex() *TrigramIndex {
	return &TrigramIndex{
		version:         TrigramIndexFormatVersion,
		builtAtUnixNano: time.Now().UnixNano(),
		postings:        make(map[uint32][]int32),
	}
}

type indexedTarget struct {
	docID int32
	path  string
	data  []byte // optional pre-read content (e.g. from racy-mtime verification)
}

type trigramFileResult struct {
	docID       int32
	contentHash uint64
	tgs         map[uint32]struct{}
}

func indexTargetsIntoPostings(targets []indexedTarget, fileMeta []IndexedFileMeta, postings map[uint32][]int32) {
	if len(targets) == 0 {
		return
	}

	results := make(chan trigramFileResult, trigramResultsBufSize)
	stopCh := make(chan struct{})
	targetChan := make(chan indexedTarget, trigramFileChanBufSize)

	waitDone := startTrigramIndexWorkers(len(targets), targetChan, results, stopCh)
	feedTrigramIndexTargets(targets, targetChan, waitDone, stopCh)

	for ft := range results {
		if int(ft.docID) >= 0 && int(ft.docID) < len(fileMeta) {
			fileMeta[ft.docID].ContentHash = ft.contentHash
		}
		for tg := range ft.tgs {
			postings[tg] = append(postings[tg], ft.docID)
		}
	}
}

func startTrigramIndexWorkers(
	targetCount int,
	targetChan <-chan indexedTarget,
	results chan<- trigramFileResult,
	stopCh <-chan struct{},
) <-chan struct{} {
	numWorkers := trigramWorkerCount
	if targetCount < numWorkers {
		numWorkers = targetCount
	}

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("search.trigram_worker", "extract trigrams from candidate files").
			StartSimple(func() {
				defer wg.Done()
				for target := range targetChan {
					select {
					case <-stopCh:
						return
					default:
					}
					ft, ok := buildTrigramFileResult(target)
					if !ok {
						continue
					}
					select {
					case results <- ft:
					case <-stopCh:
						return
					}
				}
			})
	}

	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine("search.trigram_wait", "wait for trigram workers").
		StartSimple(func() {
			wg.Wait()
			close(waitDone)
			close(results)
		})
	return waitDone
}

func buildTrigramFileResult(target indexedTarget) (trigramFileResult, bool) {
	data := target.data
	if data == nil {
		var err error
		data, err = fileutil.ReadFile(target.path)
		if err != nil {
			return trigramFileResult{}, false
		}
	}
	ft := trigramFileResult{
		docID:       target.docID,
		contentHash: hashFileContent(data),
	}
	if !IsBinary(data) {
		// Always index in case-insensitive lowercase form for universal lookup
		ft.tgs = ExtractTrigrams(data, true)
	}
	return ft, true
}

func feedTrigramIndexTargets(
	targets []indexedTarget,
	targetChan chan<- indexedTarget,
	waitDone <-chan struct{},
	stopCh chan<- struct{},
) {
	goroutinelabels.NewGoroutine("search.trigram_feed", "feed files to trigram workers").
		StartSimple(func() {
			timer := time.NewTimer(trigramBuildWaitTimeout)
			defer timer.Stop()
			var stopOnce sync.Once
			signalStop := func() {
				stopOnce.Do(func() { close(stopCh) })
			}
			for _, target := range targets {
				select {
				case targetChan <- target:
				case <-timer.C:
					signalStop()
					close(targetChan)
					return
				}
			}
			close(targetChan)
			buildTimer := time.NewTimer(trigramBuildWaitTimeout)
			select {
			case <-waitDone:
				if !buildTimer.Stop() {
					select {
					case <-buildTimer.C:
					default:
					}
				}
			case <-buildTimer.C:
				signalStop()
			}
		})
}

// BuildIndex builds a trigram index over a collection of file paths.
func BuildIndex(files []string) (*TrigramIndex, error) {
	collected := make([]collectedFile, len(files))
	for i, path := range files {
		cf := collectedFile{path: path}
		if info, err := fileutil.Stat(path); err == nil {
			cf.meta = IndexedFileMeta{
				ModTimeUnixNano: info.ModTime().UnixNano(),
				Size:            info.Size(),
			}
		}
		collected[i] = cf
	}
	return buildIndexFromCollected(collected)
}

func buildIndexFromCollected(collected []collectedFile) (*TrigramIndex, error) {
	idx := NewTrigramIndex()
	idx.populateFromCollected(collected)
	return idx, nil
}

func (idx *TrigramIndex) populateFromCollected(collected []collectedFile) {
	idx.version = TrigramIndexFormatVersion
	idx.builtAtUnixNano = time.Now().UnixNano()
	idx.files = make([]string, len(collected))
	idx.fileMeta = make([]IndexedFileMeta, len(collected))
	idx.postings = make(map[uint32][]int32)

	targets := make([]indexedTarget, len(collected))
	for i, cf := range collected {
		idx.files[i] = cf.path
		idx.fileMeta[i] = cf.meta
		targets[i] = indexedTarget{docID: int32(i), path: cf.path}
	}
	indexTargetsIntoPostings(targets, idx.fileMeta, idx.postings)
}

type modifiedFileEntry struct {
	file collectedFile
	data []byte
}

func (idx *TrigramIndex) isFileModified(oldMeta IndexedFileMeta, cf collectedFile) (bool, []byte) {
	if oldMeta.ModTimeUnixNano != cf.meta.ModTimeUnixNano || oldMeta.Size != cf.meta.Size {
		return true, nil
	}
	// Racy-mtime window check: if the file was modified near the index build time,
	// verify its content hash to catch same-second, same-length overwrites.
	if idx.builtAtUnixNano-oldMeta.ModTimeUnixNano <= int64(trigramRacyWindow) {
		data, err := fileutil.ReadFile(cf.path)
		if err != nil {
			return false, nil
		}
		if hashFileContent(data) != oldMeta.ContentHash {
			return true, data
		}
	}
	return false, nil
}

// Refresh incrementally reconciles the trigram index against currentFiles.
// Added and modified files (by ModTimeUnixNano, Size, or racy-window ContentHash)
// are indexed, deleted files matching pruneScope (or all missing files when
// pruneScope is nil) and stale postings for modified files are removed, and
// unchanged files outside the racy window are never read from disk.
// Returns true if the index was modified.
func (idx *TrigramIndex) Refresh(currentFiles []collectedFile, pruneScope func(cleanPath string) bool) (bool, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if idx.postings == nil {
		idx.postings = make(map[uint32][]int32)
	}

	// Legacy cached indexes without current version or per-file metadata cannot
	// be incrementally diffed; rebuild once so subsequent loads have full metadata.
	if idx.version != TrigramIndexFormatVersion || len(idx.fileMeta) != len(idx.files) {
		idx.populateFromCollected(currentFiles)
		return true, nil
	}

	refreshStart := time.Now().UnixNano()
	existingByPath := make(map[string]int32, len(idx.files))
	for i, p := range idx.files {
		existingByPath[filepath.Clean(p)] = int32(i)
	}

	seenExisting := make([]bool, len(idx.files))
	modifiedDocIDs := make(map[int32]struct{})
	var modifiedFiles []modifiedFileEntry
	var addedFiles []collectedFile

	for _, cf := range currentFiles {
		cleanPath := filepath.Clean(cf.path)
		docID, exists := existingByPath[cleanPath]
		if !exists {
			addedFiles = append(addedFiles, cf)
			continue
		}
		if seenExisting[docID] {
			continue
		}
		seenExisting[docID] = true
		if changed, preRead := idx.isFileModified(idx.fileMeta[docID], cf); changed {
			modifiedDocIDs[docID] = struct{}{}
			modifiedFiles = append(modifiedFiles, modifiedFileEntry{file: cf, data: preRead})
		}
	}

	deletedDocIDs := make(map[int32]struct{})
	for i, seen := range seenExisting {
		if seen {
			continue
		}
		if pruneScope == nil || pruneScope(filepath.Clean(idx.files[i])) {
			deletedDocIDs[int32(i)] = struct{}{}
		}
	}

	if len(addedFiles) == 0 && len(modifiedFiles) == 0 && len(deletedDocIDs) == 0 {
		return false, nil
	}

	// Fast path: only new files were added, so existing docIDs and postings stay intact.
	if len(deletedDocIDs) == 0 && len(modifiedFiles) == 0 {
		targets := make([]indexedTarget, 0, len(addedFiles))
		for _, cf := range addedFiles {
			newID := int32(len(idx.files)) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
			idx.files = append(idx.files, cf.path)
			idx.fileMeta = append(idx.fileMeta, cf.meta)
			targets = append(targets, indexedTarget{docID: newID, path: cf.path})
		}
		indexTargetsIntoPostings(targets, idx.fileMeta, idx.postings)
		idx.builtAtUnixNano = refreshStart
		return true, nil
	}

	idx.compactAndReindex(deletedDocIDs, modifiedDocIDs, modifiedFiles, addedFiles, refreshStart)
	return true, nil
}

func (idx *TrigramIndex) compactAndReindex(
	deletedDocIDs map[int32]struct{},
	modifiedDocIDs map[int32]struct{},
	modifiedFiles []modifiedFileEntry,
	addedFiles []collectedFile,
	refreshStart int64,
) {
	oldToNew := make([]int32, len(idx.files))
	for i := range oldToNew {
		oldToNew[i] = trigramInvalidDocID
	}

	var newFiles []string
	var newMeta []IndexedFileMeta

	for i, p := range idx.files {
		oldID := int32(i)
		if _, isDeleted := deletedDocIDs[oldID]; isDeleted {
			continue
		}
		if _, isModified := modifiedDocIDs[oldID]; isModified {
			continue
		}
		oldToNew[i] = int32(len(newFiles)) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
		newFiles = append(newFiles, p)
		newMeta = append(newMeta, idx.fileMeta[i])
	}

	var targets []indexedTarget
	for _, mf := range modifiedFiles {
		newID := int32(len(newFiles)) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
		newFiles = append(newFiles, mf.file.path)
		newMeta = append(newMeta, mf.file.meta)
		targets = append(targets, indexedTarget{docID: newID, path: mf.file.path, data: mf.data})
	}
	for _, cf := range addedFiles {
		newID := int32(len(newFiles)) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
		newFiles = append(newFiles, cf.path)
		newMeta = append(newMeta, cf.meta)
		targets = append(targets, indexedTarget{docID: newID, path: cf.path})
	}

	// Strip deleted and modified docIDs from postings and remap surviving docIDs.
	for tg, list := range idx.postings {
		writeIdx := 0
		for _, oldID := range list {
			if oldID < 0 || int(oldID) >= len(oldToNew) {
				continue
			}
			newID := oldToNew[oldID]
			if newID == trigramInvalidDocID {
				continue
			}
			list[writeIdx] = newID
			writeIdx++
		}
		if writeIdx == 0 {
			delete(idx.postings, tg)
		} else {
			idx.postings[tg] = list[:writeIdx]
		}
	}

	idx.files = newFiles
	idx.fileMeta = newMeta
	indexTargetsIntoPostings(targets, idx.fileMeta, idx.postings)
	idx.builtAtUnixNano = refreshStart
}

// FilterCandidates returns candidate file paths that match all query trigrams.
// If query has < 3 chars, returns all files in index.
func (idx *TrigramIndex) FilterCandidates(query string) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	queryTgs := ExtractQueryTrigrams(query, true)
	if len(queryTgs) == 0 {
		// Cannot filter with trigrams: return all indexed files
		res := make([]string, len(idx.files))
		copy(res, idx.files)
		return res
	}

	// Intersect posting lists, starting with the smallest posting list.
	ordered := append([]uint32(nil), queryTgs...)
	sort.Slice(ordered, func(i, j int) bool {
		return len(idx.postings[ordered[i]]) < len(idx.postings[ordered[j]])
	})
	var candidateSet map[int32]struct{}
	for i, tg := range ordered {
		postings, ok := idx.postings[tg]
		if !ok || len(postings) == 0 {
			// A required trigram is absent anywhere in the index: 0 matches
			return nil
		}

		if i == 0 {
			candidateSet = make(map[int32]struct{}, len(postings))
			for _, docID := range postings {
				candidateSet[docID] = struct{}{}
			}
			continue
		}
		// Retain candidates present in this posting list without allocating another map.
		present := make(map[int32]struct{}, min(len(candidateSet), len(postings)))
		for _, docID := range postings {
			if _, found := candidateSet[docID]; found {
				present[docID] = struct{}{}
			}
		}
		candidateSet = present
		if len(candidateSet) == 0 {
			return nil
		}
	}

	var candidates []string
	for docID := range candidateSet {
		if int(docID) >= 0 && int(docID) < len(idx.files) {
			candidates = append(candidates, idx.files[docID])
		}
	}
	sort.Strings(candidates)
	return candidates
}

// IsWordBoundary returns true if position is adjacent to non-alphanumeric runes.
func IsWordBoundary(line []byte, start, end int) bool {
	if start > 0 && start <= len(line) {
		prev := rune(line[start-1])
		if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' {
			return false
		}
	}
	if end >= 0 && end < len(line) {
		next := rune(line[end])
		if unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' {
			return false
		}
	}
	return true
}

// LineSearch scans lines of a file for matches with surrounding context.
func LineSearch(filePath string, data []byte, matcher func(line []byte) (int, int, bool), contextLines int) []Match {
	if matcher == nil {
		return nil
	}
	var matches []Match
	lines := bytes.Split(data, []byte("\n"))
	numLines := len(lines)

	for lineIdx, line := range lines {
		start, _, ok := matcher(line)
		if !ok {
			continue
		}

		lineNum := lineIdx + 1
		colNum := start + 1

		var before []string
		if contextLines > 0 {
			from := lineIdx - contextLines
			if from < 0 {
				from = 0
			}
			for i := from; i < lineIdx; i++ {
				before = append(before, string(lines[i]))
			}
		}

		var after []string
		if contextLines > 0 {
			to := lineIdx + contextLines + 1
			if to > numLines {
				to = numLines
			}
			for i := lineIdx + 1; i < to; i++ {
				after = append(after, string(lines[i]))
			}
		}

		matches = append(matches, Match{
			File:          filePath,
			Line:          lineNum,
			Column:        colNum,
			EndLine:       lineNum,
			LineContent:   string(line),
			ContextBefore: before,
			ContextAfter:  after,
		})
	}

	return matches
}

// SerializedTrigramIndex is the on-disk format for the cached trigram index.
type SerializedTrigramIndex struct {
	Version         int
	BuiltAtUnixNano int64
	Files           []string
	FileMeta        []IndexedFileMeta
	Postings        map[uint32][]int32
}

// SaveToFile serializes the trigram index to disk using encoding/gob.
func (idx *TrigramIndex) SaveToFile(path string) error {
	if idx == nil {
		return fmt.Errorf("trigram index is nil")
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	version := idx.version
	if version == 0 {
		version = TrigramIndexFormatVersion
	}
	payload := SerializedTrigramIndex{
		Version:         version,
		BuiltAtUnixNano: idx.builtAtUnixNano,
		Files:           idx.files,
		FileMeta:        idx.fileMeta,
		Postings:        idx.postings,
	}
	if err := enc.Encode(&payload); err != nil {
		return err
	}
	return fileutil.WriteDurableFile(path, buf.Bytes(), trigramCacheFilePerm)
}

// LoadIndexFromFile deserializes a cached trigram index from disk.
// Legacy cache files with an unsupported version return an error so callers
// transparently rebuild them with current per-file metadata.
func LoadIndexFromFile(path string) (*TrigramIndex, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var payload SerializedTrigramIndex
	dec := gob.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Version != TrigramIndexFormatVersion {
		return nil, fmt.Errorf("unsupported trigram index cache version %d (expected %d)", payload.Version, TrigramIndexFormatVersion)
	}
	if len(payload.FileMeta) != len(payload.Files) {
		return nil, fmt.Errorf("corrupt trigram index cache: files (%d) != fileMeta (%d)", len(payload.Files), len(payload.FileMeta))
	}
	if payload.Postings == nil {
		payload.Postings = make(map[uint32][]int32)
	}

	return &TrigramIndex{
		version:         payload.Version,
		builtAtUnixNano: payload.BuiltAtUnixNano,
		files:           payload.Files,
		fileMeta:        payload.FileMeta,
		postings:        payload.Postings,
	}, nil
}
