package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
)

// RewriteSubcommandHelpPath rewrites CLI invocation examples in Long and Example
// across cmd and all of its nested subcommands from oldPath to newPath
// (e.g. "scheduler" -> "job", "feed" -> "agent feed", "object inspect" -> "inspect").
func RewriteSubcommandHelpPath(cmd *cobra.Command, oldPath, newPath string) {
	if cmd == nil || oldPath == "" || newPath == "" || oldPath == newPath {
		return
	}
	cliName := paths.CLICommandName
	if cliName == "" {
		cliName = paths.CLICommandNameDefault
	}
	rewrite := func(s string) string {
		if s == "" {
			return s
		}
		out := replaceCommandPrefix(s, cliName+" "+oldPath, cliName+" "+newPath)
		if cliName != paths.CLICommandNameDefault {
			out = replaceCommandPrefix(out, paths.CLICommandNameDefault+" "+oldPath, paths.CLICommandNameDefault+" "+newPath)
		}
		return out
	}
	cmd.Long = rewrite(cmd.Long)
	cmd.Example = rewrite(cmd.Example)
	for _, sub := range cmd.Commands() {
		RewriteSubcommandHelpPath(sub, oldPath, newPath)
	}
}

func replaceCommandPrefix(text, oldPrefix, newPrefix string) string {
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(text) {
		idx := strings.Index(text[i:], oldPrefix)
		if idx < 0 {
			b.WriteString(text[i:])
			break
		}
		matchStart := i + idx
		matchEnd := matchStart + len(oldPrefix)
		// Ensure boundary before oldPrefix (start of string or whitespace/quote/backtick)
		validBefore := matchStart == 0 || isCommandBoundaryChar(text[matchStart-1])
		// Ensure boundary after oldPrefix (end of string or whitespace/quote/backtick/newline)
		validAfter := matchEnd == len(text) || isCommandBoundaryChar(text[matchEnd])
		if validBefore && validAfter {
			b.WriteString(text[i:matchStart])
			b.WriteString(newPrefix)
			i = matchEnd
		} else {
			b.WriteString(text[i : matchStart+1])
			i = matchStart + 1
		}
	}
	return b.String()
}

func isCommandBoundaryChar(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\r', '"', '\'', '`', '(', ')', ',', ';':
		return true
	default:
		return false
	}
}
