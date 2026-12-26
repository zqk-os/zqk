package resourcehygiene

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// PolicyCompactMetricStreams is the steward file-budget policy for .zqk/streams:
	// enforces size-aware rolling eviction and atomic tail compaction on high-frequency
	// metric streams while strictly preserving tamper-evident audit and journal hash chains.
	PolicyCompactMetricStreams = "compact_metric_streams"

	// defaultMetricStreamMaxFileBytes is the default per-segment byte cap for compactable
	// high-frequency metric stream files (4 MiB).
	defaultMetricStreamMaxFileBytes int64 = 4 * 1024 * 1024

	// Soft watermark ratios (integer percent) for proactive rolling eviction:
	// when .zqk/streams exceeds softMetricStreamBudgetPercent of MaxBytes, compact/evict
	// compactable metric streams down toward targetMetricStreamBudgetPercent so growth
	// between steward sweeps cannot immediately re-breach the hard ceiling.
	softMetricStreamBudgetPercent   int64 = 85
	targetMetricStreamBudgetPercent int64 = 75

	streamSegmentSuffix       = "_stream.json"
	legacyStreamSegmentSuffix = ".jsonl"
)

// softMetricStreamBudgetBytes returns the soft trigger threshold for proactive compaction.
func softMetricStreamBudgetBytes(maxBytes int64) int64 {
	if maxBytes <= 0 {
		return 0
	}
	return maxBytes * softMetricStreamBudgetPercent / 100
}

// targetMetricStreamBudgetBytes returns the post-compaction headroom target under MaxBytes.
func targetMetricStreamBudgetBytes(maxBytes int64) int64 {
	if maxBytes <= 0 {
		return 0
	}
	return maxBytes * targetMetricStreamBudgetPercent / 100
}

// effectiveMetricStreamBudgetBytes chooses the directory-level compaction ceiling:
// hard MaxBytes when already over budget, soft target when the soft watermark is breached,
// or 0 when no directory-level metric eviction/compaction is required.
func effectiveMetricStreamBudgetBytes(totalBytes, maxBytes int64) int64 {
	if maxBytes <= 0 {
		return 0
	}
	if totalBytes > maxBytes {
		// Already over the hard ceiling: reclaim past MaxBytes down to the soft target
		// so the next metric burst has headroom before another hard breach.
		return targetMetricStreamBudgetBytes(maxBytes)
	}
	if totalBytes > softMetricStreamBudgetBytes(maxBytes) {
		return targetMetricStreamBudgetBytes(maxBytes)
	}
	return 0
}

// protectedStreamKinds are tamper-evident, hash-chained, or audit/journal stream kinds
// that MUST NEVER be evicted, truncated, or mutated by steward file-budget enforcement.
var protectedStreamKinds = map[string]bool{
	"audit_event":          true,
	"change_journal_entry": true,
	"guard_journal":        true,
	"agent_instruction":    true,
	"process_lifecycle":    true,
}

// compactableMetricStreamKinds is the explicit allowlist of high-frequency metric stream
// kinds eligible for size-aware rolling eviction and atomic tail compaction.
var compactableMetricStreamKinds = map[string]bool{
	"base_metric":              true,
	"scheduler_health_metric":  true,
	"command_metric":           true,
	"file_lock_metric":         true,
	"audit_aggregation_metric": true,
	"code_quality_metric":      true,
	"kind_mapping_metric":      true,
}

// StreamCompactionResult summarizes one size-aware metric stream compaction sweep.
type StreamCompactionResult struct {
	BytesBefore    int64    `json:"bytes_before"`
	BytesAfter     int64    `json:"bytes_after"`
	BytesReclaimed int64    `json:"bytes_reclaimed"`
	FilesCompacted int      `json:"files_compacted"`
	FilesEvicted   int      `json:"files_evicted"`
	CompactedPaths []string `json:"compacted_paths,omitempty"`
	EvictedPaths   []string `json:"evicted_paths,omitempty"`
}

// IsProtectedStreamKind reports whether kind is a tamper-evident audit/journal stream
// whose segments and hash chains must never be mutated or evicted by file-budget sweeps.
func IsProtectedStreamKind(kind string) bool {
	return protectedStreamKinds[strings.ToLower(strings.TrimSpace(kind))]
}

// IsCompactableMetricStreamKind reports whether kind is a high-frequency metric stream
// eligible for size-aware rolling eviction and tail compaction.
func IsCompactableMetricStreamKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" || IsProtectedStreamKind(k) {
		return false
	}
	if compactableMetricStreamKinds[k] {
		return true
	}
	return strings.HasSuffix(k, "_metric") || strings.HasSuffix(k, "_metrics")
}

