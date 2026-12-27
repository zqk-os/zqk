package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The expected strings spell every glyph as an escape so the pins hold the
// legacy output bytes independently of the strutil constants that render them.

func TestAdjustEmojiPadding_GH3567TrimsOneSpacePerWarningSign(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, in, want string
	}{
		{"one warning sign", "\u2502 \u26a0 a  \u2502\n\u2502 b    \u2502", "\u2502 \u26a0 a \u2502\n\u2502 b    \u2502"},
		{"emoji presentation", "\u2502 \u26a0\ufe0f x   \u2502", "\u2502 \u26a0\ufe0f x  \u2502"},
		{"two signs in one cell", "\u2502 \u26a0\u26a0 c   \u2502 d \u2502", "\u2502 \u26a0\u26a0 c \u2502 d \u2502"},
		{"no table border", "\u26a0 plain  ", "\u26a0 plain  "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, adjustEmojiPadding(tc.in))
		})
	}
}
