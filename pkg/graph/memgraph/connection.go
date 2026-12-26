package memgraph

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	memgraphErrBoltClientNotInitialized = "bolt client not initialized"
	memgraphParamProps                  = "props"
	memgraphParamFromID                 = "fromID"
	memgraphParamToID                   = "toID"
	memgraphParamPropFmt                = "prop_%s"
	memgraphQueryWhere                  = " WHERE "
	memgraphQueryAnd                    = " AND "
	memgraphQuerySet                    = " SET "
	memgraphQueryReturnN                = " RETURN n"
	memgraphQueryLimitFmt               = " LIMIT %d"
	memgraphQuerySkipFmt                = " SKIP %d"
	memgraphSetNodePropFmt              = "n.`%s` = $%s"
	memgraphSetEdgePropFmt              = "r.`%s` = $%s"
	memgraphRemoveNodePropFmt           = " REMOVE n.`%s`"
)

// memgraphConnection implements the GraphConnection interface for MemGraph
// This is an internal type - users interact with the provider.GraphConnection interface
// It embeds BaseConnection to reuse shared transaction state management
type memgraphConnection struct {
	*provider.BaseConnection // Embedded for transaction state management
	boltClient               *boltClient
	session                  neo4j.SessionWithContext // Current session (if any)
	config                   MemGraphConfig
}

// buildLabelFilter returns a Cypher label filter like ":LabelA:LabelB" safely.
func buildLabelFilter(labels []string) string {
	if len(labels) == 0 {
		return ""
	}

	var b strings.Builder
	for _, label := range labels {
		if label == emptyValue {
			continue
		}
		b.WriteString(":")
		b.WriteString(label)
	}

	return b.String()
}

// matchNodeByID constructs a MATCH clause and parameter map for a node by ID and labels, respecting context namespace.
func matchNodeByID(ctx context.Context, id string, labels []string) (string, map[string]any) {
	labelFilter := buildLabelFilter(labels)
	query := safeCypher("MATCH (n%s {id: $id})", labelFilter)
	params := map[string]any{
		objects.FieldKeyID: id,
	}
	if ns := getNamespaceFromContext(ctx); ns != "" {
		query = safeCypher("MATCH (n%s {id: $id, namespace_id: $namespace_id})", labelFilter)
		params[objects.FieldKeyNamespaceID] = ns
	}
	return query, params
}

// matchEdge constructs a MATCH clause and parameter map for an edge between two node IDs.
func matchEdge(fromID, toID, edgeType string) (string, map[string]any) {
	fromLabel := nodeLabelFromID(fromID)
	toLabel := nodeLabelFromID(toID)
	query := safeCypher("MATCH (a%s {id: $fromID})-[r:%s]->(b%s {id: $toID})", fromLabel, edgeType, toLabel)
	params := map[string]any{
		memgraphParamFromID: fromID,
		memgraphParamToID:   toID,
	}
	return query, params
}

// applyLimitOffset appends LIMIT and SKIP clauses if specified in filter pagination.
func applyLimitOffset(query string, limit, offset int) string {
	if limit > 0 {
		query += safeCypher(memgraphQueryLimitFmt, limit)
	}
	if offset > 0 {
		query += safeCypher(memgraphQuerySkipFmt, offset)
	}
	return query
}

// appendCypherWhere appends WHERE clause and joins multiple conditions with AND.
func appendCypherWhere(query string, whereClauses []string) string {
	if len(whereClauses) == 0 {
		return query
	}
	return query + memgraphQueryWhere + strings.Join(whereClauses, memgraphQueryAnd)
}

func (c *memgraphConnection) queryRecords(ctx context.Context, query string, params map[string]any, limit, offset int) ([]*neo4j.Record, error) {
	if limit > 0 || offset > 0 {
		query = applyLimitOffset(query, limit, offset)
	}
	return c.executeBoltQuery(ctx, query, params)
}

