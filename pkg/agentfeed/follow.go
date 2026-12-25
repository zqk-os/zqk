package agentfeed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultFollowPollInterval is the fallback tick interval when fsnotify misses an event
	// (e.g. across network/bind-mounted directories) or while waiting for the feed file to appear.
	DefaultFollowPollInterval = 100 * time.Millisecond
	followReadChunkBytes      = 32 * 1024
)

// FollowFilter configures daemonless real-time streaming over the agent chat channel JSONL.
type FollowFilter struct {
	// Limit bounds the initial backlog window emitted before live streaming begins (0 = DefaultTailLimit).
	Limit int
	// Since bounds the initial backlog lookback window (0 = DefaultTailLookback).
	Since time.Duration
	// EventTypes restricts emitted events to these types (empty = all non-ack events unless IncludeAcks is true).
	EventTypes []string
	// AgentID restricts emitted events to those sent by this seat (empty = any).
	AgentID string
	// ToAgentID restricts emitted events to those addressed to this seat (empty = any).
	ToAgentID string
	// IncludeAcks includes kernel_ack and peer_ack events in follow mode when EventTypes is empty.
	IncludeAcks bool
	// SkipInitialBacklog starts streaming from the current EOF without emitting historical backlog events.
	SkipInitialBacklog bool
	// PollInterval overrides the fallback poll interval (0 = DefaultFollowPollInterval).
	PollInterval time.Duration
	// Now overrides the clock used for initial backlog lookback cutoff (zero = time.Now).
	Now time.Time
	// OnReady, if non-nil, is called once the watcher is armed and initial snapshot/seek is complete.
	OnReady func()
}

// Normalize validates and normalizes a FollowFilter, failing closed on out-of-range input.
func (f FollowFilter) Normalize() (FollowFilter, error) {
	tf := TailFilter{
		Limit:      f.Limit,
		Since:      f.Since,
		EventTypes: f.EventTypes,
		AgentID:    f.AgentID,
		ToAgentID:  f.ToAgentID,
		Now:        f.Now,
	}
	norm, err := tf.Normalize()
	if err != nil {
		return f, err
	}
	out := f
	out.Limit = norm.Limit
	out.Since = norm.Since
	out.EventTypes = norm.EventTypes
	out.AgentID = norm.AgentID
	out.ToAgentID = norm.ToAgentID
	out.Now = norm.Now
	if out.PollInterval < 0 {
		return out, errfmt.Errorf("%w: poll interval %s must be non-negative", ErrTailFilter, f.PollInterval)
	}
	if out.PollInterval == 0 {
		out.PollInterval = DefaultFollowPollInterval
	}
	return out, nil
}

// FollowEvents streams matching events from the agent chat channel JSONL in real time without
// requiring an MCP daemon. It tolerates missing files/directories until created, handles partial
// lines and file rotation/truncation safely, suppresses ack events by default unless requested,
// and exits cleanly with nil on ctx.Done().
func FollowEvents(ctx context.Context, projectRoot string, filter FollowFilter, emit func(TailEvent) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if emit == nil {
		return errfmt.Errorf("follow emit callback is required")
	}
	f, err := filter.Normalize()
	if err != nil {
		return err
	}
	feedPath, err := resolveFeedPath(projectRoot)
	if err != nil {
		return err
	}
	typeSet := make(map[string]struct{}, len(f.EventTypes))
	for _, t := range f.EventTypes {
		typeSet[t] = struct{}{}
	}
	cutoff := f.Now.Add(-f.Since)

	watcher := newFeedDirWatcher(feedPath)
	defer watcher.close()

	follower := newFeedLineFollower(feedPath)
	defer follower.close()

	if err := runInitialFollowPass(ctx, follower, f, typeSet, cutoff, emit); err != nil {
		return err
	}
	if f.OnReady != nil {
		f.OnReady()
	}

	return runLiveFollowLoop(ctx, watcher, follower, f, typeSet, cutoff, emit)
}

func resolveFeedPath(projectRoot string) (string, error) {
	root, err := resolveTailRoot(projectRoot)
	if err != nil {
		return "", err
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	if err != nil {
		return "", errfmt.Errorf("read agent chat channel config: %w", err)
	}
	return datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg), nil
}

func isContextDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func runInitialFollowPass(
	ctx context.Context,
	follower *feedLineFollower,
	f FollowFilter,
	typeSet map[string]struct{},
	cutoff time.Time,
	emit func(TailEvent) error,
) error {
	if isContextDone(ctx) {
		return nil
	}
	if f.SkipInitialBacklog {
		return follower.seekToCurrentEOF()
	}

	ring := make([]TailEvent, 0, f.Limit)
	next := 0
	err := follower.drainLines(ctx, func(line []byte) error {
		te, ok := parseFollowLine(line, f, typeSet, cutoff, true)
		if !ok {
			return nil
		}
		if len(ring) < f.Limit {
			ring = append(ring, te)
			return nil
		}
		ring[next] = te
		next = (next + 1) % f.Limit
		return nil
	})
	if err != nil {
		return err
	}
	if len(ring) == f.Limit && next != 0 {
		ordered := make([]TailEvent, 0, f.Limit)
		ordered = append(ordered, ring[next:]...)
		ordered = append(ordered, ring[:next]...)
		ring = ordered
	}
	for _, ev := range ring {
		if isContextDone(ctx) {
			return nil
		}
		if err := emit(ev); err != nil {
			return err
		}
	}
	return nil
}

func runLiveFollowLoop(
	ctx context.Context,
	watcher *feedDirWatcher,
	follower *feedLineFollower,
	f FollowFilter,
	typeSet map[string]struct{},
	cutoff time.Time,
	emit func(TailEvent) error,
) error {
	ticker := time.NewTicker(f.PollInterval)
	defer ticker.Stop()

	onLine := func(line []byte) error {
		te, ok := parseFollowLine(line, f, typeSet, cutoff, false)
		if !ok {
			return nil
		}
		if isContextDone(ctx) {
			return nil
		}
		return emit(te)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-watcher.events():
			if !ok {
				watcher.disableEvents()
			}
		case _, ok := <-watcher.errors():
			if !ok {
				watcher.disableErrors()
			}
		case <-ticker.C:
		}
		if isContextDone(ctx) {
			return nil
		}
		watcher.refreshWatch()
		if err := follower.drainLines(ctx, onLine); err != nil {
			return err
		}
	}
}

func shouldSkipFollowEventType(et string, typeSet map[string]struct{}, includeAcks bool) bool {
	if len(typeSet) > 0 {
		_, ok := typeSet[et]
		return !ok
	}
	if !includeAcks && (et == FeedEventTypeKernelAck || et == FeedEventTypePeerAck) {
		return true
	}
	return false
}

func parseFollowLine(
	line []byte,
	f FollowFilter,
	typeSet map[string]struct{},
	cutoff time.Time,
	enforceCutoff bool,
) (TailEvent, bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return TailEvent{}, false
	}
	var ev map[string]any
	if err := json.Unmarshal(trimmed, &ev); err != nil || ev == nil {
		return TailEvent{}, false
	}
	et := eventTypeOf(ev)
	if shouldSkipFollowEventType(et, typeSet, f.IncludeAcks) {
		return TailEvent{}, false
	}
	te, ok, untimed := projectMatchedTailEvent(ev, et, f.AgentID, f.ToAgentID, cutoff, enforceCutoff)
	if untimed {
		return TailEvent{}, false
	}
	return te, ok
}

// feedLineFollower incrementally reads newline-delimited JSON lines from a file,
// tolerating missing files, partial writes, oversize lines, truncation, and rotation.
type feedLineFollower struct {
	path       string
	file       *fileutil.File
	fileInfo   fileutil.FileInfo
	offset     int64
	partial    []byte
	discarding bool
	readBuf    []byte
}

func newFeedLineFollower(path string) *feedLineFollower {
	return &feedLineFollower{
		path:    path,
		readBuf: make([]byte, followReadChunkBytes),
	}
}

func (fl *feedLineFollower) resetReadState() {
	fl.offset = 0
	fl.partial = fl.partial[:0]
	fl.discarding = false
}

