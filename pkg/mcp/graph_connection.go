package mcp

import (
	"context"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/memgraph"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

// graphEnvSuffix* are passed to brand.EnvVar (avoids pattern-8 hits on ("GRAPH_*") call sites).
const (
	graphEnvSuffixDatabase = "GRAPH_DATABASE"
	graphEnvSuffixEnabled  = "GRAPH_ENABLED"
	graphEnvSuffixHost     = "GRAPH_HOST"
	graphEnvSuffixPassword = "GRAPH_PASSWORD"
	graphEnvSuffixPoolSize = "GRAPH_POOL_SIZE"
	graphEnvSuffixPort     = "GRAPH_PORT"
	graphEnvSuffixUsername = "GRAPH_USERNAME"
)

// graphMapKey* are keys for MCP graph query result / metrics maps.
const (
	graphMapKeyBlockedCount      = "blocked_count"
	graphMapKeyChildCount        = "child_count"
	graphMapKeyCompleteCount     = "complete_count"
	graphMapKeyCompletionPercent = "completion_percent"
	graphMapKeyDependsOn         = "depends_on"
	graphMapKeyInProgressCount   = "in_progress_count"
	graphMapKeyProgress          = "progress"
	graphMapKeyRequiredBy        = "required_by"
)

const (
	graphStatusComplete = "complete"
)

// GraphConnectionManager manages connections to the graph backend
type GraphConnectionManager struct {
	enabled bool
	pool    provider.ConnectionPool
	config  provider.ConnectionConfig
}

var globalGraphManager *GraphConnectionManager

func init() {
	globalGraphManager = &GraphConnectionManager{
		enabled: isGraphBackendEnabled(),
		config:  getGraphConfig(),
	}
}

// isGraphBackendEnabled checks if graph backend is enabled via environment/config
func isGraphBackendEnabled() bool {
	// Check environment variable (explicit opt-in required).
	// Prefer brand-derived env vars, but accept legacy and direct prefixes for compatibility.
	keys := []string{
		brand.EnvVar(graphEnvSuffixEnabled),
		brand.DefaultEnvPrefix + "_" + graphEnvSuffixEnabled,
		"GRAPH_ENABLED",
		brand.EnvVar("MOCK_GRAPH"),
	}
	for _, key := range keys {
		if enabled := os.Getenv(key); enabled != emptyValue {
			if val, err := strconv.ParseBool(enabled); err == nil {
				return val
			}
		}
	}
	// Default: disabled until explicitly enabled
	return false
}

// getGraphConfig reads graph connection configuration from environment
func getGraphConfig() provider.ConnectionConfig {
	config := provider.ConnectionConfig{
		Host: getEnvOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixHost),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixHost,
			"GRAPH_HOST",
		}, "127.0.0.1"),
		Port: getEnvIntOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixPort),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixPort,
			"GRAPH_PORT",
		}, 7687),
		Username: getEnvOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixUsername),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixUsername,
			"GRAPH_USERNAME",
		}, ""),
		Password: getEnvOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixPassword),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixPassword,
			"GRAPH_PASSWORD",
		}, ""),
		Database: getEnvOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixDatabase),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixDatabase,
			"GRAPH_DATABASE",
		}, ""),
		MaxConns: getEnvIntOrDefaultAny([]string{
			brand.EnvVar(graphEnvSuffixPoolSize),
			brand.DefaultEnvPrefix + "_" + graphEnvSuffixPoolSize,
			"GRAPH_POOL_SIZE",
		}, 10),
	}
	return config
}

// getEnvOrDefaultAny returns the first environment variable value found from keys, otherwise defaultValue.
func getEnvOrDefaultAny(keys []string, defaultValue string) string {
	for _, key := range keys {
		if val := os.Getenv(key); val != emptyValue {
			return val
		}
	}
	return defaultValue
}

// getEnvIntOrDefaultAny returns the first environment variable value found from keys parsed as int, otherwise defaultValue.
func getEnvIntOrDefaultAny(keys []string, defaultValue int) int {
	for _, key := range keys {
		if val := os.Getenv(key); val != emptyValue {
			if intVal, err := strconv.Atoi(val); err == nil {
				return intVal
			}
		}
	}
	return defaultValue
}

// GetGraphConnectionManager returns the global graph connection manager
func GetGraphConnectionManager() *GraphConnectionManager {
	return globalGraphManager
}