func (c *memgraphConnection) rollbackOpenTransaction() {
	if !c.HasOpenTransaction() {
		return
	}
	if tx := c.GetOpenTransaction(); tx != nil {
		if err := tx.Rollback(pkgctx.NewSystemContext()); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	c.ClearTransaction()
}

// Reset implements ConnectionWrapper.Reset
// BaseConnection.Reset() is called automatically, but we can add provider-specific reset logic here
func (c *memgraphConnection) Reset() {
	c.BaseConnection.Reset()
	if c.session != nil {
		if err := c.session.Close(context.Background()); err != nil {
			logging.LogSwallowedError(err)
		}
		c.session = nil
	}
}

// CloseInternal implements ConnectionWrapper.CloseInternal
func (c *memgraphConnection) CloseInternal() error {
	c.rollbackOpenTransaction()

	// Close session if open
	if c.session != nil {
		if err := c.session.Close(pkgctx.NewSystemContext()); err != nil {
			logging.LogSwallowedError(err)
		}
		c.session = nil
	}

	// Note: We don't close the driver here - it's managed by the pool
	return nil
}

// getOrCreateSession gets the current session or creates a new one
func (c *memgraphConnection) getOrCreateSession(ctx context.Context) (neo4j.SessionWithContext, error) {
	if c.session != nil {
		return c.session, nil
	}

	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	if c.boltClient.driver == nil {
		return nil, errfmt.Errorf("bolt driver not initialized")
	}

	// Create a new session
	session := c.boltClient.newSession(ctx, neo4j.SessionConfig{})
	if session == nil {
		return nil, errfmt.Errorf("failed to create session - driver returned nil")
	}
	c.session = session
	return session, nil
}

// CreateNode creates a new node in the graph

func getNamespaceFromContext(ctx context.Context) string {
	if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil {
		if secCtx.NamespaceID != "" && secCtx.NamespaceID != "*" {
			return secCtx.NamespaceID
		}
	}
	return ""
}

func (c *memgraphConnection) CreateNode(ctx context.Context, node provider.Node) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	// Build Cypher query
	labels := strings.Join(node.Labels, ":")

	// Build properties map
	props := map[string]any{
		objects.FieldKeyID: node.ID,
	}
	if ns := getNamespaceFromContext(ctx); ns != "" {
		props[objects.FieldKeyNamespaceID] = ns
	}
	for key, value := range node.Properties {
		props[key] = value
	}

	query := safeCypher("CREATE (n:%s $props) RETURN n", labels)
	params := map[string]any{
		memgraphParamProps: props,
	}

	// Check if we're in a transaction
	if c.HasOpenTransaction() {
		// If in transaction, delegate to transaction
		tx := c.GetOpenTransaction()
		if memTx, ok := tx.(*memgraphTransaction); ok {
			return memTx.CreateNode(ctx, node)
		}
	}

	// Auto-commit mode: use ExecuteWrite for write operations
	session, err := c.getOrCreateSession(ctx)
	if err != nil {
		return err
	}

	_, err = session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		result, err := tx.Run(ctx, query, params)
		if err != nil {
			return nil, err
		}
		_, err = result.Collect(ctx)
		return nil, err
	})

	return err
}

// GetNode retrieves a node by ID and labels
func (c *memgraphConnection) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := matchNodeByID(ctx, id, labels)
	query += " RETURN n"

	records, err := c.executeBoltQuery(ctx, query, params)
	if err != nil {
		return nil, err
	}

	return parseSingleNode(records)
}

// UpdateNode updates a node's properties and labels
func (c *memgraphConnection) UpdateNode(ctx context.Context, id string, updates provider.NodeUpdates) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	label := nodeLabelFromID(id)
	query := safeCypher("MATCH (n%s {id: $id})", label)
	params := map[string]any{
		objects.FieldKeyID: id,
	}

	// Update properties
	if len(updates.Properties) > 0 {
		setClauses := []string{}
		for key, value := range updates.Properties {
			paramKey := makeParamKey(key)
			setClauses = append(setClauses, safeCypher(memgraphSetNodePropFmt, key, paramKey))
			params[paramKey] = value
		}
		if len(setClauses) > 0 {
			query += memgraphQuerySet + setClauses[0]
			for i := 1; i < len(setClauses); i++ {
				query += ", " + setClauses[i]
			}
		}
	}

	// Add labels
	for _, label := range updates.AddLabels {
		query += safeCypher(" SET n:%s", label)
	}

	// Remove labels (Cypher doesn't have direct REMOVE LABEL, so we use a workaround)
	// For now, we'll skip label removal as it requires more complex Cypher

	// FieldUnset: SET-merge cannot drop keys; REMOVE the property on the node.
	// TRACK: follow-up in kernel backlog
	for _, key := range updates.RemoveProperties {
		query += safeCypher(memgraphRemoveNodePropFmt, key)
	}

	query += memgraphQueryReturnN

	_, err := c.executeBoltQuery(ctx, query, params)
	return err
}

// DeleteNode deletes a node from the graph
func (c *memgraphConnection) DeleteNode(ctx context.Context, id string, labels []string) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := matchNodeByID(ctx, id, labels)
	query += " DETACH DELETE n"

	_, err := c.executeBoltQuery(ctx, query, params)
	return err
}

