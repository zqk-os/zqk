package storage

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// StreamChainGenesisHash is the deterministic prev_hash for the first entry in a stream segment chain.
	StreamChainGenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

	// StreamFieldEntryHash is the JSON key storing the SHA-256 hash of a stream record.
	StreamFieldEntryHash = "entry_hash"
	// StreamFieldPrevHash is the JSON key storing the previous record's entry_hash.
	StreamFieldPrevHash = "prev_hash"
	// StreamFieldSigner is the JSON key storing the actor/account that produced the record.
	StreamFieldSigner = "signer"

	streamChainScanInitialBufSize = 64 * 1024
)

func newStreamSegmentScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, streamChainScanInitialBufSize), MaxStreamScanBufferSize)
	return scanner
}

type streamChainTip struct {
	Count    int    `json:"count"`
	LastHash string `json:"last_hash"`
}

// StreamChainViolation describes a single integrity failure discovered during chain verification.
type StreamChainViolation struct {
	StreamKind string `json:"stream_kind"`
	File       string `json:"file"`
	Line       int    `json:"line,omitempty"`
	EntryID    string `json:"entry_id,omitempty"`
	Reason     string `json:"reason"`
}

// StreamChainVerificationResult summarizes cryptographic chain verification across stream segments.
type StreamChainVerificationResult struct {
	Valid           bool                   `json:"valid"`
	FilesChecked    int                    `json:"files_checked"`
	EntriesVerified int                    `json:"entries_verified"`
	Violations      []StreamChainViolation `json:"violations,omitempty"`
}

var (
	streamChainCacheMu sync.Mutex
	streamChainCache   = make(map[string]streamChainTip)
)

// streamChainTipPath returns the sidecar tip file path stored outside the stream segment directory
// (under .zqk/state/stream_chain_tips/<kind>/<file>.tip) so stream directories contain only segment files.
func streamChainTipPath(segmentPath string) string {
	if tipPath, ok := paths.StreamChainTipPathForSegment(segmentPath); ok {
		return tipPath
	}
	clean := filepath.Clean(segmentPath)
	kindDir := filepath.Dir(clean)
	return filepath.Join(filepath.Dir(kindDir), "."+paths.StreamChainTipsSubdir, filepath.Base(kindDir), filepath.Base(clean)+paths.StreamChainTipSuffix)
}

// ComputeStreamEntryHash computes a deterministic SHA-256 hex digest over the canonical JSON
// encoding of record excluding entry_hash itself.
func ComputeStreamEntryHash(record map[string]any) (string, error) {
	canonical := make(map[string]any, len(record))
	for k, v := range record {
		if k == StreamFieldEntryHash {
			continue
		}
		canonical[k] = v
	}
	payload, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func resolveStreamSigner(record map[string]any) string {
	for _, key := range []string{StreamFieldSigner, "created_by", "actor"} {
		if s := strings.TrimSpace(objects.GetString(record, key)); s != emptyValue {
			return s
		}
	}
	return pkgctx.SystemAccountID
}

func loadStreamChainTipLocked(segmentPath string) streamChainTip {
	streamChainCacheMu.Lock()
	cached, ok := streamChainCache[segmentPath]
	streamChainCacheMu.Unlock()
	if ok && cached.LastHash != emptyValue {
		return cached
	}

	// Prefer persisted tip file if present.
	if data, err := fileutil.ReadFile(streamChainTipPath(segmentPath)); err == nil {
		var tip streamChainTip
		if json.Unmarshal(data, &tip) == nil && tip.LastHash != emptyValue {
			return tip
		}
	}

	// Otherwise scan existing segment file if present to recover last entry_hash and count.
	f, err := fileutil.Open(segmentPath)
	if err != nil {
		return streamChainTip{Count: 0, LastHash: StreamChainGenesisHash}
	}
	defer closeCloserOrLog(f)

	scanner := newStreamSegmentScanner(f)
	count := 0
	lastHash := StreamChainGenesisHash
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		count++
		var raw map[string]any
		if json.Unmarshal([]byte(line), &raw) == nil {
			if h := strings.TrimSpace(objects.GetString(raw, StreamFieldEntryHash)); h != emptyValue {
				lastHash = h
			}
		}
	}
	return streamChainTip{Count: count, LastHash: lastHash}
}

