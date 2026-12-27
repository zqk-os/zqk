package snapshot

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	checksnap "github.com/zqk-os/zqk/pkg/systemcheck/snapshot"
)

// VerificationStats tracks snapshot verification outcomes.
type VerificationStats struct {
	Verified   int
	Mismatches int
	NotFound   int
}

// VerifyOptions configures snapshot-to-live-storage verification.
type VerifyOptions struct {
	CSnapFile  string
	Fields     []string
	MaxObjects int
	Strict     bool
	Out        io.Writer
	Logger     logging.Logger
	Storage    storage.ObjectStorageProvider
}

// ReadAndExpandSnapshot reads and expands a compressed snapshot file.
func ReadAndExpandSnapshot(csnapFile string) ([]map[string]any, error) {
	if strings.TrimSpace(csnapFile) == "" {
		return nil, errfmt.Errorf("compressed snapshot file path is empty")
	}
	return checksnap.ReadAndExpandSnapshot(csnapFile)
}

// CalculateVerifyCount computes how many objects to verify given maxObjects (0 = all).
func CalculateVerifyCount(totalObjects, maxObjects int) int {
	return checksnap.CalculateVerifyCount(totalObjects, maxObjects)
}

// Verify compares expanded snapshot objects against live objects from opts.Storage.
func Verify(ctx context.Context, opts VerifyOptions) (VerificationStats, error) {
	ctx = concurrency.ContextOrBackground(ctx)
	logger := resolveLogger(opts.Logger)
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	if strings.TrimSpace(opts.CSnapFile) == "" {
		return VerificationStats{}, errfmt.Errorf("compressed snapshot file path is empty")
	}
	if opts.Storage == nil {
		return VerificationStats{}, errfmt.Errorf("storage provider is nil")
	}
	if err := writeOut(out, "Reading compressed snapshot: %s\n", opts.CSnapFile); err != nil {
		return VerificationStats{}, err
	}
	expanded, err := ReadAndExpandSnapshot(opts.CSnapFile)
	if err != nil {
		return VerificationStats{}, err
	}
	if err := writeOut(out, "Expanding snapshot (%d objects)...\n", len(expanded)); err != nil {
		return VerificationStats{}, err
	}
	if err := writeOut(out, "\nVerifying objects against live system...\n"); err != nil {
		return VerificationStats{}, err
	}

	stats := VerificationStats{}
	verifyCount := CalculateVerifyCount(len(expanded), opts.MaxObjects)
	if opts.MaxObjects > 0 && opts.MaxObjects < len(expanded) {
		if err := writeOut(out, "(Verifying first %d of %d objects)\n", verifyCount, len(expanded)); err != nil {
			return stats, err
		}
	}

	for i := range verifyCount {
		expandedObj := expanded[i]
		objID, ok := expandedObj[objects.FieldKeyID].(string)
		if !ok {
			logging.Fluent(logger).Warn("Expanded object missing ID").Index(i).Log()
			stats.Mismatches++
			continue
		}
		match, diff, verr := VerifySingleObject(ctx, opts.Storage, expandedObj, objID, opts.Fields, opts.Strict)
		if verr != nil {
			return stats, verr
		}
		if diff == nil {
			if err := writeOut(out, "  "+strutil.GlyphFailureEmoji+" %s: Not found in live system\n", objID); err != nil {
				return stats, err
			}
			stats.NotFound++
			continue
		}
		if err := OutputVerificationResult(out, objID, match, diff, i, opts.Fields); err != nil {
			return stats, err
		}
		if match {
			stats.Verified++
		} else {
			stats.Mismatches++
			if opts.Strict {
				return stats, errfmt.Errorf("mismatch detected for object %s", objID)
			}
		}
	}
	return stats, OutputVerificationSummary(out, stats, verifyCount, opts.Strict)
}

