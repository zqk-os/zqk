package lifecycle_builders

import (
	"fmt"
	"go/format"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/drifthotspots"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	emptyValue                     = ""
	defaultVersion                 = "v1_0_0"
	defaultVersionPackage          = "bldr_lifecycle_v1"
	maxGeneratedLifecycleFuncLines = 75
)

// GenerateBuilderFromYAML reads a YAML lifecycle file and generates a builder Go file
func GenerateBuilderFromYAML(yamlPath, outputDir string) error {
	if err := strutil.ErrorOnBlank(outputDir, "output directory"); err != nil {
		return err
	}
	// Read YAML file
	data, err := fileutil.ReadFile(yamlPath)
	if err != nil {
		return errfmt.Newf("failed to read YAML file").Wrap(err)
	}

	// Parse YAML into Lifecycle
	var lifecycle objects.Lifecycle
	if err := yaml.Unmarshal(data, &lifecycle); err != nil {
		return errfmt.Newf("failed to parse YAML").Wrap(err)
	}

	// Determine object type (use filename as fallback if object_type field is empty)
	baseName := filepath.Base(yamlPath)
	objectType := strings.TrimSuffix(baseName, "_lifecycle.yaml")
	objectType = strings.TrimSuffix(objectType, "_lifecycle.yml")
	objectType = strings.TrimSuffix(objectType, ".yaml")
	objectType = strings.TrimSuffix(objectType, ".yml")
	if lifecycle.ObjectType != emptyValue {
		objectType = lifecycle.ObjectType
	}

	// Generate to sibling directory: pkg/specbuilder/bldr_lifecycle_v1 (same level as lifecycle_builders)
	parentDir := filepath.Dir(outputDir)
	versionDir := filepath.Join(parentDir, defaultVersionPackage)
	if err := fileutil.MkdirAll(versionDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create version directory").Wrap(err)
	}

	modRoot, err := paths.ModuleRootFromPath(outputDir)
	if err != nil {
		return errfmt.Newf("module root for codegen").Wrap(err)
	}
	modImport, err := paths.ModuleImportPath(modRoot)
	if err != nil {
		return errfmt.Newf("module import path").Wrap(err)
	}
	wireToConst, err := drifthotspots.LoadFieldKeyWireToConstFromModuleRoot(modRoot)
	if err != nil {
		return errfmt.Newf("field keys for codegen").Wrap(err)
	}

	// Parent import is always the lifecycle_builders package (BaseLifecycleBuilder / RegisterBuilder),
	// not filepath.Base(outputDir). Passing --output-dir pkg/specbuilder/bldr_lifecycle_v1 used to
	// emit a self-import and break the build.
	code, err := generateBuilderCode(&lifecycle, objectType, defaultVersion, defaultVersionPackage, wireToConst, modImport, "lifecycle_builders")
	if err != nil {
		return errfmt.Newf("failed to generate code").Wrap(err)
	}

	// Format Go code
	formatted, err := format.Source([]byte(code))
	if err != nil {
		// If formatting fails, use unformatted code (better than failing completely)
		formatted = []byte(code)
	}

	// Output file: {object_type}_builder.go (version in directory/package name, not filename)
	outputFile, err := safepath.JoinUnderRoot(versionDir, fmt.Sprintf("%s_builder.go", objectType))
	if err != nil {
		return errfmt.Newf("invalid output file path for %q", objectType).Wrap(err)
	}

	// Write output file atomically
	if err := fileutil.WriteFileAtomic(outputFile, formatted, paths.FilePerm644); err != nil {
		return errfmt.Newf("failed to write output file").Wrap(err)
	}

	return nil
}

// mapKeyExpr returns a Go map key expression: objects.FieldKeyX when wire matches field_keys.go, else quoted string.
func mapKeyExpr(k string, wireToConst map[string]string) string {
	if cname, ok := wireToConst[k]; ok {
		return "objects." + cname
	}
	return fmt.Sprintf("%q", k)
}

// generateBuilderCode generates Go code for a lifecycle builder from a Lifecycle
//
//nolint:unparam // Codegen helpers currently return an always-nil error for forward compatibility.
func generateBuilderCode(lifecycle *objects.Lifecycle, objectType, version, packageName string, wireToConst map[string]string, moduleImport, specbuilderChildDir string) (string, error) {
	var buf strings.Builder

	typeName := toCamelCase(objectType) + "LifecycleBuilder"
	constructorName := "New" + typeName
	parentImport := paths.SpecbuilderPackageImportPath(moduleImport, specbuilderChildDir)

	writeLifecycleHeaderAndType(&buf, typeName, objectType, version, packageName, moduleImport, parentImport)
	writeLifecycleConstructor(&buf, lifecycle, typeName, constructorName, objectType, version, wireToConst)
	if len(lifecycle.Statuses) > 0 || len(lifecycle.Transitions) > 0 {
		writeLifecycleDataMethods(&buf, lifecycle, typeName, objectType)
	}

	buf.WriteString("func init() {\n")
	fmt.Fprintf(&buf, "\tlifecycle_builders.RegisterBuilder(%s())\n", constructorName)
	buf.WriteString("}\n")

	return buf.String(), nil
}

