package diskmaint

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// LogRecord is one line of the removal log. Kind is "removal" for a removed
// scratch dir or worktree, "cache_trim" for a cache summary and "run" for the
// run summary.
type LogRecord struct {
	Time     time.Time `json:"time"`
	RunID    string    `json:"run_id"`
	Kind     string    `json:"kind"`
	Category string    `json:"category,omitempty"`
	Path     string    `json:"path,omitempty"`
	Entries  int       `json:"entries,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Task     string    `json:"task,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Level    int       `json:"level,omitempty"`
	Free     int64     `json:"free_after_bytes,omitempty"`
	Alert    string    `json:"alert,omitempty"`

	Interrupted string `json:"interrupted,omitempty"`
}

// AppendLog appends the records of a real run to the JSONL log at path.
func AppendLog(path string, rep *Report, now time.Time) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, rec := range logRecords(rep, now.UTC()) {
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return err
	}
	f, err := fileutil.OpenAppend(path)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		return closeAfterError(f, err)
	}
	return f.Close()
}

func closeAfterError(f *fileutil.File, err error) error {
	if closeErr := f.Close(); closeErr != nil {
		return closeErr
	}
	return err
}

func logRecords(rep *Report, now time.Time) []LogRecord {
	base := LogRecord{Time: now, RunID: rep.RunID}
	var out []LogRecord
	for _, c := range rep.Categories {
		if c.Removals == nil && c.Entries > 0 {
			rec := base
			rec.Kind, rec.Category, rec.Path, rec.Entries, rec.Bytes = "cache_trim", c.Category, c.Target, c.Entries, c.Bytes
			out = append(out, rec)
		}
		for _, rm := range c.Removals {
			rec := base
			rec.Kind, rec.Category, rec.Path, rec.Bytes = "removal", c.Category, rm.Path, rm.Bytes
			rec.Reason, rec.Task, rec.Branch = rm.Reason, rm.Task, rm.Branch
			out = append(out, rec)
		}
	}
	summary := base
	summary.Kind, summary.Bytes, summary.Level, summary.Free, summary.Alert = "run", rep.ReclaimedBytes, rep.Level, rep.FreeAfter, rep.Alert
	summary.Interrupted = rep.Interrupted
	return append(out, summary)
}
