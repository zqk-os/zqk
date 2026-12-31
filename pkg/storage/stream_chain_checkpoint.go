package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	auditEventJournalBreakAck    = "journal_chain_break_acknowledged"
	auditTargetJournalCheckpoint = "JOURNAL-CHAIN-CHECKPOINT"
	auditSeverityHigh            = "high"
)

// StreamChainCheckpoint records an operator-audited checkpoint for a stream segment
// containing pre-upgrade chain or tip breaks. Verification waives prev_hash mismatches
// only up to EntryCount when PrefixSHA256, LastHash, and CheckpointHash all match.
type StreamChainCheckpoint struct {
	StreamKind     string `json:"stream_kind"`
	SegmentFile    string `json:"segment_file"`
	EntryCount     int    `json:"entry_count"`
	LastHash       string `json:"last_hash"`
	PrefixSHA256   string `json:"prefix_sha256"`
	AcknowledgedAt string `json:"acknowledged_at"`
	Signer         string `json:"signer"`
	Reason         string `json:"reason"`
	CheckpointHash string `json:"checkpoint_hash"`
}

// StreamChainAcknowledgeOptions configures operator acknowledgement of pre-upgrade journal chain breaks.
type StreamChainAcknowledgeOptions struct {
	ProjectRoot string
	StreamKinds []string
	Signer      string
	Reason      string
}

// StreamChainAcknowledgeResult summarizes an audited journal break acknowledgement run.
type StreamChainAcknowledgeResult struct {
	CheckpointsCreated int                    `json:"checkpoints_created"`
	FilesAcknowledged  []string               `json:"files_acknowledged,omitempty"`
	AuditEventRecorded bool                   `json:"audit_event_recorded"`
	SkippedValidFiles  int                    `json:"skipped_valid_files"`
	RefusedFiles       []StreamChainViolation `json:"refused_files,omitempty"`
}

type pendingStreamCheckpoint struct {
	streamKind  string
	segmentPath string
	checkpoint  StreamChainCheckpoint
}

func writeStreamPrefixLine(h hash.Hash, line string) error {
	if _, err := h.Write([]byte(line)); err != nil {
		return err
	}
	if _, err := h.Write([]byte("\n")); err != nil {
		return err
	}
	return nil
}

// ComputeStreamChainCheckpointHash computes the deterministic SHA-256 digest over cp
// excluding CheckpointHash itself.
func ComputeStreamChainCheckpointHash(cp *StreamChainCheckpoint) (string, error) {
	if cp == nil {
		return "", errfmt.Errorf("checkpoint cannot be nil")
	}
	payload := map[string]any{
		"stream_kind":     cp.StreamKind,
		"segment_file":    cp.SegmentFile,
		"entry_count":     cp.EntryCount,
		"last_hash":       cp.LastHash,
		"prefix_sha256":   cp.PrefixSHA256,
		"acknowledged_at": cp.AcknowledgedAt,
		"signer":          cp.Signer,
		"reason":          cp.Reason,
	}
	return ComputeStreamEntryHash(payload)
}

func loadAndVerifyStreamChainCheckpoint(streamKind, segmentPath string) (*StreamChainCheckpoint, []StreamChainViolation) {
	cpPath, ok := paths.StreamChainCheckpointPathForSegment(segmentPath)
	if !ok {
		return nil, nil
	}
	data, err := fileutil.ReadFile(cpPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     fmt.Sprintf("failed to read stream chain checkpoint: %v", err),
		}}
	}

	var cp StreamChainCheckpoint
	if unmarshalErr := json.Unmarshal(data, &cp); unmarshalErr != nil {
		return nil, []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     fmt.Sprintf("invalid or tampered stream chain checkpoint: %v", unmarshalErr),
		}}
	}

	if cp.StreamKind != streamKind ||
		cp.SegmentFile != filepath.Base(segmentPath) ||
		cp.EntryCount <= 0 ||
		strings.TrimSpace(cp.LastHash) == emptyValue ||
		strings.TrimSpace(cp.PrefixSHA256) == emptyValue ||
		strings.TrimSpace(cp.Signer) == emptyValue ||
		strings.TrimSpace(cp.Reason) == emptyValue ||
		strings.TrimSpace(cp.CheckpointHash) == emptyValue {
		return nil, []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     "invalid or tampered stream chain checkpoint: missing required fields or segment mismatch",
		}}
	}

	expectedHash, hashErr := ComputeStreamChainCheckpointHash(&cp)
	if hashErr != nil || expectedHash != cp.CheckpointHash {
		return nil, []StreamChainViolation{{
			StreamKind: streamKind,
			File:       segmentPath,
			Reason:     "invalid or tampered stream chain checkpoint: checkpoint_hash mismatch",
		}}
	}

	return &cp, nil
}

