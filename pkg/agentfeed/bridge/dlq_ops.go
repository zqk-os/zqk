package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultDLQFeedSubdir is the subdirectory under state for agent_feed artifacts.
	DefaultDLQFeedSubdir = "agent_feed"
	// DefaultDLQFileName is the canonical egress dead-letter queue filename.
	DefaultDLQFileName = "egress_dlq.jsonl"
	// RedactedValue replaces secret material in bridge diagnostics and DLQ output.
	RedactedValue = "[REDACTED]"

	maxDLQFileBytes     = 16 * 1024 * 1024
	dlqScannerInitBytes = 64 * 1024
	dlqScannerMaxBytes  = 4 * 1024 * 1024
)

// DefaultDLQRelPath returns the canonical project-relative path for the egress DLQ.
var DefaultDLQRelPath = filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.StateDir, DefaultDLQFeedSubdir, DefaultDLQFileName))

var (
	sensitiveKeyFragments = []string{
		"token",
		"secret",
		"password",
		"passwd",
		"api_key",
		"apikey",
		"auth",
		"bearer",
		"webhook",
		"credential",
		"private_key",
		"signing",
	}

	reURLUserInfo     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@]+)@`)
	reWebhookPath     = regexp.MustCompile(`(?i)(https?://[^/\s]+(?:/api)?/(?:webhooks|services|incomingwebhooks|bot[^/\s]*))/[^\s"'` + "`" + `<>]+`)
	reTelegramBotPath = regexp.MustCompile(`(?i)(/bot)\d+:[A-Za-z0-9_-]+`)
	reQuerySecret     = regexp.MustCompile(`(?i)([?&](?:token|secret|key|api[_-]?key|access[_-]?token|auth|password|passwd|sig|signature|credential|webhook[_-]?secret)=)[^&\s"'` + "`" + `<>]+`)
	reAuthScheme      = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)
	reAuthHeader      = regexp.MustCompile(`(?i)\b(Authorization\s*:\s*)[^\r\n,;]+`)
	reInlineSecret    = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key|access[_-]?token|webhook[_-]?url|webhook[_-]?secret|signing[_-]?secret|private[_-]?key|credential)(\s*[:=]\s*)[^\s"',;]+`)
)

// DefaultDLQPath returns the canonical egress DLQ path under projectRoot.
func DefaultDLQPath(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return DefaultDLQRelPath
	}
	return filepath.Join(paths.StateDirPath(root), DefaultDLQFeedSubdir, DefaultDLQFileName)
}

// ResolveDLQPath validates an optional override path or falls back to DefaultDLQPath(projectRoot).
func ResolveDLQPath(projectRoot, override string) (string, error) {
	trimmed := strings.TrimSpace(override)
	if strings.ContainsRune(trimmed, '\x00') {
		return "", errfmt.Errorf("invalid --dlq-path: contains NUL byte")
	}
	if trimmed != "" {
		return filepath.Clean(trimmed), nil
	}
	return DefaultDLQPath(projectRoot), nil
}

// ReadDLQ reads all DeadLetterEntry records from path.
// If path does not exist, it returns an empty slice and nil error.
// Malformed JSONL lines fail closed with an explicit line-numbered error.
func ReadDLQ(path string) ([]DeadLetterEntry, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return nil, errfmt.Errorf("dlq path is required")
	}
	if strings.ContainsRune(cleanPath, '\x00') {
		return nil, errfmt.Errorf("invalid dlq path: contains NUL byte")
	}
	if !fileutil.Exists(cleanPath) {
		return []DeadLetterEntry{}, nil
	}

	f, err := fileutil.Open(cleanPath)
	if err != nil {
		return nil, errfmt.Newf("open dead-letter queue %q", cleanPath).Wrap(err)
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxDLQFileBytes+1))
	if err != nil {
		return nil, errfmt.Newf("read dead-letter queue %q", cleanPath).Wrap(err)
	}
	if len(raw) > maxDLQFileBytes {
		return nil, errfmt.Errorf("dead-letter queue %q exceeds maximum size of %d bytes", cleanPath, maxDLQFileBytes)
	}

	entries := make([]DeadLetterEntry, 0)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, dlqScannerInitBytes), dlqScannerMaxBytes)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry DeadLetterEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, errfmt.Newf("malformed dead-letter entry at line %d", lineNum).Wrap(err)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("scan dead-letter queue %q", cleanPath).Wrap(err)
	}
	return entries, nil
}

