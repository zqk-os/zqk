// Package storage: object WAL (write-ahead log) for Option B write-behind.
// Provides durability and crash recovery for create/update/delete before background persist.

package wal

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/walutil"
)

const (
	ObjectWALFileName        = "object.wal"
	ObjectWALCheckpointExt   = ".checkpoint"
	LegacyObjectWALFileName  = "object_wal"     // pre-rename; migrated on first open
	LegacyObjectWALFileName2 = "object_wal.wal" // after first consistency rename; migrated to object.wal
	// MaxWALLineSize is the maximum supported line length when reading the WAL.
	// Records can contain base64-encoded YAML (data_base64); default bufio.Scanner limit (64KB) is too small.
	MaxWALLineSize = 2 * 1024 * 1024 // 2 MiB per line
	// DefaultWALScanBufferSize is the initial allocation size for WAL scanner and tail read buffers (64 KiB).
	DefaultWALScanBufferSize = 64 * 1024

	objectWALFileName        = ObjectWALFileName
	objectWALCheckpointExt   = ObjectWALCheckpointExt
	legacyObjectWALFileName  = LegacyObjectWALFileName
	legacyObjectWALFileName2 = LegacyObjectWALFileName2
	maxWALLineSize           = MaxWALLineSize
	defaultWALScanBufferSize = DefaultWALScanBufferSize
)

// walReplayIdle memos a ReplayWALChunk pass so idle polls skip Open while the WAL stamp
// and appliedSeq have not moved.
type walReplayIdle struct {
	appliedSeq int64
	hitLimit   bool
}

var objectWALReplayMemo stampmemo.Table[walReplayIdle]

// WALRecord is one log entry: create, update, or delete.
type WALRecord struct {
	Op      string `json:"op"` // "create", "update", "delete"
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Seq     int64  `json:"seq"`
	DataB64 string `json:"data_base64,omitempty"` // base64-encoded YAML for create/update
}

// ObjectWAL is an append-only write-ahead log for object write-behind.
// Thread-safe: Append and Sync may be called concurrently; Replay during init only.
type ObjectWAL struct {
	mu          sync.Mutex
	file        *fileutil.File
	bw          *bufio.Writer
	path        string
	ckPath      string
	nextSeq     int64
	projectRoot string
}

// legacyWALPathWithContent returns the path to a legacy WAL file that exists and has non-zero size,
// preferring object_wal.wal over object_wal. Empty string if none.
func legacyWALPathWithContent(dir string) string {
	for _, legacyName := range []string{legacyObjectWALFileName2, legacyObjectWALFileName} {
		legacy := filepath.Join(dir, legacyName)
		if st, err := fileutil.Stat(legacy); err == nil && st.Size() > 0 {
			return legacy
		}
	}
	return ""
}

// migrateObjectWALToCanonicalNames renames legacy WAL files to object.wal / object.wal.checkpoint.
// Handles: object_wal (original), object_wal.wal (after first consistency rename). Idempotent.
func migrateObjectWALToCanonicalNames(projectRoot string) error {
	if projectRoot == emptyValue {
		return nil
	}
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir)
	canonical := filepath.Join(dir, objectWALFileName)
	ckCanonical := canonical + objectWALCheckpointExt
	if st, err := fileutil.Stat(canonical); err == nil {
		if st.Size() > 0 {
			return nil
		}
		// Empty object.wal blocks the rename below: something (e.g. recycle/touch) created the
		// canonical name before legacy could be migrated, leaving both object.wal (empty) and
		// object_wal (data). Drop the stale empty pair so legacy can become canonical.
		if legacyWALPathWithContent(dir) != emptyValue {
			logging.LogSwallowedError(fileutil.RemoveFile(canonical))
			logging.LogSwallowedError(fileutil.RemoveFile(ckCanonical))
		} else {
			return nil
		}
	}

	for _, legacyName := range []string{legacyObjectWALFileName2, legacyObjectWALFileName} {
		legacy := filepath.Join(dir, legacyName)
		if _, err := fileutil.Stat(legacy); err != nil {
			continue
		}
		if err := fileutil.Rename(legacy, canonical); err != nil {
			return errfmt.Errorf(ConstStreamMigrateObjectWalRenameStrToStrErr, legacyName, objectWALFileName, err)
		}
		ckLegacy := legacy + objectWALCheckpointExt
		if _, err := fileutil.Stat(ckLegacy); err == nil {
			var err_swallow_40 = fileutil.Rename(ckLegacy, ckCanonical)
			if err_swallow_40 != nil {
				logging.LogSwallowedError(

					// NewObjectWAL creates or opens the WAL under projectRoot/.zqk/wal/object.wal.
					// Migrates legacy object_wal or object_wal.wal to object.wal if present.
					// Caller must call Close when done. Replay (if any) should be done after construction
					// before appending new records.
					err_swallow_40)
			}
		}
		return nil
	}
	return nil
}