// ListNodes lists nodes matching the filter
func (c *memgraphConnection) ListNodes(ctx context.Context, filter provider.NodeFilter) ([]*provider.Node, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	// Build label filter
	labelFilter := buildLabelFilter(filter.Labels)

	query := safeCypher("MATCH (n%s)", labelFilter)
	params := map[string]any{}

	// Add property filters
	whereClauses := []string{}
	for key, value := range filter.Properties {
		paramKey := makeParamKey(key)
		whereClauses = append(whereClauses, safeCypher(memgraphSetNodePropFmt, key, paramKey))
		params[paramKey] = value
	}

	query = appendCypherWhere(query, whereClauses)

	query += memgraphQueryReturnN

	records, err := c.queryRecords(ctx, query, params, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}

	// Convert results to nodes
	nodes := []*provider.Node{}
	for _, record := range records {
		nodeValue, ok := record.Values[0].(neo4j.Node)
		if !ok {
			continue
		}

		node := convertNeo4jNode(nodeValue)
		if node.ID != emptyValue {
			nodes = append(nodes, node)
		}
	}

	return nodes, nil
}

// CreateEdge creates a new edge/relationship in the graph
func (c *memgraphConnection) CreateEdge(ctx context.Context, edge provider.Edge) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	fromLabel := nodeLabelFromID(edge.FromID)
	toLabel := nodeLabelFromID(edge.ToID)
	query := safeCypher("MATCH (a%s {id: $fromID}), (b%s {id: $toID}) CREATE (a)-[r:%s $props]->(b) RETURN r", fromLabel, toLabel, edge.Type)
	params := map[string]any{
		memgraphParamFromID: edge.FromID,
		memgraphParamToID:   edge.ToID,
		memgraphParamProps:  edge.Properties,
	}

	_, err := c.executeBoltQuery(ctx, query, params)
	return err
}

// GetEdge retrieves an edge by from/to IDs and type
func (c *memgraphConnection) GetEdge(ctx context.Context, fromID, toID, edgeType string) (*provider.Edge, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := matchEdge(fromID, toID, edgeType)
	query += " RETURN r, a.id AS fromID, b.id AS toID"

	records, err := c.executeBoltQuery(ctx, query, params)
	if err != nil {
		return nil, err
	}

	return parseSingleEdge(records, fromID, toID)
}

// UpdateEdge updates an edge's properties
func (c *memgraphConnection) UpdateEdge(ctx context.Context, fromID, toID, edgeType string, updates provider.EdgeUpdates) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := matchEdge(fromID, toID, edgeType)

	// Update properties
	if len(updates.Properties) > 0 {
		setClauses := []string{}
		for key, value := range updates.Properties {
			paramKey := makeParamKey(key)
			setClauses = append(setClauses, safeCypher(memgraphSetEdgePropFmt, key, paramKey))
			params[paramKey] = value
		}
		if len(setClauses) > 0 {
			query += memgraphQuerySet + setClauses[0]
			for i := 1; i < len(setClauses); i++ {
				query += ", " + setClauses[i]
			}
		}
	}

	query += " RETURN r"

	_, err := c.executeBoltQuery(ctx, query, params)
	return err
}

