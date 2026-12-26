package cleanup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// linuxProcRoot is the procfs mount root for Linux FD scanning; overridden in unit tests.
var linuxProcRoot = "/proc"

func hasOpenAgentFDsLinux(cleanRoot, prefix string) (bool, error) {
	procs, err := fileutil.ReadDir(linuxProcRoot)
	if err != nil {
		return false, err
	}
	selfPID := fmt.Sprintf("%d", os.Getpid())
	for _, p := range procs {
		name := p.Name()
		if !p.IsDir() || name == selfPID || !isAllDigits(name) {
			continue
		}
		if !linuxPIDMatchesAgent(name) {
			continue
		}
		fdDir := filepath.Join(linuxProcRoot, name, "fd")
		fds, fdErr := fileutil.ReadDir(fdDir)
		if fdErr != nil {
			continue
		}
		for _, fd := range fds {
			dest, linkErr := fileutil.Readlink(filepath.Join(fdDir, fd.Name()))
			if linkErr != nil {
				continue
			}
			if dest == cleanRoot || strings.HasPrefix(dest, prefix) {
				return true, nil
			}
		}
	}
	return false, nil
}

func linuxPIDMatchesAgent(pid string) bool {
	cmdlinePath := filepath.Join(linuxProcRoot, pid, "cmdline")
	data, err := fileutil.ReadFile(cmdlinePath)
	if err == nil && len(data) > 0 {
		identity := strings.ReplaceAll(string(data), "\x00", " ")
		if matchesAgentProcess(identity) {
			return true
		}
	}
	commPath := filepath.Join(linuxProcRoot, pid, "comm")
	comm, err := fileutil.ReadFile(commPath)
	if err != nil {
		return false
	}
	return matchesAgentProcess(strings.TrimSpace(string(comm)))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// hasOpenAgentFDsDarwin avoids slow `lsof +D`; inspect only matching agent PIDs.
func hasOpenAgentFDsDarwin(ctx context.Context, cleanRoot, _ string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pgrepOut, err := exec.CommandContext(ctx, "pgrep", "-f", agentProcPattern).Output()
	if err != nil || len(bytes.TrimSpace(pgrepOut)) == 0 {
		logging.LogSwallowedError(err)
		return false, nil
	}
	pidsCSV := strings.Join(strings.Fields(string(pgrepOut)), ",")
	if pidsCSV == "" {
		return false, nil
	}

	lsofOut, lsofErr := exec.CommandContext(ctx, "lsof", "-n", "-P", "-a", "-p", pidsCSV, "-F", "n").Output()
	if lsofErr != nil && len(bytes.TrimSpace(lsofOut)) == 0 {
		// lsof exits non-zero when the PID list yields no open files.
		return false, nil
	}
	for _, line := range strings.Split(string(lsofOut), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		openPath := line[1:]
		if pathUnderRoot(cleanRoot, openPath) {
			return true, nil
		}
	}
	return false, nil
}