func writeLifecycleHeaderAndType(buf *strings.Builder, typeName, objectType, version, packageName, moduleImport, parentImport string) {
	buf.WriteString("// Code generated by zqk-admin system generate-builders. DO NOT EDIT.\n\n")
	fmt.Fprintf(buf, "package %s\n\n", packageName)

	buf.WriteString("import (\n")
	fmt.Fprintf(buf, "\t%q\n", paths.ObjectsImportPath(moduleImport))
	fmt.Fprintf(buf, "\t%q\n", parentImport)
	buf.WriteString(")\n\n")

	fmt.Fprintf(buf, "// %s builds the %s lifecycle at version %s\n", typeName, objectType, version)
	fmt.Fprintf(buf, "// File: %s/%s_builder.go - version is encoded in package/directory name\n", packageName, objectType)
	fmt.Fprintf(buf, "type %s struct {\n", typeName)
	buf.WriteString("\t*lifecycle_builders.BaseLifecycleBuilder\n")
	buf.WriteString("}\n\n")
}

func writeLifecycleConstructor(buf *strings.Builder, lifecycle *objects.Lifecycle, typeName, constructorName, objectType, version string, wireToConst map[string]string) {
	fmt.Fprintf(buf, "// %s creates a new builder for %s lifecycle version %s\n", constructorName, objectType, version)
	fmt.Fprintf(buf, "func %s() *%s {\n", constructorName, typeName)
	fmt.Fprintf(buf, "\tbuilder := &%s{\n", typeName)
	fmt.Fprintf(buf, "\t\tBaseLifecycleBuilder: lifecycle_builders.NewBaseLifecycleBuilder(%q, %q),\n", objectType, version)
	buf.WriteString("\t}\n\n")

	hasSetters := lifecycle.Extends != emptyValue || len(lifecycle.StatusMapping) > 0 || lifecycle.PercentComplete.Method != emptyValue
	if hasSetters {
		writeLifecycleConfigSetters(buf, lifecycle, wireToConst)
	}

	if len(lifecycle.Statuses) > 0 || len(lifecycle.Transitions) > 0 {
		buf.WriteString("\t// Add statuses and transitions\n")
		fmt.Fprintf(buf, "\tbuilder.add%sLifecycleData()\n\n", toCamelCase(objectType))
	}

	buf.WriteString("\treturn builder\n")
	buf.WriteString("}\n\n")
}

func writeLifecycleConfigSetters(buf *strings.Builder, lifecycle *objects.Lifecycle, wireToConst map[string]string) {
	buf.WriteString("\t// Configure the lifecycle\n")
	buf.WriteString("\tbuilder.")

	if lifecycle.Extends != emptyValue {
		fmt.Fprintf(buf, "\n\t\tSetExtends(%q).", lifecycle.Extends)
	}

	if len(lifecycle.StatusMapping) > 0 {
		buf.WriteString("\n\t\tSetStatusMapping(map[string]string{")
		keys := make([]string, 0, len(lifecycle.StatusMapping))
		for k := range lifecycle.StatusMapping {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(buf, "\n\t\t\t%s: %q,", mapKeyExpr(k, wireToConst), lifecycle.StatusMapping[k])
		}
		buf.WriteString("\n\t\t}).")
	}

	if lifecycle.PercentComplete.Method != emptyValue {
		buf.WriteString("\n\t\tSetPercentComplete(objects.PercentCompleteConfig{")
		fmt.Fprintf(buf, "\n\t\t\tMethod: %q,", lifecycle.PercentComplete.Method)
		if len(lifecycle.PercentComplete.DefaultByStatus) > 0 {
			buf.WriteString("\n\t\t\tDefaultByStatus: ")
			buf.WriteString(formatValueWithFieldKeys(lifecycle.PercentComplete.DefaultByStatus, 3, wireToConst))
			buf.WriteString(",")
		}
		if len(lifecycle.PercentComplete.MilestoneBased) > 0 {
			buf.WriteString("\n\t\t\tMilestoneBased: ")
			buf.WriteString(formatValueWithFieldKeys(lifecycle.PercentComplete.MilestoneBased, 3, wireToConst))
			buf.WriteString(",")
		}
		buf.WriteString("\n\t\t})")
	}

	buf.WriteString("\n\n")
}

