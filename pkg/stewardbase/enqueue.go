package stewardbase

import (
	"context"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// StewardEnqueueDetailMaxBytes caps optional MaintenanceOp.Detail on the steward JSONL queue.
const StewardEnqueueDetailMaxBytes = 512

// Log events (POL-CODE-007 stable keys for dashboards).
const LogEventStewardEnqueue = "datacell_steward_enqueue"

// truncateUTF8Bytes trims s so its UTF-8 byte length is at most maxBytes
// without splitting a multi-byte rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Step back from maxBytes while on UTF-8 continuation bytes (10xxxxxx).
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// EnqueueStewardMaintenance persists one steward enqueue JSONL record.
func EnqueueStewardMaintenance(ctx context.Context, projectRoot string, profile datacell.StorageProfile, op datacell.MaintenanceOp, logger logging.Logger) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return errfmt.Errorf("enqueue steward maintenance: %w", err)
		}
	}
	if !profile.IsKnown() {
		return errfmt.Errorf("enqueue steward maintenance: unknown storage_profile %q", profile)
	}

	detail := truncateUTF8Bytes(op.Detail, StewardEnqueueDetailMaxBytes)

	rec := map[string]any{
		objects.FieldKeySchemaVersion: "steward_enqueue_v1",
		"storage_profile":             string(profile),
		"op":                          op.Name,
		"detail":                      detail,
		"enqueued_at_rfc3339":         time.Now().UTC().Format(time.RFC3339),
	}

	if err := AppendStewardEnqueueRecord(projectRoot, rec); err != nil {
		return err
	}

	if logger != nil {
		logging.Fluent(logger).Info(LogEventStewardEnqueue).
			String("storage_profile", string(profile)).
			String("op", op.Name).
			String("detail", detail).
			Log()
	}
	return nil
}

// AppendStewardEnqueueRecord appends one JSON line to the steward enqueue JSONL file.
func AppendStewardEnqueueRecord(projectRoot string, rec map[string]any) error {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == "" {
		return errfmt.Errorf("append steward enqueue: project root required")
	}
	root := filepath.Clean(trimmedRoot)
	if root == "" || root == "." {
		return errfmt.Errorf("append steward enqueue: project root required")
	}
	if rec == nil {
		return errfmt.Errorf("append steward enqueue: record required")
	}

	// Fallback path calculation to avoid datacell dependency
	path := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "datacell", "steward_enqueue.jsonl")

	if err := fileutil.AppendJSONLine(path, rec); err != nil {
		return errfmt.Errorf("append steward enqueue: %w", err)
	}
	return nil
}