// DeleteEdge deletes an edge from the graph
func (c *memgraphConnection) DeleteEdge(ctx context.Context, fromID, toID, edgeType string) error {
	if c.boltClient == nil {
		return errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := matchEdge(fromID, toID, edgeType)
	query += " DELETE r"

	_, err := c.executeBoltQuery(ctx, query, params)
	return err
}

// ListEdges lists edges matching the filter
//
//nolint:gocyclo // Edge listing supports many filter combinations; refactor later
func (c *memgraphConnection) ListEdges(ctx context.Context, filter provider.EdgeFilter) ([]*provider.Edge, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	query := "MATCH (a)-[r"
	if filter.Type != emptyValue {
		query += ":" + filter.Type
	}
	query += "]->(b)"

	params := map[string]any{}
	whereClauses := []string{}

	// Add from/to filters
	if filter.FromID != emptyValue {
		whereClauses = append(whereClauses, "a.id = $fromID")
		params[memgraphParamFromID] = filter.FromID
	}
	if filter.ToID != emptyValue {
		whereClauses = append(whereClauses, "b.id = $toID")
		params[memgraphParamToID] = filter.ToID
	}

	// Add property filters
	for key, value := range filter.Properties {
		paramKey := makeParamKey(key)
		whereClauses = append(whereClauses, safeCypher(memgraphSetEdgePropFmt, key, paramKey))
		params[paramKey] = value
	}

	query = appendCypherWhere(query, whereClauses)

	query += " RETURN a.id AS fromID, b.id AS toID, type(r) AS type, r AS properties"

	records, err := c.queryRecords(ctx, query, params, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}

	// Convert results to edges
	edges := []*provider.Edge{}
	for _, record := range records {
		if len(record.Values) < 4 {
			continue
		}

		fromID, _ := record.Values[0].(string)
		toID, _ := record.Values[1].(string)
		edgeType, _ := record.Values[2].(string)
		relValue, ok := record.Values[3].(neo4j.Relationship)

		if fromID != emptyValue && toID != emptyValue && edgeType != emptyValue && ok {
			edge := convertNeo4jRelationship(relValue, fromID, toID)
			edges = append(edges, edge)
		}
	}

	return edges, nil
}

// ExecuteQuery executes a Cypher query
func (c *memgraphConnection) ExecuteQuery(ctx context.Context, query provider.Query) (*provider.QueryResult, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	if query.Language != provider.QueryLanguageCypher {
		return nil, errfmt.Errorf("unsupported query language: %s", query.Language)
	}

	records, err := c.executeBoltQuery(ctx, query.Query, query.Params)
	if err != nil {
		return nil, err
	}

	// Convert records to rows (map[string]any)
	// Also extract nodes and convert them to provider.Node format
	rows := make([]map[string]any, 0, len(records))
	nodes := make([]*provider.Node, 0)

	for _, record := range records {
		row := make(map[string]any)
		for i, key := range record.Keys {
			if i < len(record.Values) {
				value := record.Values[i]
				// Convert neo4j.Node to provider.Node if found
				if neo4jNode, ok := value.(neo4j.Node); ok {
					convertedNode := convertNeo4jNode(neo4jNode)
					row[key] = convertedNode
					// Also add to nodes list if it's the main result (typically "n")
					if key == "n" || len(nodes) == 0 {
						nodes = append(nodes, convertedNode)
					}
				} else {
					row[key] = value
				}
			}
		}
		rows = append(rows, row)
	}

	// Convert response to QueryResult
	result := &provider.QueryResult{
		Nodes: nodes,
		Rows:  rows,
		Meta:  make(map[string]any),
	}

	return result, nil
}

func buildStandardVectorQuery(query *provider.VectorQuery) (string, map[string]any) {
	labelFilter := buildLabelFilter(query.Filter.Labels)
	cypherQuery := safeCypher("MATCH (n%s)", labelFilter)

	params := map[string]any{
		"vector":    query.Vector,
		"threshold": query.Threshold,
	}
	whereClauses := []string{"vector.similarity(n.embedding, $vector) > $threshold"}
	for key, value := range query.Filter.Properties {
		paramKey := makeParamKey(key)
		whereClauses = append(whereClauses, safeCypher(memgraphSetNodePropFmt, key, paramKey))
		params[paramKey] = value
	}

	cypherQuery = appendCypherWhere(cypherQuery, whereClauses)
	cypherQuery += " RETURN n, vector.similarity(n.embedding, $vector) AS similarity"
	if query.Limit > 0 {
		cypherQuery += safeCypher(" ORDER BY similarity DESC LIMIT %d", query.Limit)
	} else {
		cypherQuery += " ORDER BY similarity DESC"
	}
	return cypherQuery, params
}

func extractRecordRow(record *neo4j.Record) map[string]any {
	row := make(map[string]any)
	for i, key := range record.Keys {
		if i < len(record.Values) {
			row[key] = record.Values[i]
		}
	}
	return row
}

func convertVectorRecords(records []*neo4j.Record, extractNodes bool) ([]*provider.Node, []map[string]any) {
	nodes := []*provider.Node{}
	rows := make([]map[string]any, 0, len(records))
	for _, record := range records {
		row := extractRecordRow(record)
		if extractNodes {
			if nodeValue, ok := row["n"].(neo4j.Node); ok {
				nodes = append(nodes, convertNeo4jNode(nodeValue))
			}
		}
		rows = append(rows, row)
	}
	return nodes, rows
}

// ExecuteVectorQuery executes a vector similarity search query
//
//nolint:gocritic // Provider interface uses value VectorQuery
func (c *memgraphConnection) ExecuteVectorQuery(ctx context.Context, query provider.VectorQuery) (*provider.QueryResult, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	var cypherQuery string
	var params map[string]any
	isStandard := query.Query == emptyValue
	if isStandard {
		cypherQuery, params = buildStandardVectorQuery(&query)
	} else {
		cypherQuery = query.Query
		params = map[string]any{
			"vector":    query.Vector,
			"threshold": query.Threshold,
		}
		for key, value := range query.Filter.Properties {
			params[key] = value
		}
	}

	records, err := c.executeBoltQuery(ctx, cypherQuery, params)
	if err != nil {
		return nil, errfmt.Newf("vector query execution failed").Wrap(err)
	}

	nodes, rows := convertVectorRecords(records, isStandard)
	res := &provider.QueryResult{
		Rows: rows,
		Meta: map[string]any{
			"query_type": "vector_similarity",
			"threshold":  query.Threshold,
		},
	}
	if isStandard {
		res.Nodes = nodes
	}
	return res, nil
}

func buildTraversalQuery(traversal *provider.TraversalQuery) (string, map[string]any) {
	relType := ""
	if traversal.Relationship != "" {
		relType = ":" + traversal.Relationship
	}
	var relPattern string
	switch traversal.Direction {
	case provider.DirectionOutgoing:
		relPattern = safeCypher("-[r%s*1..%d]->", relType, traversal.MaxDepth)
	case provider.DirectionIncoming:
		relPattern = safeCypher("<-[r%s*1..%d]-", relType, traversal.MaxDepth)
	case provider.DirectionBoth:
		relPattern = safeCypher("-[r%s*1..%d]-", relType, traversal.MaxDepth)
	default:
		relPattern = safeCypher("-[*1..%d]-", traversal.MaxDepth)
	}

	startLabels := buildLabelFilter(traversal.Filter.Labels)
	query := safeCypher("MATCH path = (start%s {id: $startID})%s(end) RETURN path, start, end, relationships(path) AS rels", startLabels, relPattern)
	params := map[string]any{
		"startID": traversal.StartNodeID,
	}

	if len(traversal.Filter.Properties) > 0 {
		whereClauses := make([]string, 0, len(traversal.Filter.Properties))
		for key, value := range traversal.Filter.Properties {
			paramKey := makeParamKey(key)
			whereClauses = append(whereClauses, safeCypher("end.`%s` = $%s", key, paramKey))
			params[paramKey] = value
		}
		query = appendCypherWhere(query, whereClauses)
	}
	return query, params
}

func extractPathNodesAndEdges(pathValue neo4j.Path) ([]*provider.Node, []*provider.Edge) {
	nodes := make([]*provider.Node, 0, len(pathValue.Nodes))
	for _, node := range pathValue.Nodes {
		nodes = append(nodes, convertNeo4jNode(node))
	}
	edges := make([]*provider.Edge, 0, len(pathValue.Relationships))
	for i, rel := range pathValue.Relationships {
		var fromID, toID string
		if i < len(pathValue.Nodes)-1 {
			fromID = convertNeo4jNode(pathValue.Nodes[i]).ID
			toID = convertNeo4jNode(pathValue.Nodes[i+1]).ID
		} else if len(pathValue.Nodes) > 0 {
			fromID = convertNeo4jNode(pathValue.Nodes[0]).ID
			toID = convertNeo4jNode(pathValue.Nodes[len(pathValue.Nodes)-1]).ID
		}
		edges = append(edges, convertNeo4jRelationship(rel, fromID, toID))
	}
	return nodes, edges
}

// ExecuteTraversal executes a graph traversal query
//
//nolint:gocritic // Interface uses value TraversalQuery
func (c *memgraphConnection) ExecuteTraversal(ctx context.Context, traversal provider.TraversalQuery) (*provider.QueryResult, error) {
	if c.boltClient == nil {
		return nil, errors.New(memgraphErrBoltClientNotInitialized)
	}

	query, params := buildTraversalQuery(&traversal)
	records, err := c.executeBoltQuery(ctx, query, params)
	if err != nil {
		return nil, err
	}

	nodes := []*provider.Node{}
	edges := []*provider.Edge{}
	rows := make([]map[string]any, 0, len(records))

	for _, record := range records {
		if len(record.Values) > 0 {
			if pathValue, ok := record.Values[0].(neo4j.Path); ok {
				pathNodes, pathEdges := extractPathNodesAndEdges(pathValue)
				nodes = append(nodes, pathNodes...)
				edges = append(edges, pathEdges...)
			}
		}
		rows = append(rows, extractRecordRow(record))
	}

	return &provider.QueryResult{
		Nodes: nodes,
		Edges: edges,
		Rows:  rows,
		Meta:  make(map[string]any),
	}, nil
}

// BeginTransaction starts a new transaction
// Implementation is in transaction.go
// BeginNestedTransaction starts a nested transaction (savepoint)
// Implementation is in transaction.go

// HasOpenTransaction and GetOpenTransaction are provided by BaseConnection
// No need to reimplement them

// HealthCheck checks if the connection is healthy
func (c *memgraphConnection) HealthCheck(ctx context.Context) error {
	if c.boltClient == nil {
		return errfmt.Errorf("bolt client not initialized")
	}
	return c.boltClient.verifyConnectivity(ctx)
}

// Close closes the connection
// This method exists for backward compatibility
//
// Deprecated: Use ConnectionPool.ReturnConnection() instead
func (c *memgraphConnection) Close() error {
	return c.CloseConnection()
}

// CloseConnection closes the connection and rolls back any open transaction.
func (c *memgraphConnection) CloseConnection() error {
	c.rollbackOpenTransaction()
	return c.CloseInternal()
}

func rollbackBatchTx(ctx context.Context, tx provider.GraphTransaction) {
	if err := tx.Rollback(ctx); err != nil {
		logging.LogSwallowedError(err)
	}
}

func executeBatchCreateNodeChunk(ctx context.Context, tx provider.GraphTransaction, operations []provider.Operation, start int) (int, bool, error) {
	if _, ok := operations[start].Data.(provider.Node); !ok {
		return start, false, nil
	}
	chunkEnd := start + 1
	for chunkEnd < len(operations) && chunkEnd-start < 500 {
		if operations[chunkEnd].Type != "create_node" {
			break
		}
		if _, nextOk := operations[chunkEnd].Data.(provider.Node); !nextOk {
			break
		}
		chunkEnd++
	}
	if chunkEnd-start <= 1 {
		return start, false, nil
	}

	labelGroups := make(map[string][]int)
	for j := start; j < chunkEnd; j++ {
		currNode := operations[j].Data.(provider.Node)
		lf := buildLabelFilter(currNode.Labels)
		labelGroups[lf] = append(labelGroups[lf], j)
	}

	for lf, indices := range labelGroups {
		batchData := make([]map[string]any, 0, len(indices))
		for _, j := range indices {
			currNode := operations[j].Data.(provider.Node)
			props := map[string]any{objects.FieldKeyID: currNode.ID}
			for k, v := range currNode.Properties {
				props[k] = v
			}
			batchData = append(batchData, props)
		}

		query := safeCypher("UNWIND $batch AS row MERGE (n%s {id: row.id}) SET n = row RETURN n", lf)
		if _, err := tx.ExecuteQuery(ctx, provider.Query{
			Language: provider.QueryLanguageCypher,
			Query:    query,
			Params:   map[string]any{"batch": batchData},
		}); err != nil {
			return chunkEnd, true, err
		}
	}
	return chunkEnd, true, nil
}

func executeBatchCreateEdgeChunk(ctx context.Context, tx provider.GraphTransaction, operations []provider.Operation, start int) (int, bool, error) {
	edge, ok := operations[start].Data.(provider.Edge)
	if !ok {
		return start, false, nil
	}
	edgeType := edge.Type
	fromLabel := nodeLabelFromID(edge.FromID)
	toLabel := nodeLabelFromID(edge.ToID)
	chunkEnd := start + 1
	for chunkEnd < len(operations) && chunkEnd-start < 500 {
		if operations[chunkEnd].Type != "create_edge" {
			break
		}
		nextEdge, nextOk := operations[chunkEnd].Data.(provider.Edge)
		if !nextOk || nextEdge.Type != edgeType || nodeLabelFromID(nextEdge.FromID) != fromLabel || nodeLabelFromID(nextEdge.ToID) != toLabel {
			break
		}
		chunkEnd++
	}
	if chunkEnd-start <= 1 {
		return start, false, nil
	}

	batchData := make([]map[string]any, 0, chunkEnd-start)
	for j := start; j < chunkEnd; j++ {
		currEdge := operations[j].Data.(provider.Edge)
		batchData = append(batchData, map[string]any{
			memgraphParamFromID: currEdge.FromID,
			memgraphParamToID:   currEdge.ToID,
			memgraphParamProps:  currEdge.Properties,
		})
	}

	query := safeCypher("UNWIND $batch AS row MATCH (a%s {id: row.fromID}), (b%s {id: row.toID}) MERGE (a)-[r:%s]->(b) SET r = row.props RETURN r", fromLabel, toLabel, edgeType)
	_, err := tx.ExecuteQuery(ctx, provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    query,
		Params:   map[string]any{"batch": batchData},
	})
	return chunkEnd, true, err
}

