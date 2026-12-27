package grep

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/search"
)

func runGrepStats(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	format := flags.String(cmd, "format")
	pathFlag := flags.String(cmd, "path")
	statsLang := flags.String(cmd, "stats-lang")
	includeHidden := flags.Bool(cmd, "hidden")
	if err := flags.Err(); err != nil {
		return err
	}

	targetPath := resolveROIProjectRoot(pathFlag, args)
	var languages []string
	if strings.TrimSpace(statsLang) != "" {
		languages = splitRawLanguages([]string{statsLang})
	}

	stats, err := search.ComputePolyglotIndexStats(cmd.Context(), targetPath, search.PolyglotIndexStatsOptions{
		Languages:     languages,
		IncludeHidden: includeHidden,
	})
	if err != nil {
		return fmt.Errorf("failed computing polyglot symbol-index stats: %w", err)
	}

	return renderPolyglotStats(cmd.OutOrStdout(), format, stats)
}

func renderPolyglotStats(out io.Writer, format string, stats *search.PolyglotIndexStats) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case formatJSON:
		return cli.WriteJSON(out, stats)
	case formatYAML:
		return cli.WriteYAML(out, stats)
	default:
		_, err := io.WriteString(out, search.FormatPolyglotIndexStats(stats))
		return err
	}
}
