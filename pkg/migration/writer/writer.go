package writer

import (
	"context"
	"maps"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

const emptyValue = ""

// GraphWriter writes objects to the graph backend
type GraphWriter struct {
	conn provider.GraphConnection
}

// NewGraphWriter creates a new graph writer
func NewGraphWriter(conn provider.GraphConnection) *GraphWriter {
	return &GraphWriter{
		conn: conn,
	}
}

func (w *GraphWriter) validateConnAndCtx(ctx context.Context) error {
	if w == nil || w.conn == nil {
		return errfmt.Errorf("graph writer connection is nil")
	}
	if ctx == nil {
		return errfmt.Errorf("context cannot be nil")
	}
	return ctx.Err()
}

// CreateDocumentNode creates a Document node (Phase 1)
func (w *GraphWriter) CreateDocumentNode(ctx context.Context, docID, filePath, content string) error {
	if err := w.validateConnAndCtx(ctx); err != nil {
		return err
	}
	node := provider.Node{
		ID:     docID,
		Labels: []string{"Document"},
		Properties: map[string]any{
			"source_path":           filePath,
			objects.FieldKeyContent: content,
			objects.FieldKeyType:    "yaml",
		},
	}

	return w.conn.CreateNode(ctx, node)
}

// CreateEntityNode creates an Entity node (Phase 2)
func (w *GraphWriter) CreateEntityNode(ctx context.Context, entityID, entityKind string, properties map[string]any, embedding []float32) error {
	if err := w.validateConnAndCtx(ctx); err != nil {
		return err
	}
	// Convert entity kind to label (e.g., "backlog_item" -> "BacklogItem")
	label := toLabel(entityKind)

	props := maps.Clone(properties)
	if props == nil {
		props = make(map[string]any)
	}

	// Add embedding if provided without mutating caller's properties map
	if embedding != nil {
		props["embedding"] = embedding
	}

	node := provider.Node{
		ID:         entityID,
		Labels:     []string{label, "Entity"},
		Properties: props,
	}

	return w.conn.CreateNode(ctx, node)
}

// CreateRelationshipEdge creates a relationship edge (Phase 3)
func (w *GraphWriter) CreateRelationshipEdge(ctx context.Context, fromID, toID, edgeType string, properties map[string]any) error {
	if err := w.validateConnAndCtx(ctx); err != nil {
		return err
	}
	props := maps.Clone(properties)
	if props == nil {
		props = make(map[string]any)
	}
	edge := provider.Edge{
		FromID:     fromID,
		ToID:       toID,
		Type:       edgeType,
		Properties: props,
	}

	return w.conn.CreateEdge(ctx, edge)
}

// CreateHASSOURCEEdge creates a HAS_SOURCE edge linking Entity to Document
func (w *GraphWriter) CreateHASSOURCEEdge(ctx context.Context, entityID, documentID string) error {
	return w.CreateRelationshipEdge(ctx, entityID, documentID, "HAS_SOURCE", nil)
}

// toLabel converts a snake_case kind to PascalCase label
func toLabel(kind string) string {
	return provider.ToLabel(kind)
}

// CreateBatch creates multiple nodes/edges in a batch
func (w *GraphWriter) CreateBatch(ctx context.Context, operations []provider.Operation) (*provider.BatchResult, error) {
	if err := w.validateConnAndCtx(ctx); err != nil {
		return nil, err
	}
	return w.conn.ExecuteBatch(ctx, operations)
}
