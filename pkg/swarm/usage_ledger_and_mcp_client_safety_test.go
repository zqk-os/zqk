package swarm

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadUsageRecords_LargeLineOver64KiB(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}

	largeTaskID := "TASK-" + strings.Repeat("x", 80*1024)
	rec := UsageRecord{
		TaskID: largeTaskID,
		Model:  "test-model",
	}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := fileutil.WriteSecureFile(ledgerPath, append(line, '\n')); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	records, err := ReadUsageRecords(root)
	if err != nil {
		t.Fatalf("ReadUsageRecords failed on >64KiB JSONL line: %v", err)
	}
	if len(records) != 1 || records[0].TaskID != largeTaskID {
		t.Fatalf("unexpected records count/taskID: len=%d", len(records))
	}
}
