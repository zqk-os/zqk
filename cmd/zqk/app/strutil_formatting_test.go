package app

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func newPinnedUsageRoot() *cobra.Command {
	run := func(*cobra.Command, []string) {}
	root := &cobra.Command{Use: "zqk", Short: "pinned root"}
	root.AddGroup(&cobra.Group{ID: "getting_started", Title: "Getting Started:"})
	root.AddGroup(&cobra.Group{ID: "everyday", Title: "Everyday Commands:"})
	root.AddCommand(
		&cobra.Command{Use: "init", Short: "Initialize a project", GroupID: "getting_started", Run: run},
		&cobra.Command{Use: "object", Short: "Manage objects", GroupID: "everyday", Run: run},
		&cobra.Command{Use: "workflow", GroupID: "everyday", Run: run},
		&cobra.Command{Use: "a-very-long-command-name", Short: "Not curated", Run: run},
		&cobra.Command{Use: "secret", Short: "Hidden", Hidden: true, Run: run},
		&cobra.Command{Use: "help", Short: "Help about any command", Run: run},
	)
	return root
}

func TestStrutilFormattingRootUsageCurated(t *testing.T) {
	want := strings.Join([]string{
		"Usage:\n  zqk [command]\n",
		"\nGetting Started:\n",
		"  init        Initialize a project\n",
		"\nEveryday Commands:\n",
		"  object      Manage objects\n",
		"  workflow    \n",
		"\nAdditional Commands:\n",
		"  help        Help about any command\n",
		"\nFlags:\n  -h, --help[=true|false]   help for zqk\n",
		"\nShowing 3 curated commands (of 4 total). Run \"zqk help --all\" to display all commands, or \"zqk [command] --help\" for details.\n",
	}, "")
	assert.Equal(t, want, formatRootUsage(newPinnedUsageRoot(), false))
}

func TestStrutilFormattingRootUsageAll(t *testing.T) {
	want := strings.Join([]string{
		"Usage:\n  zqk [command]\n",
		"\nGetting Started:\n",
		"  init                     Initialize a project\n",
		"\nEveryday Commands:\n",
		"  object                   Manage objects\n",
		"  workflow                 \n",
		"\nAdditional Commands:\n",
		"  a-very-long-command-name Not curated\n",
		"  help                     Help about any command\n",
		"\nFlags:\n  -h, --help[=true|false]   help for zqk\n",
		"\nUse \"zqk [command] --help\" for more information about a command.\n",
	}, "")
	assert.Equal(t, want, formatRootUsage(newPinnedUsageRoot(), true))
}

func TestStrutilFormattingReminderAge(t *testing.T) {
	cases := map[time.Duration]string{
		0:                                     "0s",
		29*time.Second + 500*time.Millisecond: "30s",
		59*time.Second + 600*time.Millisecond: "60s",
		time.Minute:                           "1m",
		15*time.Minute + 30*time.Second:       "16m",
		59*time.Minute + 45*time.Second:       "60m",
		time.Hour:                             "1.0h",
		90 * time.Minute:                      "1.5h",
		26*time.Hour + 3*time.Minute:          "26.1h",
	}
	for d, want := range cases {
		assert.Equal(t, want, strutil.FormatDurationAge(d), d.String())
	}
}
