package interactionpolicy

import (
	"strings"
	"unicode"
)

// maxDriveRunes caps the compiled hunger signal so hooks stay short.
const maxDriveRunes = 600

// SkipCASOverlay is true when catalog text must win over the shared POL body.
// Idle, push-ahead, and inbox share PROCESS-ADMIN; overlay would replace them
// with empty-column or "ack then hourglass" prose. TRACK
func SkipCASOverlay(event string) bool {
	switch event {
	case EventIdle, EventPushAhead, EventInboxUnacked, EventStaleBaseBlocked:
		return true
	default:
		return false
	}
}

// OverlayFromPolicyTyped replaces catalog GuidingStep with drive extracted from a
// typed PolicyDocument body. Returns false when the body yields nothing useful.
func OverlayFromPolicyTyped(step *Step, policy PolicyDocument) bool {
	if step == nil || strings.TrimSpace(policy.Body) == "" {
		return false
	}
	drive := DriveFromPolicyBody(policy.Body)
	if drive == "" {
		return false
	}
	step.GuidingStep = drive
	return true
}

// OverlayFromPolicy replaces catalog GuidingStep with drive extracted from a
// CAS policy body. Returns false when the body yields nothing useful — keep
// the catalog reflex.
func OverlayFromPolicy(step *Step, policy map[string]any) bool {
	if step == nil || policy == nil {
		return false
	}
	doc := PolicyDocumentFromMap(policy)
	return OverlayFromPolicyTyped(step, doc)
}

// DriveFromPolicyBody compiles policy markdown into one guiding paragraph.
// Prefers a Response section (the gland); otherwise the first prose block.
func DriveFromPolicyBody(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	section := extractResponseSection(body)
	if section == "" {
		section = firstProseParagraph(body)
	}
	section = collapseSpace(section)
	if section == "" {
		return ""
	}
	return clipRunes(section, maxDriveRunes)
}

// indexFoldASCII finds the first byte offset of pure-ASCII lowercase needle in s
// using ASCII-only case folding so byte offsets always match s (unlike strings.ToLower,
// which can change UTF-8 byte lengths for characters like U+0130 'İ' and cause slice panics).
func indexFoldASCII(s, lowerNeedle string) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	if n > len(s) {
		return -1
	}
	for i := 0; i <= len(s)-n; i++ {
		match := true
		for j := 0; j < n; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func extractResponseSection(body string) string {
	idx := indexFoldASCII(body, "**response")
	if idx < 0 {
		idx = indexFoldASCII(body, "\n## response")
	}
	if idx < 0 && indexFoldASCII(body, "## response") == 0 {
		idx = 0
	}
	if idx < 0 {
		return ""
	}
	rest := body[idx:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[nl+1:]
	} else {
		return ""
	}
	if cut := strings.Index(rest, "\n## "); cut >= 0 {
		rest = rest[:cut]
	}
	// POL bodies use **Parent:** / **Trigger:** as the next field, not ##.
	for _, marker := range []string{"\n**parent", "\n**trigger", "\n**persona"} {
		if cut := indexFoldASCII(rest, marker); cut >= 0 {
			rest = rest[:cut]
		}
	}
	return strings.TrimSpace(rest)
}

func firstProseParagraph(body string) string {
	var b strings.Builder
	for _, line := range strings.Split(body, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			if b.Len() > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(s, "#") {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s)
	}
	return strings.TrimSpace(b.String())
}

func collapseSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func clipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == max {
			return strings.TrimSpace(s[:i]) + "…"
		}
		n++
	}
	return s
}
