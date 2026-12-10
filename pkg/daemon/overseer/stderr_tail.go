package overseer

import (
	"strings"
	"sync"
)

const (
	defaultStderrTailBytes    = 4096
	defaultLastErrorMaxLength = 320
)

// boundedTailBuffer retains only the most recent max bytes written to it so
// supervised daemons cannot grow overseer memory unboundedly while still
// preserving actionable startup/crash stderr diagnostics for daemon status.
type boundedTailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newBoundedTailBuffer(max int) *boundedTailBuffer {
	if max <= 0 {
		max = defaultStderrTailBytes
	}
	return &boundedTailBuffer{max: max}
}

func (b *boundedTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		overflow := len(b.buf) - b.max
		b.buf = append(b.buf[:0], b.buf[overflow:]...)
	}
	return len(p), nil
}

// TailSummary returns the last non-empty diagnostic line from stderr,
// truncated to maxChars.
func (b *boundedTailBuffer) TailSummary(maxChars int) string {
	if b == nil {
		return ""
	}
	if maxChars <= 0 {
		maxChars = defaultLastErrorMaxLength
	}
	b.mu.Lock()
	raw := string(b.buf)
	b.mu.Unlock()

	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			runes := []rune(line)
			if len(runes) > maxChars {
				if maxChars <= 3 {
					return string(runes[:maxChars])
				}
				return string(runes[:maxChars-3]) + "..."
			}
			return line
		}
	}
	return ""
}
