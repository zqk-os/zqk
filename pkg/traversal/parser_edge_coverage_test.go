package traversal

import (
	"testing"
)

func TestParser_PredicatesProjectionsAndErrorEdges(t *testing.T) {
	validQueries := []string{
		`MATCH (a:goal) WHERE NOT a.status = "closed" RETURN a.id`,
		`MATCH (a:goal) WHERE (a.priority >= 1 AND a.priority <= 5) OR a.rank < 2 OR a.rank > 10 RETURN a.id`,
		`MATCH (a:goal) WHERE a.status != "draft" AND a.title CONTAINS "kernel" AND a.tag IN ["p0", "p1"] RETURN a.id`,
		`MATCH (a:goal) WHERE EXISTS ((a)-[:DEPENDS_ON]->(b:requirement)) RETURN a.id`,
		`MATCH (a:goal) RETURN COUNT(*) AS total, COLLECT(a.id) AS ids, MIN(a.priority), MAX(a) AS top`,
		`MATCH (a:goal)<-[]-(b) RETURN a`,
	}

	for _, q := range validQueries {
		if _, err := ParseZPARQL(q); err != nil {
			t.Fatalf("ParseZPARQL(%q) unexpected error: %v", q, err)
		}
	}

	invalidQueries := []string{
		`MATCH (a:goal) WHERE NOT RETURN a`,
		`MATCH (a:goal) WHERE (a.status = "open" RETURN a`,
		`MATCH (a:goal) WHERE (RETURN a`,
		`MATCH (a:goal) WHERE EXISTS (a) RETURN a`,
		`MATCH (a:goal) WHERE EXISTS a RETURN a`,
		`MATCH (a:goal) WHERE EXISTS ((a)-[:REL]->(b) RETURN a`,
		`MATCH (a:goal) WHERE a.status ~ "open" RETURN a`,
		`MATCH (a:goal) WHERE a.status = RETURN a`,
		`MATCH (a:goal) WHERE a = "x" RETURN a`,
		`MATCH (a:goal) WHERE a. = "x" RETURN a`,
		`MATCH (a:goal) WHERE 123 = "x" RETURN a`,
		`MATCH (a:goal) RETURN COUNT *`,
		`MATCH (a:goal) RETURN COUNT(a.id`,
		`MATCH (a:goal) RETURN COUNT(a.)`,
		`MATCH (a:goal) RETURN a.`,
		`MATCH (a:goal) RETURN 1.2.3`,
		`MATCH (a:goal) RETURN ["a"]`,
		`MATCH (a:goal) RETURN a AS`,
		`MATCH (a:goal RETURN a`,
		`MATCH (a:goal)-[r:REL->(b) RETURN a`,
	}

	for _, q := range invalidQueries {
		if _, err := ParseZPARQL(q); err == nil {
			t.Fatalf("ParseZPARQL(%q) expected syntax error, got nil", q)
		}
	}
}
