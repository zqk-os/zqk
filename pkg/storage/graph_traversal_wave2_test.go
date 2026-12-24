package storage

import (
	"context"
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

type wave2GraphConn struct {
	mockGraphConnection
	getNodeErr       map[string]error
	queryResult      *provider.QueryResult
	queryErr         error
	lastQuery        provider.Query
	traversalHandler func(provider.TraversalQuery) (*provider.QueryResult, error)
	outgoingEdges    map[string][]*provider.Edge
	incomingEdges    map[string][]*provider.Edge
	listEdgesErr     map[string]error
}

func (c *wave2GraphConn) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if err, ok := c.getNodeErr[id]; ok {
		return nil, err
	}
	return c.mockGraphConnection.GetNode(ctx, id, labels)
}

func (c *wave2GraphConn) ExecuteQuery(_ context.Context, query provider.Query) (*provider.QueryResult, error) {
	c.lastQuery = query
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	if c.queryResult != nil {
		return c.queryResult, nil
	}
	return &provider.QueryResult{}, nil
}

func (c *wave2GraphConn) ExecuteTraversal(_ context.Context, traversal provider.TraversalQuery) (*provider.QueryResult, error) {
	if c.traversalHandler != nil {
		return c.traversalHandler(traversal)
	}
	return nil, nil
}

func (c *wave2GraphConn) ListEdges(_ context.Context, filter provider.EdgeFilter) ([]*provider.Edge, error) {
	switch {
	case filter.FromID != "":
		if err, ok := c.listEdgesErr["out:"+filter.FromID]; ok {
			return nil, err
		}
		return c.outgoingEdges[filter.FromID], nil
	case filter.ToID != "":
		if err, ok := c.listEdgesErr["in:"+filter.ToID]; ok {
			return nil, err
		}
		return c.incomingEdges[filter.ToID], nil
	default:
		return nil, nil
	}
}

func wave2Node(id, kind string) provider.Node {
	return provider.Node{
		ID:     id,
		Labels: []string{toLabel(kind), "Entity"},
		Properties: map[string]any{
			objects.FieldKeyID:   id,
			objects.FieldKeyKind: kind,
		},
	}
}

func newWave2GraphStorage(t *testing.T, conn *wave2GraphConn) *GraphObjectStorage {
	t.Helper()
	gs, err := NewGraphObjectStorage(conn, "")
	if err != nil {
		t.Fatalf("NewGraphObjectStorage failed: %v", err)
	}
	return gs
}

func newWave2TraversalContexts(limitedPerm string) (context.Context, *pkgctx.SecurityContext, *pkgctx.SecurityContext) {
	return context.Background(),
		pkgctx.NewSystemSecurityContext(),
		pkgctx.NewSecurityContext("ACC-WAVE2-LIMITED", nil, []string{limitedPerm})
}

