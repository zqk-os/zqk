package metrics

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAppendProcessLifecycleJSONL_WritesLine(t *testing.T) {
	// Not parallel to avoid ZQK_TEST_ROOT issues
	root := t.TempDir()
	storage.BuildPathAliasCacheForProject(root)

	id := "BLI-test"
	row := map[string]any{
		objects.FieldKeyID:        id,
		objects.FieldKeyEventType: ProcessLifecycleEventCriteriaAutovalidateBatch,
		"job_id":                  "SCH-run-test",
		"x":                       1,
	}

	AppendProcessLifecycleJSONL(root, row)

	streamDir, _ := storage.GetStreamSegmentDir(root, "process_lifecycle")

	require.Eventually(t, func() bool {
		found := false
		walkErr := filepath.Walk(streamDir, func(path string, info fileutil.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			file, openErr := fileutil.Open(path)
			if openErr != nil {
				return nil
			}
			defer func() {
				if closeErr := file.Close(); closeErr != nil {
					t.Errorf("close %s: %v", path, closeErr)
				}
			}()
			sc := bufio.NewScanner(file)
			for sc.Scan() {
				var r map[string]any
				if unmarshalErr := json.Unmarshal([]byte(sc.Text()), &r); unmarshalErr == nil {
					if r[objects.FieldKeyID] == id {
						found = true
					}
				}
			}
			return nil
		})
		return walkErr == nil && found
	}, 2*time.Second, 10*time.Millisecond, "event not found in storage stream")
}

func TestTruncateProcessLifecycleDetail(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		out  string
	}{
		{"empty", "", 10, ""},
		{"short", "short", 10, "short"},
		{"exact", "1234567890", 10, "1234567890"},
		{"long", "12345678901", 10, "1234567890…"},
		{"negative max", "test", -1, "test"},
		{"zero max", "test", 0, "test"},
		{"unicode", "こんにちは", 2, "こん…"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateProcessLifecycleDetail(tt.in, tt.max)
			if got != tt.out {
				t.Errorf("TruncateProcessLifecycleDetail(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.out)
			}
		})
	}
}

func TestAppendProcessLifecycleJSONL_EmptyArgs(t *testing.T) {
	// Should not panic
	AppendProcessLifecycleJSONL("", nil)
	AppendProcessLifecycleJSONL("some/dir", nil)
}
