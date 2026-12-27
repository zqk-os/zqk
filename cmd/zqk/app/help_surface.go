package app

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	// maxDefaultVisibleTopLevelCommands bounds the default root help surface so
	// onboarding and everyday commands stay immediately scannable.
	maxDefaultVisibleTopLevelCommands = 25

	helpSurfaceAllFlag = "all"
	minHelpNamePadding = 11
)

var publicTopLevelGroupIDs = []string{
	"getting_started",
	"everyday",
	"integrations",
	"advanced",
}

// curatedTopLevelCommandNames defines the curated default top-level command set
// shown by `zqk --help` and `zqk help`. All other registered non-hidden commands
// remain directly executable and discoverable via `zqk help --all`.
var curatedTopLevelCommandNames = []string{
	// Getting Started (4)
	"init",
	"onboard",
	"quickstart",
	"prime",
	// Everyday Commands (12)
	"do",
	"go",
	"object",
	"new",
	"plan",
	"workflow",
	"system",
	"test",
	"grep",
	"query",
	"mutate",
	"explain",
	// Integrations & Automation (4)
	"mcp",
	"daemon",
	"feed",
	"scheduler",
	// Advanced Knowledge Kernel (4)
	"agent",
	"graph",
	"docman",
	"spec",
}

type helpSurfaceValidationResult struct {
	DefaultVisibleCount int
	FullVisibleCount    int
	GroupCounts         map[string]int
}

func curatedTopLevelCommandSet(allowlist []string) map[string]struct{} {
	set := make(map[string]struct{}, len(allowlist))
	for _, name := range allowlist {
		set[name] = struct{}{}
	}
	return set
}

// configureCuratedHelpSurface installs the curated default root help renderer
// and custom `help` subcommand supporting `--all` progressive disclosure.
// Subcommands continue to inherit Cobra's unmodified default help and usage output.
func configureCuratedHelpSurface(root *cobra.Command) {
	if root == nil {
		return
	}
	defaultHelpFunc := root.HelpFunc()
	defaultUsageFunc := root.UsageFunc()

	if root.Flags().Lookup(helpSurfaceAllFlag) == nil {
		root.Flags().Bool(helpSurfaceAllFlag, false, "Show all available top-level commands in help output")
	}

	root.SetHelpCommand(newCuratedHelpCmd(root))
	root.InitDefaultHelpCmd()

	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if cmd != root {
			defaultHelpFunc(cmd, args)
			return
		}
		showAll, err := readAndResetBoolFlag(cmd, helpSurfaceAllFlag)
		if err != nil {
			cmd.PrintErrln("Error reading help flag:", err)
			return
		}
		if err := renderRootHelp(cmd, showAll); err != nil {
			cmd.PrintErrln("Error rendering help:", err)
		}
	})

	root.SetUsageFunc(func(cmd *cobra.Command) error {
		if cmd != root {
			return defaultUsageFunc(cmd)
		}
		return renderRootUsage(cmd, false)
	})
}

func newCuratedHelpCmd(root *cobra.Command) *cobra.Command {
	helpCmd := &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		Long: "Help provides help for any command in the application.\n" +
			"By default, top-level help displays a curated set of onboarding and everyday commands.\n" +
			"Pass --all to display every registered top-level command.",
		Example: "  # Show curated top-level help\n" +
			"  zqk help\n" +
			"  # Show all registered top-level commands\n" +
			"  zqk help --all\n" +
			"  # Show help for a specific command\n" +
			"  zqk help object",
		ValidArgsFunction: func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeHelpTopics(root, args, toComplete)
		},
		RunE: func(c *cobra.Command, args []string) error {
			return runCuratedHelpCmd(root, c, args)
		},
	}
	helpCmd.Flags().Bool(helpSurfaceAllFlag, false, "Show all available top-level commands")
	return helpCmd
}

func runCuratedHelpCmd(root, helpCmd *cobra.Command, args []string) error {
	showAll, err := readAndResetBoolFlag(helpCmd, helpSurfaceAllFlag)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return renderRootHelp(root, showAll)
	}
	target, _, findErr := root.Find(args)
	if target == nil || findErr != nil {
		return fmt.Errorf("unknown help topic %#q", args)
	}
	if target == root {
		return renderRootHelp(root, showAll)
	}
	target.InitDefaultHelpFlag()
	target.InitDefaultVersionFlag()
	return target.Help()
}