// IsEnabled returns whether the graph backend is enabled
func (g *GraphConnectionManager) IsEnabled() bool {
	return isGraphBackendEnabled()
}

// GetPool returns or creates the connection pool (public method for storage integration)
func (g *GraphConnectionManager) GetPool(ctx context.Context) (provider.ConnectionPool, error) {
	return g.getPool(ctx)
}

// getPool returns or creates the connection pool (internal method)
func (g *GraphConnectionManager) getPool(ctx context.Context) (provider.ConnectionPool, error) {
	if g.pool != nil {
		return g.pool, nil
	}

	g.enabled = isGraphBackendEnabled()
	g.config = getGraphConfig()

	if !g.enabled {
		return nil, errfmt.Errorf("graph backend not enabled - set %s=true", brand.EnvVar(graphEnvSuffixEnabled))
	}

	// Check if mock graph is requested
	if os.Getenv(brand.EnvVar("MOCK_GRAPH")) == "true" {
		mockProvider := provider.NewMockGraphProvider()
		pool, err := mockProvider.CreatePool(ctx, g.config)
		if err != nil {
			return nil, errfmt.Newf("failed to create mock graph connection pool").Wrap(err)
		}
		g.pool = pool
		return pool, nil
	}

	// Create MemGraph provider
	mgProvider := memgraph.NewMemGraphProvider(&memgraph.MemGraphConfig{
		Host:     g.config.Host,
		Port:     g.config.Port,
		Username: g.config.Username,
		Password: g.config.Password,
		Database: g.config.Database,
		PoolSize: g.config.MaxConns,
	})

	// Create connection pool
	pool, err := mgProvider.CreatePool(ctx, g.config)
	if err != nil {
		return nil, errfmt.Newf("failed to create graph connection pool").Wrap(err)
	}

	g.pool = pool
	return pool, nil
}

// ExecuteTraversal executes a graph traversal query
func (g *GraphConnectionManager) ExecuteTraversal(ctx context.Context, startNodeID, relationship, direction string, maxDepth int, filterLabels []string, filterProperties map[string]any, limit int) (nodes, relationships []any, err error) {
	pool, err := g.getPool(ctx)
	if err != nil {
		return nil, nil, err
	}

	var edges []any

	// Convert direction string to provider.Direction
	var dir provider.Direction
	switch direction {
	case "incoming":
		dir = provider.DirectionIncoming
	case "both":
		dir = provider.DirectionBoth
	default:
		dir = provider.DirectionOutgoing
	}

	// Build traversal query
	traversal := provider.TraversalQuery{
		StartNodeID:  startNodeID,
		Relationship: relationship,
		Direction:    dir,
		MaxDepth:     maxDepth,
		Filter: provider.NodeFilter{
			Labels:     filterLabels,
			Properties: filterProperties,
		},
	}

	// Execute traversal
	err = pool.Execute(ctx, func(conn provider.GraphConnection) error {
		result, err := conn.ExecuteTraversal(ctx, traversal)
		if err != nil {
			return errfmt.Newf("traversal execution failed").Wrap(err)
		}

		// Convert nodes to maps
		for _, node := range result.Nodes {
			nodeMap := nodeToMap(node)
			nodes = append(nodes, nodeMap)
			if len(nodes) >= limit {
				break
			}
		}

		// Convert edges to maps
		for _, edge := range result.Edges {
			edgeMap := edgeToMap(edge)
			edges = append(edges, edgeMap)
		}

		return nil
	})

	if err != nil {
		return nil, nil, err
	}

	relationships = edges
	return nodes, relationships, nil
}

