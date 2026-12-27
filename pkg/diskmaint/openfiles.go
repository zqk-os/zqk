package diskmaint

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// openProbeTimeout bounds one system-wide open-file listing.
const openProbeTimeout = 2 * time.Minute

const deletedSuffix = " (deleted)"

// OpenFileProbe lists every path that running processes hold open, including
// working directories and executables. An error means the listing is
// incomplete and callers must keep every candidate.
type OpenFileProbe interface {
	OpenPaths(ctx context.Context) (*OpenSet, error)
}

// OpenSet is a sorted set of absolute open paths.
type OpenSet struct {
	paths []string
	// UninspectedOtherUsers counts processes owned by other users whose open
	// files could not be read. Scratch roots are per-user, so these are ignored.
	UninspectedOtherUsers int
}

// NewOpenSet builds an OpenSet from absolute paths.
func NewOpenSet(list []string) *OpenSet {
	cleaned := make([]string, 0, len(list))
	for _, p := range list {
		p = strings.TrimSuffix(strings.TrimSpace(p), deletedSuffix)
		if filepath.IsAbs(p) {
			cleaned = append(cleaned, filepath.Clean(p))
		}
	}
	sort.Strings(cleaned)
	return &OpenSet{paths: cleaned}
}

// Holds reports whether root or any path beneath it is open.
func (s *OpenSet) Holds(root string) bool {
	if s == nil {
		return true
	}
	root = filepath.Clean(root)
	i := sort.SearchStrings(s.paths, root)
	if i < len(s.paths) && s.paths[i] == root {
		return true
	}
	prefix := root + string(filepath.Separator)
	j := sort.SearchStrings(s.paths, prefix)
	return j < len(s.paths) && strings.HasPrefix(s.paths[j], prefix)
}

// DefaultOpenFileProbe returns the platform probe: /proc on Linux, lsof elsewhere.
func DefaultOpenFileProbe() OpenFileProbe {
	if runtime.GOOS == "linux" {
		return &procfsProbe{procRoot: "/proc", selfUID: currentUID()}
	}
	return &lsofProbe{selfPID: currentPID(), run: runLsof}
}

type lsofProbe struct {
	selfPID int
	run     func(ctx context.Context) ([]byte, error)
}

func runLsof(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, openProbeTimeout)
	defer cancel()
	cmd := execwrap.CommandContext(ctx, "lsof", "-n", "-P", "-w", "-F", "pn")
	stdout, stderr := execwrap.CaptureOutput(cmd)
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), errfmt.Errorf("lsof: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func (p *lsofProbe) OpenPaths(ctx context.Context) (*OpenSet, error) {
	out, err := p.run(ctx)
	if err != nil {
		return nil, errfmt.Newf("list open files").Wrap(err)
	}
	return parseLsofOutput(out, p.selfPID)
}

// parseLsofOutput reads `lsof -F pn` field output. The listing must include
// selfPID; otherwise lsof did not see this process and the result is unusable.
func parseLsofOutput(out []byte, selfPID int) (*OpenSet, error) {
	var list []string
	sawSelf := false
	self := "p" + strconv.Itoa(selfPID)
	for _, line := range bytes.Split(out, []byte("\n")) {
		s := string(line)
		switch {
		case s == self:
			sawSelf = true
		case strings.HasPrefix(s, "n"):
			list = append(list, s[1:])
		}
	}
	if !sawSelf {
		return nil, errfmt.Errorf("open-file listing did not include this process (pid %d); refusing to trust it", selfPID)
	}
	return NewOpenSet(list), nil
}

type procfsProbe struct {
	procRoot string
	selfUID  int
}

func (p *procfsProbe) OpenPaths(ctx context.Context) (*OpenSet, error) {
	entries, err := fileutil.ReadDir(p.procRoot)
	if err != nil {
		return nil, errfmt.Newf("read %s", p.procRoot).Wrap(err)
	}
	var list []string
	others := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, convErr := strconv.Atoi(e.Name()); convErr != nil {
			continue
		}
		pidDir := filepath.Join(p.procRoot, e.Name())
		uid, ok := ownerUID(pidDir)
		if !ok {
			continue
		}
		links, readErr := readProcLinks(pidDir)
		if readErr != nil {
			if uid != p.selfUID {
				others++
				continue
			}
			return nil, errfmt.Newf("read open files of pid %s", e.Name()).Wrap(readErr)
		}
		list = append(list, links...)
	}
	set := NewOpenSet(list)
	set.UninspectedOtherUsers = others
	return set, nil
}

// readProcLinks resolves fd/*, cwd and exe. A process that exits mid-scan
// yields no links rather than an error.
func readProcLinks(pidDir string) ([]string, error) {
	fds, err := fileutil.ReadDir(filepath.Join(pidDir, "fd"))
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	links := make([]string, 0, len(fds))
	for _, fd := range fds {
		if target, linkErr := fileutil.Readlink(filepath.Join(pidDir, "fd", fd.Name())); linkErr == nil {
			links = append(links, target)
		}
	}
	for _, name := range []string{"cwd", "exe"} {
		if target, linkErr := fileutil.Readlink(filepath.Join(pidDir, name)); linkErr == nil {
			links = append(links, target)
		}
	}
	return links, nil
}
