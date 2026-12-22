package rollback

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	metadataKeyReason = "reason"
	metadataKeySHA256 = "sha256"
	sha256Prefix      = "sha256:"

	errPointIDRequired       = "point id is required"
	errInvalidPointIDFmt     = "invalid point id %q: must not contain path separators or traversal segments"
	errPointNil              = "rollback point is nil"
	errPointNotFoundFmt      = "rollback point not found: %s"
	errPointNotFoundCorrupt  = "rollback point not found: %s (store contains %d corrupt line(s))"
	errInvalidSnapshotFmt    = "rollback point %s failed integrity validation: %s"
	errScanRollbackStoreFmt  = "scan rollback store: %w"
	errMarshalCanonicalFmt   = "marshal canonical rollback point: %w"
	errCorruptSnapshotJSON   = "corrupt snapshot JSON: %v"
	errMissingPointID        = "missing rollback point id"
	errMissingTimestamp      = "missing or zero timestamp"
	errMissingScopeType      = "missing scope_type"
	errMissingScopeID        = "missing scope_id"
	errObjectMissingID       = "object_states[%d]: missing id"
	errObjectMissingKind     = "object_states[%d]: missing kind"
	errObjectNilState        = "object_states[%d]: nil state"
	errDigestMismatchFmt     = "sha256 digest mismatch: expected %s, computed %s"
	errInvalidDigestMetadata = "metadata.sha256 must be a non-empty string when present"
)

// InspectObjectSummary describes an affected object captured in a rollback point.
type InspectObjectSummary struct {
	ID   string `json:"id" yaml:"id"`
	Kind string `json:"kind" yaml:"kind"`
}

// InspectReport is the structured inspection view for a single rollback point.
type InspectReport struct {
	ID          string                 `json:"id" yaml:"id"`
	Timestamp   string                 `json:"timestamp" yaml:"timestamp"`
	ScopeType   string                 `json:"scope_type" yaml:"scope_type"`
	ScopeID     string                 `json:"scope_id" yaml:"scope_id"`
	Reason      string                 `json:"reason" yaml:"reason"`
	ObjectCount int                    `json:"object_count" yaml:"object_count"`
	AffectedIDs []string               `json:"affected_ids" yaml:"affected_ids"`
	Objects     []InspectObjectSummary `json:"objects" yaml:"objects"`
	SHA256      string                 `json:"sha256" yaml:"sha256"`
	Metadata    map[string]any         `json:"metadata,omitempty" yaml:"metadata,omitempty"`
}

