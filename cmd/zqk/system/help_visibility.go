package system

import "github.com/spf13/cobra"

// everydayVisibleSystemSubcommands defines the curated set of everyday
// operator and agent subcommands shown in `zqk system --help` (ADR-0049
// Wave 3). All other subcommands registered on `system` remain fully
// callable and spec-compliant, with Hidden set to true so the default
// help surface stays concise and scannable.
// Note: "init" and "agent-onboard" are hidden declared aliases of canonical
// top-level "init" and "onboard" (GH-3380) and are intentionally excluded.
var everydayVisibleSystemSubcommands = map[string]struct{}{
	"align":              {},
	"check":              {},
	"check-policy":       {},
	"completion":         {},
	"dashboard":          {},
	"doctor":             {},
	"git":                {},
	"health-digest":      {},
	"improvement-report": {},
	"metrics":            {},
	"repair":             {},
	"self-test":          {},
	"snapshot-expand":    {},
	"snapshot-scenario":  {},
	"snapshot-verify":    {},
	"state-commit":       {},
	"state-diff":         {},
	"state-restore":      {},
	"status":             {},
	"sync":               {},
	"sync-git-hooks":     {},
	"sync-specs":         {},
	"truth-sentinel":     {},
	"upgrade":            {},
	"validate":           {},
	"version":            {},
}

// applySystemHelpVisibility hides internal, maintenance-only, one-off
// migration, daemon-shim, and generated-spec subcommands from default
// `zqk system --help` output while preserving 100% backwards compatibility
// (every hidden subcommand remains registered, callable, and spec-covered).
func applySystemHelpVisibility(systemCmd *cobra.Command) {
	for _, sub := range systemCmd.Commands() {
		if _, keepVisible := everydayVisibleSystemSubcommands[sub.Name()]; !keepVisible {
			sub.Hidden = true
		}
	}
}