// attachStreamChainFields stamps signer, prev_hash, and deterministic SHA-256 entry_hash onto record.
// Caller must hold streamMutexForKind(kind).
func attachStreamChainFields(segmentPath string, record map[string]any) (streamChainTip, error) {
	prev := loadStreamChainTipLocked(segmentPath)
	if prev.LastHash == emptyValue {
		prev.LastHash = StreamChainGenesisHash
	}

	record[StreamFieldSigner] = resolveStreamSigner(record)
	record[StreamFieldPrevHash] = prev.LastHash

	entryHash, err := ComputeStreamEntryHash(record)
	if err != nil {
		return streamChainTip{}, errfmt.Newf("stream: compute entry hash").Wrap(err)
	}
	record[StreamFieldEntryHash] = entryHash

	return streamChainTip{
		Count:    prev.Count + 1,
		LastHash: entryHash,
	}, nil
}

// commitStreamChainTip updates the in-memory and on-disk tip after a record is appended.
// Caller must hold streamMutexForKind(kind).
// The .tip sidecar is a rebuildable cache (loadStreamChainTipLocked falls back to scanning
// the durable segment file on miss/staleness), so we write via atomic temp+rename without
// per-record F_FULLFSYNC to avoid stalling bulk stream appends on macOS APFS.
func commitStreamChainTip(segmentPath string, tip streamChainTip) {
	streamChainCacheMu.Lock()
	streamChainCache[segmentPath] = tip
	streamChainCacheMu.Unlock()

	if data, err := json.Marshal(tip); err == nil {
		tipPath := streamChainTipPath(segmentPath)
		if mkErr := fileutil.EnsureDir(filepath.Dir(tipPath)); mkErr == nil {
			if writeErr := writeStreamSidecarAtomic(tipPath, data); writeErr != nil {
				logging.LogSwallowedError(writeErr)
			}
		}
	}
}

func writeStreamChainTipAtomic(tipPath string, data []byte) error {
	return writeStreamSidecarAtomic(tipPath, data)
}

func writeStreamSidecarAtomic(sidecarPath string, data []byte) error {
	dir := filepath.Dir(sidecarPath)
	tmp, err := fileutil.CreateTemp(dir, "."+filepath.Base(sidecarPath)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	closed := false
	renamed := false
	defer func() {
		if !closed {
			logging.LogSwallowedError(tmp.Close())
		}
		if !renamed {
			if rmErr := fileutil.RemoveFile(tmpPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				logging.LogSwallowedError(rmErr)
			}
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(paths.FilePerm600); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if err := fileutil.Rename(tmpPath, sidecarPath); err != nil {
		return err
	}
	renamed = true
	return nil
}

// removeStreamChainTip evicts the cached chain tip and best-effort unlinks the
// persisted .tip and .checkpoint.json sidecars for a removed stream segment.
func removeStreamChainTip(segmentPath string) {
	if strings.TrimSpace(segmentPath) == emptyValue {
		return
	}
	clean := filepath.Clean(segmentPath)
	streamChainCacheMu.Lock()
	delete(streamChainCache, segmentPath)
	delete(streamChainCache, clean)
	streamChainCacheMu.Unlock()

	tipPath := streamChainTipPath(clean)
	if rmErr := fileutil.RemoveFile(tipPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}
	if cpPath, ok := paths.StreamChainCheckpointPathForSegment(clean); ok {
		if rmErr := fileutil.RemoveFile(cpPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
	}
}

func verifyStreamChainRecord(streamKind, segmentPath string, lineNum int, line, expectedPrev string, allowGenesisBoundary, waivePrevHashMismatch bool) (string, []StreamChainViolation, bool) {
	var record map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(line)))
	dec.UseNumber()
	if decErr := dec.Decode(&record); decErr != nil {
		return "", []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Line:       lineNum,
			Reason:     fmt.Sprintf("malformed JSON record: %v", decErr),
		}}, false
	}

	entryID := objects.GetString(record, "id")
	entryHash := objects.GetString(record, StreamFieldEntryHash)
	prevHash := objects.GetString(record, StreamFieldPrevHash)

	if strings.TrimSpace(entryHash) == emptyValue {
		return "", []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Line:       lineNum,
			EntryID:    entryID,
			Reason:     "missing entry_hash",
		}}, false
	}

	var violations []StreamChainViolation
	if prevHash != expectedPrev {
		// GH #3675 compatibility: daily files consolidated before re-chaining kept each
		// source PID segment's genesis prev_hash. Accept that boundary when the record's
		// own entry_hash is still valid. Verify never rewrites the file.
		genesisBoundary := allowGenesisBoundary && prevHash == StreamChainGenesisHash
		if !genesisBoundary && !waivePrevHashMismatch {
			violations = append(violations, StreamChainViolation{
				StreamKind: streamKind,
				File:       segmentPath,
				Line:       lineNum,
				EntryID:    entryID,
				Reason:     fmt.Sprintf("prev_hash mismatch: got %q, expected %q (entry removed or reordered)", prevHash, expectedPrev),
			})
		}
	}

	computed, hashErr := ComputeStreamEntryHash(record)
	if hashErr != nil {
		violations = append(violations, StreamChainViolation{
			StreamKind: streamKind,
			File:       segmentPath,
			Line:       lineNum,
			EntryID:    entryID,
			Reason:     fmt.Sprintf("failed to compute entry_hash: %v", hashErr),
		})
	} else if computed != entryHash {
		violations = append(violations, StreamChainViolation{
			StreamKind: streamKind,
			File:       segmentPath,
			Line:       lineNum,
			EntryID:    entryID,
			Reason:     fmt.Sprintf("entry_hash mismatch: stored %q, computed %q (entry tampered)", entryHash, computed),
		})
	}

	return entryHash, violations, true
}

