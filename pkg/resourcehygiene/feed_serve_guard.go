package resourcehygiene

import (
	"context"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	defaultFeedServeListenAddr = "127.0.0.1:8787"
	feedServeProbeTimeout      = 150 * time.Millisecond
	feedServeLsofTimeout       = 500 * time.Millisecond
)

var isFeedServeListeningHook = defaultIsFeedServeListening

// isProtectedFeedServeProcess reports whether a process command line represents
// an operator-started `feed serve` (or `agent feed serve`) server that is
// actively listening or running under an explicit --timeout bound.
func isProtectedFeedServeProcess(pid int, cmdLine string) bool {
	if !isFeedServeCmdLine(cmdLine) {
		return false
	}
	if hasExplicitTimeoutArg(cmdLine) {
		return true
	}
	return isFeedServeListeningHook(pid, cmdLine)
}

func isFeedServeCmdLine(cmdLine string) bool {
	fields := strings.Fields(cmdLine)
	for i := 0; i+1 < len(fields); i++ {
		if strings.HasPrefix(fields[i], "-") {
			continue
		}
		if fields[i] == "feed" && fields[i+1] == "serve" {
			return true
		}
	}
	return false
}

func hasExplicitTimeoutArg(cmdLine string) bool {
	fields := strings.Fields(cmdLine)
	for i, f := range fields {
		if strings.HasPrefix(f, "--timeout=") {
			val := strings.TrimSpace(strings.TrimPrefix(f, "--timeout="))
			return val != "" && val != "0" && val != "0s"
		}
		if f == "--timeout" && i+1 < len(fields) {
			val := strings.TrimSpace(fields[i+1])
			return val != "" && val != "0" && val != "0s"
		}
	}
	return false
}

func extractFeedServeListenAddr(cmdLine string) string {
	fields := strings.Fields(cmdLine)
	for i, f := range fields {
		if strings.HasPrefix(f, "--listen=") {
			if val := strings.TrimSpace(strings.TrimPrefix(f, "--listen=")); val != "" {
				return val
			}
		}
		if f == "--listen" && i+1 < len(fields) {
			if val := strings.TrimSpace(fields[i+1]); val != "" {
				return val
			}
		}
	}
	return defaultFeedServeListenAddr
}

func defaultIsFeedServeListening(pid int, cmdLine string) bool {
	addr := extractFeedServeListenAddr(cmdLine)
	if host, port, err := net.SplitHostPort(addr); err == nil && port != "" && port != "0" {
		if host == "" || host == "0.0.0.0" || host == "::" {
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		conn, dialErr := net.DialTimeout("tcp", addr, feedServeProbeTimeout)
		if dialErr == nil {
			if closeErr := conn.Close(); closeErr != nil {
				// Probe already succeeded; ignore close error on best-effort teardown.
				return true
			}
			return true
		}
	}

	if pid <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), feedServeLsofTimeout)
	defer cancel()
	// #nosec G204 -- fixed lsof invocation with validated positive integer PID
	out, err := exec.CommandContext(ctx, "lsof", "-Pan", "-p", strconv.Itoa(pid), "-iTCP", "-sTCP:LISTEN").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "(LISTEN)")
}
