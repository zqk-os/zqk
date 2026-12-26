package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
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

	dlqLockFileSuffix  = ".lock"
	windowsGOOS        = "windows"
	errDLQPathRequired = "dlq path is required"
	errDLQPathNulByte  = "invalid dlq path: contains NUL byte"
	errDLQPathIsDirFmt = "dead-letter queue path %q is a directory"
	errDLQEnsureDir    = "ensure dead-letter directory"
	errDLQOpenLockFmt  = "open dead-letter lock file %q"
	errDLQFlockLockFmt = "lock dead-letter queue %q"
	errDLQFlockUnFmt   = "unlock dead-letter queue %q"
	errDLQCloseLockFmt = "close dead-letter lock file %q"
	errDLQAtomicWrite  = "atomic write dead-letter queue"
	errDLQMarshalEntry = "marshal dead-letter entry"
	errDLQReadExisting = "read existing dead-letter queue"
)

var dlqPathLocks sync.Map // map[string]*sync.Mutex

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

func normalizeDLQPath(path string) (string, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return "", errfmt.Errorf(errDLQPathRequired)
	}
	if strings.ContainsRune(cleanPath, '\x00') {
		return "", errfmt.Errorf(errDLQPathNulByte)
	}
	return filepath.Clean(cleanPath), nil
}

func dlqLockKey(cleanPath string) string {
	abs, err := filepath.Abs(cleanPath)
	if err == nil {
		return abs
	}
	return cleanPath
}

func getDLQPathMutex(cleanPath string) *sync.Mutex {
	key := dlqLockKey(cleanPath)
	if existing, ok := dlqPathLocks.Load(key); ok {
		return existing.(*sync.Mutex)
	}
	actual, loaded := dlqPathLocks.LoadOrStore(key, &sync.Mutex{})
	mu, ok := actual.(*sync.Mutex)
	if !ok {
		return &sync.Mutex{}
	}
	if loaded {
		return mu
	}
	return mu
}

func withDLQFileLock(cleanPath string, createLock bool, fn func() error) (retErr error) {
	mu := getDLQPathMutex(cleanPath)
	mu.Lock()
	defer mu.Unlock()

	if info, statErr := fileutil.Stat(cleanPath); statErr == nil && info.IsDir() {
		return errfmt.Errorf(errDLQPathIsDirFmt, cleanPath)
	}
	if !createLock && !fileutil.Exists(cleanPath) {
		return fn()
	}
	if err := fileutil.EnsureDir(filepath.Dir(cleanPath)); err != nil {
		return errfmt.Newf(errDLQEnsureDir).Wrap(err)
	}

	lockPath := cleanPath + dlqLockFileSuffix
	lockFile, err := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf(errDLQOpenLockFmt, lockPath).Wrap(err)
	}
	defer func() {
		if closeErr := lockFile.Close(); closeErr != nil && retErr == nil {
			retErr = errfmt.Newf(errDLQCloseLockFmt, lockPath).Wrap(closeErr)
		}
	}()

	if runtime.GOOS != windowsGOOS {
		if flockErr := syscallutil.FileFlock(lockFile, syscallutil.LockEx); flockErr != nil {
			return errfmt.Newf(errDLQFlockLockFmt, lockPath).Wrap(flockErr)
		}
		defer func() {
			if unlockErr := syscallutil.FileFlock(lockFile, syscallutil.LockUn); unlockErr != nil && retErr == nil {
				retErr = errfmt.Newf(errDLQFlockUnFmt, lockPath).Wrap(unlockErr)
			}
		}()
	}

	return fn()
}

func readDLQEntriesWithRawLocked(cleanPath string) (entries []DeadLetterEntry, rawLines []string, retErr error) {
	if !fileutil.Exists(cleanPath) {
		return []DeadLetterEntry{}, []string{}, nil
	}

	f, err := fileutil.Open(cleanPath)
	if err != nil {
		return nil, nil, errfmt.Newf("open dead-letter queue %q", cleanPath).Wrap(err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && retErr == nil {
			retErr = errfmt.Newf("close dead-letter queue %q", cleanPath).Wrap(closeErr)
		}
	}()

	raw, err := io.ReadAll(io.LimitReader(f, maxDLQFileBytes+1))
	if err != nil {
		return nil, nil, errfmt.Newf("read dead-letter queue %q", cleanPath).Wrap(err)
	}
	if len(raw) > maxDLQFileBytes {
		return nil, nil, errfmt.Errorf("dead-letter queue %q exceeds maximum size of %d bytes", cleanPath, maxDLQFileBytes)
	}

	entries = make([]DeadLetterEntry, 0)
	rawLines = make([]string, 0)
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
			return nil, nil, errfmt.Newf("malformed dead-letter entry at line %d", lineNum).Wrap(err)
		}
		entries = append(entries, entry)
		rawLines = append(rawLines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, errfmt.Newf("scan dead-letter queue %q", cleanPath).Wrap(err)
	}
	return entries, rawLines, nil
}

