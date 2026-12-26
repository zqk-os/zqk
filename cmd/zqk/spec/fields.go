package spec

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
)

// NewSpecFieldsCmd creates the "spec fields" subcommand.
func NewSpecFieldsCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSpecFieldsCommandBuilder(), &cobra.Command{
		Use:   "fields <kind>",
		Short: "Inspect field schema and validation rules for an object kind",
		Long:  "List all fields and their types, permissions, validation rules, and purposes for an object kind specification.",
	})

	cli.BindAsyncProgress(cmd, runSpecFields)
	return cmd
}

type specFieldItem struct {
	Name         string         `json:"name" yaml:"name"`
	Type         string         `json:"type" yaml:"type"`
	Required     bool           `json:"required" yaml:"required"`
	SemanticType string         `json:"semantic_type,omitempty" yaml:"semantic_type,omitempty"`
	Permissions  string         `json:"permissions,omitempty" yaml:"permissions,omitempty"`
	Purpose      string         `json:"purpose,omitempty" yaml:"purpose,omitempty"`
	Validation   map[string]any `json:"validation,omitempty" yaml:"validation,omitempty"`
}

func runSpecFields(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		_, spec, fieldsMap, err := resolveSpecAndFields(cmd, proc, args[0])
		if err != nil {
			return err
		}
		requiredOnly, err := readBoolFlagIfPresent(cmd, "required-only")
		if err != nil {
			return err
		}

		items := collectSpecFieldItems(fieldsMap, requiredOnly)
		format := cli.GetFormat(cmd)
		if format == "json" || format == "yaml" || format == "yml" {
			data := map[string]any{
				"ontology":    spec.Ontology,
				"total_count": len(items),
				"fields":      items,
			}
			return cli.FormatOutput(cmd, data)
		}

		return cli.WriteOutput(cmd, []byte(renderSpecFieldsTable(spec, items)))
	})(cmd, args)
}

func collectSpecFieldItems(fieldsMap map[string]any, requiredOnly bool) []specFieldItem {
	var items []specFieldItem
	for fn, fv := range fieldsMap {
		fMap, ok := fv.(map[string]any)
		if !ok {
			continue
		}

		isRequired := false
		var valMap map[string]any
		if vBlock, ok := fMap["validation"].(map[string]any); ok {
			valMap = vBlock
			if req, ok := vBlock["required"].(bool); ok && req {
				isRequired = true
			}
		}
		if requiredOnly && !isRequired {
			continue
		}

		fType := objects.GetString(fMap, "type")
		if fType == "" {
			fType = "unknown"
		}
		purpose := ""
		if chk, ok := fMap["checklist"].(map[string]any); ok {
			purpose = objects.GetString(chk, "purpose")
		}

		items = append(items, specFieldItem{
			Name:         fn,
			Type:         fType,
			Required:     isRequired,
			SemanticType: objects.GetString(fMap, "semantic_type"),
			Permissions:  objects.GetString(fMap, "permissions"),
			Purpose:      purpose,
			Validation:   valMap,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Required != items[j].Required {
			return items[i].Required // required first
		}
		return items[i].Name < items[j].Name
	})
	return items
}

func renderSpecFieldsTable(spec *objects.Spec, items []specFieldItem) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "Fields for %s (%d fields)\n", spec.Ontology, len(items))
	buf.WriteString(strings.Repeat("=", len(spec.Ontology)+25) + "\n\n")

	colName, colType, colReq, colSem, colPerm, colPurpose := "FIELD", "TYPE", "REQ", "SEMANTIC", "PERM", "PURPOSE"
	maxName, maxType, maxSem, maxPerm := len(colName), len(colType), len(colSem), len(colPerm)
	for _, it := range items {
		maxName = max(maxName, len(it.Name))
		maxType = max(maxType, len(it.Type))
		maxSem = max(maxSem, len(it.SemanticType))
		maxPerm = max(maxPerm, len(it.Permissions))
	}

	formatStr := fmt.Sprintf("%%-%ds  %%-%ds  %%-3s  %%-%ds  %%-%ds  %%s\n", maxName, maxType, maxSem, maxPerm)
	fmt.Fprintf(&buf, formatStr, colName, colType, colReq, colSem, colPerm, colPurpose)
	fmt.Fprintf(&buf, formatStr,
		strings.Repeat("-", maxName),
		strings.Repeat("-", maxType),
		"---",
		strings.Repeat("-", maxSem),
		strings.Repeat("-", maxPerm),
		strings.Repeat("-", 30))

	for _, it := range items {
		reqStr := "no"
		if it.Required {
			reqStr = "yes"
		}
		pSummary := it.Purpose
		if runes := []rune(pSummary); len(runes) > 60 {
			pSummary = string(runes[:57]) + "..."
		}
		fmt.Fprintf(&buf, formatStr, it.Name, it.Type, reqStr, it.SemanticType, it.Permissions, pSummary)
	}
	return buf.String()
}