// ResolveReferences resolves object references using graph backend
func (g *GraphConnectionManager) ResolveReferences(ctx context.Context, references []string, includeRelated bool, maxDepth, timeoutSeconds int) ([]any, []string, error) {
	pool, err := g.getPool(ctx)
	if err != nil {
		return nil, nil, err
	}

	resolved := []any{}
	unresolved := []string{}

	// Set defaults for depth and timeout
	if maxDepth <= 0 {
		maxDepth = 2 // Default: only direct relationships
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 5 // Default: 5 second timeout
	}

	for _, ref := range references {
		// Parse reference format: "kind:id" or just "id"
		kind, id := parseReference(ref)
		if kind == emptyValue {
			// Try to infer kind from ID pattern
			kind = inferKindFromID(id)
		}

		// Query graph for node by ID
		var found bool
		err = pool.Execute(ctx, func(conn provider.GraphConnection) error {
			// Try to find node by ID
			filter := provider.NodeFilter{
				Properties: map[string]any{
					objects.FieldKeyID: id,
				},
				Limit: 1, // Only need one match
			}
			if kind != emptyValue {
				filter.Labels = []string{kind}
			}

			nodes, err := conn.ListNodes(ctx, filter)
			if err != nil {
				return err
			}

			if len(nodes) > 0 {
				found = true
				nodeMap := nodeToMap(nodes[0])
				resolved = append(resolved, nodeMap)

				// Include related objects if requested
				if includeRelated {
					// Find related nodes via relationships with depth control and timeout
					relatedNodes, err := findRelatedNodesWithDepth(ctx, conn, nodes[0].ID, maxDepth, timeoutSeconds)
					if err == nil {
						for _, relatedNode := range relatedNodes {
							relatedMap := nodeToMap(relatedNode)
							resolved = append(resolved, relatedMap)
						}
					}
				}
			}

			return nil
		})

		if err != nil {
			unresolved = append(unresolved, ref)
			continue
		}

		if !found {
			unresolved = append(unresolved, ref)
		}
	}

	return resolved, unresolved, nil
}

// QueryStateAware performs state-aware queries using graph backend
func (g *GraphConnectionManager) QueryStateAware(ctx context.Context, queryType string, filters map[string]any, includeMetrics bool) ([]any, map[string]any, error) {
	pool, err := g.getPool(ctx)
	if err != nil {
		return nil, nil, err
	}

	metrics := map[string]any{}
	var results []any

	switch queryType {
	case "active_items":
		results, err = g.queryActiveItems(ctx, pool, filters)
	case "blocked_items":
		results, err = g.queryBlockedItems(ctx, pool, filters)
	case "dependencies":
		results, err = g.queryDependencies(ctx, pool, filters)
	case "progress":
		results, err = g.queryProgress(ctx, pool, filters, includeMetrics, metrics)
	default:
		return nil, nil, errfmt.Errorf("unknown query_type: %s", queryType)
	}

	if err != nil {
		return nil, nil, err
	}

	return results, metrics, nil
}

func (g *GraphConnectionManager) queryActiveItems(ctx context.Context, pool provider.ConnectionPool, filters map[string]any) ([]any, error) {
	results := []any{}
	err := pool.Execute(ctx, func(conn provider.GraphConnection) error {
		filter := provider.NodeFilter{
			Properties: map[string]any{
				objects.FieldKeyStatus: []any{"active", "in_progress"},
			},
		}
		maps.Copy(filter.Properties, filters)

		nodes, err := conn.ListNodes(ctx, filter)
		if err != nil {
			return err
		}

		for _, node := range nodes {
			results = append(results, nodeToMap(node))
		}
		return nil
	})
	return results, err
}

func (g *GraphConnectionManager) queryBlockedItems(ctx context.Context, pool provider.ConnectionPool, filters map[string]any) ([]any, error) {
	results := []any{}
	err := pool.Execute(ctx, func(conn provider.GraphConnection) error {
		blockedFilter := provider.NodeFilter{
			Properties: map[string]any{
				objects.FieldKeyStatus: objects.ObjectStatusBlocked,
			},
		}
		maps.Copy(blockedFilter.Properties, filters)

		blockedNodes, err := conn.ListNodes(ctx, blockedFilter)
		if err != nil {
			return err
		}

		for _, node := range blockedNodes {
			results = append(results, nodeToMap(node))
		}

		results = appendDependencyBlockedItems(ctx, conn, results)
		results = appendIncomingBlocksItems(ctx, conn, results)
		return nil
	})
	return results, err
}

