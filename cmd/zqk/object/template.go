package object

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

// getCommandOutputWriter returns the writer for command output (stdout or test buffer).
func getCommandOutputWriter(cmd *cobra.Command) interface{ Write([]byte) (int, error) } {
	ctx := cmd.Context()
	if ctx == nil {
		return nil
	}
	return logging.GetCommandOutputWriter(ctx)
}

// NewTemplateCmd creates a new template command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewTemplateCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectTemplateCommandBuilder()
	// Community draft canon: prefer this over quick/new.
	if cmd.Long != "" {
		cmd.Long = "Canonical draft path: generate YAML, edit, then object create --file.\n" + paths.RewriteCanonicalCLIInvocations("(Alternatives: zqk quick … for text/markdown; zqk new … for scenario drafts.)\n\n") + cmd.Long
	}
	// Add RunE implementation
	cli.BindAsyncProgress(cmd, runTemplate)
	configureKindPositionalValidation(cmd, true)
	return cmd
}

func runTemplate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		kind, err := resolvePositional0Kind(cmd, proc, args, "")
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		logging.FluentEvent(proc.Logger()).Debug("Generating template").
			Kind(kind).
			Log()

		// Load field registry to get field information
		// Reload to ensure we pick up newly added specs (like workflow)
		fieldRegistry := objects.GetGlobalFieldRegistry()
		if err := fieldRegistry.Reload(); err != nil {
			return cli.EnhanceError(cmd, errfmt.Newf("failed to load field registry").Wrap(err))
		}

		kindFields, err := fieldRegistry.GetFieldsForKind(kind)
		if err != nil {
			return cli.EnhanceError(cmd, errfmt.Errorf("failed to get fields for kind %s: %w", kind, err))
		}

		// Generate template
		template := generateTemplate(kind, kindFields, resolveIDValidator(proc), proc.Logger())

		var outputPath string
		if cmd != nil && cmd.Flags() != nil && cmd.Flags().Lookup(cli.FlagOutput) != nil {
			var flagBag clipkg.FlagBag
			outputPath = flagBag.String(cmd, cli.FlagOutput)
			if err := flagBag.Err(); err != nil {
				return err
			}
		}

		// Write template ("-" / empty → stdout; POSIX convention for CLI --output)
		if outputPath != emptyValue && outputPath != "-" {
			if err := fileutil.WriteSecureFile(outputPath, []byte(template)); err != nil {
				logging.FluentEvent(proc.Logger()).Error("Failed to write template file", err).
					Path(outputPath).
					Log()
				return cli.Guard(cmd).Err(err).Wrapf("failed to write template file: %w").Return()
			}
			logging.FluentEvent(proc.Logger()).Info("Template written").
				Path(outputPath).
				Log()
			// Write status message to stdout only (do not use WriteOutput; it would overwrite the file with the message)
			msg := fmt.Sprintf("Template written to: %s\n", outputPath)
			if w := getCommandOutputWriter(cmd); w != nil {
				if _, writeErr := w.Write([]byte(msg)); writeErr != nil {
					logging.LogSwallowedError(writeErr)
				}
			}
			return nil
		}
		return cli.WriteOutput(cmd, []byte(template))
	})(cmd, args)
}

// generateTemplate creates a YAML template for an object kind
func generateTemplate(kind string, kindFields *objects.KindFields, idValidator *validation.IDValidator, _ *logging.EventLogger) string {
	var builder strings.Builder

	writeTemplateHeader(&builder, kind, idValidator)
	fmt.Fprintf(&builder, "kind: %s\n", kind)
	fmt.Fprintf(&builder, "schema_version: %q\n\n", objectSchemaV2)

	originStatus, allStatusValues := loadLifecycleStatusInfo(kind)
	requiredFields, optionalFields := partitionTemplateFields(kind, kindFields)

	if len(requiredFields) > 0 {
		builder.WriteString("# Required fields\n")
		for i := range requiredFields {
			field := requiredFields[i]
			writeFieldTemplate(&builder, &field, true, originStatus, allStatusValues)
		}
		builder.WriteString("\n")
	}

	if len(optionalFields) > 0 {
		builder.WriteString("# Optional fields (uncomment and fill in as needed)\n")
		for i := range optionalFields {
			field := optionalFields[i]
			writeFieldTemplate(&builder, &field, false, originStatus, allStatusValues)
		}
	}

	return builder.String()
}