func TestGraphTraversalWave2_Exists_AllBranches(t *testing.T) {
	ctx, sysSec, limitedSec := newWave2TraversalContexts("read:backlog_item")

	conn := &wave2GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-77001": wave2Node("GOAL-77001", objects.KindGoal),
			},
		},
		getNodeErr: map[string]error{
			"GOAL-77002": &provider.GraphError{Code: provider.ErrorCodeNodeNotFound, Message: "missing"},
			"GOAL-77003": &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"},
			"GOAL-77004": errors.New("backend failure"),
		},
	}
	gs := newWave2GraphStorage(t, conn)

	if ok, err := gs.Exists(ctx, sysSec, "GOAL-77001"); err != nil || !ok {
		t.Fatalf("Exists(GOAL-77001) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := gs.Exists(ctx, sysSec, "GOAL-77002"); err != nil || ok {
		t.Fatalf("Exists(GraphError not found) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := gs.Exists(ctx, sysSec, "GOAL-77003"); err != nil || ok {
		t.Fatalf("Exists(retryable GraphError) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := gs.Exists(ctx, sysSec, "GOAL-77004"); err == nil || ok {
		t.Fatalf("Exists(non-GraphError) = (%v, %v), want error", ok, err)
	}
	if ok, err := gs.Exists(ctx, sysSec, "GOAL-77005"); err != nil || ok {
		t.Fatalf("Exists(nil node) = (%v, %v), want (false, nil)", ok, err)
	}
	if _, err := gs.Exists(ctx, sysSec, "UNKNOWNPREFIX-999"); err == nil {
		t.Fatal("expected error when kind cannot be inferred from ID")
	}
	if _, err := gs.Exists(ctx, limitedSec, "GOAL-77001"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestGraphTraversalWave2_Count_FiltersTypesAndErrors(t *testing.T) {
	ctx, sysSec, limitedSec := newWave2TraversalContexts("read:backlog_item")

	conn := &wave2GraphConn{}
	gs := newWave2GraphStorage(t, conn)

	if _, err := gs.Count(ctx, limitedSec, ListFilter{Kind: objects.KindGoal}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}

	numericCases := []struct {
		name  string
		value any
		want  int
	}{
		{name: "int64", value: int64(7), want: 7},
		{name: "int", value: 4, want: 4},
		{name: "float64", value: float64(9), want: 9},
	}
	for _, tc := range numericCases {
		conn.queryErr = nil
		conn.queryResult = &provider.QueryResult{Rows: []map[string]any{{"count": tc.value}}}
		filter := ListFilter{
			Kind: objects.KindGoal,
			Filters: map[string]any{
				"status":   "active",
				"priority": map[string]any{"$gte": 1, "$lte": 5},
			},
		}
		got, err := gs.Count(ctx, sysSec, filter)
		if err != nil || got != tc.want {
			t.Fatalf("Count(%s) = (%d, %v), want (%d, nil)", tc.name, got, err, tc.want)
		}
	}

	// Empty rows -> 0, nil.
	conn.queryResult = &provider.QueryResult{Rows: nil}
	if got, err := gs.Count(ctx, sysSec, ListFilter{Kind: objects.KindGoal}); err != nil || got != 0 {
		t.Fatalf("Count(empty rows) = (%d, %v), want (0, nil)", got, err)
	}

	// Missing count column -> error.
	conn.queryResult = &provider.QueryResult{Rows: []map[string]any{{"other": 1}}}
	if _, err := gs.Count(ctx, sysSec, ListFilter{Kind: objects.KindGoal}); err == nil {
		t.Fatal("expected error when count field is missing")
	}

	// Unexpected count type -> error.
	conn.queryResult = &provider.QueryResult{Rows: []map[string]any{{"count": "bad"}}}
	if _, err := gs.Count(ctx, sysSec, ListFilter{Kind: objects.KindGoal}); err == nil {
		t.Fatal("expected error for non-numeric count value")
	}

	// Retryable ExecuteQuery error -> wrapped error.
	conn.queryErr = &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "query timeout"}
	if _, err := gs.Count(ctx, sysSec, ListFilter{Kind: objects.KindGoal}); err == nil {
		t.Fatal("expected error when ExecuteQuery fails")
	}
}

func TestGraphTraversalWave2_GetRelated_PermissionsAndErrors(t *testing.T) {
	ctx := context.Background()
	limitedSec := pkgctx.NewSecurityContext("ACC-WAVE2-LIMITED", nil, []string{"read:goal"})

	start := wave2Node("GOAL-77101", objects.KindGoal)
	allowed := wave2Node("GOAL-77102", objects.KindGoal)
	denied := wave2Node("MAT-77103", "maturation_report")
	noKind := provider.Node{ID: "GOAL-77104", Properties: map[string]any{objects.FieldKeyID: "GOAL-77104"}}

	var lastTraversal provider.TraversalQuery
	conn := &wave2GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-77101": start,
				"GOAL-77102": allowed,
				"MAT-77103":  denied,
				"GOAL-77104": noKind,
			},
		},
		traversalHandler: func(q provider.TraversalQuery) (*provider.QueryResult, error) {
			lastTraversal = q
			return &provider.QueryResult{Nodes: []*provider.Node{&allowed, &denied, nil}}, nil
		},
	}
	gs := newWave2GraphStorage(t, conn)

	related, err := gs.GetRelated(ctx, limitedSec, "GOAL-77101", "goal_ref", 2)
	if err != nil {
		t.Fatalf("GetRelated failed: %v", err)
	}
	if lastTraversal.Relationship != "GOAL_REF" || lastTraversal.MaxDepth != 2 {
		t.Fatalf("unexpected traversal query: %+v", lastTraversal)
	}
	if len(related) != 1 || objects.GetString(related[0], objects.FieldKeyID) != "GOAL-77102" {
		t.Fatalf("expected only permitted GOAL-77102, got %v", related)
	}

	// Start node missing kind field -> error.
	if _, err := gs.GetRelated(ctx, limitedSec, "GOAL-77104", "", 1); err == nil {
		t.Fatal("expected error when start object has no kind field")
	}
	// Start node read fails -> error.
	if _, err := gs.GetRelated(ctx, limitedSec, "GOAL-77999", "", 1); err == nil {
		t.Fatal("expected error when start object does not exist")
	}
	// Traversal returns retryable error -> error.
	conn.traversalHandler = func(_ provider.TraversalQuery) (*provider.QueryResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeConnectionFailed, Message: "lost conn"}
	}
	if _, err := gs.GetRelated(ctx, limitedSec, "GOAL-77101", "", 1); err == nil {
		t.Fatal("expected error when ExecuteTraversal fails")
	}
}

