package storage

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	streamSegmentNonceBytes       = 6
	streamSegmentCollisionRetries = 16
)

// PID shards are named YYYY-MM-DD_pid<PID>_<nonce>_stream.json (or legacy
// YYYY-MM-DD_pid<PID>_stream.json); see getSegmentPathWithWriter.
// TRACK: follow-up in kernel backlog
var streamPIDSegmentRe = regexp.MustCompile(`_pid(\d+)_`)

// streamWriterIdentity gives each process/writer instance a unique per-start
// nonce and tracks segment files created by this instance to guard against
// cross-namespace PID reuse and container-restart filename collisions (GH #3849).
type streamWriterIdentity struct {
	mu    sync.Mutex
	nonce string
	owned map[string]bool
}

var defaultStreamWriter = newStreamWriterIdentity()

func newStreamWriterIdentity() *streamWriterIdentity {
	return &streamWriterIdentity{
		nonce: generateStreamSegmentNonce(),
		owned: make(map[string]bool),
	}
}

func generateStreamSegmentNonce() string {
	var b [streamSegmentNonceBytes]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

func (w *streamWriterIdentity) ensureNonceLocked() string {
	if w.nonce == "" {
		w.nonce = generateStreamSegmentNonce()
	}
	return w.nonce
}

func (w *streamWriterIdentity) currentNonce() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ensureNonceLocked()
}

func (w *streamWriterIdentity) resolveSegmentPath(dir, date string, pid int) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.ensureNonceLocked()
	if w.owned == nil {
		w.owned = make(map[string]bool)
	}

	for attempt := 0; attempt < streamSegmentCollisionRetries; attempt++ {
		filename := fmt.Sprintf("%s_pid%d_%s%s", date, pid, w.nonce, streamFileSuffix)
		candidate := filepath.Join(dir, filename)
		if w.owned[candidate] {
			return candidate, nil
		}
		_, err := fileutil.Stat(candidate)
		if fileutil.IsNotExist(err) {
			w.owned[candidate] = true
			return candidate, nil
		}
		if err != nil {
			return "", errfmt.Newf("stream: stat segment %s", candidate).Wrap(err)
		}
		// Collision: a segment file with this nonce already exists on disk and was
		// not created by this writer instance. Rotate nonce and retry.
		w.nonce = generateStreamSegmentNonce()
	}
	return "", errfmt.Errorf("stream: failed to allocate unique segment filename after %d attempts", streamSegmentCollisionRetries)
}

func streamSegmentWriterPID(name string) (int, bool) {
	m := streamPIDSegmentRe.FindStringSubmatch(name)
	if len(m) < 2 {
		return 0, false
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func unixPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func streamSegmentWriterStillLive(name string) bool {
	pid, ok := streamSegmentWriterPID(name)
	if !ok {
		return false
	}
	return unixPIDAlive(pid)
}

// streamMergeFilesForDate returns the segment files that may be compacted for date.
// Today's live-PID shards stay on disk (writers still append); dead-PID shards merge.
func streamMergeFilesForDate(date, todayBase string, files []string) (mergeFiles []string, skip bool) {
	if date != todayBase {
		return files, false
	}
	dead := make([]string, 0, len(files))
	for _, file := range files {
		if streamSegmentWriterStillLive(filepath.Base(file)) {
			continue
		}
		dead = append(dead, file)
	}
	if len(dead) == 0 {
		return nil, true
	}
	return dead, false
}
