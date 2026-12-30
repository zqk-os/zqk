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
	"github.com/zqk-os/zqk/pkg/strutil"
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
	wildcard := schemeFlag == "all" || schemeFlag == "*"
	if (!explicitCustomScheme || wildcard) && (err != nil || len(all) == 0) {
		all = acronyms.ListAll()
	}

	if handled, werr := writeExplainStructured(cmd, formatNorm, all); handled {
		return werr
	}
	return cli.WriteOutput(cmd, []byte(acronyms.FormatTableGroupedByScheme(all)))
}

func formatExplainItem(item acronyms.Acronym) string {
	var sb strings.Builder
	if item.ID != "" {
		fmt.Fprintf(&sb, "ID         : %s\n", item.ID)
	}
	if item.SchemeRef != "" {
		fmt.Fprintf(&sb, "SCHEME     : %s\n", item.SchemeRef)
	}
	fmt.Fprintf(&sb, "ACRONYM    : %s\n", item.Code)
	fmt.Fprintf(&sb, "FULL NAME  : %s\n", item.FullName)
	fmt.Fprintf(&sb, "CATEGORY   : %s\n", item.Category)
	fmt.Fprintf(&sb, "DEFINITION : %s\n", item.Definition)
	fmt.Fprintf(&sb, "CONTEXT    : %s\n", item.Context)
	if len(item.RelatedRefs) > 0 {
		fmt.Fprintf(&sb, "RELATED    : %s\n", strings.Join(item.RelatedRefs, ", "))
	}
	return sb.String()
}

func renderExplainItem(
	cmd *cobra.Command,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	schemeFlag string,
	query string,
	formatNorm string,
	crossScheme bool,
) error {
	lookupScheme := schemeFlag
	if crossScheme {
		lookupScheme = "all"
	}

	var hits []acronyms.Acronym
	if store != nil {
		lookedUp, lookupErr := acronyms.LookupAllInStore(ctx, secCtx, store, query, lookupScheme)
		if lookupErr == nil {
			hits = lookedUp
		}
	}
	if len(hits) == 0 {
		if item, found := acronyms.Lookup(query); found {
			hits = []acronyms.Acronym{item}
		}
	}

	if len(hits) == 0 {
		return unknownAcronymError(ctx, secCtx, store, query, schemeFlag)
	}

	// Preserve single-object JSON/YAML for unambiguous lookups; emit a sequence for homonyms.
	var structured any = hits[0]
	if len(hits) > 1 {
		structured = hits
	}
	if handled, werr := writeExplainStructured(cmd, formatNorm, structured); handled {
		return werr
	}

	var sb strings.Builder
	if len(hits) > 1 {
		schemes := make(map[string]struct{}, len(hits))
		for _, h := range hits {
			if h.SchemeRef != "" {
				schemes[h.SchemeRef] = struct{}{}
			}
		}
		if len(schemes) > 1 {
			fmt.Fprintf(&sb, "Homonym %q appears in %d vocabulary schemes (%d senses):\n\n", hits[0].Code, len(schemes), len(hits))
		} else {
			fmt.Fprintf(&sb, "Term %q matched %d senses:\n\n", hits[0].Code, len(hits))
		}
	}
	for i, item := range hits {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(formatExplainItem(item))
		if len(item.RelatedRefs) > 0 {
			sb.WriteString("\n")
		}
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

func isListVerb(arg string) bool {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "list", "ls":
		return true
	default:
		return false
	}
}

func isFilterVerb(arg string) bool {
	return strings.EqualFold(strings.TrimSpace(arg), "filter")
}

func runExplain(cmd *cobra.Command, args []string) error {
	formatFlag := getStringFlag(cmd, "format")
	formatNorm, err := validateExplainFormat(formatFlag)
	if err != nil {
		return err
	}

	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		store := proc.Storage()
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		syncFlag := cli.OptionalBoolFlag(cmd, "sync")
		schemeFlag := strings.TrimSpace(getStringFlag(cmd, "scheme"))
		schemeChanged := cmd.Flags().Changed("scheme")
		explicitCustomScheme := schemeChanged && schemeFlag != "" && schemeFlag != acronyms.KernelAcronymsSchemeID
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
			return cli.WriteOutput(cmd, []byte(fmt.Sprintf(strutil.GlyphSuccess+" Successfully synchronized %d acronym terms into scheme %s\n", synced, acronyms.KernelAcronymsSchemeID)))
		}

		listMode := len(args) == 0
		filterMode := false
		query := ""
		if len(args) > 0 {
			raw := strings.TrimSpace(args[0])
			switch {
			case isListVerb(raw):
				listMode = true
				// list without an explicit --scheme enumerates every vocabulary schema.
				if !schemeChanged {
					schemeFlag = "all"
					explicitCustomScheme = true
				}
			case isFilterVerb(raw):
				listMode = true
				filterMode = true
				if !schemeChanged {
					return fmt.Errorf("explain filter requires --scheme <VOC-...>. Usage: %s",
						paths.CLIUsage("explain", "filter", "--scheme", "VOC-KERNEL-ACRONYMS"))
				}
			default:
				query = raw
			}
		}

		if explicitCustomScheme || (filterMode && schemeChanged) {
			if verr := verifyCustomScheme(ctx, secCtx, store, schemeFlag); verr != nil {
				// Wildcard "all" is a virtual scheme selector, not a stored object.
				if schemeFlag != "all" && schemeFlag != "*" {
					return verr
				}
			}
		}

		if listMode {
			return renderExplainList(cmd, ctx, secCtx, store, schemeFlag, explicitCustomScheme || schemeFlag == "all" || schemeFlag == "*", formatNorm)
		}

		if query == "" {
			return fmt.Errorf("acronym query must not be empty. Usage: %s",
				paths.CLIUsage("explain", "<acronym>"))
		}
		// Homonym disambiguation: search across schemes unless the caller pinned --scheme.
		crossScheme := !schemeChanged
		return renderExplainItem(cmd, ctx, secCtx, store, schemeFlag, query, formatNorm, crossScheme)
	})(cmd, args)
}