func TestGraphTraversalWave2_GetPath_MultiHopCycleAndReadFailure(t *testing.T) {
	ctx := context.Background()
	sysSec := pkgctx.NewSystemSecurityContext()

	nodeA := wave2Node("GOAL-77201", objects.KindGoal)
	nodeB := wave2Node("GOAL-77202", objects.KindGoal)
	nodeC := wave2Node("GOAL-77203", objects.KindGoal)
	blankIDNode := provider.Node{ID: "BLANK-NODE", Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal}}

	// Cycle A <-> B, plus B -> C, plus blank-ID neighbor.
	adjacency := map[string][]*provider.Node{
		"GOAL-77201": {&nodeB, &blankIDNode},
		"GOAL-77202": {&nodeA, &nodeC},
		"GOAL-77203": {&nodeA},
	}
	conn := &wave2GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-77201": nodeA,
				"GOAL-77202": nodeB,
				"GOAL-77203": nodeC,
			},
		},
		traversalHandler: func(q provider.TraversalQuery) (*provider.QueryResult, error) {
			return &provider.QueryResult{Nodes: adjacency[q.StartNodeID]}, nil
		},
	}
	gs := newWave2GraphStorage(t, conn)

	// Happy multi-hop path A -> B -> C.
	path, err := gs.GetPath(ctx, sysSec, "GOAL-77201", "GOAL-77203")
	if err != nil {
		t.Fatalf("GetPath(A->C) failed: %v", err)
	}
	if len(path) != 3 || objects.GetString(path[0], objects.FieldKeyID) != "GOAL-77201" || objects.GetString(path[2], objects.FieldKeyID) != "GOAL-77203" {
		t.Fatalf("unexpected path A->C: %v", path)
	}

	// Negative boundary: cyclical graph with unreachable target must terminate cleanly with empty path.
	noPath, err := gs.GetPath(ctx, sysSec, "GOAL-77201", "GOAL-77999")
	if err != nil {
		t.Fatalf("GetPath(cycle unreachable) returned error: %v", err)
	}
	if len(noPath) != 0 {
		t.Fatalf("expected empty path on unreachable cycle target, got %d nodes", len(noPath))
	}

	// Negative boundary: target found in traversal, but Read fails when hydrating path.
	delete(conn.nodes, "GOAL-77203")
	if _, err := gs.GetPath(ctx, sysSec, "GOAL-77201", "GOAL-77203"); err == nil {
		t.Fatal("expected error when hydrating path node fails Read")
	}
}