func writeLifecycleDataMethods(buf *strings.Builder, lifecycle *objects.Lifecycle, typeName, objectType string) {
	methodName := fmt.Sprintf("add%sLifecycleData", toCamelCase(objectType))
	var blocks []string
	totalLines := 0

	for _, status := range lifecycle.Statuses {
		block := formatLifecycleStatusBlock(status)
		blocks = append(blocks, block)
		totalLines += strings.Count(block, "\n") + 1
	}
	for _, transition := range lifecycle.Transitions {
		block := formatLifecycleTransitionBlock(transition)
		blocks = append(blocks, block)
		totalLines += strings.Count(block, "\n") + 1
	}

	if totalLines <= maxGeneratedLifecycleFuncLines {
		fmt.Fprintf(buf, "// %s adds the %s lifecycle statuses and transitions\n", methodName, objectType)
		fmt.Fprintf(buf, "func (b *%s) %s() {\n", typeName, methodName)
		for _, block := range blocks {
			buf.WriteString(block)
		}
		buf.WriteString("\n}\n\n")
		return
	}

	chunks := chunkLifecycleBlocks(blocks, maxGeneratedLifecycleFuncLines)
	fmt.Fprintf(buf, "// %s adds the %s lifecycle statuses and transitions\n", methodName, objectType)
	fmt.Fprintf(buf, "func (b *%s) %s() {\n", typeName, methodName)
	for i := range chunks {
		fmt.Fprintf(buf, "\tb.%sPart%d()\n", methodName, i+1)
	}
	buf.WriteString("}\n\n")

	for i, chunk := range chunks {
		fmt.Fprintf(buf, "func (b *%s) %sPart%d() {\n", typeName, methodName, i+1)
		for _, block := range chunk {
			buf.WriteString(block)
		}
		buf.WriteString("\n}\n\n")
	}
}

func chunkLifecycleBlocks(blocks []string, maxLines int) [][]string {
	var chunks [][]string
	var current []string
	currentLines := 0
	for _, block := range blocks {
		lines := strings.Count(block, "\n") + 1
		if len(current) > 0 && currentLines+lines > maxLines {
			chunks = append(chunks, current)
			current = nil
			currentLines = 0
		}
		current = append(current, block)
		currentLines += lines
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}

func formatLifecycleStatusBlock(status objects.Status) string {
	var buf strings.Builder
	buf.WriteString("\n\tb.AddStatus(objects.Status{")
	fmt.Fprintf(&buf, "\n\t\tValue: %q,", status.Value)
	fmt.Fprintf(&buf, "\n\t\tDisplay: %q,", status.Display)
	if status.Origin {
		buf.WriteString("\n\t\tOrigin: true,")
	}
	if status.Terminal {
		buf.WriteString("\n\t\tTerminal: true,")
	}
	if status.Archive {
		buf.WriteString("\n\t\tArchive: true,")
	}
	if status.WorkDone {
		buf.WriteString("\n\t\tWorkDone: true,")
	}
	if status.Satisfied {
		buf.WriteString("\n\t\tSatisfied: true,")
	}
	if status.System {
		buf.WriteString("\n\t\tSystem: true,")
	}
	if len(status.Preconditions) > 0 {
		buf.WriteString("\n\t\tPreconditions: []string{")
		for _, precond := range status.Preconditions {
			fmt.Fprintf(&buf, "\n\t\t\t%q,", precond)
		}
		buf.WriteString("\n\t\t},")
	}
	if status.Description != emptyValue {
		desc := strings.ReplaceAll(status.Description, "\n", "\\n")
		desc = strings.ReplaceAll(desc, "\"", "\\\"")
		fmt.Fprintf(&buf, "\n\t\tDescription: %q,", desc)
	}
	writeShockwavePolicyLiteral(&buf, status.Shockwave, "\t\t")
	buf.WriteString("\n\t})")
	return buf.String()
}

func formatLifecycleTransitionBlock(transition objects.Transition) string {
	var buf strings.Builder
	buf.WriteString("\n\n\tb.AddTransition(objects.Transition{")
	fmt.Fprintf(&buf, "\n\t\tFrom: %q,", transition.From)
	fmt.Fprintf(&buf, "\n\t\tTo: %q,", transition.To)
	desc := strings.ReplaceAll(transition.Description, "\n", "\\n")
	desc = strings.ReplaceAll(desc, "\"", "\\\"")
	fmt.Fprintf(&buf, "\n\t\tDescription: %q,", desc)
	fmt.Fprintf(&buf, "\n\t\tManual: %v,", transition.Manual)
	fmt.Fprintf(&buf, "\n\t\tAuto: %v,", transition.Auto)
	if len(transition.Preconditions) > 0 {
		buf.WriteString("\n\t\tPreconditions: []string{")
		for _, precond := range transition.Preconditions {
			fmt.Fprintf(&buf, "\n\t\t\t%q,", precond)
		}
		buf.WriteString("\n\t\t},")
	}
	if transition.OnDependentStatus != nil {
		buf.WriteString("\n\t\tOnDependentStatus: &objects.DependentStatusTrigger{")
		fmt.Fprintf(&buf, "\n\t\t\tKind: %q,", transition.OnDependentStatus.Kind)
		buf.WriteString("\n\t\t\tTo: objects.StringOrSlice{")
		for _, st := range transition.OnDependentStatus.To {
			fmt.Fprintf(&buf, "\n\t\t\t\t%q,", st)
		}
		buf.WriteString("\n\t\t\t},")
		buf.WriteString("\n\t\t},")
	}
	if len(transition.SideEffects) > 0 {
		buf.WriteString("\n\t\tSideEffects: []objects.TransitionSideEffect{")
		for _, se := range transition.SideEffects {
			buf.WriteString("\n\t\t\t{")
			if se.Clear != emptyValue {
				fmt.Fprintf(&buf, "Clear: %q,", se.Clear)
			}
			buf.WriteString("},")
		}
		buf.WriteString("\n\t\t},")
	}
	writeShockwavePolicyLiteral(&buf, transition.Shockwave, "\t\t")
	buf.WriteString("\n\t})")
	return buf.String()
}

func writeShockwavePolicyLiteral(buf *strings.Builder, p objects.ShockwavePolicy, indent string) {
	if p.Mode == emptyValue {
		return
	}
	fmt.Fprintf(buf, "\n%sShockwave: objects.ShockwavePolicy{", indent)
	fmt.Fprintf(buf, "\n%s\tMode: %q,", indent, p.Mode)
	if p.Fail != emptyValue {
		fmt.Fprintf(buf, "\n%s\tFail: %q,", indent, p.Fail)
	}
	writeStringSliceLiteral(buf, "LineageKinds", p.LineageKinds, indent)
	writeStringSliceLiteral(buf, "ClusterKinds", p.ClusterKinds, indent)
	writeStringSliceLiteral(buf, "ClusterRefFields", p.ClusterRefFields, indent)
	writeStringSliceLiteral(buf, "LineageRefFields", p.LineageRefFields, indent)
	writeStringSliceLiteral(buf, "ExclusiveKinds", p.ExclusiveKinds, indent)
	fmt.Fprintf(buf, "\n%s},", indent)
}

func writeStringSliceLiteral(buf *strings.Builder, field string, values []string, indent string) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintf(buf, "\n%s\t%s: []string{", indent, field)
	for _, v := range values {
		fmt.Fprintf(buf, "\n%s\t\t%q,", indent, v)
	}
	fmt.Fprintf(buf, "\n%s\t},", indent)
}

