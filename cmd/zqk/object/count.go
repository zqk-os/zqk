package object

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"

	"github.com/zqk-os/zqk/pkg/objects"
)

// NewCountCmd creates a new count command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewCountCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectCountCommandBuilder()
	// Add RunE implementation
	cli.BindAsyncProgress(cmd, runCount)

	// Add count-specific flags using shared utility (query flags not in DNA yet — count_harness_flags is expected-names only)
	clipkg.AddCountFlags(cmd)

	cmd.ValidArgsFunction = kindCompletion

	// Field-aware flag completions for count (group-by + filter).
	if err := cmd.RegisterFlagCompletionFunc("group-by", completeGroupBy); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := cmd.RegisterFlagCompletionFunc("filter", completeFilterField); err != nil {
		logging.LogSwallowedError(err)
	}

	ensureCmdAnnotations(cmd)
	cmd.Annotations[AnnotationKindValidate] = KindValidateCountArg0
	addAllKindsFlag(cmd)

	return cmd
}

func runCount(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if err := RequireElevatedInternal(cmd); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		var flags clipkg.FlagBag
		groupBy := flags.String(cmd, "group-by")
		includeZeroCount := flags.Bool(cmd, "include-zero-count")
		if err := flags.Err(); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		var multiKinds []string
		var singleKind string
		kindArg := ""
		if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
			kindArg = strings.TrimSpace(args[0])
		} else if k, err := cmd.Flags().GetString("kind"); err == nil && strings.TrimSpace(k) != "" {
			kindArg = strings.TrimSpace(k)
		}
		if kindArg != "" {
			if list, ok := kindsListFromPRERun(cmd); ok {
				if len(list) > 1 {
					multiKinds = list
				} else {
					singleKind = list[0]
				}
			} else {
				var rerr error
				if strings.Contains(kindArg, ",") {
					multiKinds, rerr = objects.ResolveAndValidateKindsCommaSeparated(proc.ProjectRoot(), kindArg)
				} else {
					singleKind, rerr = objects.ResolveAndValidateKindForProject(proc.ProjectRoot(), kindArg)
				}
				if rerr != nil {
					return cli.Guard(cmd).Err(rerr).Return()
				}
			}
		}

		// Build filters
		filters, nsScope, err := parseCountFilters(cmd, proc)
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		if singleKind != "" {
			if err := clipkg.ValidateFilterFields(singleKind, filters); err != nil {
				return cli.Guard(cmd).Err(err).Return()
			}
		}

		// If no kind specified or wildcard, count all discoverable kinds
		if kindArg == "" || kindArg == "*" || kindArg == "all" {
			return cli.EnhanceError(cmd, countAllKinds(cmd, proc, filters, groupBy, includeZeroCount, nsScope))
		}

		// Check if argument contains comma-separated kinds
		if strings.Contains(kindArg, ",") {
			return cli.EnhanceError(cmd, countMultipleKinds(cmd, proc, multiKinds, filters, includeZeroCount, nsScope))
		}

		// Single kind specified
		kind := singleKind
		logging.FluentEvent(proc.Logger()).Debug("Counting objects").
			String("kind", kind).
			Int("filter_count", len(filters)).
			String("group_by", groupBy).
			Log()

		if groupBy != emptyValue {
			return cli.EnhanceError(cmd, countSingleKindWithGrouping(cmd, proc, kind, filters, groupBy, nsScope))
		}
		return cli.EnhanceError(cmd, countSingleKindWithoutGrouping(cmd, proc, kind, filters, nsScope))
	})(cmd, args)
}

// outputAllKindsCount is now a wrapper around shared utility for backward compatibility
func outputAllKindsCount(cmd *cobra.Command, counts map[string]int, format string, scopeNote string, nsScope NamespaceQueryScope) error {
	data, err := clipkg.OutputAllKindsCount(counts, format, scopeNote, attachNamespaceScopeMeta(nil, nsScope))
	if err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}
	return cli.WriteOutput(cmd, data)
}
