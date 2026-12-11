package configsync

import (
	"context"
	"fmt"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
)

// SchedulerJobTypesValidator compares the compiled SchedulerJobBuilder job_type
// enum against .zqk/specs/objects/kernel/scheduler_job.yaml.
type SchedulerJobTypesValidator struct {
	requireFile bool
}

// NewSchedulerJobTypesValidator constructs a SchedulerJobTypesValidator.
func NewSchedulerJobTypesValidator(requireFile bool) *SchedulerJobTypesValidator {
	return &SchedulerJobTypesValidator{requireFile: requireFile}
}

func (v *SchedulerJobTypesValidator) Name() string {
	return "scheduler_job_types"
}

func (v *SchedulerJobTypesValidator) ConfigSource() string {
	return filepath.ToSlash(filepath.Join(paths.ProcessInternalObjectSpecsDir, "kernel", "scheduler_job.yaml"))
}

func (v *SchedulerJobTypesValidator) TruthSource() string {
	return "pkg/specbuilder/bldr_v2.NewSchedulerJobBuilder"
}

type enumItemWithLine struct {
	value string
	line  int
}

// Validate checks that the YAML spec job_type enum and the compiled builder enum match.
func (v *SchedulerJobTypesValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	relPath := v.ConfigSource()
	data, missingFindings, err := readConfigOrMissing(projectRoot, relPath, v.Name(), "scheduler job spec", v.requireFile)
	if err != nil || data == nil {
		return missingFindings, err
	}

	yamlEnums, err := parseJobTypeEnumWithLines(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}

	compiledEnums := extractCompiledJobTypeEnum()
	compiledSet := make(map[string]bool, len(compiledEnums))
	for _, jt := range compiledEnums {
		compiledSet[jt] = true
	}

	var findings []Finding
	seenYAML := make(map[string]int, len(yamlEnums))

	for _, item := range yamlEnums {
		if firstLine, dup := seenYAML[item.value]; dup {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingShadowed,
				File:      relPath,
				Line:      item.line,
				Entry:     item.value,
				Message:   fmt.Sprintf("duplicate job_type enum value %q (already defined at line %d)", item.value, firstLine),
				Severity:  SeverityError,
			})
			continue
		}
		seenYAML[item.value] = item.line

		if !compiledSet[item.value] {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingOrphan,
				File:      relPath,
				Line:      item.line,
				Entry:     item.value,
				Message:   fmt.Sprintf("job_type %q in %s is missing from compiled SchedulerJobBuilder enum", item.value, relPath),
				Severity:  SeverityError,
			})
		}
	}

	for _, jt := range compiledEnums {
		if _, ok := seenYAML[jt]; !ok {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      relPath,
				Entry:     jt,
				Message:   fmt.Sprintf("compiled job_type %q is missing from %s", jt, relPath),
				Severity:  SeverityError,
			})
		}
	}

	return findings, nil
}

func extractCompiledJobTypeEnum() []string {
	spec := bldr_v2.NewSchedulerJobBuilder().Build()
	rawField, ok := spec.Fields["job_type"]
	if !ok || rawField == nil {
		return nil
	}
	fieldMap, ok := rawField.(map[string]any)
	if !ok {
		return nil
	}
	valMap, ok := fieldMap["validation"].(map[string]any)
	if !ok {
		return nil
	}
	rawEnum, ok := valMap["enum"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(rawEnum))
	for _, v := range rawEnum {
		out = append(out, fmt.Sprint(v))
	}
	return out
}

func parseJobTypeEnumWithLines(data []byte) ([]enumItemWithLine, error) {
	root, err := parseYAMLRootNode(data)
	if err != nil || root == nil {
		return nil, err
	}
	fieldsNode := findYAMLMappingValue(root, "fields")
	jobTypeNode := findYAMLMappingValue(fieldsNode, "job_type")
	validationNode := findYAMLMappingValue(jobTypeNode, "validation")
	enumNode := findYAMLMappingValue(validationNode, "enum")
	if enumNode == nil || enumNode.Kind != yaml.SequenceNode {
		return nil, nil
	}

	items := make([]enumItemWithLine, 0, len(enumNode.Content))
	for _, n := range enumNode.Content {
		if n.Kind == yaml.ScalarNode && n.Value != "" {
			items = append(items, enumItemWithLine{value: n.Value, line: n.Line})
		}
	}
	return items, nil
}
