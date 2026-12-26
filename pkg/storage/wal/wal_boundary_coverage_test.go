package wal

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func makeWALDirForBoundaryTest(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	return dir
}

func writeNonEmptyDirBlocker(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "blocker"), []byte("x"), paths.FilePerm600))
}

func makeFileBlockerRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("not-a-dir"), paths.FilePerm600))
	return root
}

func mustCloseTestWAL(t *testing.T, w *ObjectWAL) {
	t.Helper()
	require.NoError(t, w.Close())
}

func openTestObjectWAL(t *testing.T) (string, *ObjectWAL) {
	t.Helper()
	root := t.TempDir()
	w, err := NewObjectWAL(root)
	require.NoError(t, err)
	return root, w
}

func TestValidateRecordSize_BoundaryAndAdversarial(t *testing.T) {
	require.NoError(t, ValidateRecordSize("create", "goal", "G-1", nil))
	require.NoError(t, ValidateRecordSize("create", "goal", "G-1", []byte("id: G-1\n")))

	medium := bytes.Repeat([]byte("a"), maxWALLineSize/4+128)
	require.NoError(t, ValidateRecordSize("update", "goal", "G-2", medium))

	longID := strings.Repeat("k", 1100)
	require.NoError(t, ValidateRecordSize("create", "goal", longID, []byte("id: G-3\n")))

	oversized := bytes.Repeat([]byte("z"), maxWALLineSize)
	err := ValidateRecordSize("create", "goal", "G-BIG", oversized)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds")

	badAuditYAML := append([]byte(":\t:\n\t["), bytes.Repeat([]byte(" "), maxWALLineSize/4+64)...)
	err = ValidateRecordSize("create", objects.KindAuditEvent, "AE-BAD", badAuditYAML)
	require.Error(t, err)
}

func TestCompactEncoding_AdversarialPayloads(t *testing.T) {
	enc, err := encodePayloadCompact(objects.KindAuditEvent, nil)
	require.NoError(t, err)
	require.Empty(t, enc)

	_, err = encodePayloadCompact(objects.KindAuditEvent, []byte(":\t:\n\t["))
	require.Error(t, err)

	_, err = encodePayloadCompact(objects.KindAuditEvent, []byte("metadata:\n  1: unmarshalable\n"))
	require.Error(t, err)

	dec, err := decodePayloadCompact(objects.KindAuditEvent, "")
	require.NoError(t, err)
	require.Nil(t, dec)

	_, err = decodePayloadCompact("goal", "!!!invalid-base64!!!")
	require.Error(t, err)

	badJSONB64 := base64.StdEncoding.EncodeToString([]byte("not-json-array"))
	_, err = decodePayloadCompact(objects.KindAuditEvent, badJSONB64)
	require.Error(t, err)

	shortArrB64 := base64.StdEncoding.EncodeToString([]byte(`["AE-1","audit_event",""]`))
	yamlOut, err := decodePayloadCompact(objects.KindAuditEvent, shortArrB64)
	require.NoError(t, err)
	require.Contains(t, string(yamlOut), "AE-1")

	_, err = marshalCompactRecord(&WALRecord{Op: "create", Kind: "goal", ID: "G1", DataB64: "!!!bad!!!"})
	require.Error(t, err)
	badAuditB64 := base64.StdEncoding.EncodeToString([]byte(":\t:\n\t["))
	_, err = marshalCompactRecord(&WALRecord{Op: "create", Kind: objects.KindAuditEvent, ID: "AE1", DataB64: badAuditB64})
	require.Error(t, err)

	_, err = marshalCompactBatch(nil)
	require.Error(t, err)
	_, err = marshalCompactBatch([]*WALRecord{{Op: "create", Kind: "goal", ID: "G1", DataB64: "!!!bad!!!"}})
	require.Error(t, err)
	_, err = marshalCompactBatch([]*WALRecord{{Op: "create", Kind: objects.KindAuditEvent, ID: "AE1", DataB64: badAuditB64}})
	require.Error(t, err)

	require.Equal(t, int64(42), getMaxSeqFromLine([]byte(`{"s": 	42,"o":"c"}`)))

	mixedBatch := []byte(`["bad-element",{"o":"c","k":"goal","i":"G1","s":1,"d":"!!!"},{"o":"c","k":"goal","i":"G2","s":2}]`)
	recs, err := parseWALLine(mixedBatch)
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Equal(t, "G2", recs[0].ID)

	_, err = parseWALLine([]byte(`["only-invalid-element"]`))
	require.Error(t, err)
	_, err = parseWALLine([]byte(`{"o":"c","k":"goal","i":"G1","s":1,"d":"!!!bad!!!"}`))
	require.Error(t, err)
	_, err = parseWALLine([]byte(`{"kind":"goal","id":"G1","seq":1}`))
	require.Error(t, err)
}