func executeBatchUpdateNodeChunk(ctx context.Context, tx provider.GraphTransaction, operations []provider.Operation, start int) (int, bool, error) {
	if _, ok := operations[start].Data.(map[string]any); !ok {
		return start, false, nil
	}
	chunkEnd := start + 1
	for chunkEnd < len(operations) && chunkEnd-start < 500 {
		if operations[chunkEnd].Type != "update_node" {
			break
		}
		if _, nextOk := operations[chunkEnd].Data.(map[string]any); !nextOk {
			break
		}
		chunkEnd++
	}
	if chunkEnd-start <= 1 {
		return start, false, nil
	}

	labelGroups := make(map[string][]int)
	for j := start; j < chunkEnd; j++ {
		curr := operations[j].Data.(map[string]any)
		currID, _ := curr[objects.FieldKeyID].(string)
		lf := nodeLabelFromID(currID)
		labelGroups[lf] = append(labelGroups[lf], j)
	}

	for lf, indices := range labelGroups {
		batchData := make([]map[string]any, 0, len(indices))
		for _, j := range indices {
			curr := operations[j].Data.(map[string]any)
			currID, _ := curr[objects.FieldKeyID].(string)
			props, _ := curr["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
			}
			rowProps := maps.Clone(props)
			rowProps[objects.FieldKeyID] = currID
			batchData = append(batchData, map[string]any{
				objects.FieldKeyID: currID,
				"props":            rowProps,
			})
		}

		query := safeCypher("UNWIND $batch AS row MATCH (n%s {id: row.id}) SET n = row.props RETURN n", lf)
		if _, err := tx.ExecuteQuery(ctx, provider.Query{
			Language: provider.QueryLanguageCypher,
			Query:    query,
			Params:   map[string]any{"batch": batchData},
		}); err != nil {
			return chunkEnd, true, err
		}
	}
	return chunkEnd, true, nil
}

