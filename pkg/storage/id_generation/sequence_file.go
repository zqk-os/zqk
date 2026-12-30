// Package id_generation: cross-process atomic ID allocation via a sequence file.
// Used by BatchIDGenerator when sequenceFileDir is set so the same ID is never handed out twice,
// for both single and batch allocation (one lock, increment by count, return range).

package id_generation

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

const sequenceFilePrefix = ".next_"
const sequenceFileSuffix = "_seq"

var (
	seqFileLocks   = make(map[string]*sync.Mutex)
	seqFileLocksMu sync.Mutex
)

func getSeqFileMutex(path string) *sync.Mutex {
	seqFileLocksMu.Lock()
	defer seqFileLocksMu.Unlock()
	m, ok := seqFileLocks[path]
	if !ok {
		m = &sync.Mutex{}
		seqFileLocks[path] = m
	}
	return m
}

// lockSequencePath takes the in-process mutex for seqPath and returns its unlock function.
func lockSequencePath(seqPath string) func() {
	procMu := getSeqFileMutex(seqPath)
	procMu.Lock()
	return procMu.Unlock
}

// AllocateSequenceRange atomically allocates the next count IDs from the sequence file in dir.
// File is named .next_<prefix>_seq (e.g. .next_AUD_seq). Uses flock(LOCK_EX) so only one process
// holds the sequence at a time. When the file is empty, seedMax is called (if non-nil) to set
// current from existing data. Returns IDs in the form prefix-N (e.g. AUD-1, AUD-2) with optional
// zero-padding when minDigits > 0. startAt is the minimum first sequence (e.g. 1).
func AllocateSequenceRange(dir, prefix string, minDigits, startAt, count int, seedMax func() (int, error)) ([]string, error) {
	if count <= 0 {
		count = 1
	}
	seqPath, err := resolveSequenceFilePath(dir, prefix)
	if err != nil {
		return nil, err
	}
	defer lockSequencePath(seqPath)()

	file, closeFile, err := openSequenceFile(seqPath)
	if err != nil {
		return nil, errfmt.Newf(ConstOpenSequenceFile).Wrap(err)
	}
	defer closeFile()

	if err := acquireSequenceFlock(file); err != nil {
		return nil, err
	}
	defer func() {
		logging.LogSwallowedError(syscallutil.FileFlock(file, syscallutil.LockUn))
	}()

	current, err := readCurrentSequence(file, seedMax)
	if err != nil {
		return nil, err
	}

	nextStart := current + 1
	if nextStart < startAt {
		nextStart = startAt
	}
	nextEnd := nextStart + count - 1

	if err := writeNextSequence(file, nextEnd); err != nil {
		return nil, err
	}

	return formatSequenceIDs(prefix, minDigits, nextStart, count), nil
}

func resolveSequenceFilePath(dir, prefix string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == emptyValue {
		return "", errfmt.Errorf(ConstSequenceFileDirIsEmpty)
	}
	// Safe filename: reject traversal or path separators in prefix, then strip dashes.
	if strings.Contains(prefix, "..") || strings.ContainsAny(prefix, "/\\\x00") {
		return "", errfmt.Errorf("invalid sequence prefix: must not contain path separators or traversal segments")
	}
	safePrefix := strings.ReplaceAll(strings.TrimSpace(prefix), "-", "")
	if safePrefix == emptyValue {
		safePrefix = "seq"
	}
	seqPath, err := safepath.JoinUnderRoot(dir, sequenceFilePrefix+safePrefix+sequenceFileSuffix)
	if err != nil {
		return "", errfmt.Newf(ConstOpenSequenceFile).Wrap(err)
	}
	return seqPath, nil
}

const (
	initialSequenceFlockBackoff = 2 * time.Millisecond
	maxSequenceFlockBackoff     = 50 * time.Millisecond
)

var sequenceFlockTimeout = 60 * time.Second

func jitteredSequenceFlockBackoff(backoff, remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	sleep := backoff
	if half := backoff / 2; half > 0 {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			logging.LogSwallowedError(err)
			sleep = half
		} else {
			jitter := binary.LittleEndian.Uint64(buf[:]) % uint64(half+1)
			if jitter <= math.MaxInt64 {
				sleep = half + time.Duration(jitter)
			} else {
				sleep = half
			}
		}
	}
	if sleep > remaining {
		return remaining
	}
	return sleep
}

func acquireSequenceFlock(file *fileutil.File) error {
	deadline := time.Now().Add(sequenceFlockTimeout)
	backoff := initialSequenceFlockBackoff
	for {
		flockErr := syscallutil.FileFlock(file, syscallutil.LockEx|syscallutil.LockNB)
		if flockErr == nil {
			return nil
		}
		if !errors.Is(flockErr, syscallutil.EWouldBlock) {
			return errfmt.Newf(ConstLockSequenceFile).Wrap(flockErr)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errfmt.Newf(ConstLockSequenceFile).Wrap(flockErr)
		}
		time.Sleep(jitteredSequenceFlockBackoff(backoff, remaining))
		if backoff < maxSequenceFlockBackoff {
			backoff *= 2
			if backoff > maxSequenceFlockBackoff {
				backoff = maxSequenceFlockBackoff
			}
		}
	}
}

func readCurrentSequence(file *fileutil.File, seedMax func() (int, error)) (int, error) {
	if _, err := file.Seek(0, 0); err != nil {
		return 0, errfmt.Newf(ConstReadSequenceFile).Wrap(err)
	}
	var current int
	scanner := bufio.NewScanner(file)
	if scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != emptyValue {
			parsed, parseErr := strconv.Atoi(line)
			if parseErr != nil {
				logging.LogSwallowedError(parseErr)
			}
			if parsed > 0 {
				current = parsed
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, errfmt.Newf(ConstReadSequenceFile).Wrap(err)
	}

	if current == 0 && seedMax != nil {
		seed, err := seedMax()
		if err == nil && seed >= 0 {
			current = seed
		}
	}
	return current, nil
}

func writeNextSequence(file *fileutil.File, nextEnd int) error {
	if err := file.Truncate(0); err != nil {
		return errfmt.Newf(ConstTruncateSequenceFile).Wrap(err)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return errfmt.Newf(ConstSeekSequenceFile).Wrap(err)
	}
	if _, err := fmt.Fprintf(file, "%d\n", nextEnd); err != nil {
		return errfmt.Newf(ConstWriteSequenceFile).Wrap(err)
	}
	if err := syncSequenceFile(file, file.Name()); err != nil {
		return errfmt.Newf(ConstSyncSequenceFile).Wrap(err)
	}
	return nil
}

func formatSequenceIDs(prefix string, minDigits, nextStart, count int) []string {
	prefixWithDash := prefix
	if prefixWithDash != emptyValue && prefixWithDash[len(prefixWithDash)-1] != '-' {
		prefixWithDash += "-"
	}
	formatStr := fmt.Sprintf("%%s%%0%dd", minDigits)
	if minDigits <= 0 {
		formatStr = "%s%d"
	}
	ids := make([]string, 0, count)
	for i := 0; i < count; i++ {
		seq := nextStart + i
		id := fmt.Sprintf(formatStr, prefixWithDash, seq)
		ids = append(ids, id)
	}
	return ids
}
