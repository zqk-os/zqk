// Package id_generation: cross-process atomic ID allocation via a sequence file.
// Used by BatchIDGenerator when sequenceFileDir is set so the same ID is never handed out twice,
// for both single and batch allocation (one lock, increment by count, return range).

package id_generation

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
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

// AllocateSequenceRange atomically allocates the next count IDs from the sequence file in dir.
// File is named .next_<prefix>_seq (e.g. .next_AUD_seq). Uses flock(LOCK_EX) so only one process
// holds the sequence at a time. When the file is empty, seedMax is called (if non-nil) to set
// current from existing data. Returns IDs in the form prefix-N (e.g. AUD-1, AUD-2) with optional
// zero-padding when minDigits > 0. startAt is the minimum first sequence (e.g. 1).
func AllocateSequenceRange(dir, prefix string, minDigits, startAt, count int, seedMax func() (int, error)) ([]string, error) {
	if dir == emptyValue {
		return nil, errfmt.Errorf(ConstSequenceFileDirIsEmpty)
	}
	if count <= 0 {
		count = 1
	}
	// Safe filename: prefix with dash removed, e.g. AUD -> AUD, CHA -> CHA
	safePrefix := strings.ReplaceAll(prefix, "-", "")
	if safePrefix == emptyValue {
		safePrefix = "seq"
	}
	if err := validateSequencePrefix(safePrefix); err != nil {
		return nil, err
	}
	seqPath := filepath.Join(dir, sequenceFilePrefix+safePrefix+sequenceFileSuffix)
	procMu := getSeqFileMutex(seqPath)
	procMu.Lock()
	defer procMu.Unlock()

	file, err := fileutil.OpenFile(seqPath, fileutil.O_RDWR|fileutil.O_CREATE, paths.FilePerm600)
	if err != nil {
		return nil, errfmt.Newf(ConstOpenSequenceFile).Wrap(err)
	}
	defer file.Close()

	deadline := time.Now().Add(5 * time.Second)
	backoff := 5 * time.Millisecond
	for {
		flockErr := syscallutil.FileFlock(file, syscallutil.LockEx|syscallutil.LockNB)
		if flockErr == nil {
			break
		}
		if !errors.Is(flockErr, syscallutil.EWouldBlock) {
			return nil, errfmt.Newf(ConstLockSequenceFile).Wrap(flockErr)
		}
		if time.Now().After(deadline) {
			return nil, errfmt.Newf(ConstLockSequenceFile).Wrap(flockErr)
		}
		time.Sleep(backoff)
		if backoff < 100*time.Millisecond {
			backoff *= 2
		}
	}
	defer func() {
		logging.LogSwallowedError(syscallutil.FileFlock(file, syscallutil.LockUn))
	}()

	var current int
	scanner := bufio.NewScanner(file)
	if scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != emptyValue {
			var err_swallow_6 error
			current, err_swallow_6 = strconv.Atoi(line)
			if err_swallow_6 != nil {
				logging.LogSwallowedError(err_swallow_6)
			}
			if current < 0 {
				current = 0
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf(ConstReadSequenceFile).Wrap(err)
	}

	if current == 0 && seedMax != nil {
		seed, err := seedMax()
		if err == nil && seed >= 0 {
			current = seed
		}
	}

	nextStart := current + 1
	if nextStart < startAt {
		nextStart = startAt
	}
	nextEnd := nextStart + count - 1

	if err := file.Truncate(0); err != nil {
		return nil, errfmt.Newf(ConstTruncateSequenceFile).Wrap(err)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, errfmt.Newf(ConstSeekSequenceFile).Wrap(err)
	}
	if _, err := fmt.Fprintf(file, "%d\n", nextEnd); err != nil {
		return nil, errfmt.Newf(ConstWriteSequenceFile).Wrap(err)
	}
	if err := file.Sync(); err != nil {
		return nil, errfmt.Newf(ConstSyncSequenceFile).Wrap(err)
	}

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
	return ids, nil
}

func validateSequencePrefix(prefix string) error {
	if strings.Contains(prefix, "..") || strings.ContainsAny(prefix, `/\`) || strings.ContainsRune(prefix, '\x00') {
		return errfmt.Errorf("invalid sequence prefix %q: must not contain path separators, '..', or NUL bytes", prefix)
	}
	for _, r := range prefix {
		if r < 0x20 || r == 0x7f {
			return errfmt.Errorf("invalid sequence prefix %q: must not contain control characters", prefix)
		}
	}
	return nil
}