func TestObjectWAL_ClosedAndOversizedBoundaries(t *testing.T) {
	_, w := openTestObjectWAL(t)

	tooLongID := strings.Repeat("x", validation.MaxObjectIDLength+10)
	require.Error(t, w.Append(&WALRecord{Op: "create", Kind: "goal", ID: tooLongID}))
	require.Error(t, w.AppendWithSync(&WALRecord{Op: "create", Kind: "goal", ID: tooLongID}))
	require.Error(t, w.Append(&WALRecord{Op: "create", Kind: "goal", ID: "G1", DataB64: "!!!bad!!!"}))

	oversizedB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), maxWALLineSize))
	require.Error(t, w.Append(&WALRecord{Op: "create", Kind: "goal", ID: "G-BIG", DataB64: oversizedB64}))

	require.Error(t, w.AppendBatch([]*WALRecord{{Op: "create", Kind: "goal", ID: tooLongID}}))
	require.Error(t, w.AppendBatchWithSync([]*WALRecord{{Op: "create", Kind: "goal", ID: tooLongID}}))
	require.Error(t, w.AppendBatch([]*WALRecord{{Op: "create", Kind: "goal", ID: "G1", DataB64: "!!!bad!!!"}}))
	require.Error(t, w.AppendBatch([]*WALRecord{{Op: "create", Kind: "goal", ID: "G-BIG", DataB64: oversizedB64}}))

	mustCloseTestWAL(t, w)
	require.Error(t, w.Append(&WALRecord{Op: "create", Kind: "goal", ID: "G-CLOSED"}))
	require.Error(t, w.AppendBatch([]*WALRecord{{Op: "create", Kind: "goal", ID: "G-CLOSED"}}))
	require.Error(t, w.Sync())

	orphanWAL, err := NewObjectWAL(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, ReleaseObjectWAL("", orphanWAL))
}

func TestObjectWAL_OpenMigrateAndSanitizeFailClosed(t *testing.T) {
	blockedRoot := makeFileBlockerRoot(t)
	_, err := NewObjectWAL(blockedRoot)
	require.Error(t, err)
	_, err = AcquireObjectWAL(blockedRoot)
	require.Error(t, err)
	require.Error(t, WriteAppliedSeq(blockedRoot, 1))

	require.NoError(t, migrateObjectWALToCanonicalNames(""))

	// Empty canonical with no legacy content -> no-op.
	emptyCanonRoot := t.TempDir()
	emptyWalDir := makeWALDirForBoundaryTest(t, emptyCanonRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(emptyWalDir, objectWALFileName), nil, paths.FilePerm600))
	require.NoError(t, migrateObjectWALToCanonicalNames(emptyCanonRoot))

	// Empty canonical + non-empty legacy + checkpoint dir blocker -> migrates WAL, swallows ck rename error.
	migRoot := t.TempDir()
	migDir := makeWALDirForBoundaryTest(t, migRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(migDir, objectWALFileName), nil, paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(migDir, legacyObjectWALFileName), []byte(`{"o":"c","k":"goal","i":"G1","s":1}`+"\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(migDir, legacyObjectWALFileName+objectWALCheckpointExt), []byte(`{"applied_seq":1}`), paths.FilePerm600))
	writeNonEmptyDirBlocker(t, filepath.Join(migDir, objectWALFileName+objectWALCheckpointExt))
	require.NoError(t, migrateObjectWALToCanonicalNames(migRoot))

	// Legacy rename blocked by read-only WAL dir -> fails closed.
	renameFailRoot := t.TempDir()
	renameFailDir := makeWALDirForBoundaryTest(t, renameFailRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(renameFailDir, legacyObjectWALFileName), []byte("data\n"), paths.FilePerm600))
	require.NoError(t, os.Chmod(renameFailDir, 0o500))
	t.Cleanup(func() {
		if chErr := os.Chmod(renameFailDir, paths.DirPerm755); chErr != nil {
			t.Errorf("restore renameFailDir perms: %v", chErr)
		}
	})
	if os.Geteuid() != 0 {
		require.Error(t, migrateObjectWALToCanonicalNames(renameFailRoot))
		_, err = NewObjectWAL(renameFailRoot)
		require.Error(t, err)
		require.Error(t, CompactWAL(renameFailRoot))
	}

	// Directory at WAL path causes sanitizeTornTailOnOpen and NewObjectWAL to fail closed.
	dirWalRoot := t.TempDir()
	dirWalPath := filepath.Join(makeWALDirForBoundaryTest(t, dirWalRoot), objectWALFileName)
	require.NoError(t, fileutil.MkdirAll(dirWalPath, paths.DirPerm755))
	require.Error(t, sanitizeTornTailOnOpen(dirWalPath))
	_, err = NewObjectWAL(dirWalRoot)
	require.Error(t, err)

	// Oversized line triggers readLastSeqFromFile error logging during NewObjectWAL and ReopenAfterCompact.
	hugeLineRoot := t.TempDir()
	hugeWalPath := filepath.Join(makeWALDirForBoundaryTest(t, hugeLineRoot), objectWALFileName)
	hugeLine := append(bytes.Repeat([]byte("x"), maxWALLineSize+128), '\n')
	require.NoError(t, fileutil.WriteFile(hugeWalPath, hugeLine, paths.FilePerm600))
	wHuge, err := NewObjectWAL(hugeLineRoot)
	require.NoError(t, err)
	require.NoError(t, wHuge.ReopenAfterCompact())
	mustCloseTestWAL(t, wHuge)
}

