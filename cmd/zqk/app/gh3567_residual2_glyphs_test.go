package app

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/federation"
)

// The expected string spells every glyph as an escape so the pin holds the
// legacy output bytes independently of the strutil constants that render them.

func TestPrintJoinDiscovery_GH3567OutputIsByteIdentical(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "gh3567"}
	cmd.SetOut(&buf)
	plain := func(a ...any) string { return fmt.Sprint(a...) }
	resp := &federation.HandshakeResponse{
		KernelID:     "REM-GH3567",
		Capabilities: []federation.Capability{{ID: "CAP-1", Kind: "agent_skill", Name: "Review"}},
	}
	printJoinDiscovery(cmd, resp, plain, plain, plain)
	assert.Equal(t,
		"\u2714 Peer identified: REM-GH3567\n"+
			"\u2139 Trust Level: Verified (FHP v1.0)\n"+
			"\n\u2726 Advertised Capabilities:\n"+
			"  - CAP-1 (agent_skill): Review\n",
		buf.String())
}