func TestGraphTraversalWave2_GetNeighbors_BulkAndEdgeFallback(t *testing.T) {
	ctx := context.Background()
	limitedSec := pkgctx.NewSecurityContext("ACC-WAVE2-LIMITED", nil, []string{"read:goal"})

	center := wave2Node("GOAL-77300", objects.KindGoal)
	outNode := wave2Node("GOAL-77301", objects.KindGoal)
	inNode := wave2Node("GOAL-77302", objects.KindGoal)
	deniedNode := wave2Node("MAT-77303", "maturation_report")

	conn := &wave2GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-77300": center,
				"GOAL-77301": outNode,
				"GOAL-77302": inNode,
				"MAT-77303":  deniedNode,
			},
		},
		outgoingEdges: map[string][]*provider.Edge{
			"GOAL-77300": {
				{FromID: "GOAL-77300", ToID: "GOAL-77301"},
				{FromID: "GOAL-77300", ToID: "GOAL-77301"},
				{FromID: "GOAL-77300", ToID: "GOAL-77300"},
				{FromID: "GOAL-77300", ToID: "MAT-77303"},
				{FromID: "GOAL-77300", ToID: "GOAL-77399"},
			},
		},
		incomingEdges: map[string][]*provider.Edge{
			"GOAL-77300": {
				{FromID: "GOAL-77302", ToID: "GOAL-77300"},
				{FromID: "GOAL-77300", ToID: "GOAL-77300"},
			},
		},
		getNodeErr: map[string]error{
			"GOAL-77399": &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "node timeout"},
		},
	}
	gs := newWave2GraphStorage(t, conn)

	// 1. Bulk traversal with self, nil, duplicate, and denied nodes filtered out.
	conn.traversalHandler = func(_ provider.TraversalQuery) (*provider.QueryResult, error) {
		return &provider.QueryResult{Nodes: []*provider.Node{nil, &center, &outNode, &outNode, &deniedNode}}, nil
	}
	bulkRes, err := gs.GetNeighbors(ctx, limitedSec, "GOAL-77300", "both")
	if err != nil || len(bulkRes) != 1 || objects.GetString(bulkRes[0], objects.FieldKeyID) != "GOAL-77301" {
		t.Fatalf("bulk GetNeighbors(both) = (%v, %v), want [GOAL-77301]", bulkRes, err)
	}
	// Also cover incoming switch arm on bulk traversal.
	if _, err := gs.GetNeighbors(ctx, limitedSec, "GOAL-77300", "incoming"); err != nil {
		t.Fatalf("bulk GetNeighbors(incoming) failed: %v", err)
	}

	// 2. Fallback to ListEdges when ExecuteTraversal returns empty.
	conn.traversalHandler = nil
	fallbackBoth, err := gs.GetNeighbors(ctx, limitedSec, "GOAL-77300", "both")
	if err != nil || len(fallbackBoth) != 2 {
		t.Fatalf("fallback GetNeighbors(both) = (%v, %v), want 2 permitted neighbors", fallbackBoth, err)
	}

	// 3. Retryable ListEdges errors in fallback path are tolerated cleanly.
	conn.listEdgesErr = map[string]error{
		"out:GOAL-77300": &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "out err"},
		"in:GOAL-77300":  &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "in err"},
	}
	errFallback, err := gs.GetNeighbors(ctx, limitedSec, "GOAL-77300", "both")
	if err != nil || len(errFallback) != 0 {
		t.Fatalf("fallback with retryable ListEdges errors = (%v, %v), want empty slice", errFallback, err)
	}

	// 4. Start object missing -> error.
	if _, err := gs.GetNeighbors(ctx, limitedSec, "GOAL-77998", "outgoing"); err == nil {
		t.Fatal("expected error when start node does not exist")
	}
}