func executeBatchSingleOp(ctx context.Context, tx provider.GraphTransaction, op provider.Operation) (any, error) {
	switch op.Type {
	case "create_node":
		node, ok := op.Data.(provider.Node)
		if !ok {
			return nil, errfmt.Errorf("invalid node data for create_node operation")
		}
		return node, tx.CreateNode(ctx, node)

	case "update_node":
		updateData, ok := op.Data.(map[string]any)
		if !ok {
			return nil, errfmt.Errorf("invalid update data for update_node operation")
		}
		id, _ := updateData[objects.FieldKeyID].(string)
		updates := provider.NodeUpdates{}
		if props, ok := updateData["properties"].(map[string]any); ok {
			updates.Properties = props
		}
		if labels, ok := updateData["add_labels"].([]string); ok {
			updates.AddLabels = labels
		}
		return updateData, tx.UpdateNode(ctx, id, updates)

	case "delete_node":
		deleteData, ok := op.Data.(map[string]any)
		if !ok {
			return nil, errfmt.Errorf("invalid delete data for delete_node operation")
		}
		id, _ := deleteData[objects.FieldKeyID].(string)
		labels := []string{}
		if labelsData, ok := deleteData["labels"].([]string); ok {
			labels = labelsData
		}
		return deleteData, tx.DeleteNode(ctx, id, labels)

	case "create_edge":
		edge, ok := op.Data.(provider.Edge)
		if !ok {
			return nil, errfmt.Errorf("invalid edge data for create_edge operation")
		}
		return edge, tx.CreateEdge(ctx, edge)

	case "update_edge":
		updateData, ok := op.Data.(map[string]any)
		if !ok {
			return nil, errfmt.Errorf("invalid update data for update_edge operation")
		}
		fromID, _ := updateData["from_id"].(string)
		toID, _ := updateData["to_id"].(string)
		edgeType, _ := updateData[objects.FieldKeyType].(string)
		updates := provider.EdgeUpdates{}
		if props, ok := updateData["properties"].(map[string]any); ok {
			updates.Properties = props
		}
		return updateData, tx.UpdateEdge(ctx, fromID, toID, edgeType, updates)

	case "delete_edge":
		deleteData, ok := op.Data.(map[string]any)
		if !ok {
			return nil, errfmt.Errorf("invalid delete data for delete_edge operation")
		}
		fromID, _ := deleteData["from_id"].(string)
		toID, _ := deleteData["to_id"].(string)
		edgeType, _ := deleteData[objects.FieldKeyType].(string)
		return deleteData, tx.DeleteEdge(ctx, fromID, toID, edgeType)

	case "execute_query":
		queryData, ok := op.Data.(provider.Query)
		if !ok {
			return nil, errfmt.Errorf("invalid query data for execute_query operation")
		}
		return tx.ExecuteQuery(ctx, queryData)

	default:
		return nil, errfmt.Errorf("unknown operation type: %s", op.Type)
	}
}

