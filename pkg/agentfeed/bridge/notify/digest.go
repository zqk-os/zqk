package notify

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
)

const (
	// DefaultDigestMaxEvents is the default bounded ring capacity for DigestBuffer.
	DefaultDigestMaxEvents = 256

	maxDigestBodySnippetLen = 120
	digestTruncateSuffix    = "..."
	digestEventIDPrefix     = "digest-"
	digestSummaryFmt        = "Alert Digest: %d event(s) (critical=%d, warning=%d, info=%d)"
	digestDroppedSuffixFmt  = " [+%d dropped]"
)

// DigestBuffer is a thread-safe bounded ring buffer collecting suppressed or digestable
// alert events for periodic summary delivery.
type DigestBuffer struct {
	mu        sync.Mutex
	maxEvents int
	events    []AlertEvent
	dropped   int
}

// NewDigestBuffer creates a bounded DigestBuffer. Values <= 0 default to DefaultDigestMaxEvents.
func NewDigestBuffer(maxEvents int) *DigestBuffer {
	if maxEvents <= 0 {
		maxEvents = DefaultDigestMaxEvents
	}
	return &DigestBuffer{
		maxEvents: maxEvents,
		events:    make([]AlertEvent, 0, maxEvents),
	}
}

// Add appends ev to the ring buffer, evicting the oldest entry if full.
func (d *DigestBuffer) Add(ev AlertEvent) {
	if d == nil {
		return
	}
	cloned := cloneAlertEvent(ev)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.events) >= d.maxEvents {
		copy(d.events, d.events[1:])
		d.events[len(d.events)-1] = cloned
		d.dropped++
		return
	}
	d.events = append(d.events, cloned)
}

type digestStats struct {
	buffered int
	dropped  int
}

func (d *DigestBuffer) stats() digestStats {
	if d == nil {
		return digestStats{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return digestStats{buffered: len(d.events), dropped: d.dropped}
}

// Len returns the number of buffered events awaiting flush.
func (d *DigestBuffer) Len() int {
	return d.stats().buffered
}

// Dropped returns the number of oldest events evicted due to ring capacity since last clear.
func (d *DigestBuffer) Dropped() int {
	return d.stats().dropped
}

// Snapshot returns a copy of buffered events and the dropped count without clearing the buffer.
func (d *DigestBuffer) Snapshot() ([]AlertEvent, int) {
	if d == nil {
		return nil, 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.events) == 0 {
		return nil, d.dropped
	}
	out := make([]AlertEvent, len(d.events))
	copy(out, d.events)
	return out, d.dropped
}

// Clear resets the buffered events and dropped counter.
func (d *DigestBuffer) Clear() {
	if d == nil {
		return
	}
	concurrency.DoLocked(&d.mu, func() {
		d.events = d.events[:0]
		d.dropped = 0
	})
}

// FormatDigestMessage builds a concise, human-readable bridge.EgressMessage for a batch of events.
func FormatDigestMessage(ch bridge.Channel, recipient string, now time.Time, events []AlertEvent, dropped int) bridge.EgressMessage {
	ts := now.UTC()
	counts := countBySeverity(events)

	summary := fmt.Sprintf(digestSummaryFmt,
		len(events), counts[SeverityCritical], counts[SeverityWarning], counts[SeverityInfo])
	if dropped > 0 {
		summary += fmt.Sprintf(digestDroppedSuffixFmt, dropped)
	}

	var b strings.Builder
	b.WriteString(summary)
	for _, ev := range events {
		b.WriteString("\n- [")
		b.WriteString(strings.ToUpper(string(ev.Severity)))
		b.WriteString("] ")
		b.WriteString(string(ev.Kind))
		b.WriteString(": ")
		b.WriteString(strings.TrimSpace(ev.Title))
		if snippet := truncateSnippet(ev.Body, maxDigestBodySnippetLen); snippet != "" {
			b.WriteString(" — ")
			b.WriteString(snippet)
		}
	}

	return bridge.EgressMessage{
		EventID:   digestEventIDPrefix + strconv.FormatInt(ts.UnixNano(), 10),
		Channel:   normalizeChannel(ch),
		Recipient: strings.TrimSpace(recipient),
		EventType: string(EventKindDigestSummary),
		Summary:   summary,
		Body:      b.String(),
		Timestamp: ts,
		Metadata: map[string]string{
			"digest":        "true",
			"event_count":   strconv.Itoa(len(events)),
			"dropped_count": strconv.Itoa(dropped),
		},
	}
}

func countBySeverity(events []AlertEvent) map[Severity]int {
	counts := make(map[Severity]int, len(severityRanks))
	for _, ev := range events {
		sev := NormalizeSeverity(string(ev.Severity))
		counts[sev]++
	}
	return counts
}

func truncateSnippet(raw string, maxLen int) string {
	trimmed := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if trimmed == "" || len(trimmed) <= maxLen {
		return trimmed
	}
	cut := maxLen - len(digestTruncateSuffix)
	if cut <= 0 {
		return digestTruncateSuffix
	}
	return trimmed[:cut] + digestTruncateSuffix
}

func cloneAlertEvent(ev AlertEvent) AlertEvent {
	cloned := ev
	if len(ev.Metadata) > 0 {
		cloned.Metadata = make(map[string]string, len(ev.Metadata))
		for k, v := range ev.Metadata {
			cloned.Metadata[k] = v
		}
	}
	return cloned
}
