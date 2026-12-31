// Extracted from compressed_snapshot.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

func CompressObjects(objects []map[string]any, dict *SnapshotDictionary, refTime time.Time) ([]CompressedObject, error) {
	rev := buildReverseDictionary(dict, refTime)
	compressed := make([]CompressedObject, 0, len(objects))

	for _, obj := range objects {
		compressedObj, err := compressObject(obj, rev)
		if err != nil {
			return nil, errfmt.Newf(ConstMiscFailedToCompressObject).Wrap(err)
		}
		compressed = append(compressed, compressedObj)
	}

	return compressed, nil
}

func compressObject(obj map[string]any, rev *reverseDictionary) (CompressedObject, error) {
	compressed := make(CompressedObject)

	for key, value := range obj {
		fieldID, hasFieldID := rev.fieldNames[key]
		fieldKey := key
		if hasFieldID {
			fieldKey = fmt.Sprintf("f%d", fieldID)
		}

		compressedValue, err := compressValue(value, key, rev)
		if err != nil {
			return nil, errfmt.Errorf(ConstMiscFailedToCompressValueForFieldSW, key, err)
		}
		compressed[fieldKey] = compressedValue
	}

	return compressed, nil
}

func compressValue(value any, fieldPath string, rev *reverseDictionary) (any, error) {
	switch v := value.(type) {
	case map[string]any:
		return compressObject(v, rev)
	case []any:
		compressed := make([]any, 0, len(v))
		for _, elem := range v {
			compressedElem, err := compressValue(elem, fieldPath, rev)
			if err != nil {
				return nil, err
			}
			compressed = append(compressed, compressedElem)
		}
		return compressed, nil
	case []string:
		compressed := make([]any, 0, len(v))
		for _, elem := range v {
			compressedElem, err := compressValue(elem, fieldPath, rev)
			if err != nil {
				return nil, err
			}
			compressed = append(compressed, compressedElem)
		}
		return compressed, nil
	case string:
		// 1. Delta encoding for timestamps
		if isTimestampField(fieldPath) && !rev.referenceTimestamp.IsZero() {
			if ts, err := time.Parse(time.RFC3339, v); err == nil {
				delta := ts.Sub(rev.referenceTimestamp).Seconds()
				return fmt.Sprintf("t%d", int64(delta)), nil
			}
		}

		// 2. Dictionary reference
		if valueID, hasValueID := rev.values[v]; hasValueID {
			return fmt.Sprintf("v%d", valueID), nil
		}

		// 3. Pattern reference
		if pattern := extractPattern(v); pattern != emptyValue {
			if patternID, hasPatternID := rev.patterns[pattern]; hasPatternID {
				return fmt.Sprintf("p%d:%s", patternID, v), nil
			}
		}

		return v, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0.0, nil
		}
		return v, nil
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return float32(0.0), nil
		}
		return v, nil
	default:
		return v, nil
	}
}

// ExpandObjects expands compressed objects back to original format
func ExpandObjects(compressed []CompressedObject, dict *SnapshotDictionary, refTime time.Time) ([]map[string]any, error) {
	expanded := make([]map[string]any, 0, len(compressed))

	for _, compObj := range compressed {
		expandedObj, err := expandObject(compObj, dict, refTime)
		if err != nil {
			return nil, errfmt.Newf(ConstMiscFailedToExpandObject).Wrap(err)
		}
		expanded = append(expanded, expandedObj)
	}

	return expanded, nil
}

func expandObject(compObj CompressedObject, dict *SnapshotDictionary, refTime time.Time) (map[string]any, error) {
	expanded := make(map[string]any)

	for key, value := range compObj {
		fieldName := key
		if strings.HasPrefix(key, "f") && len(key) > 1 {
			if fieldID, err := strconv.Atoi(key[1:]); err == nil {
				if resolved, ok := dict.FieldNames[fieldID]; ok {
					fieldName = resolved
				}
			}
		}

		expandedValue, err := expandValue(value, fieldName, dict, refTime)
		if err != nil {
			return nil, errfmt.Errorf(ConstMiscFailedToExpandValueForFieldSW, fieldName, err)
		}
		expanded[fieldName] = expandedValue
	}

	return expanded, nil
}