// streamKindFromSlashPath extracts the immediate stream kind directory under "/streams/<kind>/...".
func streamKindFromSlashPath(slashPath string) (string, bool) {
	const marker = "/" + paths.StreamsDir + "/"
	idx := strings.LastIndex(slashPath, marker)
	if idx < 0 {
		return "", false
	}
	rest := slashPath[idx+len(marker):]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", false
	}
	return rest[:slash], true
}

func isStreamSegmentFile(name string) bool {
	if IsTempFileName(name) || IsLockFileName(name) {
		return false
	}
	return strings.HasSuffix(name, streamSegmentSuffix) || strings.HasSuffix(name, legacyStreamSegmentSuffix)
}

type metricStreamCandidate struct {
	path    string
	kind    string
	name    string
	size    int64
	modTime time.Time
	perm    fileutil.FileMode
}

type metricStreamCompactionState struct {
	res          *StreamCompactionResult
	totalBytes   int64
	compactedSet map[string]bool
	dryRun       bool
}

func (s *metricStreamCompactionState) recordCompaction(path string, freed int64) {
	if freed <= 0 {
		return
	}
	s.res.BytesReclaimed += freed
	s.totalBytes -= freed
	if !s.compactedSet[path] {
		s.compactedSet[path] = true
		s.res.FilesCompacted++
		s.res.CompactedPaths = append(s.res.CompactedPaths, path)
	}
}

func (s *metricStreamCompactionState) recordEviction(path string, size int64) {
	s.res.FilesEvicted++
	s.res.BytesReclaimed += size
	s.res.EvictedPaths = append(s.res.EvictedPaths, path)
	s.totalBytes -= size
}

func (s *metricStreamCompactionState) evictCandidate(cand metricStreamCandidate) error {
	if !s.dryRun {
		if rmErr := fileutil.Remove(cand.path); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			return errfmt.Newf("evict metric stream segment %s", cand.path).Wrap(rmErr)
		}
		unlinkStreamChainTipSidecar(cand.path)
	}
	s.recordEviction(cand.path, cand.size)
	return nil
}

func (s *metricStreamCompactionState) compactCandidateToTarget(
	cand *metricStreamCandidate,
	target int64,
	removeIfEmpty bool,
) error {
	freed, removed, err := compactJSONLFileToTailBudget(cand.path, target, cand.perm, s.dryRun, removeIfEmpty)
	if err != nil {
		return err
	}
	if removed {
		s.recordEviction(cand.path, cand.size)
		cand.size = 0
		return nil
	}
	if freed > 0 {
		cand.size -= freed
		s.recordCompaction(cand.path, freed)
	}
	return nil
}

func collectMetricStreamCandidates(
	streamsDir string,
	skipPaths map[string]bool,
) ([]metricStreamCandidate, int64, error) {
	var totalBytes int64
	var candidates []metricStreamCandidate

	walkErr := filepath.WalkDir(streamsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			logging.LogSwallowedError(err)
			return nil
		}
		if skipPaths != nil && skipPaths[path] {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			logging.LogSwallowedError(statErr)
			return nil
		}
		size := info.Size()
		totalBytes += size

		rel, relErr := filepath.Rel(streamsDir, path)
		if relErr != nil {
			logging.LogSwallowedError(relErr)
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 2 {
			return nil
		}
		kind := parts[0]
		name := d.Name()

		if !IsCompactableMetricStreamKind(kind) || !isStreamSegmentFile(name) {
			return nil
		}
		if isProtectedStewardFile(filepath.ToSlash(path), name) {
			return nil
		}

		perm := info.Mode().Perm()
		if perm == 0 {
			perm = paths.FilePerm600
		}
		candidates = append(candidates, metricStreamCandidate{
			path:    path,
			kind:    kind,
			name:    name,
			size:    size,
			modTime: info.ModTime(),
			perm:    perm,
		})
		return nil
	})
	if walkErr != nil {
		return nil, 0, errfmt.Newf("walk streams directory %s", streamsDir).Wrap(walkErr)
	}
	return candidates, totalBytes, nil
}

func sortMetricStreamCandidatesOldestFirst(candidates []metricStreamCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.Before(candidates[j].modTime)
		}
		return candidates[i].path < candidates[j].path
	})
}

