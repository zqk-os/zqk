package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuditStream_WALPermissions0600AndConcurrentPublish(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	stream := NewAuditStream(root)

	const workers = 4
	const perWorker = 10
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("audit_wal_concurrent_test", "verify serialized audit WAL writes").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				stream.Publish(context.Background(), AuditRecord{
					ID:     fmt.Sprintf("w%d-r%d", workerID, i),
					Action: "update_node",
					Target: "BLI-1",
				})
			}
		})
	}
	wg.Wait()

	walPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "audit", "wal.jsonl")
	info, err := fileutil.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal.jsonl: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != paths.FilePerm600 {
		t.Fatalf("expected wal.jsonl mode %o, got %o", paths.FilePerm600, info.Mode().Perm())
	}

	raw, err := fileutil.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read wal.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != workers*perWorker {
		t.Fatalf("expected %d WAL lines, got %d", workers*perWorker, len(lines))
	}
	for idx, line := range lines {
		var rec AuditRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d corrupted JSON: %v (%q)", idx, err, line)
		}
	}
}