func verifyStreamChainTip(streamKind, segmentPath string, entries int, lastHash string, hashesByCount []string) []StreamChainViolation {
	tipData, tipErr := fileutil.ReadFile(streamChainTipPath(segmentPath))
	if tipErr != nil {
		return nil
	}
	var tip streamChainTip
	if unmarshalErr := json.Unmarshal(tipData, &tip); unmarshalErr != nil {
		return []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     fmt.Sprintf("corrupted chain tip metadata: %v", unmarshalErr),
		}}
	}

	var violations []StreamChainViolation
	switch {
	case entries < tip.Count:
		violations = append(violations, StreamChainViolation{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     fmt.Sprintf("entry count mismatch: segment has %d entries, chain tip expects %d (entry removed or truncated)", entries, tip.Count),
		})
		if tip.LastHash != emptyValue && tip.LastHash != lastHash {
			violations = append(violations, StreamChainViolation{
				StreamKind: streamKind,
				File:       segmentPath,
				Reason:     fmt.Sprintf("chain tip hash mismatch: segment ends at %q, tip expects %q", lastHash, tip.LastHash),
			})
		}
	case entries == tip.Count:
		if tip.LastHash != emptyValue && tip.LastHash != lastHash {
			violations = append(violations, StreamChainViolation{
				StreamKind: streamKind,
				File:       segmentPath,
				Reason:     fmt.Sprintf("chain tip hash mismatch: segment ends at %q, tip expects %q", lastHash, tip.LastHash),
			})
		}
	case entries > tip.Count:
		// A process exiting between segment append and .tip commit can leave the sidecar
		// lagging behind an unbroken forward chain extension. Verify the segment matches
		// the persisted tip exactly at tip.Count so rewrites/splices still fail closed.
		if tip.Count > 0 && tip.LastHash != emptyValue {
			if tip.Count > len(hashesByCount) || hashesByCount[tip.Count-1] != tip.LastHash {
				gotAtTip := emptyValue
				if tip.Count <= len(hashesByCount) {
					gotAtTip = hashesByCount[tip.Count-1]
				}
				violations = append(violations, StreamChainViolation{
					StreamKind: streamKind,
					File:       segmentPath,
					Reason:     fmt.Sprintf("chain tip hash mismatch: segment at entry %d is %q, tip expects %q", tip.Count, gotAtTip, tip.LastHash),
				})
			}
		}
	}
	return violations
}