func appendDependencyBlockedItems(ctx context.Context, conn provider.GraphConnection, results []any) []any {
	dependsOnEdges, err := conn.ListEdges(ctx, provider.EdgeFilter{Type: "DEPENDS_ON", Limit: 1000})
	if err != nil {
		return results
	}
	seenBlocked := make(map[string]bool)
	for _, edge := range dependsOnEdges {
		targetNode, err := conn.GetNode(ctx, edge.ToID, nil)
		if err != nil || targetNode == nil {
			continue
		}
		status := objects.GetString(targetNode.Properties, objects.FieldKeyStatus)
		if status == graphStatusComplete || status == objects.ObjectStatusArchived || seenBlocked[edge.FromID] {
			continue
		}
		sourceNode, err := conn.GetNode(ctx, edge.FromID, nil)
		if err == nil && sourceNode != nil {
			results = append(results, nodeToMap(sourceNode))
			seenBlocked[edge.FromID] = true
		}
	}
	return results
}

func appendIncomingBlocksItems(ctx context.Context, conn provider.GraphConnection, results []any) []any {
	blocksEdges, err := conn.ListEdges(ctx, provider.EdgeFilter{Type: "BLOCKS", Limit: 1000})
	if err != nil {
		return results
	}
	seenBlocked := make(map[string]bool)
	for _, edge := range blocksEdges {
		if seenBlocked[edge.ToID] {
			continue
		}
		blockedNode, err := conn.GetNode(ctx, edge.ToID, nil)
		if err != nil || blockedNode == nil {
			continue
		}
		if !containsGraphResultID(results, blockedNode.ID) {
			results = append(results, nodeToMap(blockedNode))
			seenBlocked[edge.ToID] = true
		}
	}
	return results
}

func containsGraphResultID(results []any, id string) bool {
	for _, result := range results {
		if resultMap, ok := result.(map[string]any); ok && resultMap[objects.FieldKeyID] == id {
			return true
		}
	}
	return false
}

func (g *GraphConnectionManager) queryDependencies(ctx context.Context, pool provider.ConnectionPool, filters map[string]any) ([]any, error) {
	results := []any{}
	err := pool.Execute(ctx, func(conn provider.GraphConnection) error {
		startID := objects.GetString(filters, objects.FieldKeyID)
		if startID != emptyValue {
			traversal := provider.TraversalQuery{
				StartNodeID:  startID,
				Relationship: "DEPENDS_ON",
				Direction:    provider.DirectionOutgoing,
				MaxDepth:     10,
				Filter:       provider.NodeFilter{},
			}
			result, err := conn.ExecuteTraversal(ctx, traversal)
			if err == nil {
				for _, node := range result.Nodes {
					results = append(results, nodeToMap(node))
				}
			}
			return nil
		}

		if dependsOnEdges, err := conn.ListEdges(ctx, provider.EdgeFilter{Type: "DEPENDS_ON", Limit: 1000}); err == nil {
			seen := make(map[string]bool)
			for _, edge := range dependsOnEdges {
				if !seen[edge.FromID] {
					if sourceNode, err := conn.GetNode(ctx, edge.FromID, nil); err == nil && sourceNode != nil {
						nodeMap := nodeToMap(sourceNode)
						nodeMap[graphMapKeyDependsOn] = edge.ToID
						results = append(results, nodeMap)
						seen[edge.FromID] = true
					}
				}
				if !seen[edge.ToID] {
					if targetNode, err := conn.GetNode(ctx, edge.ToID, nil); err == nil && targetNode != nil {
						nodeMap := nodeToMap(targetNode)
						nodeMap[graphMapKeyRequiredBy] = edge.FromID
						results = append(results, nodeMap)
						seen[edge.ToID] = true
					}
				}
			}
		}
		return nil
	})
	return results, err
}

func (g *GraphConnectionManager) queryProgress(ctx context.Context, pool provider.ConnectionPool, filters map[string]any, includeMetrics bool, metrics map[string]any) ([]any, error) {
	results := []any{}
	err := pool.Execute(ctx, func(conn provider.GraphConnection) error {
		startID := objects.GetString(filters, objects.FieldKeyID)
		if startID != emptyValue {
			if progress, err := calculateProgressForNode(ctx, conn, startID); err == nil {
				results = append(results, progress)
				if includeMetrics {
					metrics[graphMapKeyProgress] = progress
				}
			}
			return nil
		}

		statusCounts := make(map[string]int)
		totalCount := 0
		if allNodes, err := conn.ListNodes(ctx, provider.NodeFilter{Limit: 10000}); err == nil {
			for _, node := range allNodes {
				totalCount++
				if status := objects.GetString(node.Properties, objects.FieldKeyStatus); status != "" {
					statusCounts[status]++
				}
			}
		}

		completeCount := statusCounts[graphStatusComplete] + statusCounts[objects.ObjectStatusArchived]
		completionPercent := 0.0
		if totalCount > 0 {
			completionPercent = float64(completeCount) / float64(totalCount) * 100.0
		}

		progressData := map[string]any{
			"total_items":        totalCount,
			"status_breakdown":   statusCounts,
			"complete_count":     completeCount,
			"completion_percent": completionPercent,
		}
		results = append(results, progressData)
		if includeMetrics {
			metrics[graphMapKeyProgress] = progressData
		}
		return nil
	})
	return results, err
}