func closeFeedFileWithLog(f *fileutil.File) {
	if f == nil {
		return
	}
	if err := f.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (fl *feedLineFollower) close() {
	if fl.file != nil {
		closeFeedFileWithLog(fl.file)
		fl.file = nil
	}
	fl.fileInfo = nil
	fl.resetReadState()
}

func (fl *feedLineFollower) seekToCurrentEOF() error {
	f, err := fileutil.Open(fl.path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return errfmt.Newf("open agent feed %s", fl.path).Wrap(err)
	}
	st, err := f.Stat()
	if err != nil {
		closeFeedFileWithLog(f)
		return errfmt.Newf("stat open agent feed %s", fl.path).Wrap(err)
	}
	if _, err := f.Seek(st.Size(), io.SeekStart); err != nil {
		closeFeedFileWithLog(f)
		return errfmt.Newf("seek agent feed %s", fl.path).Wrap(err)
	}
	fl.file = f
	fl.fileInfo = st
	if st.Size() >= 0 {
		fl.offset = st.Size()
	}
	return nil
}

func (fl *feedLineFollower) ensureOpen() (bool, error) {
	curInfo, err := fileutil.Stat(fl.path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			fl.close()
			return false, nil
		}
		return false, errfmt.Newf("stat agent feed %s", fl.path).Wrap(err)
	}
	if fl.file != nil {
		if !fileutil.SameFile(fl.fileInfo, curInfo) || curInfo.Size() < fl.offset {
			fl.close()
		} else {
			return true, nil
		}
	}
	f, err := fileutil.Open(fl.path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, errfmt.Newf("open agent feed %s", fl.path).Wrap(err)
	}
	st, err := f.Stat()
	if err != nil {
		closeFeedFileWithLog(f)
		return false, errfmt.Newf("stat open agent feed %s", fl.path).Wrap(err)
	}
	fl.file = f
	fl.fileInfo = st
	fl.resetReadState()
	return true, nil
}

func (fl *feedLineFollower) drainLines(ctx context.Context, onLine func([]byte) error) error {
	ready, err := fl.ensureOpen()
	if err != nil || !ready {
		return err
	}
	for {
		if isContextDone(ctx) {
			return nil
		}
		n, rerr := fl.file.Read(fl.readBuf)
		if n > 0 {
			fl.offset += int64(n)
			if err := fl.consumeChunk(fl.readBuf[:n], onLine); err != nil {
				return err
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return errfmt.Newf("read agent feed %s", fl.path).Wrap(rerr)
		}
	}
}

func (fl *feedLineFollower) consumeChunk(chunk []byte, onLine func([]byte) error) error {
	rem := chunk
	for len(rem) > 0 {
		nl := bytes.IndexByte(rem, '\n')
		if nl < 0 {
			fl.appendPartial(rem)
			return nil
		}
		seg := rem[:nl]
		rem = rem[nl+1:]
		if fl.discarding {
			fl.discarding = false
			fl.partial = fl.partial[:0]
			continue
		}
		if len(fl.partial)+len(seg) > MaxCorrespondenceLineSize {
			fl.partial = fl.partial[:0]
			continue
		}
		var complete []byte
		if len(fl.partial) == 0 {
			complete = seg
		} else {
			complete = append(fl.partial, seg...)
		}
		err := onLine(complete)
		fl.partial = fl.partial[:0]
		if err != nil {
			return err
		}
	}
	return nil
}

func (fl *feedLineFollower) appendPartial(seg []byte) {
	if fl.discarding {
		return
	}
	if len(fl.partial)+len(seg) > MaxCorrespondenceLineSize {
		fl.discarding = true
		fl.partial = fl.partial[:0]
		return
	}
	fl.partial = append(fl.partial, seg...)
}

type feedDirWatcher struct {
	targetDir  string
	watchedDir string
	watcher    *fsnotify.Watcher
	evCh       <-chan fsnotify.Event
	errCh      <-chan error
}

func newFeedDirWatcher(feedPath string) *feedDirWatcher {
	w := &feedDirWatcher{targetDir: filepath.Dir(feedPath)}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return w
	}
	w.watcher = fsw
	w.evCh = fsw.Events
	w.errCh = fsw.Errors
	w.refreshWatch()
	return w
}

func (w *feedDirWatcher) refreshWatch() {
	if w.watcher == nil || w.watchedDir == w.targetDir {
		return
	}
	best := deepestExistingDir(w.targetDir)
	if best == "" || best == w.watchedDir {
		return
	}
	if err := w.watcher.Add(best); err != nil {
		return
	}
	if w.watchedDir != "" {
		if err := w.watcher.Remove(w.watchedDir); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	w.watchedDir = best
}

func (w *feedDirWatcher) events() <-chan fsnotify.Event { return w.evCh }
func (w *feedDirWatcher) errors() <-chan error          { return w.errCh }
func (w *feedDirWatcher) disableEvents()                { w.evCh = nil }
func (w *feedDirWatcher) disableErrors()                { w.errCh = nil }

func (w *feedDirWatcher) close() {
	if w.watcher != nil {
		if err := w.watcher.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
		w.watcher = nil
		w.evCh = nil
		w.errCh = nil
	}
}

func deepestExistingDir(dir string) string {
	cur := filepath.Clean(dir)
	for {
		if info, err := fileutil.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}