// sanitizeTornTailOnOpen inspects the WAL file before opening in append mode.
// If an abrupt process crash or power loss left an incomplete/torn line at EOF
// (without trailing newline), this truncates the file back to the last valid newline
// so subsequent writes do not get merged with torn bytes (CRIT-CEF-R14-RCV-CRASH-REPLAY-001).
func sanitizeTornTailOnOpen(path string) error {
	f, err := fileutil.OpenFile(path, fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	if size == 0 {
		return nil
	}

	lastByte := make([]byte, 1)
	if _, err := f.ReadAt(lastByte, size-1); err != nil {
		return err
	}
	if lastByte[0] == '\n' {
		return nil
	}

	chunkSize := int64(DefaultWALScanBufferSize)
	if chunkSize > size {
		chunkSize = size
	}
	buf := make([]byte, chunkSize)
	offset := size - chunkSize
	if _, err := f.ReadAt(buf, offset); err != nil {
		return err
	}

	lastNewlineIdx := bytes.LastIndexByte(buf, '\n')
	var truncatePos int64
	if lastNewlineIdx >= 0 {
		truncatePos = offset + int64(lastNewlineIdx) + 1
	} else {
		for offset > 0 {
			nextChunk := chunkSize
			if nextChunk > offset {
				nextChunk = offset
			}
			offset -= nextChunk
			buf = make([]byte, nextChunk)
			if _, err := f.ReadAt(buf, offset); err != nil {
				return err
			}
			idx := bytes.LastIndexByte(buf, '\n')
			if idx >= 0 {
				truncatePos = offset + int64(idx) + 1
				break
			}
		}
	}

	return f.Truncate(truncatePos)
}

func NewObjectWAL(projectRoot string) (*ObjectWAL, error) {
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf(ConstStreamObjectWalRequiresNonEmptyProjectRoot)
	}
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		return nil, errfmt.Newf(ConstStreamCreateWalDir).Wrap(err)
	}
	if err := migrateObjectWALToCanonicalNames(projectRoot); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, objectWALFileName)
	ckPath := path + objectWALCheckpointExt

	if err := sanitizeTornTailOnOpen(path); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error("failed to sanitize torn WAL tail on open", err).Log()
	}

	f, err := fileutil.OpenFile(path, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return nil, errfmt.Newf("open WAL file").Wrap(err)
	}

	// Initialize nextSeq from file (count lines or read last seq). For simplicity we use
	// a checkpoint file that stores last written seq; on create we set nextSeq from
	// last line in file or 0. We'll set nextSeq from ReadLastSeq on startup.
	w := &ObjectWAL{
		file:        f,
		bw:          bufio.NewWriter(f),
		path:        path,
		ckPath:      ckPath,
		projectRoot: projectRoot,
	}
	w.seedNextSeq()
	return w, nil
}

// seedNextSeq sets nextSeq above both the highest seq in the WAL file and the applied
// checkpoint. Compaction can leave the file empty while applied_seq stays high; reusing
// seqs at or below it makes replay and compaction treat unapplied records as applied.
// Call with w.mu held or during init before any Append.
func (w *ObjectWAL) seedNextSeq() {
	lastSeq, seqErr := w.readLastSeqFromFile()
	if seqErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error(ConstStreamSwallowedErrorValN, seqErr).Log()
	}
	appliedSeq, ckErr := ReadAppliedSeq(w.projectRoot)
	if ckErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error(ConstStreamSwallowedErrorValN, ckErr).Log()
	}
	atomic.StoreInt64(&w.nextSeq, max(lastSeq, appliedSeq)+1)
}

