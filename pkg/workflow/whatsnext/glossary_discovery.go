package whatsnext

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
)

// GlossaryDiscoveryTip steers agents toward schema-grouped vocabulary lookup.
// Surfaced on whats-next so orientation always points at zqk explain / zqk glossary.
func GlossaryDiscoveryTip() string {
	return "Glossary: look up schema-grouped kernel terms with " +
		paths.CLIUsage("explain", "<TERM>") + " or " + paths.CLIUsage("glossary") +
		" (list groups by VOC schema; filter with --scheme VOC-KERNEL-ACRONYMS|ARCHITECTURE|CLI|PROCESS)."
}

// AppendGlossaryDiscoveryTip appends the glossary discovery cue when missing.
func AppendGlossaryDiscoveryTip(tips []string) []string {
	cue := GlossaryDiscoveryTip()
	for _, tip := range tips {
		if strings.Contains(tip, "schema-grouped") || strings.Contains(tip, paths.CLIUsage("glossary")) {
			return tips
		}
	}
	return append(tips, cue)
}
