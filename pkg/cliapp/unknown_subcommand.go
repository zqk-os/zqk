package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// UnknownSubcommandError is returned when a non-runnable command group is
// invoked with an unrecognized subcommand token (with or without --help).
type UnknownSubcommandError struct {
	Command     *cobra.Command
	Unknown     string
	Suggestions []string
}

func (e *UnknownSubcommandError) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "unknown command %q for %q", e.Unknown, e.Command.CommandPath())
	if len(e.Suggestions) > 0 {
		sb.WriteString("\n\nDid you mean this?\n")
		for _, s := range e.Suggestions {
			fmt.Fprintf(&sb, "\t%s\n", s)
		}
	}
	return sb.String()
}

// ValidateUnknownSubcommand checks whether args target a non-runnable command
// group with an unrecognized subcommand token, including when --help / -h or
// the `help` subcommand is used.
//
// Cobra's built-in legacyArgs only validates unknown subcommands on the root
// command (`!cmd.HasParent()`), causing subcommand groups like `zqk system
// no-such-command --help` to silently print group help and exit 0.
func ValidateUnknownSubcommand(root *cobra.Command, args []string) error {
	if root == nil || len(args) == 0 {
		return nil
	}

	targetArgs := args
	switch args[0] {
	case "__complete", "__completeNoDesc":
		return nil
	case "help":
		if len(args) == 1 {
			return nil
		}
		targetArgs = args[1:]
	}

	cmd, remaining, err := root.Find(targetArgs)
	if err != nil {
		return err
	}
	if cmd == nil || !cmd.HasSubCommands() || cmd.Runnable() {
		return nil
	}

	posArgs := extractPositionalArgs(cmd, remaining)
	if len(posArgs) == 0 {
		return nil
	}

	unknown := posArgs[0]
	return &UnknownSubcommandError{
		Command:     cmd,
		Unknown:     unknown,
		Suggestions: suggestSubcommands(cmd, unknown),
	}
}

// extractPositionalArgs strips known flags (and their values) from remaining
// args, returning only positional tokens.
func extractPositionalArgs(cmd *cobra.Command, args []string) []string {
	localFlags := cmd.Flags()
	inheritedFlags := cmd.InheritedFlags()
	persistentFlags := cmd.PersistentFlags()

	lookupLong := func(name string) *pflag.Flag {
		if f := localFlags.Lookup(name); f != nil {
			return f
		}
		if f := persistentFlags.Lookup(name); f != nil {
			return f
		}
		return inheritedFlags.Lookup(name)
	}
	lookupShort := func(short string) *pflag.Flag {
		if f := localFlags.ShorthandLookup(short); f != nil {
			return f
		}
		if f := persistentFlags.ShorthandLookup(short); f != nil {
			return f
		}
		return inheritedFlags.ShorthandLookup(short)
	}

	pos := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		s := args[i]
		if s == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if s == "-h" || s == "--help" {
			continue
		}
		if strings.HasPrefix(s, "--") {
			if strings.Contains(s, "=") {
				continue
			}
			f := lookupLong(s[2:])
			if f != nil && f.NoOptDefVal == "" && i+1 < len(args) {
				i++
			}
			continue
		}
		if strings.HasPrefix(s, "-") && len(s) > 1 {
			if strings.Contains(s, "=") {
				continue
			}
			if len(s) == 2 {
				f := lookupShort(s[1:])
				if f != nil && f.NoOptDefVal == "" && i+1 < len(args) {
					i++
				}
			}
			continue
		}
		if s != "" {
			pos = append(pos, s)
		}
	}
	return pos
}

// suggestSubcommands returns nearest-match subcommand names for unknown,
// checking Cobra's built-in suggestions first and falling back to hidden
// subcommands as well so mistyped commands always get helpful hints.
func suggestSubcommands(cmd *cobra.Command, unknown string) []string {
	if cmd.DisableSuggestions {
		return nil
	}
	minDist := cmd.SuggestionsMinimumDistance
	if minDist <= 0 {
		minDist = 2
	}

	if suggestions := cmd.SuggestionsFor(unknown); len(suggestions) > 0 {
		return suggestions
	}

	type candidate struct {
		name string
		dist int
	}
	var cands []candidate
	lowerUnknown := strings.ToLower(unknown)
	for _, sub := range cmd.Commands() {
		if sub.Deprecated != "" {
			continue
		}
		name := sub.Name()
		lowerName := strings.ToLower(name)
		d := levenshteinDistance(lowerUnknown, lowerName)
		if d <= minDist || strings.HasPrefix(lowerName, lowerUnknown) || strings.HasPrefix(lowerUnknown, lowerName) {
			cands = append(cands, candidate{name: name, dist: d})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].dist != cands[j].dist {
			return cands[i].dist < cands[j].dist
		}
		return cands[i].name < cands[j].name
	})

	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.name)
		if len(out) >= 3 {
			break
		}
	}
	return out
}

func levenshteinDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, 0, lb)
	curr := make([]int, 0, lb)
	for j := 0; j <= lb; j++ {
		prev = append(prev, j)
		curr = append(curr, 0)
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}