// readLastSeqFromFile scans the WAL file and returns the highest seq (0 if empty or error).
// Supports v1, v2 single, and v2 batch lines. Call with w.mu held or during init before any Append.
func (w *ObjectWAL) readLastSeqFromFile() (int64, error) {
	var last int64
	err := walutil.ScanFileLines(w.path, maxWALLineSize, func(line []byte) {
		seq := getMaxSeqFromLine(line)
		if seq > last {
			last = seq
		}
	})
	return last, err
}

// Append appends a record to the WAL and assigns Seq. Uses compact v2 format (short keys, positional payload for known kinds). Does not sync; call Sync for durability.
// Rejects records with object ID longer than validation.MaxObjectIDLength or marshalled line larger than maxWALLineSize (see WAL_LONG_RECORD_SAFEGUARDS.md).
func (w *ObjectWAL) Append(rec *WALRecord) error {
	if len(rec.ID) > validation.MaxObjectIDLength {
		return errfmt.Errorf(ConstStreamWalRecordObjectIdLengthIntExceedsMaxIntKindStr, len(rec.ID), validation.MaxObjectIDLength, rec.Kind)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	seq := atomic.AddInt64(&w.nextSeq, 1) - 1
	rec.Seq = seq
	line, err := marshalCompactRecord(rec)
	if err != nil {
		return errfmt.Newf(ConstStreamMarshalWalRecord).Wrap(err)
	}
	if len(line) > maxWALLineSize {
		return errfmt.Errorf(ConstStreamWalRecordMarshalledSizeIntExceedsMaxLineSizeInt, len(line), maxWALLineSize, rec.Kind, rec.ID)
	}
	if w.bw == nil || w.file == nil {
		return errfmt.Errorf("WAL closed; reopen required before append")
	}
	if _, err := w.bw.Write(line); err != nil {
		return errfmt.Newf("write WAL").Wrap(err)
	}
	if err := w.bw.WriteByte('\n'); err != nil {
		return errfmt.Newf(ConstStreamWriteWalNewline).Wrap(err)
	}
	return nil
}

// ValidateRecordSize checks whether an object's marshalled YAML payload fits within
// MaxWALLineSize when encoded as a compact WAL record. Create and import paths call
// this upfront so oversized objects are rejected before persisting to CAS rather than
// succeeding on create/import and failing every subsequent Update when written to WAL.
func ValidateRecordSize(op, kind, id string, yamlData []byte) error {
	if len(yamlData) == 0 {
		return nil
	}
	// Fast path: payloads under 512 KiB with normal metadata cannot exceed the 2 MiB WAL line cap.
	if len(yamlData) <= maxWALLineSize/4 && len(kind)+len(id) <= 1024 {
		return nil
	}
	rec := &WALRecord{
		Op:      op,
		Kind:    kind,
		ID:      id,
		Seq:     1,
		DataB64: base64.StdEncoding.EncodeToString(yamlData),
	}
	line, err := marshalCompactRecord(rec)
	if err != nil {
		return errfmt.Newf(ConstStreamMarshalWalRecord).Wrap(err)
	}
	if len(line) > maxWALLineSize {
		return errfmt.Errorf(ConstStreamWalRecordMarshalledSizeIntExceedsMaxLineSizeInt, len(line), maxWALLineSize, kind, id)
	}
	return nil
}

// AppendBatch appends multiple records in one WAL line (v2 batch format). Assigns sequential Seq to each record. Does not sync; call Sync for durability.
// Rejects if any record has object ID longer than validation.MaxObjectIDLength or if the marshalled batch line would exceed maxWALLineSize.
func (w *ObjectWAL) AppendBatch(recs []*WALRecord) error {
	if len(recs) == 0 {
		return nil
	}
	for _, rec := range recs {
		if len(rec.ID) > validation.MaxObjectIDLength {
			idPreview := rec.ID
			if len(idPreview) > 64 {
				idPreview = idPreview[:64] + "..."
			}
			return errfmt.Errorf(ConstStreamWalBatchRecordObjectIdLengthIntExceedsMaxIntKind, len(rec.ID), validation.MaxObjectIDLength, rec.Kind, idPreview)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range recs {
		recs[i].Seq = atomic.AddInt64(&w.nextSeq, 1) - 1
	}
	line, err := marshalCompactBatch(recs)
	if err != nil {
		return errfmt.Newf(ConstStreamMarshalWalBatch).Wrap(err)
	}
	if len(line) > maxWALLineSize {
		return errfmt.Errorf(ConstStreamWalBatchMarshalledSizeIntExceedsMaxLineSizeInt, len(line), maxWALLineSize, len(recs))
	}
	if w.bw == nil || w.file == nil {
		return errfmt.Errorf("WAL closed; reopen required before append")
	}
	if _, err := w.bw.Write(line); err != nil {
		return errfmt.Newf(ConstStreamWriteWalBatch).Wrap(err)
	}
	if err := w.bw.WriteByte('\n'); err != nil {
		return errfmt.Newf(ConstStreamWriteWalNewline).Wrap(err)
	}
	return nil
}

// Sync flushes the buffer and syncs the WAL file to disk.
func (w *ObjectWAL) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bw == nil || w.file == nil {
		return errfmt.Errorf("WAL closed; reopen required before sync")
	}
	if err := w.bw.Flush(); err != nil {
		return err
	}
	return w.file.Sync()
}

// AppendWithSync appends a record to the WAL and immediately syncs to disk (fsync).
func (w *ObjectWAL) AppendWithSync(rec *WALRecord) error {
	if err := w.Append(rec); err != nil {
		return err
	}
	return w.Sync()
}

// AppendBatchWithSync appends multiple records and immediately syncs to disk (fsync).
func (w *ObjectWAL) AppendBatchWithSync(records []*WALRecord) error {
	if err := w.AppendBatch(records); err != nil {
		return err
	}
	return w.Sync()
}

// Close closes the WAL file (flushes first). Idempotent.
// Flush errors are returned (CEF E:F-REL-003 / BLI-CEF-R2-REL-WAL-CLOSE).
func (w *ObjectWAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closeLocked()
}

func (w *ObjectWAL) closeLocked() error {
	if w.file == nil {
		return nil
	}
	err := walutil.CloseAfterFlush(w.bw, w.file)
	w.file = nil
	w.bw = nil
	return err
}

func (w *ObjectWAL) reopenLocked() error {
	f, err := fileutil.OpenFile(w.path, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf("open WAL file").Wrap(err)
	}
	w.file = f
	w.bw = bufio.NewWriter(f)
	w.seedNextSeq()
	return nil
}

// ReopenAfterCompact reopens the WAL path after CompactWAL renamed a new file into place.
// Prefer CompactInPlace from TryCompactWAL so Close+rename+reopen stay under w.mu.
func (w *ObjectWAL) ReopenAfterCompact() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.closeLocked(); err != nil {
		return err
	}
	return w.reopenLocked()
}

// CompactInPlace closes the write FD, runs CompactWAL (path rename), and reopens on the same
// *ObjectWAL while holding w.mu so concurrent Append/Sync cannot write to a deleted inode.
func (w *ObjectWAL) CompactInPlace(projectRoot string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.closeLocked(); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error(ErrMsgSwallowedError, err).Log()
	}
	compactErr := CompactWAL(projectRoot)
	if reopenErr := w.reopenLocked(); reopenErr != nil {
		if compactErr != nil {
			return compactErr
		}
		return reopenErr
	}
	return compactErr
}