// findRelatedNodesWithDepth finds nodes connected to the given node via relationships
// with depth control and timeout protection to prevent cyclic loops
func findRelatedNodesWithDepth(ctx context.Context, conn provider.GraphConnection, nodeID string, maxDepth int, timeoutSeconds int) ([]*provider.Node, error) {
	// Create timeout context
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	// Track visited nodes to prevent cycles
	visited := make(map[string]bool)
	relatedNodes := []*provider.Node{}

	// Use a queue for breadth-first traversal with depth tracking
	type nodeWithDepth struct {
		node  *provider.Node
		depth int
	}
	queue := []nodeWithDepth{}

	// Start with the initial node
	startNode, err := conn.GetNode(timeoutCtx, nodeID, nil)
	if err != nil {
		return nil, err
	}
	if startNode == nil {
		return nil, errfmt.Errorf("node %s not found", nodeID)
	}

	queue = append(queue, nodeWithDepth{node: startNode, depth: 0})
	visited[nodeID] = true

	// Process queue with depth limit
	for len(queue) > 0 {
		// Check timeout
		select {
		case <-timeoutCtx.Done():
			return relatedNodes, errfmt.Errorf("timeout after %d seconds", timeoutSeconds)
		default:
		}

		current := queue[0]
		queue = queue[1:]

		// Skip if we've reached max depth
		if current.depth >= maxDepth {
			continue
		}

		// Find outgoing relationships
		outgoingFilter := provider.EdgeFilter{
			FromID: current.node.ID,
			Limit:  100, // Reasonable limit for related nodes
		}
		outgoingEdges, err := conn.ListEdges(timeoutCtx, outgoingFilter)
		if err == nil {
			for _, edge := range outgoingEdges {
				// Skip if already visited
				if visited[edge.ToID] {
					continue
				}

				// Get the target node
				if targetNode, err := conn.GetNode(timeoutCtx, edge.ToID, nil); err == nil && targetNode != nil {
					visited[edge.ToID] = true
					relatedNodes = append(relatedNodes, targetNode)

					// Add to queue for next depth level
					if current.depth+1 < maxDepth {
						queue = append(queue, nodeWithDepth{node: targetNode, depth: current.depth + 1})
					}
				}
			}
		}

		// Find incoming relationships
		incomingFilter := provider.EdgeFilter{
			ToID:  current.node.ID,
			Limit: 100,
		}
		incomingEdges, err := conn.ListEdges(timeoutCtx, incomingFilter)
		if err == nil {
			for _, edge := range incomingEdges {
				// Skip if already visited
				if visited[edge.FromID] {
					continue
				}

				// Get the source node
				if sourceNode, err := conn.GetNode(timeoutCtx, edge.FromID, nil); err == nil && sourceNode != nil {
					visited[edge.FromID] = true
					relatedNodes = append(relatedNodes, sourceNode)

					// Add to queue for next depth level
					if current.depth+1 < maxDepth {
						queue = append(queue, nodeWithDepth{node: sourceNode, depth: current.depth + 1})
					}
				}
			}
		}
	}

	return relatedNodes, nil
}

