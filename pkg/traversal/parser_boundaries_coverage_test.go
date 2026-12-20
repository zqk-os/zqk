package traversal

import (
	"strings"
	"testing"
)

func parseZPARQLForTest(query string) (*QueryAST, error) {
	p, err := NewParser(query)
	if err != nil {
		return nil, err
	}
	return p.Parse()
}

func TestParseQuery_PredicateAndLiteralOperatorsCoverage(t *testing.T) {
	t.Parallel()

	validQueries := []struct {
		name  string
		query string
	}{
		{
			name:  "all comparison operators and literals",
			query: `MATCH (n:Goal) WHERE n.a != "x" AND n.b < 10 AND n.c <= 3.14 AND n.d > 1 AND n.e >= 2 AND n.f CONTAINS "sub" AND n.g IN ["a", "b"] AND n.h = true AND n.i = null AND n.j IN [] RETURN n.a`,
		},
		{
			name:  "NOT and parenthesized boolean expr",
			query: `MATCH (n:Goal) WHERE NOT (n.status = "archived" OR n.status = "closed") RETURN n`,
		},
		{
			name:  "EXISTS subquery predicate",
			query: `MATCH (n:Goal) WHERE EXISTS((n)-[:DEPENDS_ON]->(m:Goal)) RETURN n.id AS goal_id`,
		},
		{
			name:  "aggregate projections COUNT STAR, COLLECT prop, MIN, MAX with alias",
			query: `MATCH (n:Goal) RETURN COUNT(*) AS total, COLLECT(n.id) AS ids, MIN(n.score) AS lo, MAX(n) AS hi ORDER BY n.id DESC`,
		},
	}

	for _, tc := range validQueries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ast, err := parseZPARQLForTest(tc.query)
			if err != nil {
				t.Fatalf("ParseQuery(%s) unexpected error: %v", tc.name, err)
			}
			if ast == nil {
				t.Fatalf("ParseQuery(%s) returned nil AST", tc.name)
			}
		})
	}
}

func TestParseQuery_NegativeSyntaxBoundaries(t *testing.T) {
	t.Parallel()

	invalidQueries := []struct {
		name  string
		query string
	}{
		{"NOT invalid inner", `MATCH (n:Goal) WHERE NOT 123 RETURN n`},
		{"unclosed paren", `MATCH (n:Goal) WHERE (n.a = 1 RETURN n`},
		{"invalid expr inside paren", `MATCH (n:Goal) WHERE (123) RETURN n`},
		{"EXISTS missing lparen", `MATCH (n:Goal) WHERE EXISTS n RETURN n`},
		{"EXISTS invalid pattern", `MATCH (n:Goal) WHERE EXISTS(123) RETURN n`},
		{"EXISTS missing rparen", `MATCH (n:Goal) WHERE EXISTS((n)-[:REL]->(m) RETURN n`},
		{"missing dot in property ref", `MATCH (n:Goal) WHERE n = 1 RETURN n`},
		{"missing field after dot", `MATCH (n:Goal) WHERE n. = 1 RETURN n`},
		{"invalid comparison operator", `MATCH (n:Goal) WHERE n.a MATCH 1 RETURN n`},
		{"invalid literal value", `MATCH (n:Goal) WHERE n.a = MATCH RETURN n`},
		{"list literal bad item", `MATCH (n:Goal) WHERE n.a IN [MATCH] RETURN n`},
		{"list literal missing comma or rbracket", `MATCH (n:Goal) WHERE n.a IN ["a" "b"] RETURN n`},
		{"aggregate missing lparen", `MATCH (n:Goal) RETURN COUNT *`},
		{"aggregate missing rparen", `MATCH (n:Goal) RETURN COUNT(*`},
		{"aggregate bad property ref", `MATCH (n:Goal) RETURN COLLECT(n.)`},
		{"invalid projection token", `MATCH (n:Goal) RETURN 1.2.3`},
		{"list literal projection", `MATCH (n:Goal) RETURN ["a"]`},
		{"missing alias after AS", `MATCH (n:Goal) RETURN n.id AS 123`},
	}

	for _, tc := range invalidQueries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseZPARQLForTest(tc.query)
			if err == nil {
				t.Fatalf("ParseQuery(%s) expected syntax error, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), ErrCodeZPARQLSyntaxError) {
				t.Fatalf("ParseQuery(%s) error = %q, want %s", tc.name, err.Error(), ErrCodeZPARQLSyntaxError)
			}
		})
	}
}
