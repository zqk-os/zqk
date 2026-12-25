package spec

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NewSpecGetCmd creates the "spec get" / "spec show" subcommand.
func NewSpecGetCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSpecGetCommandBuilder(), &cobra.Command{
		Use:     "get <kind>",
		Aliases: []string{"show"},
		Short:   "Get object specification details",
		Long:    "Display specification details for an object kind including ontology, traits, and field requirements.",
	})

	cli.BindAsyncProgress(cmd, runSpecGet)
	return cmd
}

func runSpecGet(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		_, spec, fieldsMap, err := resolveSpecAndFields(cmd, proc, args[0])
		if err != nil {
			return err
		}
		raw, err := readBoolFlagIfPresent(cmd, "raw")
		if err != nil {
			return err
		}

		fieldNames := make([]string, 0, len(fieldsMap))
		var requiredFields []string
		for fn, fv := range fieldsMap {
			fieldNames = append(fieldNames, fn)
			if fMap, ok := fv.(map[string]any); ok {
				if vBlock, ok := fMap["validation"].(map[string]any); ok {
					if req, ok := vBlock["required"].(bool); ok && req {
						requiredFields = append(requiredFields, fn)
					}
				}
			}
		}
		sort.Strings(fieldNames)
		sort.Strings(requiredFields)

		traits := spec.ResolvedTraits
		if raw || len(traits) == 0 {
			traits = spec.Traits
		}

		format := cli.GetFormat(cmd)
		if format == "json" || format == "yaml" || format == "yml" {
			data := map[string]any{
				"schema_version":  spec.SchemaVersion,
				"ontology":        spec.Ontology,
				"extends":         spec.Extends,
				"composes":        spec.Composes,
				"visibility":      spec.Visibility,
				"namespace":       spec.Namespace,
				"description":     spec.Description,
				"id_prefixes":     spec.IDPrefixes,
				"id_synonyms":     spec.IDSynonyms,
				"storage_profile": spec.StorageProfile,
				"traits":          traits,
				"required_fields": requiredFields,
				"field_count":     len(fieldNames),
				"fields":          fieldsMap,
			}
			return cli.FormatOutput(cmd, data)
		}

		// Table format
		var buf strings.Builder
		fmt.Fprintf(&buf, "Specification: %s\n", spec.Ontology)
		buf.WriteString(strings.Repeat("=", len(spec.Ontology)+15) + "\n\n")
		fmt.Fprintf(&buf, "  Schema Version:    %s\n", spec.SchemaVersion)
		fmt.Fprintf(&buf, "  Ontology:          %s\n", spec.Ontology)
		if spec.Extends != "" {
			fmt.Fprintf(&buf, "  Extends:           %s\n", spec.Extends)
		}
		if len(spec.Composes) > 0 {
			fmt.Fprintf(&buf, "  Composes:          %s\n", strings.Join(spec.Composes, ", "))
		}
		if spec.Visibility != "" {
			fmt.Fprintf(&buf, "  Visibility:        %s\n", spec.Visibility)
		}
		if spec.StorageProfile != "" {
			fmt.Fprintf(&buf, "  Storage Profile:   %s\n", spec.StorageProfile)
		}
		if len(spec.IDPrefixes) > 0 {
			fmt.Fprintf(&buf, "  ID Prefixes:       %s\n", strings.Join(spec.IDPrefixes, ", "))
		}
		if spec.Description != "" {
			fmt.Fprintf(&buf, "\nDescription:\n  %s\n", spec.Description)
		}
		if len(traits) > 0 {
			fmt.Fprintf(&buf, "\nTraits (%d):\n", len(traits))
			for _, t := range traits {
				fmt.Fprintf(&buf, "  - %s\n", t)
			}
		}
		fmt.Fprintf(&buf, "\nFields (%d):\n", len(fieldNames))
		fmt.Fprintf(&buf, "  Required: %s\n", strings.Join(requiredFields, ", "))
		fmt.Fprintf(&buf, "  All:      %s\n", strings.Join(fieldNames, ", "))
		buf.WriteString(paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("\nTip: Run 'zqk spec fields %s' for field-level attributes and validation rules.\n", spec.Ontology)))

		return cli.WriteOutput(cmd, []byte(buf.String()))
	})(cmd, args)
}