// WriteDLQAtomic atomically writes entries to path as JSONL using fileutil.WriteDurableSecureFile.
func WriteDLQAtomic(path string, entries []DeadLetterEntry) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return errfmt.Errorf("dlq path is required")
	}
	if strings.ContainsRune(cleanPath, '\x00') {
		return errfmt.Errorf("invalid dlq path: contains NUL byte")
	}
	if err := fileutil.EnsureDir(filepath.Dir(cleanPath)); err != nil {
		return errfmt.Newf("ensure dead-letter directory").Wrap(err)
	}

	var buf bytes.Buffer
	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return errfmt.Newf("marshal dead-letter entry").Wrap(err)
		}
		_, _ = buf.Write(line)
		_ = buf.WriteByte('\n')
	}

	if err := fileutil.WriteDurableSecureFile(cleanPath, buf.Bytes()); err != nil {
		return errfmt.Newf("atomic write dead-letter queue").Wrap(err)
	}
	return nil
}

// FilterDLQEntries filters entries by optional channel and applies optional positive limit.
func FilterDLQEntries(entries []DeadLetterEntry, channel Channel, limit int) []DeadLetterEntry {
	ch := normalizeChannel(channel)
	out := make([]DeadLetterEntry, 0, len(entries))
	for _, entry := range entries {
		if ch != "" && normalizeChannel(entry.Channel) != ch {
			continue
		}
		out = append(out, entry)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// RedactString scrubs credentials, auth headers, webhook secrets, and secret query parameters.
func RedactString(s string) string {
	if s == "" {
		return ""
	}
	out := reURLUserInfo.ReplaceAllString(s, "${1}"+RedactedValue+"@")
	out = reWebhookPath.ReplaceAllString(out, "${1}/"+RedactedValue)
	out = reTelegramBotPath.ReplaceAllString(out, "${1}"+RedactedValue)
	out = reQuerySecret.ReplaceAllString(out, "${1}"+RedactedValue)
	out = reAuthScheme.ReplaceAllString(out, "${1} "+RedactedValue)
	out = reAuthHeader.ReplaceAllString(out, "${1}"+RedactedValue)
	out = reInlineSecret.ReplaceAllString(out, "${1}${2}"+RedactedValue)
	return out
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// RedactDeadLetterEntry returns a copy of entry with all credential/secret material scrubbed.
func RedactDeadLetterEntry(entry DeadLetterEntry) DeadLetterEntry {
	out := entry
	out.Error = RedactString(entry.Error)
	out.Message = cloneEgressMessage(entry.Message)
	out.Message.Target = RedactString(out.Message.Target)
	out.Message.Recipient = RedactString(out.Message.Recipient)
	out.Message.Summary = RedactString(out.Message.Summary)
	out.Message.Body = RedactString(out.Message.Body)
	if len(out.Message.Metadata) > 0 {
		for k, v := range out.Message.Metadata {
			if isSensitiveKey(k) {
				out.Message.Metadata[k] = RedactedValue
			} else {
				out.Message.Metadata[k] = RedactString(v)
			}
		}
	}
	return out
}

// RedactDeadLetterEntries returns a redacted copy of all entries.
func RedactDeadLetterEntries(entries []DeadLetterEntry) []DeadLetterEntry {
	out := make([]DeadLetterEntry, len(entries))
	for i, entry := range entries {
		out[i] = RedactDeadLetterEntry(entry)
	}
	return out
}

// BridgeStatus summarizes registered ingress/egress adapters and dead-letter queue health.
type BridgeStatus struct {
	IngressChannels     []Channel       `json:"ingress_channels"`
	EgressChannels      []Channel       `json:"egress_channels"`
	DLQPath             string          `json:"dlq_path"`
	DLQExists           bool            `json:"dlq_exists"`
	DLQCount            int             `json:"dlq_count"`
	DLQByChannel        map[Channel]int `json:"dlq_by_channel"`
	Healthy             bool            `json:"healthy"`
	CredentialsRedacted bool            `json:"credentials_redacted"`
	DLQError            string          `json:"dlq_error,omitempty"`
}

// InspectBridgeStatus inspects registered ingress/egress adapters and the dead-letter queue at dlqPath.
func InspectBridgeStatus(dlqPath string, egressReg *EgressRegistry) BridgeStatus {
	if egressReg == nil {
		egressReg = defaultEgressRegistry
	}
	status := BridgeStatus{
		IngressChannels:     RegisteredChannels(),
		EgressChannels:      egressReg.ListChannels(),
		DLQPath:             dlqPath,
		DLQExists:           dlqPath != "" && fileutil.Exists(dlqPath),
		DLQByChannel:        map[Channel]int{},
		Healthy:             true,
		CredentialsRedacted: true,
	}
	if !status.DLQExists {
		return status
	}
	entries, err := ReadDLQ(dlqPath)
	if err != nil {
		status.Healthy = false
		status.DLQError = RedactString(err.Error())
		return status
	}
	status.DLQCount = len(entries)
	for _, entry := range entries {
		ch := normalizeChannel(entry.Channel)
		status.DLQByChannel[ch]++
	}
	return status
}

// DLQReplayOptions configures a dead-letter queue replay operation.
type DLQReplayOptions struct {
	DLQPath  string
	Channel  Channel
	DryRun   bool
	Registry *EgressRegistry
	Now      func() time.Time
}

// DLQReplayResult reports structured outcomes of a DLQ replay operation.
type DLQReplayResult struct {
	DLQPath   string   `json:"dlq_path"`
	Channel   string   `json:"channel,omitempty"`
	DryRun    bool     `json:"dry_run"`
	Total     int      `json:"total"`
	Replayed  int      `json:"replayed"`
	Failed    int      `json:"failed"`
	Remaining int      `json:"remaining"`
	Errors    []string `json:"errors,omitempty"`
}

// ReplayDLQ replays dead-lettered messages against the configured EgressRegistry.
// In dry-run mode it reports counts without mutating disk or invoking adapters.
// In live mode it atomically rewrites the remaining un-replayed/failed entries via WriteDLQAtomic.
func ReplayDLQ(ctx context.Context, opts DLQReplayOptions) (DLQReplayResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	entries, err := ReadDLQ(opts.DLQPath)
	if err != nil {
		return DLQReplayResult{}, err
	}

	filterCh := normalizeChannel(opts.Channel)
	res := DLQReplayResult{
		DLQPath: opts.DLQPath,
		Channel: string(filterCh),
		DryRun:  opts.DryRun,
	}

	if opts.DryRun {
		matched := FilterDLQEntries(entries, filterCh, 0)
		res.Total = len(matched)
		res.Remaining = len(entries)
		return res, nil
	}

	reg := opts.Registry
	if reg == nil {
		reg = defaultEgressRegistry
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	router := NewEgressRouter(EgressRouterConfig{
		DisableRetries: true,
		Registry:       reg,
		Now:            nowFn,
	})

	remaining := make([]DeadLetterEntry, 0, len(entries))
	for _, entry := range entries {
		entryCh := normalizeChannel(entry.Channel)
		if filterCh != "" && entryCh != filterCh {
			remaining = append(remaining, entry)
			continue
		}

		res.Total++
		msg := cloneEgressMessage(entry.Message)
		if normalizeChannel(msg.Channel) == "" {
			msg.Channel = entryCh
		}

		if err := router.Dispatch(ctx, msg); err != nil {
			res.Failed++
			redactedErr := RedactString(err.Error())
			res.Errors = append(res.Errors, redactedErr)
			updated := entry
			updated.Attempts++
			updated.Error = redactedErr
			updated.DeadLetteredAt = nowFn().UTC()
			remaining = append(remaining, updated)
			continue
		}
		res.Replayed++
	}

	res.Remaining = len(remaining)
	if fileutil.Exists(opts.DLQPath) || len(remaining) > 0 {
		if err := WriteDLQAtomic(opts.DLQPath, remaining); err != nil {
			return DLQReplayResult{}, err
		}
	}
	return res, nil
}
