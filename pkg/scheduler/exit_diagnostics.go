package scheduler

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// ExitDiagnosticEventName identifies structured daemon exit records in diagnostics.jsonl.
const ExitDiagnosticEventName = "scheduler_exit"

// ExitDiagnosticRecord is appended as a JSONL line to <root>/.zqk/scheduler/diagnostics.jsonl
// whenever the scheduler daemon exits or catches a shutdown signal.
type ExitDiagnosticRecord struct {
	Event         string  `json:"event"`
	TS            string  `json:"ts"`
	PID           int     `json:"pid"`
	Reason        string  `json:"reason"`
	Signal        string  `json:"signal,omitempty"`
	UptimeSeconds float64 `json:"uptime_seconds"`
}

// wave5CloseWithDebugLog closes a resource and logs any close error at debug level.
func wave5CloseWithDebugLog(c io.Closer, msg string) {
	if c == nil {
		return
	}
	if err := c.Close(); err != nil {
		wave5LogBestEffortErr(msg, err)
	}
}

// wave5LogBestEffortErr logs a best-effort error at debug level using the system profile logger.
func wave5LogBestEffortErr(msg string, err error) {
	if err == nil {
		return
	}
	SLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Debug(msg).WithError(err).Log()
}

// SchedulerDiagnosticsPath returns the path to <root>/.zqk/scheduler/diagnostics.jsonl.
func SchedulerDiagnosticsPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir, SchedulerEventsFileName)
}

// AppendExitDiagnostic appends a structured JSONL exit record to diagnostics.jsonl.
func AppendExitDiagnostic(projectRoot string, rec ExitDiagnosticRecord) error {
	if cleanProjectRootForMatch(projectRoot) == emptyValue {
		return nil
	}
	if rec.Event == emptyValue {
		rec.Event = ExitDiagnosticEventName
	}
	if rec.TS == emptyValue {
		rec.TS = zqktime.NowRFC3339UTC()
	}
	if rec.PID <= 0 {
		rec.PID = os.Getpid()
	}
	if rec.Reason == emptyValue {
		rec.Reason = "shutdown"
	}
	if rec.UptimeSeconds < 0 {
		rec.UptimeSeconds = 0
	}
	rec.UptimeSeconds = math.Round(rec.UptimeSeconds*1000) / 1000

	diagPath := SchedulerDiagnosticsPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(diagPath), paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create scheduler diagnostics directory").Wrap(err)
	}

	line, err := json.Marshal(rec)
	if err != nil {
		return errfmt.Newf("failed to marshal exit diagnostic record").Wrap(err)
	}
	line = append(line, '\n')

	f, err := fileutil.OpenFile(diagPath, fileutil.O_CREATE|fileutil.O_APPEND|fileutil.O_WRONLY, paths.FilePerm644)
	if err != nil {
		return errfmt.Newf("failed to open scheduler diagnostics log").Wrap(err)
	}
	defer func() {
		wave5CloseWithDebugLog(f, "Failed to close scheduler diagnostics log")
	}()

	if _, err := f.Write(line); err != nil {
		return errfmt.Newf("failed to write exit diagnostic record").Wrap(err)
	}
	return nil
}

// ReadLastExitDiagnostic reads <root>/.zqk/scheduler/diagnostics.jsonl and returns the most recent
// ExitDiagnosticRecord, or (nil, nil) if no exit record exists.
func ReadLastExitDiagnostic(projectRoot string) (*ExitDiagnosticRecord, error) {
	if cleanProjectRootForMatch(projectRoot) == emptyValue {
		return nil, nil
	}
	diagPath := SchedulerDiagnosticsPath(projectRoot)
	data, err := readFileWithTimeout(diagPath, pidFileReadTimeout)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("failed to read scheduler diagnostics log").Wrap(err)
	}

	lines := bytes.Split(data, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := bytes.TrimSpace(lines[i])
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var rec ExitDiagnosticRecord
		if unmarshalErr := json.Unmarshal(trimmed, &rec); unmarshalErr != nil {
			continue
		}
		if rec.Event == ExitDiagnosticEventName && rec.TS != emptyValue && rec.Reason != emptyValue {
			return &rec, nil
		}
	}
	return nil, nil
}

// NewExitDiagnosticRecord constructs an ExitDiagnosticRecord using the current PID, UTC timestamp,
// and uptime measured from startedAt.
func NewExitDiagnosticRecord(reason, sigName string, startedAt time.Time) ExitDiagnosticRecord {
	var uptime float64
	if !startedAt.IsZero() {
		uptime = time.Since(startedAt).Seconds()
		if uptime < 0 {
			uptime = 0
		}
	}
	return ExitDiagnosticRecord{
		Event:         ExitDiagnosticEventName,
		TS:            zqktime.NowRFC3339UTC(),
		PID:           os.Getpid(),
		Reason:        reason,
		Signal:        sigName,
		UptimeSeconds: math.Round(uptime*1000) / 1000,
	}
}