func isAcknowledgeableStreamViolation(v StreamChainViolation) bool {
	return strings.HasPrefix(v.Reason, "prev_hash mismatch:") ||
		strings.HasPrefix(v.Reason, "entry count mismatch:") ||
		strings.HasPrefix(v.Reason, "chain tip hash mismatch:")
}

func scanStreamSegmentForCheckpoint(segmentPath string) (entryCount int, lastHash, prefixSHA256 string, err error) {
	f, err := fileutil.Open(segmentPath)
	if err != nil {
		return 0, "", "", errfmt.Newf("open stream segment %s", segmentPath).Wrap(err)
	}
	defer closeCloserOrLog(f)

	scanner := newStreamSegmentScanner(f)
	hasher := sha256.New()
	lastHash = StreamChainGenesisHash
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		entryCount++
		if wErr := writeStreamPrefixLine(hasher, line); wErr != nil {
			return 0, "", "", errfmt.Newf("hash stream segment %s", segmentPath).Wrap(wErr)
		}
		var record map[string]any
		if jsonErr := json.Unmarshal([]byte(line), &record); jsonErr == nil {
			if h := strings.TrimSpace(objects.GetString(record, StreamFieldEntryHash)); h != emptyValue {
				lastHash = h
			}
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return 0, "", "", errfmt.Newf("scan stream segment %s", segmentPath).Wrap(scanErr)
	}
	return entryCount, lastHash, hex.EncodeToString(hasher.Sum(nil)), nil
}

func validateAcknowledgeStreamOptions(secCtx *pkgctx.SecurityContext, opts StreamChainAcknowledgeOptions) (projectRoot, signer, reason string, err error) {
	projectRoot = strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == emptyValue {
		return "", "", "", errfmt.Errorf("project root is required")
	}
	reason = strings.TrimSpace(opts.Reason)
	if reason == emptyValue {
		return "", "", "", errfmt.Errorf("reason is required to acknowledge journal chain breaks")
	}
	signer = strings.TrimSpace(opts.Signer)
	if signer == emptyValue && secCtx != nil {
		signer = strings.TrimSpace(secCtx.AccountID)
	}
	if signer == emptyValue {
		return "", "", "", errfmt.Errorf("signer is required to acknowledge journal chain breaks")
	}
	if len(opts.StreamKinds) == 0 {
		return "", "", "", errfmt.Errorf("at least one stream kind is required")
	}
	return projectRoot, signer, reason, nil
}

func buildPendingCheckpointForSegment(kind, segPath, nowStr, signer, reason string, result *StreamChainAcknowledgeResult) (*pendingStreamCheckpoint, error) {
	_, violations, vErr := VerifyStreamFileChain(kind, segPath)
	if vErr != nil {
		result.RefusedFiles = append(result.RefusedFiles, StreamChainViolation{
			StreamKind: kind,
			File:       segPath,
			Reason:     vErr.Error(),
		})
		return nil, nil //nolint:nilerr // recorded in result.RefusedFiles for aggregated refusal reporting
	}
	if len(violations) == 0 {
		result.SkippedValidFiles++
		return nil, nil
	}

	var nonAckViolations []StreamChainViolation
	for _, v := range violations {
		if !isAcknowledgeableStreamViolation(v) {
			nonAckViolations = append(nonAckViolations, v)
		}
	}
	if len(nonAckViolations) > 0 {
		result.RefusedFiles = append(result.RefusedFiles, nonAckViolations...)
		return nil, nil
	}

	entryCount, lastHash, prefixSHA256, scanErr := scanStreamSegmentForCheckpoint(segPath)
	if scanErr != nil {
		return nil, scanErr
	}
	if entryCount == 0 {
		return nil, nil
	}

	cp := StreamChainCheckpoint{
		StreamKind:     kind,
		SegmentFile:    filepath.Base(segPath),
		EntryCount:     entryCount,
		LastHash:       lastHash,
		PrefixSHA256:   prefixSHA256,
		AcknowledgedAt: nowStr,
		Signer:         signer,
		Reason:         reason,
	}
	cpHash, hashErr := ComputeStreamChainCheckpointHash(&cp)
	if hashErr != nil {
		return nil, errfmt.Newf("compute checkpoint hash for %s", segPath).Wrap(hashErr)
	}
	cp.CheckpointHash = cpHash
	return &pendingStreamCheckpoint{
		streamKind:  kind,
		segmentPath: segPath,
		checkpoint:  cp,
	}, nil
}