func tryExecuteBatchChunk(ctx context.Context, tx provider.GraphTransaction, operations []provider.Operation, idx int) (int, bool, error) {
	switch operations[idx].Type {
	case "create_node":
		return executeBatchCreateNodeChunk(ctx, tx, operations, idx)
	case "create_edge":
		return executeBatchCreateEdgeChunk(ctx, tx, operations, idx)
	case "update_node":
		return executeBatchUpdateNodeChunk(ctx, tx, operations, idx)
	default:
		return idx, false, nil
	}
}

// ExecuteBatch executes a batch of operations
func (c *memgraphConnection) ExecuteBatch(ctx context.Context, operations []provider.Operation) (*provider.BatchResult, error) {
	if c.boltClient == nil {
		return nil, errfmt.Errorf("bolt client not initialized")
	}

	result := &provider.BatchResult{
		Errors:  []error{},
		Results: []any{},
	}
	if len(operations) == 0 {
		return result, nil
	}

	var tx provider.GraphTransaction
	var startedTx bool
	if !c.HasOpenTransaction() {
		var err error
		tx, err = c.BeginTransaction(ctx)
		if err != nil {
			return nil, errfmt.Newf("failed to begin transaction for batch").Wrap(err)
		}
		startedTx = true
	} else {
		tx = c.GetOpenTransaction()
	}

	startTime := time.Now()
	chunkCount := 0
	fallbackSingleCount := 0
	collector := provider.GetGlobalGraphProviderMetricsCollector()
	defer func() {
		var finalErr error
		if len(result.Errors) > 0 {
			finalErr = result.Errors[0]
		}
		collector.RecordBatch(len(operations), time.Since(startTime), chunkCount, fallbackSingleCount > 0, finalErr)
	}()

	for i := 0; i < len(operations); {
		chunkEnd, chunked, chunkErr := tryExecuteBatchChunk(ctx, tx, operations, i)
		if chunked {
			chunkCount++
			if chunkErr != nil {
				result.FailureCount++
				result.Errors = append(result.Errors, errfmt.Errorf("batch %s operation failed at index %d: %w", operations[i].Type, i, chunkErr))
				if startedTx && tx != nil {
					rollbackBatchTx(ctx, tx)
					return result, errfmt.Errorf("batch operation failed at index %d: %w", i, chunkErr)
				}
				break
			}
			result.SuccessCount += chunkEnd - i
			for j := i; j < chunkEnd; j++ {
				result.Results = append(result.Results, operations[j].Data)
			}
			i = chunkEnd
			continue
		}

		fallbackSingleCount++
		opResult, opErr := executeBatchSingleOp(ctx, tx, operations[i])
		if opErr != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, errfmt.Errorf("operation %d (%s) failed: %w", i, operations[i].Type, opErr))
			if startedTx && tx != nil {
				rollbackBatchTx(ctx, tx)
				return result, errfmt.Errorf("batch operation failed at index %d: %w", i, opErr)
			}
		} else {
			result.SuccessCount++
			result.Results = append(result.Results, opResult)
		}
		i++
	}

	if startedTx && tx != nil {
		if err := tx.Commit(ctx); err != nil {
			rollbackBatchTx(ctx, tx)
			return result, errfmt.Newf("failed to commit batch transaction").Wrap(err)
		}
	}

	return result, nil
}

// nodeLabelFromID determines the node label from its ID namespace prefix
func nodeLabelFromID(id string) string {
	if strings.HasPrefix(id, "code_entity:") {
		return ":CodeEntity"
	}
	if strings.HasPrefix(id, "source_file:") {
		return ":SourceFile"
	}
	if strings.HasPrefix(id, "package:") {
		return ":Package"
	}
	return ""
}

func sanitizeParamKey(key string) string {
	var sb strings.Builder
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteRune('_')
		}
	}
	return sb.String()
}

func makeParamKey(key string) string {
	return "prop_" + sanitizeParamKey(key)
}
