package snapshot

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMalformedJSONLDoesNotInfiniteSpin(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "corrupt.jsonl")
	outputPath := filepath.Join(dir, "expanded.jsonl")

	// Mix valid lines with malformed JSON lines (previously caused json.NewDecoder infinite CPU spin).
	content := "{\"object_id\":\"GOAL-1\"}\n" +
		"{not-valid-json\n" +
		"   \n" +
		"{\"object_id\":\"GOAL-2\"}\n" +
		"truncated-trailing-line"
	if err := fileutil.WriteFile(inputPath, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	results, err := LoadCheckResults(inputPath)
	if err != nil {
		t.Fatalf("LoadCheckResults: %v", err)
	}
	if len(results) != 2 || results[0].ObjectID != "GOAL-1" || results[1].ObjectID != "GOAL-2" {
		t.Fatalf("unexpected LoadCheckResults: %+v", results)
	}

	logger := logging.GetLoggerFromProfile("system")
	if err := ExpandCheckSnapshotBackground(inputPath, outputPath, logger); err != nil {
		t.Fatalf("ExpandCheckSnapshotBackground: %v", err)
	}

	expanded, err := LoadCheckResults(outputPath)
	if err != nil {
		t.Fatalf("LoadCheckResults(expanded): %v", err)
	}
	if len(expanded) != 2 || expanded[0].ObjectID != "GOAL-1" || expanded[1].ObjectID != "GOAL-2" {
		t.Fatalf("unexpected expanded results: %+v", expanded)
	}
}