func writeTemplateHeader(builder *strings.Builder, kind string, idValidator *validation.IDValidator) {
	fmt.Fprintf(builder, "# Template for %s object\n", kind)
	fmt.Fprintf(builder, "# Fill in the values below and use: %s object create %s --file <this-file>\n", paths.CLICommandName, kind)
	if idValidator != nil {
		if err := idValidator.LoadPatterns(); err == nil {
			prefixes := idValidator.GetValidPrefixes(kind)
			pattern := idValidator.GetPattern(kind)
			if len(prefixes) > 0 {
				fmt.Fprintf(builder, "# Accepted ID prefixes: %s\n", strings.Join(prefixes, ", "))
			}
			if pattern != emptyValue {
				fmt.Fprintf(builder, "# Accepted ID pattern: %s\n", pattern)
			}
			if len(prefixes) > 0 || pattern != emptyValue {
				builder.WriteString("# (Omit 'id' to auto-generate a valid ID)\n")
			}
		}
	}
	builder.WriteString("# (Temp files named tmp-* or tmp_* are automatically removed after successful creation unless --keep-file is set)\n\n")
}

func loadLifecycleStatusInfo(kind string) (originStatus string, allStatusValues []string) {
	lifecycleLoader := objects.GetGlobalLifecycleLoader()
	lifecycle, err := lifecycleLoader.LoadLifecycle(kind)
	when.When(func() bool { return err == nil }).Then(func() {
		if origin, initErr := lifecycleLoader.GetOriginStatus(kind); initErr == nil {
			originStatus = origin
		}
		for _, status := range lifecycle.Statuses {
			allStatusValues = append(allStatusValues, status.Value)
		}
	}).OrElse(func() {
		originStatus = "proposed"
		allStatusValues = []string{"proposed", "approved", objectStatusInProgress, "implemented", objectStatusArchived}
	}).Run()
	return originStatus, allStatusValues
}

func partitionTemplateFields(kind string, kindFields *objects.KindFields) (requiredFields, optionalFields []objects.FieldInfo) {
	specializedSet := make(map[string]bool, len(kindFields.SpecializedFields))
	for i := range kindFields.SpecializedFields {
		specializedSet[kindFields.SpecializedFields[i].Name] = true
	}

	for i := range kindFields.AllFields {
		field := &kindFields.AllFields[i]
		if field.Name == "kind" || field.Name == "schema_version" {
			continue
		}

		when.When(func() bool {
			return field.Required || (kind == objects.KindAgentTask && field.Name == objects.FieldKeyArtifacts)
		}).Then(func() {
			requiredFields = append(requiredFields, *field)
		}).OrElse(func() {
			// Omit empty reference fields from the YAML template when unset,
			// except specialized typed reference fields (e.g., criteria_refs,
			// requirement_refs, zqk_session agent/persona/parent/model fields, persona refs).
			if isOptionalRefField(field) && !shouldIncludeOptionalRefInTemplate(kind, field.Name, specializedSet[field.Name]) {
				return
			}
			optionalFields = append(optionalFields, *field)
		}).Run()
	}

	if kind == objects.KindAgentTask {
		hasArtifacts := false
		for _, f := range requiredFields {
			if f.Name == objects.FieldKeyArtifacts {
				hasArtifacts = true
				break
			}
		}
		if !hasArtifacts {
			requiredFields = append(requiredFields, objects.FieldInfo{
				Name:        objects.FieldKeyArtifacts,
				Type:        "list",
				Description: "Files/components touched by this object.",
				Required:    true,
			})
		}
	}
	return requiredFields, optionalFields
}

// writeFieldTemplate writes a field to the template
func writeFieldTemplate(builder *strings.Builder, field *objects.FieldInfo, required bool, originStatus string, allStatusValues []string) {
	// Add field comment with description
	if field.Description != emptyValue {
		writeCommentBlock(builder, field.Description)
	}
	if field.Type != emptyValue {
		builder.WriteString("# (type: ")
		builder.WriteString(field.Type)
		builder.WriteString(")")
		if !required {
			builder.WriteString(" [optional]")
		}
		builder.WriteString("\n")
	} else if field.Description != emptyValue && !required {
		builder.WriteString("# [optional]\n")
	}

	// Special handling for status field - use lifecycle values
	when.When(func() bool { return field.Name == "status" && len(allStatusValues) > 0 }).Then(func() {
		builder.WriteString("# Valid values: ")
		for i, statusVal := range allStatusValues {
			if i > 0 {
				builder.WriteString(", ")
			}
			fmt.Fprintf(builder, "%q", statusVal)
		}
		builder.WriteString("\n")
	}).OrElseWhen(func() bool { return field.Type == "enum" && len(field.EnumValues) > 0 }).Then(func() {
		builder.WriteString("# Valid values: ")
		for i, enumVal := range field.EnumValues {
			if i > 0 {
				builder.WriteString(", ")
			}
			fmt.Fprintf(builder, "%q", enumVal)
		}
		builder.WriteString("\n")
	}).Run()

	// Write field name and placeholder value based on type
	placeholder := getPlaceholderValue(field, originStatus)
	switch {
	case required:
		fmt.Fprintf(builder, "%s: %s\n\n", field.Name, placeholder)
	case isOptionalRefField(field):
		fmt.Fprintf(builder, "# %s: %s\n\n", field.Name, placeholder)
	default:
		fmt.Fprintf(builder, "%s: # %s\n\n", field.Name, placeholder)
	}
}