// formatValueWithFieldKeys formats a value as Go code, using objects.FieldKey* for map keys
// that match field_keys.go wire values (field-key literal gate).
func formatValueWithFieldKeys(val any, indentLevel int, wireToConst map[string]string) string {
	indent := strings.Repeat("\t", indentLevel)

	switch v := val.(type) {
	case string:
		return fmt.Sprintf("%q", v)
	case int, int8, int16, int32, int64:
		return fmt.Sprintf("%d", v)
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", v)
	case float32, float64:
		return fmt.Sprintf("%g", v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case nil:
		return "nil"
	case []any:
		var buf strings.Builder
		buf.WriteString("[]any{\n")
		for _, item := range v {
			buf.WriteString(indent + "\t")
			buf.WriteString(formatValueWithFieldKeys(item, indentLevel+1, wireToConst))
			buf.WriteString(",\n")
		}
		buf.WriteString(indent + "}")
		return buf.String()
	case map[string]any:
		var buf strings.Builder
		buf.WriteString("map[string]any{\n")
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			buf.WriteString(indent + "\t")
			if cname, ok := wireToConst[k]; ok {
				fmt.Fprintf(&buf, "objects.%s: ", cname)
			} else {
				fmt.Fprintf(&buf, "%q: ", k)
			}
			buf.WriteString(formatValueWithFieldKeys(v[k], indentLevel+1, wireToConst))
			buf.WriteString(",\n")
		}
		buf.WriteString(indent + "}")
		return buf.String()
	default:
		// For unknown types, try to convert to string (fallback)
		return fmt.Sprintf("%q", fmt.Sprintf("%v", v))
	}
}

// toCamelCase converts snake_case to CamelCase
func toCamelCase(s string) string {
	parts := strings.Split(s, "_")
	var result strings.Builder
	for _, part := range parts {
		if len(part) > 0 {
			result.WriteString(strings.ToUpper(part[0:1]) + part[1:])
		}
	}
	return result.String()
}