func expandValue(value any, fieldPath string, dict *SnapshotDictionary, refTime time.Time) (any, error) {
	switch v := value.(type) {
	case CompressedObject:
		return expandObject(map[string]any(v), dict, refTime)
	case map[string]any:
		return expandObject(v, dict, refTime)
	}

	switch v := value.(type) {
	case []any:
		expanded := make([]any, 0, len(v))
		for _, elem := range v {
			expandedElem, err := expandValue(elem, fieldPath, dict, refTime)
			if err != nil {
				return nil, err
			}
			expanded = append(expanded, expandedElem)
		}
		return expanded, nil
	case string:
		// 1. Timestamp delta (only on timestamp fields with strict full-string integer suffix)
		if isTimestampField(fieldPath) && strings.HasPrefix(v, "t") && len(v) > 1 && !refTime.IsZero() {
			if delta, err := strconv.ParseInt(v[1:], 10, 64); err == nil {
				return refTime.Add(time.Duration(delta) * time.Second).Format(time.RFC3339), nil
			}
		}

		// 2. Dictionary reference (strict full-string integer suffix so version strings like "v0.11.49" are untouched)
		if strings.HasPrefix(v, "v") && len(v) > 1 {
			if valueID, err := strconv.Atoi(v[1:]); err == nil {
				if val, ok := dict.Values[valueID]; ok {
					return val, nil
				}
			}
		}

		// 3. Pattern reference (strict "p<int>:<value>" with known pattern ID)
		if strings.HasPrefix(v, "p") && len(v) > 2 {
			if colonIdx := strings.IndexByte(v, ':'); colonIdx > 1 {
				if patternID, err := strconv.Atoi(v[1:colonIdx]); err == nil {
					if _, ok := dict.Patterns[patternID]; ok {
						return v[colonIdx+1:], nil
					}
				}
			}
		}

		return v, nil
	default:
		return v, nil
	}
}

// CalculateChecksum calculates SHA256 checksum of compressed snapshot data
func CalculateChecksum(cs *CompressedSnapshot) (string, error) {
	if cs == nil {
		return "", errfmt.Errorf("compressed snapshot is nil")
	}
	var data any = cs.Data
	dataJSON, err := json.Marshal(data)
	if err != nil && cs.Data != nil {
		// Non-finite floats cannot be encoded as JSON. Replace them only when
		// the original value cannot be marshaled, preserving checksum bytes.
		data = sanitizeNonFiniteFloats(cs.Data)
		dataJSON, err = json.Marshal(data)
	}
	if err != nil {
		return "", errfmt.Newf(ConstMiscFailedToMarshalDataForChecksum).Wrap(err)
	}

	hash := sha256.Sum256(dataJSON)
	return fmt.Sprintf("%x", hash), nil
}

func sanitizeNonFiniteFloats(v any) any {
	switch val := v.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0.0
		}
		return val
	case float32:
		f := float64(val)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return float32(0.0)
		}
		return val
	case map[string]any:
		m := make(map[string]any, len(val))
		for k, item := range val {
			m[k] = sanitizeNonFiniteFloats(item)
		}
		return m
	case CompressedObject:
		m := make(CompressedObject, len(val))
		for k, item := range val {
			m[k] = sanitizeNonFiniteFloats(item)
		}
		return m
	case []CompressedObject:
		s := make([]CompressedObject, len(val))
		for i, item := range val {
			if co, ok := sanitizeNonFiniteFloats(item).(CompressedObject); ok {
				s[i] = co
			} else if m, ok := sanitizeNonFiniteFloats(item).(map[string]any); ok {
				s[i] = CompressedObject(m)
			}
		}
		return s
	case []map[string]any:
		s := make([]map[string]any, len(val))
		for i, item := range val {
			if sm, ok := sanitizeNonFiniteFloats(item).(map[string]any); ok {
				s[i] = sm
			} else {
				s[i] = item
			}
		}
		return s
	case []any:
		s := make([]any, len(val))
		for i, item := range val {
			s[i] = sanitizeNonFiniteFloats(item)
		}
		return s
	case *SnapshotData:
		if val == nil {
			return nil
		}
		var objs []CompressedObject
		if val.Objects != nil {
			objs = sanitizeNonFiniteFloats(val.Objects).([]CompressedObject)
		}
		return &SnapshotData{
			Objects: objs,
		}
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Float64:
			f := rv.Float()
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return 0.0
			}
			return f
		case reflect.Float32:
			f := rv.Float()
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return float32(0.0)
			}
			return float32(f)
		case reflect.Slice:
			n := rv.Len()
			s := make([]any, n)
			for i := 0; i < n; i++ {
				s[i] = sanitizeNonFiniteFloats(rv.Index(i).Interface())
			}
			return s
		case reflect.Map:
			m := make(map[string]any, rv.Len())
			for _, key := range rv.MapKeys() {
				kStr := fmt.Sprintf("%v", key.Interface())
				m[kStr] = sanitizeNonFiniteFloats(rv.MapIndex(key).Interface())
			}
			return m
		default:
			return v
		}
	}
}

