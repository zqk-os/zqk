// Package process provides process-environment helpers (parent detection, idle activity) for CLI and scheduler.
package process

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mitchellh/go-ps"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	lastMeaningfulActivity        time.Time
	lastMeaningfulActivityMu      sync.RWMutex
	timeoutMonitorDisconnectDepth atomic.Int32
	pagerExitCallbacksMu          sync.Mutex
	pagerExitCallbacks            []func()
)

const emptyValue = ""

// DisconnectTimeoutMonitor temporarily disconnects the command timeout monitor and idle watchdog
// for interactive sessions (such as pagers). It registers optional onExit callbacks and returns
// a reconnect function that must be called when the interactive session ends.
// Nested calls are reference-counted so an inner session ending does not prematurely reconnect
// while an outer interactive session is still active.
func DisconnectTimeoutMonitor(onExit ...func()) func() {
	timeoutMonitorDisconnectDepth.Add(1)
	TouchMeaningfulActivity()

	if len(onExit) > 0 {
		pagerExitCallbacksMu.Lock()
		pagerExitCallbacks = append(pagerExitCallbacks, onExit...)
		pagerExitCallbacksMu.Unlock()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			remaining := timeoutMonitorDisconnectDepth.Add(-1)
			TouchMeaningfulActivity()
			if remaining > 0 {
				return
			}
			if remaining < 0 {
				timeoutMonitorDisconnectDepth.Store(0)
			}

			pagerExitCallbacksMu.Lock()
			callbacks := pagerExitCallbacks
			pagerExitCallbacks = nil
			pagerExitCallbacksMu.Unlock()

			for _, cb := range callbacks {
				if cb != nil {
					cb()
				}
			}
		})
	}
}

// IsTimeoutMonitorDisconnected reports whether the timeout monitor is currently disconnected.
func IsTimeoutMonitorDisconnected() bool {
	return timeoutMonitorDisconnectDepth.Load() > 0
}

// RegisterPagerExitCallback registers a callback to be invoked when the pager/interactive session exits.
func RegisterPagerExitCallback(cb func()) {
	if cb == nil {
		return
	}
	pagerExitCallbacksMu.Lock()
	defer pagerExitCallbacksMu.Unlock()
	pagerExitCallbacks = append(pagerExitCallbacks, cb)
}

// TouchMeaningfulActivity records that the current command did real work (e.g. zqk test run executed test_case objects).
// Used by the idle watchdog when parent is not zqk to cancel context after prolonged inactivity.
func TouchMeaningfulActivity() {
	lastMeaningfulActivityMu.Lock()
	defer lastMeaningfulActivityMu.Unlock()
	lastMeaningfulActivity = time.Now()
}

// GetLastMeaningfulActivity returns the time of last meaningful activity for the idle watchdog.
func GetLastMeaningfulActivity() time.Time {
	lastMeaningfulActivityMu.RLock()
	defer lastMeaningfulActivityMu.RUnlock()
	return lastMeaningfulActivity
}

// ParentProcessName returns the executable/command name of the process with the given PID, or empty string on error.
func ParentProcessName(pid int) string {
	return parentProcessNameForOS(runtime.GOOS, pid, "/proc", ps.FindProcess)
}

func parentProcessNameForOS(goos string, pid int, procRoot string, findProc func(int) (ps.Process, error)) string {
	if pid <= 0 {
		return emptyValue
	}
	if goos == "linux" {
		b, err := fileutil.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "comm"))
		if err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	// Try go-ps first across platforms
	if findProc != nil {
		if p, err := findProc(pid); err == nil && p != nil {
			if exe := p.Executable(); exe != emptyValue {
				return exe
			}
		}
	}
	if goos == "windows" {
		return emptyValue
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := execwrap.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	if err != nil {
		return emptyValue
	}
	return strings.TrimSpace(string(out))
}

// IsParentZqk returns true if the parent process is the main zqk executable (or our executable name).
// When false, we are likely a child of a script, IDE, or test runner; idle shutdown may apply.
func IsParentZqk() bool {
	if zqkenv.IsParentZqk().Get() == "1" {
		return true
	}
	ppid := os.Getppid()
	if ppid <= 0 {
		return false
	}
	return isParentNameZqk(ParentProcessName(ppid), ourExecutableBaseName())
}

func stripExeSuffix(name string) string {
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		return name[:len(name)-4]
	}
	return name
}

func isParentNameZqk(parentName, ourName string) bool {
	if parentName == emptyValue {
		return false
	}
	parentBase := stripExeSuffix(strings.TrimSpace(strings.ToLower(parentName)))
	ourLower := strings.TrimSpace(strings.ToLower(ourName))
	if parentBase == ourLower || brand.IsProductExecutable(parentBase) {
		return true
	}
	// Role symlinks (zqk-mcp-daemon, zqk-scheduler, …) are still the brand binary.
	brandPrefix := ourLower
	if brandPrefix == emptyValue {
		brandPrefix = brand.ExecutableName()
	}
	return strings.HasPrefix(parentBase, brandPrefix+"-")
}

func ourExecutableBaseName() string {
	exe, err := fileutil.Executable()
	if err != nil {
		return brand.ExecutableName()
	}
	return stripExeSuffix(filepath.Base(exe))
}

// CheckContextActivity rejects a canceled context and records meaningful activity.
func CheckContextActivity(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	TouchMeaningfulActivity()
	return nil
}

// CheckContextActivityAndFormat checks command activity and reads the format flag.
func CheckContextActivityAndFormat(ctx context.Context, flags interface{ GetString(string) (string, error) }) (string, error) {
	if err := CheckContextActivity(ctx); err != nil {
		return "", err
	}
	format, err := flags.GetString("format")
	if err != nil {
		return "", err
	}
	return format, nil
}
