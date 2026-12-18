package explain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/acronyms"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"gopkg.in/yaml.v3"
)

// NewExplainCmd creates the `zqk explain` (and `zqk glossary`) command.
func NewExplainCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewExplainCommandBuilder(), &cobra.Command{
		RunE: runExplain,
	})
}

func getStringFlag(cmd *cobra.Command, name string) string {
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return ""
	}
	return val
}

func getBoolFlag(cmd *cobra.Command, name string) bool {
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		return false
	}
	return val
}

func validateExplainFormat(formatFlag string) (string, error) {
	formatNorm := strings.ToLower(strings.TrimSpace(formatFlag))
	switch formatNorm {
	case "", "table", "text", "json", "yaml", "yml":
		return formatNorm, nil
	default:
		return "", fmt.Errorf("unsupported --format %q (want table|text|json|yaml). Usage: %s",
			formatFlag, paths.CLIUsage("explain", "--format", "json"))
	}
}

func verifyCustomScheme(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	schemeFlag string,
) error {
	schemeFound := false
	if store != nil {
		if obj, rerr := store.Read(ctx, secCtx, schemeFlag); rerr == nil && obj != nil {
			schemeFound = true
		} else if storedTerms, lerr := acronyms.ListFromStore(ctx, secCtx, store, schemeFlag); lerr == nil && len(storedTerms) > 0 {
			schemeFound = true
		}
	}
	if !schemeFound {
		valid := acronyms.ListSchemeIDsFromStore(ctx, secCtx, store)
		return fmt.Errorf("unknown vocabulary scheme %q (not found in kernel; valid schemes: %s; default is %s). Run '%s' to list default acronyms",
			schemeFlag, strings.Join(valid, ", "), acronyms.KernelAcronymsSchemeID, paths.CLIUsage("explain"))
	}
	return nil
}

func writeExplainStructured(cmd *cobra.Command, formatNorm string, payload any) (bool, error) {
	switch formatNorm {
	case "json":
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return true, err
		}
		return true, cli.WriteOutput(cmd, append(data, '\n'))
	case "yaml", "yml":
		data, err := yaml.Marshal(payload)
		if err != nil {
			return true, err
		}
		return true, cli.WriteOutput(cmd, data)
	default:
		return false, nil
	}
}

func renderExplainList(
	cmd *cobra.Command,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	schemeFlag string,
	explicitCustomScheme bool,
	formatNorm string,
) error {
	var all []acronyms.Acronym
	var err error
	if store != nil {
		all, err = acronyms.ListFromStore(ctx, secCtx, store, schemeFlag)
	}
	if !explicitCustomScheme && (err != nil || len(all) == 0) {
		all = acronyms.ListAll()
	}

	if handled, werr := writeExplainStructured(cmd, formatNorm, all); handled {
		return werr
	}
	return cli.WriteOutput(cmd, []byte(acronyms.FormatTable(all)))
}

func renderExplainItem(
	cmd *cobra.Command,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	schemeFlag string,
	query string,
	formatNorm string,
) error {
	var item acronyms.Acronym
	var found bool
	if store != nil {
		lookedUp, ok, lookupErr := acronyms.LookupInStore(ctx, secCtx, store, query, schemeFlag)
		if lookupErr == nil && ok {
			item = lookedUp
			found = true
		}
	}
	if !found {
		item, found = acronyms.Lookup(query)
	}

	if !found {
		return unknownAcronymError(ctx, secCtx, store, query, schemeFlag)
	}

	if handled, werr := writeExplainStructured(cmd, formatNorm, item); handled {
		return werr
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
}

func unknownAcronymError(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	query string,
	schemeFlag string,
) error {
	var suggestions []string
	if store != nil {
		if storeSuggestions, suggestErr := acronyms.FindClosestInStore(ctx, secCtx, store, query, schemeFlag); suggestErr == nil {
			suggestions = storeSuggestions
		}
	}
	if len(suggestions) == 0 {
		suggestions = acronyms.FindClosest(query)
	}
	var hint string
	if len(suggestions) > 0 {
		hint = fmt.Sprintf("\nDid you mean: %s?", strings.Join(suggestions, ", "))
	}
	return fmt.Errorf("unknown kernel acronym %q.%s\nRun '%s' without arguments to see all registered acronyms",
		query, hint, paths.CLIUsage("explain"))
}

func runExplain(cmd *cobra.Command, args []string) error {
	formatFlag := getStringFlag(cmd, "format")
	formatNorm, err := validateExplainFormat(formatFlag)
	if err != nil {
		return err
	}

	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		store := proc.GetStorageProvider()
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		syncFlag := getBoolFlag(cmd, "sync")
		schemeFlag := strings.TrimSpace(getStringFlag(cmd, "scheme"))
		explicitCustomScheme := schemeFlag != "" && schemeFlag != acronyms.KernelAcronymsSchemeID
		if schemeFlag == "" {
			schemeFlag = acronyms.KernelAcronymsSchemeID
		}

		if syncFlag {
			if store == nil {
				return fmt.Errorf("storage provider unavailable. Run '%s' inside an initialized workspace",
					paths.CLIUsage("explain", "--sync"))
			}
			synced, serr := acronyms.SyncToKernel(ctx, secCtx, store)
			if serr != nil {
				return fmt.Errorf("failed to synchronize acronyms to kernel: %w", serr)
			}
			return cli.WriteOutput(cmd, []byte(fmt.Sprintf("✓ Successfully synchronized %d acronym terms into scheme %s\n", synced, acronyms.KernelAcronymsSchemeID)))
		}

		if explicitCustomScheme {
			if verr := verifyCustomScheme(ctx, secCtx, store, schemeFlag); verr != nil {
				return verr
			}
		}

		if len(args) == 0 {
			return renderExplainList(cmd, ctx, secCtx, store, schemeFlag, explicitCustomScheme, formatNorm)
		}

		query := strings.TrimSpace(args[0])
		if query == "" {
			return fmt.Errorf("acronym query must not be empty. Usage: %s",
				paths.CLIUsage("explain", "<acronym>"))
		}
		return renderExplainItem(cmd, ctx, secCtx, store, schemeFlag, query, formatNorm)
	})(cmd, args)
}
