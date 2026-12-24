package configsync

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// CommandHelpValidator verifies Cobra command help group bindings, subcommand
// name/alias uniqueness, and non-empty Short descriptions across the command tree.
type CommandHelpValidator struct {
	rootCmd *cobra.Command
}

// NewCommandHelpValidator constructs a CommandHelpValidator.
func NewCommandHelpValidator(rootCmd *cobra.Command) *CommandHelpValidator {
	return &CommandHelpValidator{rootCmd: rootCmd}
}

func (v *CommandHelpValidator) Name() string {
	return "command_help"
}

func (v *CommandHelpValidator) ConfigSource() string {
	return "cobra command help groups & metadata"
}

func (v *CommandHelpValidator) TruthSource() string {
	return "live cobra command tree"
}

// Validate walks the live Cobra command tree to detect orphan group references,
// colliding subcommand names/aliases, and visible commands missing help text.
func (v *CommandHelpValidator) Validate(ctx context.Context, _ string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v.rootCmd == nil {
		return nil, nil
	}

	var findings []Finding
	var walk func(parent *cobra.Command)
	walk = func(parent *cobra.Command) {
		validGroups := make(map[string]bool, len(parent.Groups()))
		for _, g := range parent.Groups() {
			if g != nil {
				validGroups[g.ID] = true
			}
		}

		seenNames := make(map[string]bool)
		seenAliases := make(map[string]string) // alias -> owner command name
		for _, sub := range parent.Commands() {
			cmdPath := sub.CommandPath()

			if sub.GroupID != "" && !validGroups[sub.GroupID] {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingOrphan,
					Entry:     cmdPath,
					Message:   fmt.Sprintf("command %q references unregistered GroupID %q on parent %q", cmdPath, sub.GroupID, parent.CommandPath()),
					Severity:  SeverityError,
				})
			}

			name := sub.Name()
			if seenNames[name] {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					Entry:     cmdPath,
					Message:   fmt.Sprintf("duplicate subcommand name %q under %q", name, parent.CommandPath()),
					Severity:  SeverityError,
				})
			} else {
				seenNames[name] = true
			}

			if owner, exists := seenAliases[name]; exists {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					Entry:     cmdPath,
					Message:   fmt.Sprintf("command name %q under %q collides with alias on %q", name, parent.CommandPath(), owner),
					Severity:  SeverityWarn,
				})
			}

			for _, alias := range sub.Aliases {
				owner, aliasExists := seenAliases[alias]
				switch {
				case seenNames[alias]:
					findings = append(findings, Finding{
						Validator: v.Name(),
						Kind:      FindingShadowed,
						Entry:     cmdPath,
						Message:   fmt.Sprintf("alias %q on %q collides with subcommand %q under %q", alias, cmdPath, alias, parent.CommandPath()),
						Severity:  SeverityWarn,
					})
				case aliasExists:
					findings = append(findings, Finding{
						Validator: v.Name(),
						Kind:      FindingShadowed,
						Entry:     cmdPath,
						Message:   fmt.Sprintf("alias %q on %q collides with alias on %q under %q", alias, cmdPath, owner, parent.CommandPath()),
						Severity:  SeverityWarn,
					})
				default:
					seenAliases[alias] = name
				}
			}

			if !sub.Hidden && strings.TrimSpace(sub.Short) == "" && strings.TrimSpace(sub.Long) == "" {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingMissing,
					Entry:     cmdPath,
					Message:   fmt.Sprintf("visible command %q has no Short or Long help description", cmdPath),
					Severity:  SeverityWarn,
				})
			}

			walk(sub)
		}
	}

	walk(v.rootCmd)
	return findings, nil
}