// VerifyStreamFileChain verifies the cryptographic hash chain of a single stream segment file.
func VerifyStreamFileChain(streamKind, segmentPath string) (entries int, violations []StreamChainViolation, err error) {
	f, err := fileutil.Open(segmentPath)
	if err != nil {
		return 0, nil, errfmt.Newf("open stream segment %s", segmentPath).Wrap(err)
	}
	defer closeCloserOrLog(f)

	cp, cpViolations := loadAndVerifyStreamChainCheckpoint(streamKind, segmentPath)
	violations = append(violations, cpViolations...)

	scanner := newStreamSegmentScanner(f)
	expectedPrev := StreamChainGenesisHash
	lastHash := StreamChainGenesisHash
	var hashesByCount []string
	var prefixHasher hash.Hash
	if cp != nil {
		prefixHasher = sha256.New()
	}
	lineNum := 0
	allowGenesisBoundary := isConsolidatedDailyStreamFile(segmentPath)

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		entries++
		waivePrev := cp != nil && entries <= cp.EntryCount
		if waivePrev && prefixHasher != nil {
			if wErr := writeStreamPrefixLine(prefixHasher, line); wErr != nil {
				return entries, violations, errfmt.Newf("hash stream segment %s", segmentPath).Wrap(wErr)
			}
		}
		entryHash, recViolations, ok := verifyStreamChainRecord(streamKind, segmentPath, lineNum, line, expectedPrev, allowGenesisBoundary, waivePrev)
		violations = append(violations, recViolations...)
		if !ok {
			continue
		}
		expectedPrev = entryHash
		lastHash = entryHash
		hashesByCount = append(hashesByCount, entryHash)
		if cp != nil && entries == cp.EntryCount {
			gotPrefix := hex.EncodeToString(prefixHasher.Sum(nil))
			if gotPrefix != cp.PrefixSHA256 {
				violations = append(violations, StreamChainViolation{
					StreamKind: streamKind,
					File:       segmentPath,
					Line:       lineNum,
					Reason:     fmt.Sprintf("checkpoint prefix_sha256 mismatch: entries 1..%d were modified after acknowledgement", cp.EntryCount),
				})
			}
			if lastHash != cp.LastHash {
				violations = append(violations, StreamChainViolation{
					StreamKind: streamKind,
					File:       segmentPath,
					Line:       lineNum,
					Reason:     fmt.Sprintf("checkpoint last_hash mismatch: entry %d is %q, checkpoint expects %q", cp.EntryCount, lastHash, cp.LastHash),
				})
			}
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return entries, violations, errfmt.Newf("scan stream segment %s", segmentPath).Wrap(scanErr)
	}
	if cp != nil && entries < cp.EntryCount {
		violations = append(violations, StreamChainViolation{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     fmt.Sprintf("checkpoint entry count mismatch: segment has %d entries, checkpoint requires at least %d (entry removed or truncated)", entries, cp.EntryCount),
		})
	}

	violations = append(violations, verifyStreamChainTip(streamKind, segmentPath, entries, lastHash, hashesByCount)...)
	return entries, violations, nil
}

// VerifyStreamChains verifies cryptographic hash chains across all segment files for streamKinds.
func VerifyStreamChains(projectRoot string, streamKinds ...string) (*StreamChainVerificationResult, error) {
	result := &StreamChainVerificationResult{Valid: true}
	if projectRoot == emptyValue {
		return result, nil
	}

	for _, kind := range streamKinds {
		streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
		dirEntries, err := fileutil.ReadDir(streamDir)
		if err != nil {
			continue
		}
		var segFiles []string
		for _, de := range dirEntries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if strings.HasSuffix(name, ".json") {
				segFiles = append(segFiles, filepath.Join(streamDir, name))
			}
		}
		sort.Strings(segFiles)
		for _, segPath := range segFiles {
			result.FilesChecked++
			count, violations, vErr := VerifyStreamFileChain(kind, segPath)
			if vErr != nil {
				result.Valid = false
				result.Violations = append(result.Violations, StreamChainViolation{
					StreamKind: kind,
					File:       segPath,
					Reason:     vErr.Error(),
				})
				continue
			}
			result.EntriesVerified += count
			if len(violations) > 0 {
				result.Valid = false
				result.Violations = append(result.Violations, violations...)
			}
		}
	}

	return result, nil
}

// isConsolidatedDailyStreamFile reports whether path is a unified daily segment
// (YYYY-MM-DD_stream.json), not a per-process PID shard.
func isConsolidatedDailyStreamFile(segmentPath string) bool {
	base := filepath.Base(segmentPath)
	if strings.Contains(base, "_pid") {
		return false
	}
	return strings.HasSuffix(base, streamFileSuffix)
}