func writeCommentBlock(builder *strings.Builder, text string) {
	for line := range strings.SplitSeq(text, "\n") {
		builder.WriteString("#")
		if line != emptyValue {
			builder.WriteString(" ")
			builder.WriteString(line)
		}
		builder.WriteString("\n")
	}
}

// getPlaceholderValue returns a placeholder value for a field based on its type
func getPlaceholderValue(field *objects.FieldInfo, originStatus string) string {
	// Special handling for status field - use origin status from lifecycle
	if field.Name == "status" && originStatus != emptyValue {
		return fmt.Sprintf("%q", originStatus)
	}
	// Base-object required metadata defaults should be valid out of the box so
	// first-run template->create tutorials are executable without hunting format rules.
	switch field.Name {
	case objects.FieldKeyCreatedAt, objects.FieldKeyUpdatedAt:
		return "\"2026-01-01T00:00:00Z\""
	case objects.FieldKeyCreatedBy, objects.FieldKeyUpdatedBy:
		return fmt.Sprintf("%q", pkgctx.SystemAccountID)
	}

	if isReferenceField(field) {
		if field.Type == "list" || field.Type == "array" || field.Type == "slice" {
			return "[]"
		}
		if field.SemanticType != emptyValue && field.SemanticType != "reference" {
			return fmt.Sprintf("\"# %s reference (e.g., %s:ID-###)\"", field.SemanticType, field.SemanticType)
		}
		return "\"# reference (e.g., REF-ID-001)\""
	}

	switch field.Type {
	case "string", "text":
		return "\"\""
	case "integer", "number":
		return "0"
	case "boolean":
		return "false"
	case "list":
		return "[]"
	case "map", "object":
		return "{}"
	case "enum":
		// For enum, use first value as placeholder if available
		if len(field.EnumValues) > 0 {
			return fmt.Sprintf("%q", field.EnumValues[0])
		}
		return "\"\""
	case "reference":
		// Unreachable for typed reference fields (isReferenceField above),
		// but keep parity if call sites bypass that guard.
		if field.SemanticType != emptyValue && field.SemanticType != "reference" {
			return fmt.Sprintf("\"# %s reference (e.g., %s:ID-###)\"", field.SemanticType, field.SemanticType)
		}
		return "\"# reference (e.g., REF-ID-001)\""
	default:
		return "\"\""
	}
}

func isReferenceField(field *objects.FieldInfo) bool {
	if field == nil {
		return false
	}
	return field.Type == "reference" ||
		field.SemanticType == "reference" ||
		strings.HasSuffix(field.Name, "_ref") ||
		strings.HasSuffix(field.Name, "_refs") ||
		((strings.HasSuffix(field.Name, "_id") || strings.HasSuffix(field.Name, "_ids")) && field.Name != "id" && field.Name != "namespace_id")
}

func isOptionalRefField(field *objects.FieldInfo) bool {
	if field == nil || field.Required {
		return false
	}
	return isReferenceField(field)
}

func shouldIncludeOptionalRefInTemplate(kind, fieldName string, isSpecialized bool) bool {
	if isSpecialized && strings.HasSuffix(fieldName, "_refs") {
		return true
	}
	if kind == objects.KindZqkSession {
		switch fieldName {
		case objects.FieldKeyAgentID,
			objects.FieldKeyPersonaRef,
			objects.FieldKeyParentSessionRef,
			objects.FieldKeyModelID:
			return true
		}
	}
	if kind == objects.KindPersona {
		switch fieldName {
		case objects.FieldKeyAgentSkillRefs,
			objects.FieldKeyInteractionPolicyRefs,
			objects.FieldKeyGoalRefs,
			objects.FieldKeyMissionRefs,
			objects.FieldKeyVocabularySchemeRefs:
			return true
		}
	}
	return false
}
