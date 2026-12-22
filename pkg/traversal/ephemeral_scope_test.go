package traversal

import (
	"context"
	"testing"
)

func scopeTestIndex() *GraphIndex {
	idx := NewGraphIndex()
	idx.AddNode("GOAL-1", "goal", map[string]any{"status": "active"})
	idx.AddNode("SCH-1", "scheduler_job", map[string]any{"status": "active"})
	idx.AddNode("AGI-1", "agent_instruction", map[string]any{"status": "proposed"})
	idx.AddNode("AUD-1", "audit_event", map[string]any{"status": "completed"})
	idx.AddNode("CJE-1", "change_journal_entry", map[string]any{})
	idx.AddNode("SHM-1", "scheduler_health_metric", map[string]any{"status": "active"})
	idx.AddNode("BM-1", "base_metric", map[string]any{"status": "implemented"})
	idx.AddNode("ZQK-1", "zqk_session", map[string]any{"status": "active"})
	idx.AddNode("MCP-1", "mcp_session", map[string]any{"status": "active"})
	return idx
}

func queryIDs(t *testing.T, query string) map[string]bool {
	t.Helper()
	ast, err := ParseZPARQL(query)
	if err != nil {
		t.Fatalf("parse %q: %v", query, err)
	}
	result, err := NewQueryExecutor(scopeTestIndex()).Execute(context.Background(), ast)
	if err != nil {
		t.Fatalf("execute %q: %v", query, err)
	}
	ids := make(map[string]bool)
	for _, row := range result.Rows {
		if id, ok := row["n.id"].(string); ok {
			ids[id] = true
		}
	}
	return ids
}

func TestDefaultMatchExcludesEphemeralKinds(t *testing.T) {
	ids := queryIDs(t, "MATCH (n) RETURN n.id, n.kind, n.status")
	for _, id := range []string{"GOAL-1", "SCH-1", "AGI-1"} {
		if !ids[id] {
			t.Errorf("default MATCH omitted %s", id)
		}
	}
	for _, id := range []string{"AUD-1", "CJE-1", "SHM-1", "BM-1", "ZQK-1", "MCP-1"} {
		if ids[id] {
			t.Errorf("default MATCH included ephemeral object %s", id)
		}
	}
	if len(ids) != 3 {
		t.Errorf("default MATCH returned %d rows, want 3: %v", len(ids), ids)
	}
}

func TestLabeledMatchReturnsEphemeralKinds(t *testing.T) {
	cases := map[string]string{
		"MATCH (n:audit_event) RETURN n.id":             "AUD-1",
		"MATCH (n:change_journal_entry) RETURN n.id":    "CJE-1",
		"MATCH (n:scheduler_health_metric) RETURN n.id": "SHM-1",
		"MATCH (n:base_metric) RETURN n.id":             "BM-1",
		"MATCH (n:zqk_session) RETURN n.id":             "ZQK-1",
		"MATCH (n:mcp_session) RETURN n.id":             "MCP-1",
		"MATCH (n:scheduler_job) RETURN n.id":           "SCH-1",
		"MATCH (n:agent_instruction) RETURN n.id":       "AGI-1",
	}
	for query, want := range cases {
		ids := queryIDs(t, query)
		if !ids[want] || len(ids) != 1 {
			t.Errorf("%s returned %v, want only %s", query, ids, want)
		}
	}
}

func TestWhereKindAndIDKeepEphemeralAccess(t *testing.T) {
	byKind := queryIDs(t, "MATCH (n) WHERE n.kind = 'audit_event' RETURN n.id")
	if !byKind["AUD-1"] || len(byKind) != 1 {
		t.Errorf("WHERE n.kind = 'audit_event' returned %v", byKind)
	}
	byID := queryIDs(t, "MATCH (n) WHERE n.id = 'CJE-1' RETURN n.id")
	if !byID["CJE-1"] || len(byID) != 1 {
		t.Errorf("WHERE n.id = 'CJE-1' returned %v", byID)
	}
}