func collectPendingStreamCheckpoints(projectRoot string, streamKinds []string, signer, reason string, result *StreamChainAcknowledgeResult) ([]pendingStreamCheckpoint, error) {
	var pending []pendingStreamCheckpoint
	nowStr := time.Now().UTC().Format(time.RFC3339)

	for _, kind := range streamKinds {
		streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
		dirEntries, readErr := fileutil.ReadDir(streamDir)
		if readErr != nil {
			continue
		}
		var segFiles []string
		for _, de := range dirEntries {
			if !de.IsDir() && strings.HasSuffix(de.Name(), ".json") {
				segFiles = append(segFiles, filepath.Join(streamDir, de.Name()))
			}
		}
		sort.Strings(segFiles)

		for _, segPath := range segFiles {
			item, err := buildPendingCheckpointForSegment(kind, segPath, nowStr, signer, reason, result)
			if err != nil {
				return nil, err
			}
			if item != nil {
				pending = append(pending, *item)
			}
		}
	}
	return pending, nil
}

func writeStreamChainCheckpoints(pending []pendingStreamCheckpoint, result *StreamChainAcknowledgeResult) error {
	for _, item := range pending {
		mu := streamMutexForKind(item.streamKind)
		mu.Lock()
		err := writeSingleStreamCheckpointLocked(item)
		mu.Unlock()
		if err != nil {
			return err
		}
		result.CheckpointsCreated++
		result.FilesAcknowledged = append(result.FilesAcknowledged, item.segmentPath)
	}
	return nil
}

func writeSingleStreamCheckpointLocked(item pendingStreamCheckpoint) error {
	cpPath, ok := paths.StreamChainCheckpointPathForSegment(item.segmentPath)
	if !ok {
		return errfmt.Errorf("invalid canonical stream segment path %s", item.segmentPath)
	}
	if mkErr := fileutil.EnsureDir(filepath.Dir(cpPath)); mkErr != nil {
		return errfmt.Newf("create checkpoint directory for %s", cpPath).Wrap(mkErr)
	}
	data, marshalErr := json.MarshalIndent(item.checkpoint, "", "  ")
	if marshalErr != nil {
		return errfmt.Newf("marshal checkpoint for %s", item.segmentPath).Wrap(marshalErr)
	}
	if writeErr := writeStreamSidecarAtomic(cpPath, data); writeErr != nil {
		return errfmt.Newf("write checkpoint %s", cpPath).Wrap(writeErr)
	}
	commitStreamChainTip(item.segmentPath, streamChainTip{
		Count:    item.checkpoint.EntryCount,
		LastHash: item.checkpoint.LastHash,
	})
	return nil
}

// AcknowledgeStreamChainBreaks creates signed, audited checkpoints for stream segments that
// have pre-upgrade prev_hash or tip mismatches while refusing tampered entry_hash or malformed records.
func AcknowledgeStreamChainBreaks(ctx context.Context, secCtx *pkgctx.SecurityContext, opts StreamChainAcknowledgeOptions) (*StreamChainAcknowledgeResult, error) {
	projectRoot, signer, reason, err := validateAcknowledgeStreamOptions(secCtx, opts)
	if err != nil {
		return nil, err
	}

	result := &StreamChainAcknowledgeResult{}
	pending, err := collectPendingStreamCheckpoints(projectRoot, opts.StreamKinds, signer, reason, result)
	if err != nil {
		return nil, err
	}
	if len(result.RefusedFiles) > 0 {
		return result, errfmt.Errorf("refused to acknowledge %d violation(s) with tampered or malformed entries", len(result.RefusedFiles))
	}
	if len(pending) == 0 {
		return result, nil
	}
	if err := writeStreamChainCheckpoints(pending, result); err != nil {
		return result, err
	}

	auditErr := CreateAuditEventWithBuilder(ctx, projectRoot, secCtx, nil, &AuditEventOptions{
		EventType:  auditEventJournalBreakAck,
		Operation:  fmt.Sprintf("Acknowledged %d journal chain break(s) with audited checkpoint(s)", result.CheckpointsCreated),
		Severity:   auditSeverityHigh,
		TargetKind: "system",
		TargetID:   auditTargetJournalCheckpoint,
		Reason:     reason,
		CreatedBy:  signer,
		Metadata: map[string]any{
			"checkpoints_created": result.CheckpointsCreated,
			"files_acknowledged":  result.FilesAcknowledged,
			"signer":              signer,
		},
	})
	if auditErr != nil {
		return result, errfmt.Newf("record fail-closed audit event for journal checkpoint").Wrap(auditErr)
	}
	result.AuditEventRecorded = true
	return result, nil
}