func TestCompactWAL_AndCompactInPlace_FailClosed(t *testing.T) {
	// Corrupt checkpoint JSON fails ReadAppliedSeq and CompactWAL.
	badCkRoot := t.TempDir()
	badCkDir := makeWALDirForBoundaryTest(t, badCkRoot)
	ckPath := filepath.Join(badCkDir, objectWALFileName+objectWALCheckpointExt)
	require.NoError(t, fileutil.WriteFile(ckPath, []byte("{bad-json"), paths.FilePerm600))
	require.Error(t, CompactWAL(badCkRoot))

	// Checkpoint path is a directory -> ReadAppliedSeq fails closed.
	dirCkRoot := t.TempDir()
	dirCkPath := filepath.Join(makeWALDirForBoundaryTest(t, dirCkRoot), objectWALFileName+objectWALCheckpointExt)
	require.NoError(t, fileutil.MkdirAll(dirCkPath, paths.DirPerm755))
	_, err := ReadAppliedSeq(dirCkRoot)
	require.Error(t, err)

	// Unreadable WAL file (0000) fails CompactWAL open (restore perm in cleanup).
	unreadableRoot := t.TempDir()
	unreadableWal := filepath.Join(makeWALDirForBoundaryTest(t, unreadableRoot), objectWALFileName)
	require.NoError(t, fileutil.WriteFile(unreadableWal, []byte(`{"o":"c","k":"goal","i":"G1","s":1}`+"\n"), 0o000))
	t.Cleanup(func() {
		if chErr := os.Chmod(unreadableWal, paths.FilePerm600); chErr != nil {
			t.Errorf("restore unreadableWal perms: %v", chErr)
		}
	})
	if os.Geteuid() != 0 {
		require.Error(t, CompactWAL(unreadableRoot))
	}

	// Oversized line triggers scanner.Err() in CompactWAL.
	scanErrRoot := t.TempDir()
	scanErrWal := filepath.Join(makeWALDirForBoundaryTest(t, scanErrRoot), objectWALFileName)
	require.NoError(t, fileutil.WriteFile(scanErrWal, append(bytes.Repeat([]byte("x"), maxWALLineSize+128), '\n'), paths.FilePerm600))
	require.Error(t, CompactWAL(scanErrRoot))

	// Temp file path blocked by directory -> fails temp creation during compaction.
	tmpBlockRoot := t.TempDir()
	tmpBlockDir := makeWALDirForBoundaryTest(t, tmpBlockRoot)
	tmpBlockWal := filepath.Join(tmpBlockDir, objectWALFileName)
	require.NoError(t, fileutil.WriteFile(tmpBlockWal, []byte(`{"o":"c","k":"goal","i":"G1","s":1}`+"\n"), paths.FilePerm600))
	require.NoError(t, WriteAppliedSeq(tmpBlockRoot, 1))
	require.NoError(t, fileutil.MkdirAll(tmpBlockWal+".tmp", paths.DirPerm755))
	require.Error(t, CompactWAL(tmpBlockRoot))

	// CompactInPlace returns compactErr when CompactWAL fails and reopen succeeds.
	w1, err := NewObjectWAL(badCkRoot)
	require.NoError(t, err)
	require.Error(t, w1.CompactInPlace(badCkRoot))
	mustCloseTestWAL(t, w1)

	// CompactInPlace and ReopenAfterCompact return reopenErr when path becomes a directory.
	_, w2 := openTestObjectWAL(t)
	mustCloseTestWAL(t, w2)
	require.NoError(t, fileutil.RemoveFile(w2.GetPath()))
	require.NoError(t, fileutil.MkdirAll(w2.GetPath(), paths.DirPerm755))
	require.Error(t, w2.ReopenAfterCompact())
	require.Error(t, w2.CompactInPlace(t.TempDir()))
}