// WriteCompressedSnapshot writes a compressed snapshot to a file
func WriteCompressedSnapshot(cs *CompressedSnapshot, filePath string) error {
	checksum, err := CalculateChecksum(cs)
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToCalculateChecksum).Wrap(err)
	}
	cs.Header.Checksum = checksum

	data, err := yaml.Marshal(cs)
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToMarshalCompressedSnapshot).Wrap(err)
	}

	if err := fileutil.MkdirAll(filepath.Dir(filePath), paths.DirPerm755); err != nil {
		return errfmt.Newf(ErrMsgCreateDir).Wrap(err)
	}

	return fileutil.WriteFileAtomic(filePath, data, paths.FilePerm644)
}

// ReadCompressedSnapshot reads a compressed snapshot from a file
func ReadCompressedSnapshot(filePath string) (*CompressedSnapshot, error) {
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToReadCompressedSnapshot).Wrap(err)
	}

	var cs CompressedSnapshot
	if err := yaml.Unmarshal(data, &cs); err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToUnmarshalCompressedSnapshot).Wrap(err)
	}

	expectedChecksum := cs.Header.Checksum
	actualChecksum, err := CalculateChecksum(&cs)
	if err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToCalculateChecksum).Wrap(err)
	}

	if subtle.ConstantTimeCompare([]byte(expectedChecksum), []byte(actualChecksum)) != 1 {
		return nil, errfmt.Errorf(ConstMiscChecksumMismatchExpectedSGotS, expectedChecksum, actualChecksum)
	}

	return &cs, nil
}

const snapshotSignaturePrefix = "hmac-sha256:"

func computeSnapshotSignatureMAC(cs *CompressedSnapshot, key []byte) (string, error) {
	if cs == nil || cs.Header == nil {
		return "", errfmt.Errorf("compressed snapshot or header is nil")
	}
	if len(key) == 0 {
		return "", errfmt.Errorf("snapshot signing key is empty")
	}
	checksum := cs.Header.Checksum
	if checksum == "" {
		var err error
		checksum, err = CalculateChecksum(cs)
		if err != nil {
			return "", err
		}
		cs.Header.Checksum = checksum
	}
	dictJSON, err := json.Marshal(cs.Dictionary)
	if err != nil {
		return "", errfmt.Newf("failed to marshal snapshot dictionary for signing").Wrap(err)
	}
	dictSum := sha256.Sum256(dictJSON)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(checksum))
	mac.Write([]byte("|"))
	mac.Write([]byte(hex.EncodeToString(dictSum[:])))
	return snapshotSignaturePrefix + hex.EncodeToString(mac.Sum(nil)), nil
}

// SignCompressedSnapshot computes and sets Header.Signature using HMAC-SHA256.
func SignCompressedSnapshot(cs *CompressedSnapshot, key []byte) error {
	sig, err := computeSnapshotSignatureMAC(cs, key)
	if err != nil {
		return err
	}
	cs.Header.Signature = sig
	return nil
}

// VerifyCompressedSnapshotSignature verifies Header.Signature against key.
func VerifyCompressedSnapshotSignature(cs *CompressedSnapshot, key []byte) error {
	if cs == nil || cs.Header == nil {
		return errfmt.Errorf("compressed snapshot or header is nil")
	}
	sig := strings.TrimSpace(cs.Header.Signature)
	if sig == "" {
		return errfmt.Errorf("snapshot is unsigned")
	}
	expected, err := computeSnapshotSignatureMAC(cs, key)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return errfmt.Errorf("snapshot signature verification failed (untrusted or tampered snapshot)")
	}
	return nil
}

// CreateCompressedSnapshot creates a compressed snapshot from objects