func (s *metricStreamCompactionState) enforcePerFileCap(
	candidates []metricStreamCandidate,
	maxFileBytes int64,
) error {
	if maxFileBytes <= 0 {
		return nil
	}
	for i := range candidates {
		cand := &candidates[i]
		if cand.size <= maxFileBytes {
			continue
		}
		if err := s.compactCandidateToTarget(cand, maxFileBytes, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *metricStreamCompactionState) evictOlderSegments(
	candidates []metricStreamCandidate,
	effectiveMax int64,
) ([]metricStreamCandidate, error) {
	// Identify the newest segment per metric kind so we preserve active tails when possible.
	newestByKind := make(map[string]string)
	for _, cand := range candidates {
		newestByKind[cand.kind] = cand.path
	}

	remaining := make([]metricStreamCandidate, 0, len(candidates))
	for _, cand := range candidates {
		if s.totalBytes > effectiveMax && newestByKind[cand.kind] != cand.path {
			if err := s.evictCandidate(cand); err != nil {
				return nil, err
			}
			continue
		}
		remaining = append(remaining, cand)
	}
	return remaining, nil
}

func (s *metricStreamCompactionState) compactRemainingProportionally(
	remaining []metricStreamCandidate,
	remainingMetricBytes int64,
	availableForMetrics int64,
) error {
	for i := range remaining {
		cand := &remaining[i]
		if cand.size <= 0 {
			continue
		}
		target := (cand.size * availableForMetrics) / remainingMetricBytes
		if cand.size <= target {
			continue
		}
		if err := s.compactCandidateToTarget(cand, target, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *metricStreamCompactionState) compactResidualLargestFirst(
	remaining []metricStreamCandidate,
	effectiveMax int64,
) error {
	sort.Slice(remaining, func(i, j int) bool {
		if remaining[i].size != remaining[j].size {
			return remaining[i].size > remaining[j].size
		}
		if !remaining[i].modTime.Equal(remaining[j].modTime) {
			return remaining[i].modTime.Before(remaining[j].modTime)
		}
		return remaining[i].path < remaining[j].path
	})
	for i := range remaining {
		if s.totalBytes <= effectiveMax {
			break
		}
		cand := &remaining[i]
		if cand.size <= 0 {
			continue
		}
		excess := s.totalBytes - effectiveMax
		target := cand.size - excess
		if target < 0 {
			target = 0
		}
		if err := s.compactCandidateToTarget(cand, target, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *metricStreamCompactionState) enforceDirectoryBudget(
	candidates []metricStreamCandidate,
	maxBytes int64,
) error {
	effectiveMax := effectiveMetricStreamBudgetBytes(s.totalBytes, maxBytes)
	if effectiveMax <= 0 || s.totalBytes <= effectiveMax {
		return nil
	}

	remaining, err := s.evictOlderSegments(candidates, effectiveMax)
	if err != nil {
		return err
	}
	if s.totalBytes <= effectiveMax || len(remaining) == 0 {
		return nil
	}

	var remainingMetricBytes int64
	for _, cand := range remaining {
		remainingMetricBytes += cand.size
	}
	protectedBytes := s.totalBytes - remainingMetricBytes
	availableForMetrics := effectiveMax - protectedBytes

	if availableForMetrics <= 0 {
		// Protected streams alone meet or exceed the effective budget; evict
		// remaining metric segments while strictly leaving protected streams untouched.
		for _, cand := range remaining {
			if evictErr := s.evictCandidate(cand); evictErr != nil {
				return evictErr
			}
		}
		return nil
	}

	if err := s.compactRemainingProportionally(remaining, remainingMetricBytes, availableForMetrics); err != nil {
		return err
	}
	if s.totalBytes > effectiveMax {
		return s.compactResidualLargestFirst(remaining, effectiveMax)
	}
	return nil
}

// CompactMetricStreamsToBudget enforces size budgets on high-frequency metric JSONL streams
// under streamsDir (typically .zqk/streams) via deterministic, atomic rolling eviction and
// tail compaction, while strictly preserving audit_event, change_journal_entry, and all
// other protected hash-chained streams. Directory-level eviction engages at a soft watermark
// (85% of maxBytes) and reclaims toward a headroom target (75% of maxBytes) so growth between
// steward sweeps cannot immediately re-breach the hard ceiling.
func CompactMetricStreamsToBudget(streamsDir string, maxBytes int64, maxFileBytes int64, dryRun bool) (*StreamCompactionResult, error) {
	return compactMetricStreams(streamsDir, maxBytes, maxFileBytes, dryRun, nil)
}

func compactMetricStreams(
	streamsDir string,
	maxBytes int64,
	maxFileBytes int64,
	dryRun bool,
	skipPaths map[string]bool,
) (*StreamCompactionResult, error) {
	res := &StreamCompactionResult{}
	if strings.TrimSpace(streamsDir) == "" {
		return res, nil
	}
	if _, err := fileutil.Stat(streamsDir); err != nil {
		if fileutil.IsNotExist(err) {
			return res, nil
		}
		return res, errfmt.Newf("stat streams directory %s", streamsDir).Wrap(err)
	}

	candidates, totalBytes, err := collectMetricStreamCandidates(streamsDir, skipPaths)
	if err != nil {
		return res, err
	}

	res.BytesBefore = totalBytes
	res.BytesAfter = totalBytes
	if len(candidates) == 0 {
		return res, nil
	}

	// Sort deterministically: oldest first, tie-broken by path ascending.
	sortMetricStreamCandidatesOldestFirst(candidates)

	state := &metricStreamCompactionState{
		res:          res,
		totalBytes:   totalBytes,
		compactedSet: make(map[string]bool),
		dryRun:       dryRun,
	}

	// Phase 1: Enforce per-segment byte cap on compactable metric streams.
	if err := state.enforcePerFileCap(candidates, maxFileBytes); err != nil {
		return res, err
	}

	// Phase 2: When total .zqk/streams footprint exceeds the soft watermark (or hard
	// MaxBytes), evict older rotated metric segments first, then compact remaining
	// active metric segments toward the headroom target — never mutating protected
	// audit/journal hash-chain streams.
	if err := state.enforceDirectoryBudget(candidates, maxBytes); err != nil {
		return res, err
	}

	if state.totalBytes < 0 {
		state.totalBytes = 0
	}
	res.BytesAfter = state.totalBytes
	return res, nil
}

// compactJSONLFileToTailBudget atomically rewrites path to keep the newest contiguous
// suffix of complete, valid JSONL lines fitting within targetBytes.
// When removeIfEmpty is true and no complete line fits within targetBytes, the file is removed.
func compactJSONLFileToTailBudget(
	path string,
	targetBytes int64,
	perm fileutil.FileMode,
	dryRun bool,
	removeIfEmpty bool,
) (freed int64, removed bool, err error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, errfmt.Newf("read metric stream %s", path).Wrap(err)
	}
	origSize := int64(len(data))
	if targetBytes > 0 && origSize <= targetBytes {
		return 0, false, nil
	}

	kept := selectNewestValidJSONLLines(data, targetBytes)
	if len(kept) == 0 && removeIfEmpty {
		if !dryRun {
			if rmErr := fileutil.Remove(path); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				return 0, false, errfmt.Newf("remove empty metric stream %s", path).Wrap(rmErr)
			}
			unlinkStreamChainTipSidecar(path)
		}
		return origSize, true, nil
	}

	if len(kept) == 0 {
		// In per-file cap mode (removeIfEmpty == false), avoid emptying a file if even
		// a single valid record exceeds targetBytes.
		return 0, false, nil
	}

	freed = origSize - int64(len(kept))
	if freed <= 0 {
		return 0, false, nil
	}
	if !dryRun {
		if perm == 0 {
			perm = paths.FilePerm600
		}
		if writeErr := fileutil.WriteFileAtomic(path, kept, perm); writeErr != nil {
			return 0, false, errfmt.Newf("atomic compact metric stream %s", path).Wrap(writeErr)
		}
	}
	return freed, false, nil
}

// selectNewestValidJSONLLines returns the newest contiguous suffix of valid JSON lines
// (each terminated by '\n') whose combined byte length is <= targetBytes.
func selectNewestValidJSONLLines(data []byte, targetBytes int64) []byte {
	if targetBytes <= 0 || len(data) == 0 {
		return nil
	}
	rawLines := bytes.Split(data, []byte("\n"))
	keptRev := make([][]byte, 0, len(rawLines))
	var used int64

	for i := len(rawLines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(rawLines[i])
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			continue
		}
		lineCost := int64(len(line)) + 1 // line + trailing '\n'
		if used+lineCost > targetBytes {
			break
		}
		keptRev = append(keptRev, line)
		used += lineCost
	}

	if len(keptRev) == 0 {
		return nil
	}

	var out bytes.Buffer
	out.Grow(int(used))
	for i := len(keptRev) - 1; i >= 0; i-- {
		out.Write(keptRev[i])
		out.WriteByte('\n')
	}
	return out.Bytes()
}
