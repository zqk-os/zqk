package providers

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/hivemind"
	"github.com/zqk-os/zqk/pkg/objects"
)

type safetyMockGraphConn struct {
	provider.GraphConnection
	lastQuery  provider.Query
	vecRes     *provider.QueryResult
	queryRes   *provider.QueryResult
	travRes    *provider.QueryResult
	returnNils bool
}

func (m *safetyMockGraphConn) ExecuteVectorQuery(_ context.Context, _ provider.VectorQuery) (*provider.QueryResult, error) {
	if m.returnNils {
		return nil, nil
	}
	return m.vecRes, nil
}

func (m *safetyMockGraphConn) ExecuteQuery(_ context.Context, q provider.Query) (*provider.QueryResult, error) {
	m.lastQuery = q
	if m.returnNils {
		return nil, nil
	}
	return m.queryRes, nil
}

func (m *safetyMockGraphConn) ExecuteTraversal(_ context.Context, _ provider.TraversalQuery) (*provider.QueryResult, error) {
	if m.returnNils {
		return nil, nil
	}
	return m.travRes, nil
}

func TestMemGraphMemoryStore_NilReceiverAndNilConnGuards(t *testing.T) {
	ctx := context.Background()
	stores := []*MemGraphMemoryStore{
		nil,
		NewMemGraphMemoryStore(nil),
	}
	for _, s := range stores {
		if _, err := s.RetrieveSemantically(ctx, "q", 5); err == nil {
			t.Fatal("expected error from RetrieveSemantically on nil store/conn")
		}
		if _, err := s.FindObjectsMissingVectors(ctx, 10); err == nil {
			t.Fatal("expected error from FindObjectsMissingVectors on nil store/conn")
		}
		if err := s.LinkVectorID(ctx, "id", "vec"); err == nil {
			t.Fatal("expected error from LinkVectorID on nil store/conn")
		}
		if _, err := s.RetrieveGraphContext(ctx, "id", 1); err == nil {
			t.Fatal("expected error from RetrieveGraphContext on nil store/conn")
		}
		if _, err := s.QueryHybrid(ctx, "q", 5, hivemind.HybridConstraints{}); err == nil {
			t.Fatal("expected error from QueryHybrid on nil store/conn")
		}
		if err := s.Upsert(ctx, "id", []float32{1}); err == nil {
			t.Fatal("expected error from Upsert on nil store/conn")
		}
	}
}

func TestMemGraphMemoryStore_NilResultsFloat64ScoreAndBatchSizeClamp(t *testing.T) {
	ctx := context.Background()

	// Nil results from driver must not panic
	nilConn := &safetyMockGraphConn{returnNils: true}
	store := NewMemGraphMemoryStore(nilConn)

	if res, err := store.RetrieveSemantically(ctx, "q", 5); err != nil || res != nil {
		t.Fatalf("expected (nil, nil) on nil vector result, got (%v, %v)", res, err)
	}
	if ids, err := store.FindObjectsMissingVectors(ctx, -5); err != nil || ids != nil {
		t.Fatalf("expected (nil, nil) on nil query result, got (%v, %v)", ids, err)
	}
	if !strings.Contains(nilConn.lastQuery.Query, "LIMIT 100") {
		t.Fatalf("expected negative batchSize to clamp to default 100, got query: %s", nilConn.lastQuery.Query)
	}
	sg, err := store.RetrieveGraphContext(ctx, "id", 2)
	if err != nil || sg == nil || sg.Nodes == nil || sg.Edges == nil {
		t.Fatalf("expected empty initialized GraphSubgraph on nil traversal result, got (%+v, %v)", sg, err)
	}

	// float64 score conversion in RetrieveSemantically
	f64Conn := &safetyMockGraphConn{
		vecRes: &provider.QueryResult{
			Rows: []map[string]any{
				{objects.FieldKeyID: "OBJ-1", objects.FieldKeyScore: float64(0.875)},
			},
		},
	}
	f64Store := NewMemGraphMemoryStore(f64Conn)
	res, err := f64Store.RetrieveSemantically(ctx, "q", 1)
	if err != nil || len(res) != 1 || res[0].Score != float32(0.875) {
		t.Fatalf("expected float64 score 0.875 preserved, got (%+v, %v)", res, err)
	}
}

func TestMemGraphMemoryStore_QueryHybridDeterministicTieBreak(t *testing.T) {
	ctx := context.Background()
	conn := &safetyMockGraphConn{
		vecRes: &provider.QueryResult{
			Rows: []map[string]any{
				{"chunk_id": "c3", "parent_id": "P-CHARLIE", objects.FieldKeyScore: float64(0.9)},
				{"chunk_id": "c1", "parent_id": "P-ALPHA", objects.FieldKeyScore: float64(0.9)},
				{"chunk_id": "c2", "parent_id": "P-BRAVO", objects.FieldKeyScore: float64(0.9)},
			},
		},
	}
	store := NewMemGraphMemoryStore(conn)
	for i := 0; i < 20; i++ {
		res, err := store.QueryHybrid(ctx, "q", 10, hivemind.HybridConstraints{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 3 || res[0].ID != "P-ALPHA" || res[1].ID != "P-BRAVO" || res[2].ID != "P-CHARLIE" {
			t.Fatalf("expected deterministic ID tie-break order [P-ALPHA, P-BRAVO, P-CHARLIE], got %+v", res)
		}
	}
}
