package providers

import (
	"context"
	"fmt"
	"sort"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/hivemind"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const defaultMissingVectorBatchSize = 100

// MemGraphMemoryStore implements hivemind.MemoryStore using MemGraph.
type MemGraphMemoryStore struct {
	graphConn provider.GraphConnection
}

// NewMemGraphMemoryStore creates a new MemGraph memory store.
func NewMemGraphMemoryStore(conn provider.GraphConnection) *MemGraphMemoryStore {
	return &MemGraphMemoryStore{
		graphConn: conn,
	}
}

func (s *MemGraphMemoryStore) ensureConn() error {
	if s == nil || s.graphConn == nil {
		return fmt.Errorf("graph connection is required")
	}
	return nil
}

// RetrieveSemantically performs K-Nearest Neighbors search in the vector index.
func (s *MemGraphMemoryStore) RetrieveSemantically(ctx context.Context, query string, k int) ([]hivemind.MemoryResult, error) {
	if err := s.ensureConn(); err != nil {
		return nil, err
	}
	vq := provider.VectorQuery{
		Query: query,
		Limit: k,
	}
	res, err := s.graphConn.ExecuteVectorQuery(ctx, vq)
	if err != nil {
		return nil, fmt.Errorf(ConstVectorSearchFailedW, err)
	}
	if res == nil || len(res.Rows) == 0 {
		return nil, nil
	}

	var results []hivemind.MemoryResult
	for _, row := range res.Rows {
		// Mapping row data to MemoryResult
		id, _ := row[objects.FieldKeyID].(string)
		var score float32
		if v, ok := row[objects.FieldKeyScore].(float32); ok {
			score = v
		} else if v, ok := row[objects.FieldKeyScore].(float64); ok {
			score = float32(v)
		}
		results = append(results, hivemind.MemoryResult{
			ID:       id,
			Score:    score,
			Metadata: row,
		})
	}
	return results, nil
}

// FindObjectsMissingVectors finds objects that lack vector embeddings.
func (s *MemGraphMemoryStore) FindObjectsMissingVectors(ctx context.Context, batchSize int) ([]string, error) {
	if err := s.ensureConn(); err != nil {
		return nil, err
	}
	if batchSize <= 0 {
		batchSize = defaultMissingVectorBatchSize
	}
	q := provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    fmt.Sprintf(`MATCH (n:ZQK_Object) WHERE n.vector_id IS NULL OR n.vector_id = "" RETURN n.id AS id LIMIT %d`, batchSize),
	}
	res, err := s.graphConn.ExecuteQuery(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("failed to find objects missing vectors: %w", err)
	}
	if res == nil || len(res.Rows) == 0 {
		return nil, nil
	}
	var ids []string
	for _, row := range res.Rows {
		if id := objects.GetString(row, objects.FieldKeyID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// LinkVectorID links a generated vector ID back to the graph object.
func (s *MemGraphMemoryStore) LinkVectorID(ctx context.Context, objectID string, vectorID string) error {
	if err := s.ensureConn(); err != nil {
		return err
	}
	q := provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    `MATCH (n:ZQK_Object {id: $id}) SET n.vector_id = $vector_id`,
		Params: map[string]any{
			"id":        objectID,
			"vector_id": vectorID,
		},
	}
	_, err := s.graphConn.ExecuteQuery(ctx, q)
	if err != nil {
		return fmt.Errorf("failed to link vector id: %w", err)
	}
	return nil
}

// RetrieveGraphContext fetches structural neighbors for a given ID.
func (s *MemGraphMemoryStore) RetrieveGraphContext(ctx context.Context, id string, depth int) (*hivemind.GraphSubgraph, error) {
	if err := s.ensureConn(); err != nil {
		return nil, err
	}
	traversal := provider.TraversalQuery{
		StartNodeID: id,
		MaxDepth:    depth,
	}
	res, err := s.graphConn.ExecuteTraversal(ctx, traversal)
	if err != nil {
		return nil, fmt.Errorf(ConstGraphTraversalFailedW, err)
	}
	if res == nil {
		return &hivemind.GraphSubgraph{
			Nodes: make(map[string]any),
			Edges: make([]map[string]any, 0),
		}, nil
	}

	// Mapping graph query results to GraphSubgraph
	nodes := make(map[string]any)
	for _, node := range res.Nodes {
		nodes[node.ID] = node.Properties
	}
	edges := make([]map[string]any, 0)
	for _, edge := range res.Edges {
		edges = append(edges, map[string]any{
			"from":               edge.FromID,
			"to":                 edge.ToID,
			objects.FieldKeyType: edge.Type,
			"properties":         edge.Properties,
		})
	}
	return &hivemind.GraphSubgraph{
		Nodes: nodes,
		Edges: edges,
	}, nil
}

// QueryHybrid performs a combined semantic-structural query (Hierarchical Retrieval).
// It retrieves semantic chunks and groups them by their parent structural objects (Macro-to-Micro flow).
func (s *MemGraphMemoryStore) QueryHybrid(ctx context.Context, query string, limit int, constraints hivemind.HybridConstraints) ([]hivemind.MemoryResult, error) {
	if err := s.ensureConn(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	depth := constraints.MaxDepth
	if depth <= 0 {
		depth = 1
	}

	vq := buildHybridVectorQuery(query, limit, depth, constraints.Kind)
	res, err := s.graphConn.ExecuteVectorQuery(ctx, vq)
	if err != nil {
		return nil, fmt.Errorf("failed to execute hybrid query: %w", err)
	}
	if res == nil || len(res.Rows) == 0 {
		return nil, nil
	}

	return aggregateHybridRows(res.Rows), nil
}

func buildHybridVectorQuery(query string, limit, depth int, kind string) provider.VectorQuery {
	// Query SystemObject indices first to bound the domain, and constrain the
	// secondary vector search to chunks belonging only to those parent objects.
	filterProps := map[string]any{
		"nlp_query": query,
	}
	macroPattern := "MATCH (macro:SystemObject)"
	if kind != "" {
		macroPattern = "MATCH (macro:SystemObject {kind: $kind})"
		filterProps[objects.FieldKeyKind] = kind
	}
	queryStr := fmt.Sprintf(`
%s
MATCH (c)-[:PART_OF|DEPENDS_ON*1..%d]->(macro)
WITH c, macro, vector.similarity(c.embedding, $vector) AS score
ORDER BY score DESC LIMIT %d
RETURN c.id AS chunk_id, macro.id AS parent_id, properties(macro) AS parent_props, score
`, macroPattern, depth, limit)

	return provider.VectorQuery{
		Query: queryStr,
		Limit: limit,
		Filter: provider.NodeFilter{
			Properties: filterProps,
		},
	}
}

func parseHybridRowScore(row map[string]any, chunkID string) float32 {
	switch s := row[objects.FieldKeyScore].(type) {
	case float64:
		return float32(s)
	case float32:
		return s
	default:
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn(fmt.Sprintf("Failed to parse score for chunk %s: %v", chunkID, row[objects.FieldKeyScore])).Log()
		return 0
	}
}

func aggregateHybridRows(rows []map[string]any) []hivemind.MemoryResult {
	macroMap := make(map[string]*hivemind.MemoryResult)

	for _, row := range rows {
		chunkID := objects.GetString(row, "chunk_id")
		parentID := objects.GetString(row, "parent_id")
		if parentID == "" {
			parentID = chunkID
		}

		parentProps, _ := row["parent_props"].(map[string]any)
		score := parseHybridRowScore(row, chunkID)
		chunkMetadata := map[string]any{
			objects.FieldKeyID: chunkID,
		}

		macro, exists := macroMap[parentID]
		if !exists {
			macroMap[parentID] = &hivemind.MemoryResult{
				ID:    parentID,
				Score: score,
				Metadata: map[string]any{
					"properties": parentProps,
					"chunks":     []any{chunkMetadata},
				},
			}
			continue
		}
		if score > macro.Score {
			macro.Score = score
		}
		chunks := macro.Metadata["chunks"].([]any)
		macro.Metadata["chunks"] = append(chunks, chunkMetadata)
	}

	finalResults := make([]hivemind.MemoryResult, 0, len(macroMap))
	for _, macro := range macroMap {
		finalResults = append(finalResults, *macro)
	}

	sort.Slice(finalResults, func(i, j int) bool {
		if finalResults[i].Score != finalResults[j].Score {
			return finalResults[i].Score > finalResults[j].Score
		}
		return finalResults[i].ID < finalResults[j].ID
	})

	return finalResults
}

// Upsert adds or updates the vector embedding for a given object ID.
func (s *MemGraphMemoryStore) Upsert(ctx context.Context, id string, vector []float32) error {
	if err := s.ensureConn(); err != nil {
		return err
	}
	// Simple Cypher to upsert the vector on the node
	// In MemGraph, assuming a node with label :ZQK_Object and an index on id
	q := provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    `MATCH (n:ZQK_Object {id: $id}) SET n.embedding = $vector`,
		Params: map[string]any{
			objects.FieldKeyID: id,
			"vector":           vector,
		},
	}
	_, err := s.graphConn.ExecuteQuery(ctx, q)
	return err
}
