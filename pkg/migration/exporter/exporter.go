package exporter

import (
	"context"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const emptyValue = ""

// GraphExporter exports graph data back to YAML format
type GraphExporter struct {
	conn provider.GraphConnection
}

// NewGraphExporter creates a new graph exporter
func NewGraphExporter(conn provider.GraphConnection) *GraphExporter {
	return &GraphExporter{
		conn: conn,
	}
}

// ExportOptions configures export behavior
type ExportOptions struct {
	OutputDir    string
	ObjectTypes  []string // Filter by object types (empty = all)
	PreservePath bool     // Preserve original file structure
}

// ExportAll exports all entities from graph to YAML files
func (e *GraphExporter) ExportAll(ctx context.Context, opts ExportOptions) error {
	if e == nil {
		return errfmt.Errorf("graph exporter is nil")
	}
	outputDir := strings.TrimSpace(opts.OutputDir)
	if outputDir == emptyValue {
		return errfmt.Errorf("output directory is required")
	}
	opts.OutputDir = outputDir

	// Create output directory
	if err := fileutil.MkdirAll(opts.OutputDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create output directory").Wrap(err)
	}

	// Execute query and export entities
	// Note: This is a simplified implementation
	// Full implementation would:
	// 1. Query entities from graph (filtered by ObjectTypes if specified)
	// 2. Use the graph connection's query interface
	// 3. Export each entity to YAML format
	return e.exportEntities(ctx, opts)
}

// ExportEntity exports a single entity to YAML
func (e *GraphExporter) ExportEntity(ctx context.Context, entityID, outputPath string) error {
	// Query entity by ID
	// This is a placeholder - actual implementation would query the graph
	// and reconstruct the YAML from entity properties

	// For now, return error indicating not fully implemented
	return errfmt.Errorf("export entity not yet fully implemented - requires graph query interface")
}

// exportEntities exports entities to YAML files
func (e *GraphExporter) exportEntities(_ context.Context, opts ExportOptions) error {
	// Group entities by type for directory structure
	typeGroups := make(map[string][]map[string]any)
	for _, rawType := range opts.ObjectTypes {
		objType := strings.TrimSpace(rawType)
		if objType == emptyValue {
			continue
		}
		if objType == "." || objType == ".." || strings.ContainsAny(objType, "/\\\x00") {
			return errfmt.Errorf("invalid object type %q: path separators and traversal segments are forbidden", rawType)
		}
		typeGroups[objType] = nil
	}

	// Create directories for each object type in deterministic order, contained under OutputDir
	objTypes := make([]string, 0, len(typeGroups))
	for objType := range typeGroups {
		objTypes = append(objTypes, objType)
	}
	sort.Strings(objTypes)

	for _, objType := range objTypes {
		dirPath, err := safepath.JoinUnderRoot(opts.OutputDir, objType)
		if err != nil {
			return errfmt.Errorf("invalid export directory for object type %q: %w", objType, err)
		}
		if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
			return errfmt.Errorf("failed to create directory %s: %w", dirPath, err)
		}
	}

	return nil
}

// ExportToYAML converts entity properties to YAML format
func (e *GraphExporter) ExportToYAML(properties map[string]any) ([]byte, error) {
	// Convert properties map to YAML
	data, err := yaml.Marshal(properties)
	if err != nil {
		return nil, errfmt.Newf("failed to marshal YAML").Wrap(err)
	}

	return data, nil
}

// toLabel converts a snake_case kind to PascalCase label
func toLabel(kind string) string {
	return provider.ToLabel(kind)
}

// GetEntitySourcePath retrieves the original source path from Document node
func (e *GraphExporter) GetEntitySourcePath(ctx context.Context, entityID string) (string, error) {
	// Query for HAS_SOURCE edge to find Document node
	// This is a placeholder - requires graph query interface
	return "", errfmt.Errorf("get entity source path not yet fully implemented - requires graph query interface")
}
