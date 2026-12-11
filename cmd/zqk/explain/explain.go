package explain

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/acronyms"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"gopkg.in/yaml.v3"
)

// NewExplainCmd creates the `zqk explain` (and `zqk glossary`) command.
func NewExplainCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewExplainCommandBuilder(), &cobra.Command{
		RunE: runExplain,
	})
}

func runExplain(cmd *cobra.Command, args []string) error {
	formatFlag, _ := cmd.Flags().GetString("format")
	formatNorm := strings.ToLower(strings.TrimSpace(formatFlag))
	switch formatNorm {
	case "", "table", "text", "json", "yaml", "yml":
	default:
		return fmt.Errorf("unsupported --format %q (want table|text|json|yaml)", formatFlag)
	}

	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		store := proc.GetStorageProvider()
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		syncFlag, _ := cmd.Flags().GetBool("sync")
		schemeFlag, _ := cmd.Flags().GetString("scheme")
		schemeFlag = strings.TrimSpace(schemeFlag)
		explicitCustomScheme := schemeFlag != "" && schemeFlag != acronyms.KernelAcronymsSchemeID
		if schemeFlag == "" {
			schemeFlag = acronyms.KernelAcronymsSchemeID
		}

		if syncFlag {
			if store == nil {
				return fmt.Errorf("storage provider unavailable")
			}
			synced, err := acronyms.SyncToKernel(ctx, secCtx, store)
			if err != nil {
				return fmt.Errorf("failed to synchronize acronyms to kernel: %w", err)
			}
			return cli.WriteOutput(cmd, []byte(fmt.Sprintf("✓ Successfully synchronized %d acronym terms into scheme %s\n", synced, acronyms.KernelAcronymsSchemeID)))
		}

		if explicitCustomScheme {
			schemeFound := false
			if store != nil {
				if obj, rerr := store.Read(ctx, secCtx, schemeFlag); rerr == nil && obj != nil {
					schemeFound = true
				} else if storedTerms, lerr := acronyms.ListFromStore(ctx, secCtx, store, schemeFlag); lerr == nil && len(storedTerms) > 0 {
					schemeFound = true
				}
			}
			if !schemeFound {
				return fmt.Errorf("unknown vocabulary scheme %q (not found in kernel; default is %s)", schemeFlag, acronyms.KernelAcronymsSchemeID)
			}
		}

		if len(args) == 0 {
			var all []acronyms.Acronym
			var err error
			if store != nil {
				all, err = acronyms.ListFromStore(ctx, secCtx, store, schemeFlag)
			}
			if !explicitCustomScheme && (err != nil || len(all) == 0) {
				all = acronyms.ListAll()
			}

			switch formatNorm {
			case "json":
				data, err := json.MarshalIndent(all, "", "  ")
				if err != nil {
					return err
				}
				return cli.WriteOutput(cmd, append(data, '\n'))
			case "yaml", "yml":
				data, err := yaml.Marshal(all)
				if err != nil {
					return err
				}
				return cli.WriteOutput(cmd, data)
			}
			return cli.WriteOutput(cmd, []byte(acronyms.FormatTable(all)))
		}

		query := strings.TrimSpace(args[0])
		if query == "" {
			return fmt.Errorf("acronym query must not be empty")
		}
		var item acronyms.Acronym
		var found bool

		if store != nil {
			item, found, _ = acronyms.LookupInStore(ctx, secCtx, store, query, schemeFlag)
		}
		if !found {
			item, found = acronyms.Lookup(query)
		}

		if !found {
			var suggestions []string
			if store != nil {
				suggestions, _ = acronyms.FindClosestInStore(ctx, secCtx, store, query, schemeFlag)
			}
			if len(suggestions) == 0 {
				suggestions = acronyms.FindClosest(query)
			}
			var hint string
			if len(suggestions) > 0 {
				hint = fmt.Sprintf("\nDid you mean: %s?", strings.Join(suggestions, ", "))
			}
			return fmt.Errorf("unknown kernel acronym %q.%s\nRun 'zqk explain' without arguments to see all registered acronyms", query, hint)
		}

		switch formatNorm {
		case "json":
			data, err := json.MarshalIndent(item, "", "  ")
			if err != nil {
				return err
			}
			return cli.WriteOutput(cmd, append(data, '\n'))
		case "yaml", "yml":
			data, err := yaml.Marshal(item)
			if err != nil {
				return err
			}
			return cli.WriteOutput(cmd, data)
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("ACRONYM    : %s\n", item.Code))
		sb.WriteString(fmt.Sprintf("FULL NAME  : %s\n", item.FullName))
		sb.WriteString(fmt.Sprintf("CATEGORY   : %s\n", item.Category))
		sb.WriteString(fmt.Sprintf("DEFINITION : %s\n", item.Definition))
		sb.WriteString(fmt.Sprintf("CONTEXT    : %s\n", item.Context))
		if len(item.RelatedRefs) > 0 {
			sb.WriteString(fmt.Sprintf("RELATED    : %s\n", strings.Join(item.RelatedRefs, ", ")))
			sb.WriteString("\n")
		}
		return cli.WriteOutput(cmd, []byte(sb.String()))
	})(cmd, args)
}