// canonicalPoint is used to compute a deterministic SHA-256 digest over a rollback point,
// excluding any self-referential metadata.sha256 field so sealed snapshots can be verified.
type canonicalPoint struct {
	ID           string         `json:"id"`
	Timestamp    time.Time      `json:"ts"`
	ScopeType    string         `json:"scope_type"`
	ScopeID      string         `json:"scope_id"`
	ObjectStates []ObjectState  `json:"object_states"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// ValidatePointID fails closed when a rollback point ID is empty or contains path traversal/separator characters.
func ValidatePointID(pointID string) error {
	trimmed := strings.TrimSpace(pointID)
	if trimmed == emptyValue {
		return errfmt.Errorf(errPointIDRequired)
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") {
		return errfmt.Errorf(errInvalidPointIDFmt, trimmed)
	}
	return nil
}

// ComputePointDigest returns a deterministic hex-encoded SHA-256 digest for a RollbackPoint.
func ComputePointDigest(p *RollbackPoint) (string, error) {
	if p == nil {
		return emptyValue, errfmt.Errorf(errPointNil)
	}
	var cleanMeta map[string]any
	if len(p.Metadata) > 0 {
		cleanMeta = make(map[string]any)
		for k, v := range p.Metadata {
			if k == metadataKeySHA256 {
				continue
			}
			cleanMeta[k] = v
		}
		if len(cleanMeta) == 0 {
			cleanMeta = nil
		}
	}
	cp := canonicalPoint{
		ID:           p.ID,
		Timestamp:    p.Timestamp.UTC(),
		ScopeType:    p.ScopeType,
		ScopeID:      p.ScopeID,
		ObjectStates: p.ObjectStates,
		Metadata:     cleanMeta,
	}
	encoded, err := json.Marshal(cp)
	if err != nil {
		return emptyValue, errfmt.Errorf(errMarshalCanonicalFmt, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func resolvePointReason(p *RollbackPoint) string {
	if p == nil {
		return emptyValue
	}
	if p.Metadata != nil {
		if raw, ok := p.Metadata[metadataKeyReason]; ok {
			if reasonStr, ok := raw.(string); ok {
				trimmed := strings.TrimSpace(reasonStr)
				if trimmed != emptyValue {
					return trimmed
				}
			}
		}
	}
	if p.ScopeType != emptyValue && p.ScopeID != emptyValue {
		return p.ScopeType + ":" + p.ScopeID
	}
	return p.ScopeID
}

func normalizeDigest(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.TrimPrefix(s, sha256Prefix)
}

func validateRollbackPoint(p *RollbackPoint) (string, []string) {
	var errs []string
	if strings.TrimSpace(p.ID) == emptyValue {
		errs = append(errs, errMissingPointID)
	} else if err := ValidatePointID(p.ID); err != nil {
		errs = append(errs, err.Error())
	}
	if p.Timestamp.IsZero() {
		errs = append(errs, errMissingTimestamp)
	}
	if strings.TrimSpace(p.ScopeType) == emptyValue {
		errs = append(errs, errMissingScopeType)
	}
	if strings.TrimSpace(p.ScopeID) == emptyValue {
		errs = append(errs, errMissingScopeID)
	}
	for i, obj := range p.ObjectStates {
		if strings.TrimSpace(obj.ID) == emptyValue {
			errs = append(errs, fmt.Sprintf(errObjectMissingID, i))
		}
		if strings.TrimSpace(obj.Kind) == emptyValue {
			errs = append(errs, fmt.Sprintf(errObjectMissingKind, i))
		}
		if obj.State == nil {
			errs = append(errs, fmt.Sprintf(errObjectNilState, i))
		}
	}
	digest, err := ComputePointDigest(p)
	if err != nil {
		errs = append(errs, err.Error())
		return emptyValue, errs
	}
	if p.Metadata != nil {
		if rawExpected, exists := p.Metadata[metadataKeySHA256]; exists {
			expectedStr, ok := rawExpected.(string)
			if !ok || strings.TrimSpace(expectedStr) == emptyValue {
				errs = append(errs, errInvalidDigestMetadata)
			} else if normalizeDigest(expectedStr) != digest {
				errs = append(errs, fmt.Sprintf(errDigestMismatchFmt, normalizeDigest(expectedStr), digest))
			}
		}
	}
	return digest, errs
}

// scanRollbackWAL streams trimmed non-empty JSONL lines from path, invoking fn(lineNum, line)
// until EOF or fn returns false. Returns fileMissing=true when the WAL file does not exist yet.
func scanRollbackWAL(path string, fn func(lineNum int, line []byte) bool) (bool, error) {
	f, openErr := fileutil.Open(path)
	if openErr != nil {
		if fileutil.IsNotExist(openErr) {
			return true, nil
		}
		return false, openErr
	}
	defer f.Close() //nolint:gosec // G104: best-effort close of read-only rollback WAL file in defer

	sc := bufio.NewScanner(f)
	buf := make([]byte, 0, scannerInitialBufSize)
	sc.Buffer(buf, maxRollbackLineSize)
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !fn(lineNum, line) {
			break
		}
	}
	if scanErr := sc.Err(); scanErr != nil {
		return false, errfmt.Errorf(errScanRollbackStoreFmt, scanErr)
	}
	return false, nil
}

// Inspect returns a detailed inspection report for a single rollback point in the store.
// Fails closed on invalid/traversal IDs, unreadable store, missing point, or corrupt/invalid snapshot payload.
func (s *Store) Inspect(pointID string) (*InspectReport, error) {
	if err := ValidatePointID(pointID); err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(pointID)

	var found *RollbackPoint
	var corruptLines int
	err := concurrency.RunInRLockWithLogger(s.lockMutex(), LockNameRollbackStoreInspect, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		_, scanErr := scanRollbackWAL(s.path, func(_ int, line []byte) bool {
			var p RollbackPoint
			if unmarshalErr := json.Unmarshal(line, &p); unmarshalErr != nil {
				corruptLines++
				return true
			}
			if p.ID == targetID {
				pCopy := p
				found = &pCopy
				return false
			}
			return true
		})
		return scanErr
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		if corruptLines > 0 {
			return nil, errfmt.Errorf(errPointNotFoundCorrupt, targetID, corruptLines)
		}
		return nil, errfmt.Errorf(errPointNotFoundFmt, targetID)
	}

	digest, valErrs := validateRollbackPoint(found)
	if len(valErrs) > 0 {
		return nil, errfmt.Errorf(errInvalidSnapshotFmt, found.ID, strings.Join(valErrs, "; "))
	}

	affectedIDs := make([]string, 0, len(found.ObjectStates))
	objs := make([]InspectObjectSummary, 0, len(found.ObjectStates))
	for _, st := range found.ObjectStates {
		affectedIDs = append(affectedIDs, st.ID)
		objs = append(objs, InspectObjectSummary{
			ID:   st.ID,
			Kind: st.Kind,
		})
	}

	return &InspectReport{
		ID:          found.ID,
		Timestamp:   found.Timestamp.UTC().Format(time.RFC3339Nano),
		ScopeType:   found.ScopeType,
		ScopeID:     found.ScopeID,
		Reason:      resolvePointReason(found),
		ObjectCount: len(found.ObjectStates),
		AffectedIDs: affectedIDs,
		Objects:     objs,
		SHA256:      digest,
		Metadata:    found.Metadata,
	}, nil
}

// Inspect returns a structured inspection report for the specified rollback point in projectRoot.
func Inspect(projectRoot, pointID string) (*InspectReport, error) {
	if err := ValidatePointID(pointID); err != nil {
		return nil, err
	}
	store, err := NewStore(projectRoot)
	if err != nil {
		return nil, err
	}
	return store.Inspect(pointID)
}

// PointVerificationResult is the per-point audit outcome returned by Verify.
type PointVerificationResult struct {
	ID          string   `json:"id,omitempty" yaml:"id,omitempty"`
	Line        int      `json:"line" yaml:"line"`
	Timestamp   string   `json:"timestamp,omitempty" yaml:"timestamp,omitempty"`
	ScopeType   string   `json:"scope_type,omitempty" yaml:"scope_type,omitempty"`
	ScopeID     string   `json:"scope_id,omitempty" yaml:"scope_id,omitempty"`
	ObjectCount int      `json:"object_count" yaml:"object_count"`
	SHA256      string   `json:"sha256,omitempty" yaml:"sha256,omitempty"`
	Valid       bool     `json:"valid" yaml:"valid"`
	Errors      []string `json:"errors,omitempty" yaml:"errors,omitempty"`
}

// VerifyReport is the structured integrity audit report returned by Verify.
type VerifyReport struct {
	Valid         bool                      `json:"valid" yaml:"valid"`
	TargetPointID string                    `json:"target_point_id,omitempty" yaml:"target_point_id,omitempty"`
	TotalPoints   int                       `json:"total_points" yaml:"total_points"`
	ValidPoints   int                       `json:"valid_points" yaml:"valid_points"`
	InvalidPoints int                       `json:"invalid_points" yaml:"invalid_points"`
	CorruptLines  int                       `json:"corrupt_lines" yaml:"corrupt_lines"`
	Results       []PointVerificationResult `json:"results" yaml:"results"`
}

// Verify audits a single rollback point (when pointID is non-empty) or all stored rollback points
// for readability, JSON validity, required schema fields, and SHA-256 digest integrity.
func (s *Store) Verify(pointID string) (*VerifyReport, error) {
	targetID := strings.TrimSpace(pointID)
	if targetID != emptyValue {
		if err := ValidatePointID(targetID); err != nil {
			return nil, err
		}
	}

	results := make([]PointVerificationResult, 0)
	var totalPoints, validPoints, invalidPoints, corruptLines int
	fileMissing := false

	err := concurrency.RunInRLockWithLogger(s.lockMutex(), LockNameRollbackStoreVerify, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		missing, scanErr := scanRollbackWAL(s.path, func(lineNum int, line []byte) bool {
			var p RollbackPoint
			if unmarshalErr := json.Unmarshal(line, &p); unmarshalErr != nil {
				corruptLines++
				if targetID == emptyValue {
					totalPoints++
					invalidPoints++
					results = append(results, PointVerificationResult{
						Line:   lineNum,
						Valid:  false,
						Errors: []string{fmt.Sprintf(errCorruptSnapshotJSON, unmarshalErr)},
					})
				}
				return true
			}
			if targetID != emptyValue && p.ID != targetID {
				return true
			}

			digest, valErrs := validateRollbackPoint(&p)
			tsStr := emptyValue
			if !p.Timestamp.IsZero() {
				tsStr = p.Timestamp.UTC().Format(time.RFC3339Nano)
			}
			isValid := len(valErrs) == 0
			totalPoints++
			if isValid {
				validPoints++
			} else {
				invalidPoints++
			}
			results = append(results, PointVerificationResult{
				ID:          p.ID,
				Line:        lineNum,
				Timestamp:   tsStr,
				ScopeType:   p.ScopeType,
				ScopeID:     p.ScopeID,
				ObjectCount: len(p.ObjectStates),
				SHA256:      digest,
				Valid:       isValid,
				Errors:      valErrs,
			})
			return true
		})
		fileMissing = missing
		return scanErr
	})
	if err != nil {
		return nil, err
	}

	if targetID != emptyValue && (fileMissing || totalPoints == 0) {
		if corruptLines > 0 {
			return nil, errfmt.Errorf(errPointNotFoundCorrupt, targetID, corruptLines)
		}
		return nil, errfmt.Errorf(errPointNotFoundFmt, targetID)
	}

	overallValid := invalidPoints == 0 && (targetID != emptyValue || corruptLines == 0)
	return &VerifyReport{
		Valid:         overallValid,
		TargetPointID: targetID,
		TotalPoints:   totalPoints,
		ValidPoints:   validPoints,
		InvalidPoints: invalidPoints,
		CorruptLines:  corruptLines,
		Results:       results,
	}, nil
}

// Verify audits a single rollback point (when pointID is non-empty) or all stored rollback points in projectRoot.
func Verify(projectRoot, pointID string) (*VerifyReport, error) {
	if strings.TrimSpace(pointID) != emptyValue {
		if err := ValidatePointID(pointID); err != nil {
			return nil, err
		}
	}
	store, err := NewStore(projectRoot)
	if err != nil {
		return nil, err
	}
	return store.Verify(pointID)
}
