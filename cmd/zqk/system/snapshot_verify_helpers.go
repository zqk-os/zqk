package system

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck/snapshot"
)

// VerificationStats tracks verification statistics
type VerificationStats struct {
	Verified   int
	Mismatches int
	NotFound   int
}

// readAndExpandSnapshot reads and expands a compressed snapshot
func readAndExpandSnapshot(csnapFile string) ([]map[string]any, error) {
	return snapshot.ReadAndExpandSnapshot(csnapFile)
}

// setupStorageForVerification sets up storage provider for verification
func setupStorageForVerification(cmd *cobra.Command) (storage.ObjectStorageProvider, context.Context, error) {
	cliCtx := cli.GetContext(cmd)
	projectRoot := cliCtx.ProjectRoot
	projectRoot = ProjectRootOrResolve(projectRoot)
	if projectRoot == emptyValue {
		return nil, nil, errfmt.Errorf("project root not found")
	}

	ctx := pkgctx.NewSystemContext()
	storageFactory, err := storage.NewStorageFactory(ctx, projectRoot)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}

	return storageFactory.GetStorage(), ctx, nil
}

// calculateVerifyCount calculates how many objects to verify
func calculateVerifyCount(totalObjects, maxObjects int) int {
	return snapshot.CalculateVerifyCount(totalObjects, maxObjects)
}

// verifySingleObject verifies a single object
func verifySingleObject(ctx context.Context, storageProvider storage.ObjectStorageProvider, expandedObj map[string]any, objID string, fields []string, strict bool, logger logging.Logger) (bool, map[string]string, error) {
	secCtx := pkgctx.NewSystemSecurityContext()

	// Read live object
	liveObj, err := storageProvider.Read(ctx, secCtx, objID)
	if err != nil {
		if strict {
			return false, nil, errfmt.Errorf("object %s not found in live system", objID)
		}
		return false, nil, nil // Not found, but not strict mode
	}

	// Compare objects
	match, diff := compareObjects(expandedObj, liveObj, fields)
	return match, diff, nil
}

// outputVerificationResult outputs the result of verifying a single object
func outputVerificationResult(out io.Writer, objID string, match bool, diff map[string]string, index int, fields []string) {
	if match {
		if index < 5 { // Show first few matches
			_, _ = fmt.Fprintf(out, "  ✅ %s: Match\n", objID)
		}
	} else {
		_, _ = fmt.Fprintf(out, "  ❌ %s: Mismatch\n", objID)
		if len(fields) == 0 || len(diff) > 0 {
			diffKeys := make([]string, 0, len(diff))
			for field := range diff {
				diffKeys = append(diffKeys, field)
			}
			sort.Strings(diffKeys)
			for _, field := range diffKeys {
				_, _ = fmt.Fprintf(out, "      %s: %s\n", field, diff[field])
			}
		}
	}
}

// outputVerificationSummary outputs the verification summary
func outputVerificationSummary(out io.Writer, stats VerificationStats, verifyCount int, strict bool) error {
	_, _ = fmt.Fprintf(out, "\nVerification Summary:\n")
	_, _ = fmt.Fprintf(out, "  ✅ Verified: %d\n", stats.Verified)
	_, _ = fmt.Fprintf(out, "  ❌ Mismatches: %d\n", stats.Mismatches)
	_, _ = fmt.Fprintf(out, "  ⚠️  Not Found: %d\n", stats.NotFound)
	_, _ = fmt.Fprintf(out, "  Total Checked: %d\n", verifyCount)

	if stats.Mismatches > 0 || stats.NotFound > 0 {
		if strict {
			return errfmt.Errorf("verification failed: %d mismatches, %d not found", stats.Mismatches, stats.NotFound)
		}
		_, _ = fmt.Fprintf(out, "\n⚠️  Verification completed with issues (use --strict to fail on mismatches)\n")
	} else {
		_, _ = fmt.Fprintf(out, "\n✅ All objects verified successfully!\n")
	}

	return nil
}

// isMetadataField checks if a field is a metadata field that should be skipped
func isMetadataField(key string) bool {
	return key == "created_at" || key == "updated_at" || key == "created_by" || key == "updated_by"
}

// compareSpecificFields compares only the specified fields
func compareSpecificFields(expanded, live map[string]any, fields []string) map[string]string {
	diffs := make(map[string]string)
	fieldSet := make(map[string]bool)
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

// compareAllFields compares all fields (excluding metadata)
func compareAllFields(expanded, live map[string]any) map[string]string {
	diffs := make(map[string]string)

	// Compare all fields from expanded object
	for key, expVal := range expanded {
		// Skip metadata fields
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

	// Check for fields in live that aren't in expanded (new fields)
	for key := range live {
		if _, exists := expanded[key]; !exists {
			// Skip metadata fields
			if !isMetadataField(key) {
				diffs[key] = "field missing in expanded object"
			}
		}
	}

	return diffs
}

// snapshotValuesEqual compares two values semantically after snapshot/YAML round-trip.
// It treats equivalent slice types (e.g. []string vs []any), equivalent map types,
// equivalent numeric types (e.g. int vs int64 vs float64), and equivalent RFC3339
// timestamps (up to second precision due to csnap delta encoding) as equal.
func snapshotValuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}

	// Compare timestamps (time.Time or RFC3339/RFC3339Nano strings) at second precision
	// because csnap delta encoding stores whole-second offsets.
	if ta, okA := parseSnapshotTimestamp(a); okA {
		if tb, okB := parseSnapshotTimestamp(b); okB {
			return ta.UTC().Truncate(time.Second).Equal(tb.UTC().Truncate(time.Second))
		}
	}

	// Compare numeric values across int/uint/float types
	if fa, okA := toFloat64(a); okA {
		if fb, okB := toFloat64(b); okB {
			return fa == fb
		}
	}

	va := reflect.ValueOf(a)
	vb := reflect.ValueOf(b)

	// Compare slices element-by-element regardless of concrete slice type ([]string vs []any)
	if va.Kind() == reflect.Slice && vb.Kind() == reflect.Slice {
		if va.Len() != vb.Len() {
			return false
		}
		for i := 0; i < va.Len(); i++ {
			if !snapshotValuesEqual(va.Index(i).Interface(), vb.Index(i).Interface()) {
				return false
			}
		}
		return true
	}

	// Compare maps key-by-key regardless of concrete map type (map[string]any vs map[string]string)
	if va.Kind() == reflect.Map && vb.Kind() == reflect.Map {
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
			k := fmt.Sprint(iterA.Key().Interface())
			bVal, exists := bMap[k]
			if !exists {
				return false
			}
			if !snapshotValuesEqual(iterA.Value().Interface(), bVal) {
				return false
			}
		}
		return true
	}

	return reflect.DeepEqual(a, b)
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