func TestReplayWALChunk_AndCheckpointWait_FailClosed(t *testing.T) {
	// ReplayWALChunk with v2 batch skipping applied seq and failing on callback error.
	root, w := openTestObjectWAL(t)
	require.NoError(t, w.AppendBatchWithSync([]*WALRecord{
		{Op: "create", Kind: "goal", ID: "G1"},
		{Op: "update", Kind: "goal", ID: "G2"},
	}))
	mustCloseTestWAL(t, w)

	var seen []string
	count, lastSeq, err := ReplayWALChunk(root, 1, 0, func(rec *WALRecord) error {
		seen = append(seen, rec.ID)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Equal(t, int64(2), lastSeq)
	require.Equal(t, []string{"G2"}, seen)

	cbErr := errors.New("apply failed")
	_, _, err = ReplayWALChunk(root, 0, 0, func(rec *WALRecord) error {
		return cbErr
	})
	require.ErrorIs(t, err, cbErr)

	// ReplayWALChunk scanner error on oversized line.
	hugeRoot := t.TempDir()
	hugeWal := filepath.Join(makeWALDirForBoundaryTest(t, hugeRoot), objectWALFileName)
	require.NoError(t, fileutil.WriteFile(hugeWal, append(bytes.Repeat([]byte("a"), maxWALLineSize+128), '\n'), paths.FilePerm600))
	_, _, err = ReplayWALChunk(hugeRoot, 0, 0, func(rec *WALRecord) error { return nil })
	require.Error(t, err)

	// ReadLastSeqFromTail skips blank lines.
	blankRoot := t.TempDir()
	blankWal := filepath.Join(makeWALDirForBoundaryTest(t, blankRoot), objectWALFileName)
	require.NoError(t, fileutil.WriteFile(blankWal, []byte("\n   \n{\"o\":\"c\",\"k\":\"goal\",\"i\":\"G1\",\"s\":7}\n\n"), paths.FilePerm600))
	tailSeq, err := ReadLastSeqFromTail(blankRoot)
	require.NoError(t, err)
	require.Equal(t, int64(7), tailSeq)
}

func TestWaitForWALProcessingCheckpoint_FailClosedAndProgress(t *testing.T) {
	// WaitForWALProcessingCheckpoint fails closed on Stat error (ENOTDIR) and corrupt checkpoint.
	blockedRoot := makeFileBlockerRoot(t)
	require.Error(t, WaitForWALProcessingCheckpoint(blockedRoot, 50*time.Millisecond, 1, 5*time.Millisecond))

	corruptCkRoot := t.TempDir()
	corruptCkDir := makeWALDirForBoundaryTest(t, corruptCkRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(corruptCkDir, objectWALFileName), []byte(`{"o":"c","k":"goal","i":"G1","s":5}`+"\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(corruptCkDir, objectWALFileName+objectWALCheckpointExt), []byte("{corrupt"), paths.FilePerm600))
	require.Error(t, WaitForWALProcessingCheckpoint(corruptCkRoot, 50*time.Millisecond, 1, 5*time.Millisecond))

	// WaitForWALProcessingCheckpoint times out when checkpoint does not advance.
	timeoutRoot := t.TempDir()
	timeoutDir := makeWALDirForBoundaryTest(t, timeoutRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(timeoutDir, objectWALFileName), []byte(`{"o":"c","k":"goal","i":"G1","s":5}`+"\n"), paths.FilePerm600))
	require.Error(t, WaitForWALProcessingCheckpoint(timeoutRoot, 25*time.Millisecond, 2, 5*time.Millisecond))

	// WaitForWALProcessingCheckpoint succeeds when checkpoint advances and stabilizes.
	progRoot := t.TempDir()
	progDir := makeWALDirForBoundaryTest(t, progRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(progDir, objectWALFileName), []byte(`{"o":"c","k":"goal","i":"G1","s":5}`+"\n"), paths.FilePerm600))
	doneCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_wal_checkpoint_wait", "wait for WAL checkpoint progress").
		StartSimple(func() {
			doneCh <- WaitForWALProcessingCheckpoint(progRoot, 500*time.Millisecond, 1, 5*time.Millisecond)
		})
	require.Eventually(t, func() bool {
		if wErr := WriteAppliedSeq(progRoot, 5); wErr != nil {
			return false
		}
		select {
		case waitErr := <-doneCh:
			require.NoError(t, waitErr)
			return true
		default:
			return false
		}
	}, 500*time.Millisecond, 5*time.Millisecond)
}
