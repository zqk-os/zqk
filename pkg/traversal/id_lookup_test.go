package traversal

import "testing"

func TestSingleIDLookupAcceptsOneIDConstraint(t *testing.T) {
	cases := map[string]IDLookup{
		"MATCH (n:backlog_item) WHERE n.id = 'BLI-1' RETURN n.id;":                       {ID: "BLI-1", Kind: "backlog_item"},
		"MATCH (n) WHERE n.id = 'BLI-1' RETURN n.id, n.title;":                           {ID: "BLI-1", Kind: ""},
		"MATCH (n:backlog_item {id: 'BLI-2'}) RETURN n;":                                 {ID: "BLI-2", Kind: "backlog_item"},
		"MATCH (n:backlog_item) WHERE n.id = 'BLI-3' AND n.status = 'planned' RETURN n;": {ID: "BLI-3", Kind: "backlog_item"},
	}
	for query, want := range cases {
		ast, err := ParseZPARQL(query)
		if err != nil {
			t.Fatalf("parse %q: %v", query, err)
		}
		got, ok := SingleIDLookup(ast)
		if !ok || got != want {
			t.Errorf("SingleIDLookup(%q) = %+v, %v; want %+v, true", query, got, ok, want)
		}
	}
}

func TestSingleIDLookupRejectsQueriesThatNeedOtherObjects(t *testing.T) {
	queries := []string{
		"MATCH (n:backlog_item)-[r]->(m) WHERE n.id = 'BLI-1' RETURN n.id, m.id;",
		"MATCH (n:backlog_item) WHERE n.id = 'BLI-1' OR n.status = 'planned' RETURN n.id;",
		"MATCH (n:backlog_item) WHERE NOT n.id = 'BLI-1' RETURN n.id;",
		"MATCH (n:backlog_item) WHERE n.id IN ['BLI-1', 'BLI-2'] RETURN n.id;",
		"MATCH (n:backlog_item) WHERE n.status = 'planned' RETURN n.id;",
		"MATCH (n:backlog_item) RETURN n.id;",
		"MATCH (a:backlog_item), (b:requirement) WHERE a.id = 'BLI-1' RETURN a.id;",
	}
	for _, query := range queries {
		ast, err := ParseZPARQL(query)
		if err != nil {
			t.Fatalf("parse %q: %v", query, err)
		}
		if got, ok := SingleIDLookup(ast); ok {
			t.Errorf("SingleIDLookup(%q) = %+v, true; want false", query, got)
		}
	}
}
