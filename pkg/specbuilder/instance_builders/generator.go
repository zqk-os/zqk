package instance_builders

import (
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/safepath"
	sbyaml "github.com/zqk-os/zqk/pkg/specbuilder/yaml"
)

const instanceFileExtYAML = ".yaml"

// InstanceGenerator writes instance YAML from spec-backed builders.
type InstanceGenerator struct {
	outputDir string
	writer    *sbyaml.YAMLWriter[map[string]any]
}

// NewInstanceGenerator creates a generator that writes into outputDir.
func NewInstanceGenerator(outputDir string) *InstanceGenerator {
	return &InstanceGenerator{
		outputDir: outputDir,
		writer:    sbyaml.NewYAMLWriter[map[string]any](),
	}
}

// GenerateInstance writes an instance file for kind, id, and schemaVersion.
func (ig *InstanceGenerator) GenerateInstance(kind, id, schemaVersion string) error {
	if ig == nil || ig.writer == nil {
		return errfmt.Errorf("instance generator is not initialized")
	}
	builder := NewForKind(kind, schemaVersion)
	builder.SetID(id)
	instance, err := builder.Build()
	if err != nil {
		return errfmt.Newf("failed to build instance").Wrap(err)
	}

	// Ensure ID matches
	if instanceID := objects.GetString(instance, objects.FieldKeyID); instanceID != "" && instanceID != id {
		return errfmt.Errorf("instance ID mismatch: expected %s, got %s", id, instanceID)
	}

	// Generate filename from ID with strict outputDir containment
	filename := id + instanceFileExtYAML
	filePath, err := safepath.JoinUnderRoot(ig.outputDir, filename)
	if err != nil {
		return errfmt.Newf("invalid instance output path").Wrap(err)
	}

	if err := ig.writer.WriteToFile(instance, filePath); err != nil {
		return errfmt.Newf("failed to write instance file").Wrap(err)
	}

	return nil
}

// GenerateLatestInstance generates the latest version of an instance
func (ig *InstanceGenerator) GenerateLatestInstance(kind, id string) error {
	version, err := SchemaVersionForKind(kind)
	if err != nil {
		return errfmt.Errorf("failed to get latest version for %s: %w", kind, err)
	}

	return ig.GenerateInstance(kind, id, version)
}
