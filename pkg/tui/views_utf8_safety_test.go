package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/cmd/zqk/state"
)

func TestRenderAuditTab_UTF8ActorLineSafeTruncation(t *testing.T) {
	t.Parallel()

	m := &UIModel{
		Width: 72,
		AuditEvents: []state.JournalMutation{
			{CreatedBy: strings.Repeat("語", 40)},
			{CreatedBy: strings.Repeat("漢", 40)},
		},
	}

	var b strings.Builder
	renderAuditTab(&b, m)
	out := b.String()
	assert.True(t, utf8.ValidString(out), "rendered audit tab must remain valid UTF-8")
}
