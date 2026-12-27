package test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The expected string spells every glyph as an escape so the pin holds the
// legacy output bytes independently of the strutil constants that render them.

func TestRenderViewSectionsLocked_GH3567EmptyRegressionIsByteIdentical(t *testing.T) {
	t.Parallel()
	plain := func(a ...interface{}) string { return fmt.Sprint(a...) }
	p := dashboardPrinters{cyan: plain, green: plain, yellow: plain, red: plain, white: plain, bold: plain, dim: plain}
	var buf strings.Builder
	(&DashboardState{}).renderViewSectionsLocked(&buf, p, "regression", nil, nil)
	assert.Equal(t,
		"\U0001f6e1\ufe0f  REGRESSION TESTING SUITE (0 VERIFIED & INTACT CHAINS)\n"+
			strings.Repeat("\u2500", 78)+"\n"+
			"  \u2139 No completed regression test cases found.\n\n",
		buf.String())
}