func writeDLQAtomicLocked(cleanPath string, entries []DeadLetterEntry) error {
	if err := fileutil.EnsureDir(filepath.Dir(cleanPath)); err != nil {
		return errfmt.Newf(errDLQEnsureDir).Wrap(err)
	}

	var buf bytes.Buffer
	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return errfmt.Newf(errDLQMarshalEntry).Wrap(err)
		}
		if _, werr := buf.Write(line); werr != nil {
			return werr
		}
		if werr := buf.WriteByte('\n'); werr != nil {
			return werr
		}
	}

	if err := fileutil.WriteDurableSecureFile(cleanPath, buf.Bytes()); err != nil {
		return errfmt.Newf(errDLQAtomicWrite).Wrap(err)
	}
	return nil
}

func appendDLQEntryLocked(cleanPath string, line []byte) error {
	if err := fileutil.EnsureDir(filepath.Dir(cleanPath)); err != nil {
		return errfmt.Newf(errDLQEnsureDir).Wrap(err)
	}

	var existing []byte
	if fileutil.Exists(cleanPath) {
		data, readErr := fileutil.ReadFile(cleanPath)
		if readErr != nil {
			return errfmt.Newf(errDLQReadExisting).Wrap(readErr)
		}
		existing = data
		if len(existing) > 0 && existing[len(existing)-1] != '\n' {
			existing = append(existing, '\n')
		}
	}

	var buf bytes.Buffer
	if len(existing) > 0 {
		if _, werr := buf.Write(existing); werr != nil {
			return werr
		}
	}
	if _, werr := buf.Write(line); werr != nil {
		return werr
	}

	if err := fileutil.WriteDurableSecureFile(cleanPath, buf.Bytes()); err != nil {
		return errfmt.Newf(errDLQAtomicWrite).Wrap(err)
	}
	return nil
}

// ReadDLQ reads all DeadLetterEntry records from path.
// If path does not exist, it returns an empty slice and nil error.
// Malformed JSONL lines fail closed with an explicit line-numbered error.
func ReadDLQ(path string) ([]DeadLetterEntry, error) {
	cleanPath, err := normalizeDLQPath(path)
	if err != nil {
		return nil, err
	}
	var entries []DeadLetterEntry
	lockErr := withDLQFileLock(cleanPath, false, func() error {
		var readErr error
		entries, _, readErr = readDLQEntriesWithRawLocked(cleanPath)
		return readErr
	})
	if lockErr != nil {
		return nil, lockErr
	}
	return entries, nil
}