// GetCheckpointPath returns the checkpoint file path (for tests or external tools).
func (w *ObjectWAL) GetCheckpointPath() string { return w.ckPath }

// GetPath returns the WAL file path.
func (w *ObjectWAL) GetPath() string { return w.path }

// ReadAppliedSeq returns the last applied sequence number from the checkpoint file (0 if missing).
func ReadAppliedSeq(projectRoot string) (int64, error) {
	if projectRoot == emptyValue {
		return 0, nil
	}
	logging.LogSwallowedError(migrateObjectWALToCanonicalNames(projectRoot))
	path := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, objectWALFileName+objectWALCheckpointExt)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return 0, nil // Empty file, treat as missing
	}
	var v struct {
		AppliedSeq int64 `json:"applied_seq"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return 0, err
	}
	return v.AppliedSeq, nil
}

// WriteAppliedSeq writes the applied sequence to the checkpoint file (used by worker after apply).
func WriteAppliedSeq(projectRoot string, seq int64) error {
	if projectRoot == emptyValue {
		return nil
	}
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, objectWALFileName+objectWALCheckpointExt)
	data, err := json.Marshal(struct {
		AppliedSeq int64 `json:"applied_seq"`
	}{AppliedSeq: seq})
	if err != nil {
		return err
	}
	return fileutil.WriteDurableSecureFile(path, data)
}

// Replay reads the WAL from the beginning and calls fn for each record with seq > appliedSeq.
// Does not modify the WAL. Call before starting the background worker (e.g. on startup).
func ReplayWAL(projectRoot string, appliedSeq int64, fn func(rec *WALRecord) error) error {
	_, _, err := ReplayWALChunk(projectRoot, appliedSeq, 0, fn) // 0 = no limit
	return err
}

func rememberWALReplayIdle(path string, stamp stampmemo.Stamp, appliedSeq int64, hitLimit bool) {
	if _, err := objectWALReplayMemo.Load(path, stamp, func() (walReplayIdle, error) {
		return walReplayIdle{appliedSeq: appliedSeq, hitLimit: hitLimit}, nil
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}

// ReplayWALChunk replays up to limit records (seq > appliedSeq) from the WAL, calling fn for each.
// If limit <= 0, replays all. Returns (replayedCount, lastSeq, err).
// Use for chunked replay: replay N, process buffer, then call again with updated appliedSeq.
func ReplayWALChunk(projectRoot string, appliedSeq int64, limit int, fn func(rec *WALRecord) error) (replayed int, lastSeq int64, err error) {
	if projectRoot == emptyValue {
		return 0, appliedSeq, nil
	}
	logging.LogSwallowedError(migrateObjectWALToCanonicalNames(projectRoot))
	path := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, objectWALFileName)
	stamp := stampmemo.Of(path)
	if idle, ok := objectWALReplayMemo.Peek(path, stamp); ok && !idle.hitLimit && appliedSeq >= idle.appliedSeq {
		return 0, appliedSeq, nil
	}
	f, err := fileutil.Open(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			rememberWALReplayIdle(path, stamp, appliedSeq, false)
			return 0, appliedSeq, nil
		}
		return 0, appliedSeq, err
	}
	defer f.Close()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	sc := bufio.NewScanner(f)
	buf := make([]byte, 0, DefaultWALScanBufferSize)
	sc.Buffer(buf, maxWALLineSize)
	for sc.Scan() {
		if limit > 0 && replayed >= limit {
			rememberWALReplayIdle(path, stamp, appliedSeq, true)
			return replayed, lastSeq, nil
		}

		lineBytes := sc.Bytes()
		maxSeq := getMaxSeqFromLine(lineBytes)
		if maxSeq > 0 && maxSeq <= appliedSeq {
			continue
		}

		records, err := parseWALLine(lineBytes)
		if err != nil {
			quarantineFile := quarantineCorruptWALLines(path, "corrupt_wal_replay", [][]byte{lineBytes})
			StorageLog(logger).Warn(LogEventStorageObjectWALReplaySkipLineWarn).
				String("line", sc.Text()).
				String("quarantine_file", quarantineFile).
				WithError(err).
				Log()
			continue
		}
		for _, rec := range records {
			if rec.Seq <= appliedSeq {
				continue
			}
			if err := fn(rec); err != nil {
				return replayed, rec.Seq, errfmt.Errorf(ConstStreamReplayRecordSeqIntErr, rec.Seq, err)
			}
			replayed++
			lastSeq = rec.Seq
		}
	}
	if err := sc.Err(); err != nil {
		return replayed, lastSeq, err
	}
	if replayed > 0 && limit <= 0 {
		StorageLog(logger).Info(LogEventStorageObjectWALReplayCompletedInfo).
			Int(ConstStreamRecordsApplied, replayed).
			ProjectRoot(projectRoot).
			Log()
	}
	rememberWALReplayIdle(path, stamp, appliedSeq, false)
	return replayed, lastSeq, nil
}

// DecodeRecordData returns the decoded YAML bytes for a create/update record.
func (r *WALRecord) DecodeRecordData() ([]byte, error) {
	if r.DataB64 == emptyValue {
		return nil, nil
	}
	return base64.StdEncoding.DecodeString(r.DataB64)
}

// GetWALPath returns the path to the object WAL file for the given project root.
func GetWALPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, objectWALFileName)
}

type compactWALScanResult struct {
	unappliedRecords []WALRecord
	corruptLines     [][]byte
	totalLines       int64
	totalRecords     int64
	keptCount        int64
	minSeq           int64
	maxSeq           int64
}

func quarantineCorruptWALLines(walPath, prefix string, lines [][]byte) string {
	quarantineDir := filepath.Join(filepath.Dir(walPath), "quarantine")
	logging.LogSwallowedError(fileutil.EnsureDir(quarantineDir))
	quarantineFile := filepath.Join(quarantineDir, fmt.Sprintf("%s_%d.log", prefix, time.Now().UnixNano()))
	var qBuf bytes.Buffer
	for _, cl := range lines {
		qBuf.Write(cl)
		qBuf.WriteByte('\n')
	}
	logging.LogSwallowedError(fileutil.WriteFile(quarantineFile, qBuf.Bytes(), paths.FilePerm644))
	return quarantineFile
}

func scanWALForCompaction(walFile *fileutil.File, appliedSeq int64, logger logging.Logger) (compactWALScanResult, error) {
	var res compactWALScanResult
	scanner := bufio.NewScanner(walFile)
	buf := make([]byte, 0, DefaultWALScanBufferSize)
	scanner.Buffer(buf, maxWALLineSize)

	for scanner.Scan() {
		res.totalLines++
		lineBytes := scanner.Bytes()
		records, err := parseWALLine(lineBytes)
		if err != nil {
			res.corruptLines = append(res.corruptLines, append([]byte(nil), lineBytes...))
			StorageLog(logger).Warn(LogEventStorageObjectWALCompactionSkipLineWarn).
				Int("line_number", int(res.totalLines)).
				WithError(err).
				Log()
			continue
		}
		for _, rec := range records {
			res.totalRecords++
			if rec.Seq > res.maxSeq {
				res.maxSeq = rec.Seq
			}
			if res.minSeq == 0 || rec.Seq < res.minSeq {
				res.minSeq = rec.Seq
			}
			if rec.Seq > appliedSeq {
				res.unappliedRecords = append(res.unappliedRecords, *rec)
				res.keptCount++
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return res, errfmt.Newf(ConstStreamFailedToReadWalFile).Wrap(err)
	}
	return res, nil
}

func writeCompactedWALTempFile(tempPath string, records []WALRecord) error {
	tempFile, err := fileutil.OpenFile(tempPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_TRUNC, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToCreateTempWalFile).Wrap(err)
	}
	cleanupOnErr := func(wrapMsg string, cause error) error {
		logging.LogSwallowedError(tempFile.Close())
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		return errfmt.Newf(wrapMsg).Wrap(cause)
	}

	writer := bufio.NewWriter(tempFile)
	for _, rec := range records {
		line, err := marshalCompactRecord(&rec)
		if err != nil {
			return cleanupOnErr(ConstStreamFailedToMarshalWalRecord, err)
		}
		if _, err := writer.Write(line); err != nil {
			return cleanupOnErr(ConstStreamFailedToWriteWalRecord, err)
		}
		if err := writer.WriteByte('\n'); err != nil {
			return cleanupOnErr(ConstStreamFailedToWriteWalNewline, err)
		}
	}

	if err := writer.Flush(); err != nil {
		return cleanupOnErr(ConstStreamFailedToFlushWalFile, err)
	}
	if err := tempFile.Sync(); err != nil {
		return cleanupOnErr(ConstStreamFailedToSyncWalFile, err)
	}
	if err := tempFile.Close(); err != nil {
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		return errfmt.Newf(ConstStreamFailedToCloseTempWalFile).Wrap(err)
	}
	return nil
}

// CompactWAL removes applied entries from the WAL file, keeping only unapplied entries.
// This reduces WAL file size by removing entries that have already been processed.
// Callers that hold a live ObjectWAL write FD MUST Close (or use TryCompactWAL) before
// CompactWAL: os.Rename replaces the path and leaves open FDs on the deleted inode.
func CompactWAL(projectRoot string) error {
	if projectRoot == emptyValue {
		return errfmt.Errorf(ConstStreamProjectRootRequiredForWalCompaction)
	}
	if err := migrateObjectWALToCanonicalNames(projectRoot); err != nil {
		return err
	}

	appliedSeq, err := ReadAppliedSeq(projectRoot)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToReadCheckpoint).Wrap(err)
	}

	walPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, objectWALFileName)
	walFile, err := fileutil.Open(walPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil // No WAL file, nothing to compact
		}
		return errfmt.Newf(ConstStreamFailedToOpenWalFile).Wrap(err)
	}
	defer func() { logging.LogSwallowedError(walFile.Close()) }()

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	scanRes, err := scanWALForCompaction(walFile, appliedSeq, logger)
	if err != nil {
		return err
	}

	if appliedSeq == 0 && scanRes.totalRecords > 0 {
		StorageLog(logger).Warn(LogEventStorageObjectWALCompactionAppliedSeqZeroWarn).
			Int("total_records", int(scanRes.totalRecords)).
			Int("wal_lines", int(scanRes.totalLines)).
			Log()
	}

	// If all entries are unapplied, no compaction needed (keep only when line count matches record count and all kept)
	if scanRes.keptCount == scanRes.totalRecords && scanRes.totalRecords > 0 {
		StorageLog(logger).Info(LogEventStorageObjectWALCompactionNoRemovableInfo).
			Int("total_records", int(scanRes.totalRecords)).
			Int("applied_seq", int(appliedSeq)).
			Int("min_seq", int(scanRes.minSeq)).
			Int("max_seq", int(scanRes.maxSeq)).
			String("hint", ConstStreamToReduceWalSizeRunTheSchedulerSoTheWriteBehind).
			Log()
		return nil
	}

	tempPath := walPath + ".tmp"
	if err := writeCompactedWALTempFile(tempPath, scanRes.unappliedRecords); err != nil {
		return err
	}

	if err := fileutil.Rename(tempPath, walPath); err != nil {
		logging.LogSwallowedError(fileutil.RemoveFile(tempPath))
		return errfmt.Newf(ConstStreamFailedToReplaceWalFile).Wrap(err)
	}
	logging.LogSwallowedError(fileutil.SyncDir(filepath.Dir(walPath)))

	if len(scanRes.corruptLines) > 0 {
		quarantineFile := quarantineCorruptWALLines(walPath, "corrupt_wal", scanRes.corruptLines)
		StorageLog(logger).Warn("Quarantined corrupted WAL records during compaction").
			Int("corrupted_records", len(scanRes.corruptLines)).
			String("quarantine_file", quarantineFile).
			Log()
	}

	StorageLog(logger).Info(LogEventStorageObjectWALCompactionCompletedInfo).
		Int("total_records", int(scanRes.totalRecords)).
		Int(ConstStreamRemovedEntries, int(scanRes.totalRecords-scanRes.keptCount)).
		Int("kept_entries", int(scanRes.keptCount)).
		Int("applied_seq", int(appliedSeq)).
		Log()

	return nil
}

// ReadLastSeqFromTail seeks to the end of the WAL to read the last sequence number without scanning the entire file (K:F-L-PERFORMANCE-002).
func ReadLastSeqFromTail(projectRoot string) (int64, error) {
	walPath := GetWALPath(projectRoot)
	f, err := fileutil.Open(walPath)
	if err != nil {
		return 0, err
	}
	defer func() { logging.LogSwallowedError(f.Close()) }()

	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return 0, err
	}

	readSize := int64(DefaultWALScanBufferSize)
	if st.Size() < readSize {
		readSize = st.Size()
	}
	offset := st.Size() - readSize
	if _, err := f.Seek(offset, 0); err != nil {
		return 0, err
	}

	scanner := bufio.NewScanner(f)
	buf := make([]byte, 0, DefaultWALScanBufferSize)
	scanner.Buffer(buf, maxWALLineSize)
	var lastSeq int64
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if seq := getMaxSeqFromLine(line); seq > lastSeq {
			lastSeq = seq
		}
	}
	return lastSeq, scanner.Err()
}