func completeHelpTopics(root *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if root == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	cmd, _, err := root.Find(args)
	if err != nil || cmd == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var completions []string
	for _, sub := range cmd.Commands() {
		if sub.IsAvailableCommand() {
			completions = append(completions, fmt.Sprintf("%s\t%s", sub.Name(), sub.Short))
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func readAndResetBoolFlag(cmd *cobra.Command, flagName string) (bool, error) {
	if cmd == nil {
		return false, nil
	}
	flag := cmd.Flags().Lookup(flagName)
	if flag == nil {
		return false, nil
	}
	val, err := cmd.Flags().GetBool(flagName)
	if err != nil {
		return false, err
	}
	if flag.Changed || val {
		if setErr := flag.Value.Set("false"); setErr != nil {
			return val, setErr
		}
		flag.Changed = false
	}
	return val, nil
}

func renderRootHelp(root *cobra.Command, showAll bool) error {
	if root == nil {
		return fmt.Errorf("cannot render help for nil root command")
	}
	var b strings.Builder
	desc := strings.TrimRight(root.Long, "\n")
	if desc == "" {
		desc = strings.TrimRight(root.Short, "\n")
	}
	if desc != "" {
		b.WriteString(desc)
		b.WriteString("\n\n")
	}
	b.WriteString(formatRootUsage(root, showAll))
	_, err := io.WriteString(root.OutOrStdout(), b.String())
	return err
}

func renderRootUsage(root *cobra.Command, showAll bool) error {
	if root == nil {
		return fmt.Errorf("cannot render usage for nil root command")
	}
	_, err := io.WriteString(root.OutOrStderr(), formatRootUsage(root, showAll))
	return err
}

func formatRootUsage(root *cobra.Command, showAll bool) string {
	allowSet := curatedTopLevelCommandSet(curatedTopLevelCommandNames)
	grouped, additional, shownCount, totalCount, namePad := collectDisplayedGroupCommands(root, allowSet, showAll)

	var b strings.Builder
	fmt.Fprintf(&b, "Usage:\n  %s [command]\n", root.CommandPath())

	for _, g := range root.Groups() {
		cmds := grouped[g.ID]
		if len(cmds) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s\n", g.Title)
		b.WriteString(helpCommandTable(cmds, namePad))
	}

	if len(additional) > 0 {
		b.WriteString("\nAdditional Commands:\n")
		b.WriteString(helpCommandTable(additional, namePad))
	}

	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()
	if flagUsages := strings.TrimRight(root.LocalFlags().FlagUsages(), "\n"); flagUsages != "" {
		fmt.Fprintf(&b, "\nFlags:\n%s\n", flagUsages)
	}

	cmdPath := root.CommandPath()
	if !showAll {
		fmt.Fprintf(&b, "\nShowing %d curated commands (of %d total). Run %q to display all commands, or %q for details.\n",
			shownCount, totalCount, cmdPath+" help --all", cmdPath+" [command] --help")
	} else {
		fmt.Fprintf(&b, "\nUse %q for more information about a command.\n", cmdPath+" [command] --help")
	}

	return b.String()
}

func helpCommandTable(cmds []*cobra.Command, namePad int) string {
	rows := make([][]string, len(cmds))
	for i, sub := range cmds {
		rows[i] = []string{sub.Name(), sub.Short}
	}
	return strutil.Table{
		Rows:      rows,
		Indent:    "  ",
		Separator: strutil.NarrowColumnSeparator,
		Widths:    []int{namePad},
	}.String()
}

func collectDisplayedGroupCommands(
	root *cobra.Command,
	allowSet map[string]struct{},
	showAll bool,
) (map[string][]*cobra.Command, []*cobra.Command, int, int, int) {
	grouped := make(map[string][]*cobra.Command)
	var additional []*cobra.Command
	shownCount := 0
	totalCount := 0
	namePad := minHelpNamePadding

	for _, sub := range root.Commands() {
		if sub.Hidden || sub.Deprecated != "" {
			continue
		}
		if sub.Name() == "help" {
			if sub.GroupID == "" {
				additional = append(additional, sub)
			} else {
				grouped[sub.GroupID] = append(grouped[sub.GroupID], sub)
			}
			if len(sub.Name()) > namePad {
				namePad = len(sub.Name())
			}
			continue
		}
		if !sub.IsAvailableCommand() {
			continue
		}
		totalCount++
		_, isCurated := allowSet[sub.Name()]
		if !showAll && !isCurated {
			continue
		}
		shownCount++
		if sub.GroupID != "" {
			grouped[sub.GroupID] = append(grouped[sub.GroupID], sub)
		} else {
			additional = append(additional, sub)
		}
		if len(sub.Name()) > namePad {
			namePad = len(sub.Name())
		}
	}
	return grouped, additional, shownCount, totalCount, namePad
}

// parseRenderedHelpCommandNames extracts the displayed top-level command names
// from rendered root help output (all command sections prior to Flags).
func parseRenderedHelpCommandNames(helpOutput string) []string {
	var names []string
	inCommandSection := false
	for _, line := range strings.Split(helpOutput, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			inCommandSection = false
			continue
		}
		if !strings.HasPrefix(line, " ") {
			switch trimmed {
			case "Getting Started:",
				"Everyday Commands:",
				"Integrations & Automation:",
				"Advanced Knowledge Kernel:",
				"Administration:",
				"Additional Commands:",
				"Available Commands:":
				inCommandSection = true
			default:
				inCommandSection = false
			}
			continue
		}
		if inCommandSection && strings.HasPrefix(line, "  ") {
			fields := strings.Fields(trimmed)
			if len(fields) > 0 {
				names = append(names, fields[0])
			}
		}
	}
	return names
}

// validateCuratedHelpSurface enforces the static floor and completeness invariants:
//   - every allowlist entry is unique and registered as a non-hidden top-level command,
//   - default visible top-level command count (including `help` when present) <= 25,
//   - every registered public group retains at least one curated command,
//   - every registered non-hidden top-level command appears in renderedAllCommands.
func validateCuratedHelpSurface(
	root *cobra.Command,
	allowlist []string,
	renderedAllCommands []string,
) (helpSurfaceValidationResult, error) {
	if root == nil {
		return helpSurfaceValidationResult{}, fmt.Errorf("root command must not be nil")
	}

	registered := make(map[string]*cobra.Command)
	hasHelpCmd := false
	for _, sub := range root.Commands() {
		if sub.Hidden || sub.Deprecated != "" {
			continue
		}
		if sub.Name() == "help" {
			hasHelpCmd = true
			continue
		}
		if sub.IsAvailableCommand() {
			registered[sub.Name()] = sub
		}
	}

	groupCounts := make(map[string]int)
	seenAllow := make(map[string]struct{}, len(allowlist))
	for _, name := range allowlist {
		if _, dup := seenAllow[name]; dup {
			return helpSurfaceValidationResult{}, fmt.Errorf("duplicate command %q in curated help allowlist", name)
		}
		seenAllow[name] = struct{}{}
		sub, ok := registered[name]
		if !ok {
			return helpSurfaceValidationResult{}, fmt.Errorf("curated help allowlist references unregistered or hidden command %q", name)
		}
		if sub.GroupID != "" {
			groupCounts[sub.GroupID]++
		}
	}

	defaultVisible := len(allowlist)
	if hasHelpCmd {
		defaultVisible++
	}
	if defaultVisible > maxDefaultVisibleTopLevelCommands {
		return helpSurfaceValidationResult{}, fmt.Errorf(
			"default visible top-level command count %d exceeds maximum allowed %d",
			defaultVisible, maxDefaultVisibleTopLevelCommands,
		)
	}

	registeredGroups := make(map[string]bool)
	for _, g := range root.Groups() {
		registeredGroups[g.ID] = true
	}
	for _, gid := range publicTopLevelGroupIDs {
		if registeredGroups[gid] && groupCounts[gid] == 0 {
			return helpSurfaceValidationResult{}, fmt.Errorf("public help group %q has zero curated commands", gid)
		}
	}

	renderedSet := make(map[string]struct{}, len(renderedAllCommands))
	for _, name := range renderedAllCommands {
		renderedSet[name] = struct{}{}
	}
	var missing []string
	for name := range registered {
		if _, ok := renderedSet[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return helpSurfaceValidationResult{}, fmt.Errorf(
			"registered non-hidden commands omitted from help --all: %s",
			strings.Join(missing, ", "),
		)
	}

	return helpSurfaceValidationResult{
		DefaultVisibleCount: defaultVisible,
		FullVisibleCount:    len(registered),
		GroupCounts:         groupCounts,
	}, nil
}
