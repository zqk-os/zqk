package domain

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

const emptyValue = ""

// NewDiscoverCmd creates the discover command from the generated builder
func NewDiscoverCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDomainDiscoverCommandBuilder()
	cli.BindAsyncProgress(cmd, runDiscover)
	return cmd
}

func runDiscover(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		listResult, err := listDomainRegistries(proc, 100)
		if err != nil {
			return errfmt.Newf("failed to list domain_registry objects").Wrap(err)
		}

		if listResult == nil || len(listResult.Objects) == 0 {
			msg := paths.RewriteCanonicalCLIInvocations("No domain registries found.\nUse 'zqk object create domain_registry --file <yaml>' to register a domain.\n")
			return cli.WriteOutput(cmd, []byte(msg))
		}

		sortedObjs := make([]map[string]any, len(listResult.Objects))
		copy(sortedObjs, listResult.Objects)
		sort.Slice(sortedObjs, func(i, j int) bool {
			idI, _ := sortedObjs[i][objects.FieldKeyID].(string)
			idJ, _ := sortedObjs[j][objects.FieldKeyID].(string)
			return idI < idJ
		})

		var sb strings.Builder
		fmt.Fprintf(&sb, "Discovered %d domain registr(y/ies):\n", len(sortedObjs))
		for _, obj := range sortedObjs {
			id, _ := obj[objects.FieldKeyID].(string)
			title, _ := obj[objects.FieldKeyTitle].(string)
			if id != emptyValue {
				fmt.Fprintf(&sb, "  - %s", id)
				if title != emptyValue {
					fmt.Fprintf(&sb, " (%s)", title)
				}
				sb.WriteByte('\n')
			}
		}
		return cli.WriteOutput(cmd, []byte(sb.String()))
	})(cmd, args)
}