// WriteDLQAtomic atomically writes entries to path as JSONL using fileutil.WriteDurableSecureFile.
func WriteDLQAtomic(path string, entries []DeadLetterEntry) error {
	cleanPath, err := normalizeDLQPath(path)
	if err != nil {
		return err
	}
	return withDLQFileLock(cleanPath, true, func() error {
		return writeDLQAtomicLocked(cleanPath, entries)
	})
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
	out := secretpatterns.RedactCredentialPatterns(s, secretpatterns.CredentialTextPatterns{
		URLUserInfo: reURLUserInfo, WebhookPath: reWebhookPath, TelegramBotPath: reTelegramBotPath,
		QuerySecret: reQuerySecret, AuthScheme: reAuthScheme,
	})
	out = reAuthHeader.ReplaceAllString(out, "${1}"+RedactedValue)
	out = reInlineSecret.ReplaceAllString(out, "${1}${2}"+RedactedValue)
	return out
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return secretpatterns.ContainsSensitiveKeyFragment(lower, sensitiveKeyFragments)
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
// In live mode it serializes snapshot + merge + atomic rewrite with concurrent EgressRouter writes
// so newly appended dead-letter entries are never lost or corrupted.
func ReplayDLQ(ctx context.Context, opts DLQReplayOptions) (DLQReplayResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanPath, err := normalizeDLQPath(opts.DLQPath)
	if err != nil {
		return DLQReplayResult{}, err
	}

	var (
		snapshotEntries  []DeadLetterEntry
		snapshotRawLines []string
	)
	if lockErr := withDLQFileLock(cleanPath, false, func() error {
		var readErr error
		snapshotEntries, snapshotRawLines, readErr = readDLQEntriesWithRawLocked(cleanPath)
		return readErr
	}); lockErr != nil {
		return DLQReplayResult{}, lockErr
	}

	filterCh := normalizeChannel(opts.Channel)
	res := DLQReplayResult{
		DLQPath: opts.DLQPath,
		Channel: string(filterCh),
		DryRun:  opts.DryRun,
	}

	if opts.DryRun {
		matched := FilterDLQEntries(snapshotEntries, filterCh, 0)
		res.Total = len(matched)
		res.Remaining = len(snapshotEntries)
		return res, nil
	}
	if len(snapshotEntries) == 0 {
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

	remaining, replayedSuccessCounts, updatedByRawLine := dispatchSnapshotEntries(ctx, router, snapshotEntries, snapshotRawLines, filterCh, nowFn, &res)

	if lockErr := withDLQFileLock(cleanPath, true, func() error {
		currentEntries, currentRawLines, readErr := readDLQEntriesWithRawLocked(cleanPath)
		if readErr != nil {
			return readErr
		}
		merged := mergeReplayedDLQ(snapshotRawLines, remaining, replayedSuccessCounts, updatedByRawLine, currentEntries, currentRawLines)
		res.Remaining = len(merged)
		return writeDLQAtomicLocked(cleanPath, merged)
	}); lockErr != nil {
		return DLQReplayResult{}, lockErr
	}
	return res, nil
}

func dispatchSnapshotEntries(
	ctx context.Context,
	router *EgressRouter,
	snapshotEntries []DeadLetterEntry,
	snapshotRawLines []string,
	filterCh Channel,
	nowFn func() time.Time,
	res *DLQReplayResult,
) ([]DeadLetterEntry, map[string]int, map[string][]DeadLetterEntry) {
	remaining := make([]DeadLetterEntry, 0, len(snapshotEntries))
	replayedSuccessCounts := make(map[string]int)
	updatedByRawLine := make(map[string][]DeadLetterEntry)

	for idx, entry := range snapshotEntries {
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
			rawLine := snapshotRawLines[idx]
			updatedByRawLine[rawLine] = append(updatedByRawLine[rawLine], updated)
			continue
		}
		res.Replayed++
		replayedSuccessCounts[snapshotRawLines[idx]]++
	}
	return remaining, replayedSuccessCounts, updatedByRawLine
}

func mergeReplayedDLQ(
	snapshotRawLines []string,
	remaining []DeadLetterEntry,
	replayedSuccessCounts map[string]int,
	updatedByRawLine map[string][]DeadLetterEntry,
	currentEntries []DeadLetterEntry,
	currentRawLines []string,
) []DeadLetterEntry {
	if hasExactPrefix(currentRawLines, snapshotRawLines) {
		merged := slices.Clone(remaining)
		if len(currentEntries) > len(snapshotRawLines) {
			merged = append(merged, currentEntries[len(snapshotRawLines):]...)
		}
		return merged
	}

	merged := make([]DeadLetterEntry, 0, len(currentEntries))
	for idx, curEntry := range currentEntries {
		rawLine := currentRawLines[idx]
		if replayedSuccessCounts[rawLine] > 0 {
			replayedSuccessCounts[rawLine]--
			continue
		}
		if queue := updatedByRawLine[rawLine]; len(queue) > 0 {
			merged = append(merged, queue[0])
			updatedByRawLine[rawLine] = queue[1:]
			continue
		}
		merged = append(merged, curEntry)
	}
	return merged
}

func hasExactPrefix(currentRawLines, snapshotRawLines []string) bool {
	if len(currentRawLines) < len(snapshotRawLines) {
		return false
	}
	for i := range snapshotRawLines {
		if currentRawLines[i] != snapshotRawLines[i] {
			return false
		}
	}
	return true
}