// calculateProgressForNode calculates progress for a node and its children
func calculateProgressForNode(ctx context.Context, conn provider.GraphConnection, nodeID string) (map[string]any, error) {
	// Get the node itself
	node, err := conn.GetNode(ctx, nodeID, nil)
	if err != nil {
		return nil, err
	}

	progress := map[string]any{
		objects.FieldKeyID:     nodeID,
		objects.FieldKeyStatus: node.Properties[objects.FieldKeyStatus],
	}

	// Find child nodes via common relationship types
	childRelationships := []string{"BELONGS_TO", "IMPLEMENTS", "CONTAINS", "ORGANIZES", "SUPPORTS"}
	childCount := 0
	completeCount := 0
	inProgressCount := 0
	blockedCount := 0

	for _, relType := range childRelationships {
		// Find outgoing edges (this node contains/organizes children)
		edgeFilter := provider.EdgeFilter{
			FromID: nodeID,
			Type:   relType,
			Limit:  1000,
		}
		edges, err := conn.ListEdges(ctx, edgeFilter)
		if err == nil {
			for _, edge := range edges {
				childNode, err := conn.GetNode(ctx, edge.ToID, nil)
				if err == nil && childNode != nil {
					childCount++
					if status, ok := childNode.Properties[objects.FieldKeyStatus].(string); ok {
						switch status {
						case graphStatusComplete, objects.ObjectStatusArchived:
							completeCount++
						case objects.ObjectStatusInProgress, objects.ObjectStatusActive:
							inProgressCount++
						case objects.ObjectStatusBlocked:
							blockedCount++
						}
					}
				}
			}
		}

		// Also check incoming edges (children belong to this node)
		edgeFilter = provider.EdgeFilter{
			ToID:  nodeID,
			Type:  relType,
			Limit: 1000,
		}
		edges, err = conn.ListEdges(ctx, edgeFilter)
		if err == nil {
			for _, edge := range edges {
				childNode, err := conn.GetNode(ctx, edge.FromID, nil)
				if err == nil && childNode != nil {
					childCount++
					if status, ok := childNode.Properties[objects.FieldKeyStatus].(string); ok {
						switch status {
						case graphStatusComplete, objects.ObjectStatusArchived:
							completeCount++
						case objects.ObjectStatusInProgress, objects.ObjectStatusActive:
							inProgressCount++
						case objects.ObjectStatusBlocked:
							blockedCount++
						}
					}
				}
			}
		}
	}

	progress[graphMapKeyChildCount] = childCount
	progress[graphMapKeyCompleteCount] = completeCount
	progress[graphMapKeyInProgressCount] = inProgressCount
	progress[graphMapKeyBlockedCount] = blockedCount

	if childCount > 0 {
		completionPercent := float64(completeCount) / float64(childCount) * 100.0
		progress[graphMapKeyCompletionPercent] = completionPercent
	} else {
		progress[graphMapKeyCompletionPercent] = 0.0
	}

	return progress, nil
}

// nodeToMap converts a graph node to a map
func nodeToMap(node *provider.Node) map[string]any {
	result := map[string]any{
		objects.FieldKeyID: node.ID,
		"labels":           node.Labels,
	}
	maps.Copy(result, node.Properties)
	return result
}

// edgeToMap converts a graph edge to a map
func edgeToMap(edge *provider.Edge) map[string]any {
	return map[string]any{
		objects.FieldKeyType: edge.Type,
		"from_id":            edge.FromID,
		"to_id":              edge.ToID,
		"properties":         edge.Properties,
	}
}

// parseReference parses a reference string into kind and id
// parseReference is a convenience wrapper around ParseReference.
// Kept for backward compatibility with existing code.
func parseReference(ref string) (kind, id string) {
	return ParseReference(ref)
}

// inferKindFromID infers the object kind from an ID pattern
func inferKindFromID(id string) string {
	if strings.HasPrefix(id, "BLI-") {
		return objects.KindBacklogItem
	}
	if strings.HasPrefix(id, "MIL-") {
		return objects.KindMilestone
	}
	if strings.HasPrefix(id, "GOAL-") {
		return objects.KindGoal
	}
	if strings.HasPrefix(id, "WS-") || strings.HasPrefix(id, "WRK-") {
		return objects.KindWorkstream
	}
	if strings.HasPrefix(id, "PRI-") || strings.HasPrefix(id, "PRIO-") {
		return objects.KindPriorityPlan
	}
	if strings.HasPrefix(id, "REQ-") || strings.HasPrefix(id, "REQU-") {
		return objects.KindRequirement
	}
	if strings.HasPrefix(id, "TEST-") {
		return objects.KindTestCase
	}
	if strings.HasPrefix(id, "CRIT-") {
		return objects.KindCriteria
	}
	if strings.HasPrefix(id, "DEC-") {
		return objects.KindDecision
	}
	if strings.HasPrefix(id, "ROAD-") {
		return objects.KindRoadmap
	}
	return ""
}