// VerifySingleObject reads objID from storageProvider and compares it against expandedObj.
func VerifySingleObject(
	ctx context.Context,
	storageProvider storage.ObjectStorageProvider,
	expandedObj map[string]any,
	objID string,
	fields []string,
	strict bool,
) (bool, map[string]string, error) {
	if storageProvider == nil {
		return false, nil, errfmt.Errorf("storage provider is nil")
	}
	if expandedObj == nil {
		return false, nil, errfmt.Errorf("expanded object is nil")
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	liveObj, err := storageProvider.Read(concurrency.ContextOrBackground(ctx), secCtx, objID)
	if err != nil {
		if strict {
			return false, nil, errfmt.Errorf("object %s not found in live system", objID)
		}
		return false, nil, nil
	}
	match, diff := CompareObjects(expandedObj, liveObj, fields)
	return match, diff, nil
}

// OutputVerificationResult prints the verification verdict for a single object.
func OutputVerificationResult(out io.Writer, objID string, match bool, diff map[string]string, index int, fields []string) error {
	if out == nil {
		return nil
	}
	if match {
		if index < 5 {
			return writeOut(out, "  "+strutil.GlyphSuccessEmoji+" %s: Match\n", objID)
		}
		return nil
	}
	if err := writeOut(out, "  "+strutil.GlyphFailureEmoji+" %s: Mismatch\n", objID); err != nil {
		return err
	}
	if len(fields) == 0 || len(diff) > 0 {
		diffKeys := make([]string, 0, len(diff))
		for field := range diff {
			diffKeys = append(diffKeys, field)
		}
		sort.Strings(diffKeys)
		for _, field := range diffKeys {
			if err := writeOut(out, "      %s: %s\n", field, diff[field]); err != nil {
				return err
			}
		}
	}
	return nil
}

// OutputVerificationSummary writes final verification counts and returns an error in strict mode when issues exist.
func OutputVerificationSummary(out io.Writer, stats VerificationStats, verifyCount int, strict bool) error {
	if out == nil {
		out = io.Discard
	}
	lines := []struct {
		format string
		args   []any
	}{
		{"\nVerification Summary:\n", nil},
		{"  " + strutil.GlyphSuccessEmoji + " Verified: %d\n", []any{stats.Verified}},
		{"  " + strutil.GlyphFailureEmoji + " Mismatches: %d\n", []any{stats.Mismatches}},
		{"  " + strutil.GlyphWarning + "  Not Found: %d\n", []any{stats.NotFound}},
		{"  Total Checked: %d\n", []any{verifyCount}},
	}
	for _, line := range lines {
		if err := writeOut(out, line.format, line.args...); err != nil {
			return err
		}
	}
	if stats.Mismatches > 0 || stats.NotFound > 0 {
		if strict {
			return errfmt.Errorf("verification failed: %d mismatches, %d not found", stats.Mismatches, stats.NotFound)
		}
		return writeOut(out, "\n"+strutil.GlyphWarning+"  Verification completed with issues (use --strict to fail on mismatches)\n")
	}
	return writeOut(out, "\n"+strutil.GlyphSuccessEmoji+" All objects verified successfully!\n")
}

func writeOut(out io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(out, format, args...)
	return err
}

// CompareObjects compares expanded and live objects over fields (or all non-metadata fields when empty).
func CompareObjects(expanded, live map[string]any, fields []string) (bool, map[string]string) {
	var diffs map[string]string
	if len(fields) > 0 {
		diffs = compareSpecificFields(expanded, live, fields)
	} else {
		diffs = compareAllFields(expanded, live)
	}
	return len(diffs) == 0, diffs
}

func isMetadataField(key string) bool {
	return key == "created_at" || key == "updated_at" || key == "created_by" || key == "updated_by"
}

func compareSpecificFields(expanded, live map[string]any, fields []string) map[string]string {
	diffs := make(map[string]string)
	fieldSet := make(map[string]bool, len(fields))
	for _, f := range fields {
		fieldSet[f] = true
	}
	for field := range fieldSet {
		expVal := expanded[field]
		liveVal := live[field]
		if !snapshotValuesEqual(expVal, liveVal) {
			diffs[field] = fmt.Sprintf("expanded=%v, live=%v", expVal, liveVal)
		}
	}
	return diffs
}

func compareAllFields(expanded, live map[string]any) map[string]string {
	diffs := make(map[string]string)
	for key, expVal := range expanded {
		if isMetadataField(key) {
			continue
		}
		liveVal, exists := live[key]
		if !exists {
			diffs[key] = "field missing in live object"
			continue
		}
		if !snapshotValuesEqual(expVal, liveVal) {
			diffs[key] = fmt.Sprintf("expanded=%v, live=%v", expVal, liveVal)
		}
	}
	for key := range live {
		if _, exists := expanded[key]; !exists && !isMetadataField(key) {
			diffs[key] = "field missing in expanded object"
		}
	}
	return diffs
}

func snapshotValuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if ta, okA := parseSnapshotTimestamp(a); okA {
		if tb, okB := parseSnapshotTimestamp(b); okB {
			return ta.UTC().Truncate(time.Second).Equal(tb.UTC().Truncate(time.Second))
		}
	}
	if fa, okA := toFloat64(a); okA {
		if fb, okB := toFloat64(b); okB {
			return fa == fb
		}
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Kind() == reflect.Slice && vb.Kind() == reflect.Slice {
		return slicesSemanticallyEqual(va, vb)
	}
	if va.Kind() == reflect.Map && vb.Kind() == reflect.Map {
		return mapsSemanticallyEqual(va, vb)
	}
	return reflect.DeepEqual(a, b)
}

func slicesSemanticallyEqual(va, vb reflect.Value) bool {
	if va.Len() != vb.Len() {
		return false
	}
	for i := range va.Len() {
		if !snapshotValuesEqual(va.Index(i).Interface(), vb.Index(i).Interface()) {
			return false
		}
	}
	return true
}

func mapsSemanticallyEqual(va, vb reflect.Value) bool {
	if va.Len() != vb.Len() {
		return false
	}
	bMap := make(map[string]any, vb.Len())
	iterB := vb.MapRange()
	for iterB.Next() {
		bMap[fmt.Sprint(iterB.Key().Interface())] = iterB.Value().Interface()
	}
	iterA := va.MapRange()
	for iterA.Next() {
		bVal, exists := bMap[fmt.Sprint(iterA.Key().Interface())]
		if !exists || !snapshotValuesEqual(iterA.Value().Interface(), bVal) {
			return false
		}
	}
	return true
}

func parseSnapshotTimestamp(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		if len(t) < 20 {
			return time.Time{}, false
		}
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return parsed, true
		}
		if parsed, err := time.Parse(time.RFC3339, t); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}
