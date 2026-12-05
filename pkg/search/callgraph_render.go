package search

import (
	"fmt"
	"sort"
	"strings"
)

// GraphFormat specifies the diagram serialization format for call-graph rendering.
type GraphFormat string

const (
	// GraphFormatMermaid renders a Mermaid flowchart diagram (flowchart LR).
	GraphFormatMermaid GraphFormat = "mermaid"
	// GraphFormatDOT renders a Graphviz DOT directed graph (digraph CallGraph).
	GraphFormatDOT GraphFormat = "dot"
)

// CallGraphEdge represents a directed call relationship (From -> To) with optional
// source location and language metadata.
type CallGraphEdge struct {
	From     string `json:"from" yaml:"from"`
	To       string `json:"to" yaml:"to"`
	File     string `json:"file,omitempty" yaml:"file,omitempty"`
	Line     int    `json:"line,omitempty" yaml:"line,omitempty"`
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
}

// EdgesFromCallers converts a 1-hop CallerResult into directed call-graph edges
// pointing from each caller to the queried target symbol (caller -> target).
func EdgesFromCallers(res *CallerResult) []CallGraphEdge {
	if res == nil {
		return nil
	}
	target := strings.TrimSpace(res.Symbol)
	if target == "" || len(res.Callers) == 0 {
		return nil
	}

	edges := make([]CallGraphEdge, 0, len(res.Callers))
	for _, c := range res.Callers {
		caller := strings.TrimSpace(c.CallerName)
		if caller == "" {
			continue
		}
		line := c.CallLine
		if line == 0 {
			line = c.CallerLine
		}
		edges = append(edges, CallGraphEdge{
			From:     caller,
			To:       target,
			File:     c.File,
			Line:     line,
			Language: c.Language,
		})
	}
	return edges
}

// EdgesFromCallees converts a 1-hop CalleeResult into directed call-graph edges
// pointing from the queried source symbol to each outgoing callee (source -> callee).
func EdgesFromCallees(res *CalleeResult) []CallGraphEdge {
	if res == nil {
		return nil
	}
	source := strings.TrimSpace(res.Symbol)
	if source == "" || len(res.Callees) == 0 {
		return nil
	}

	edges := make([]CallGraphEdge, 0, len(res.Callees))
	for _, c := range res.Callees {
		callee := strings.TrimSpace(c.CalleeName)
		if callee == "" {
			continue
		}
		edges = append(edges, CallGraphEdge{
			From:     source,
			To:       callee,
			File:     c.File,
			Line:     c.Line,
			Language: c.Language,
		})
	}
	return edges
}

type normalizedGraphEdge struct {
	from string
	to   string
}

// RenderCallGraph renders rootSymbol and edges into a deterministic Mermaid flowchart
// or Graphviz DOT directed graph. Empty rootSymbol or unsupported formats fail closed.
func RenderCallGraph(rootSymbol string, edges []CallGraphEdge, format GraphFormat) (string, error) {
	root := strings.TrimSpace(rootSymbol)
	if root == "" {
		return "", fmt.Errorf("root symbol is required for call-graph rendering")
	}

	normFormat := GraphFormat(strings.ToLower(strings.TrimSpace(string(format))))
	switch normFormat {
	case GraphFormatMermaid, GraphFormatDOT:
	default:
		return "", fmt.Errorf("unsupported call-graph format %q (expected %q or %q)", format, GraphFormatMermaid, GraphFormatDOT)
	}

	nodeSet := map[string]struct{}{
		root: {},
	}
	edgeSeen := make(map[normalizedGraphEdge]struct{}, len(edges))
	dedupEdges := make([]normalizedGraphEdge, 0, len(edges))

	for _, e := range edges {
		from := strings.TrimSpace(e.From)
		to := strings.TrimSpace(e.To)
		if from == "" || to == "" {
			continue
		}
		nodeSet[from] = struct{}{}
		nodeSet[to] = struct{}{}

		key := normalizedGraphEdge{from: from, to: to}
		if _, exists := edgeSeen[key]; exists {
			continue
		}
		edgeSeen[key] = struct{}{}
		dedupEdges = append(dedupEdges, key)
	}

	// Assign stable, deterministic node IDs: root is always n0, followed by
	// remaining unique symbols in lexicographical order.
	otherNodes := make([]string, 0, len(nodeSet)-1)
	for sym := range nodeSet {
		if sym == root {
			continue
		}
		otherNodes = append(otherNodes, sym)
	}
	sort.Strings(otherNodes)

	orderedNodes := make([]string, 0, len(nodeSet))
	orderedNodes = append(orderedNodes, root)
	orderedNodes = append(orderedNodes, otherNodes...)

	nodeIDs := make(map[string]string, len(orderedNodes))
	for i, sym := range orderedNodes {
		nodeIDs[sym] = fmt.Sprintf("n%d", i)
	}

	sort.Slice(dedupEdges, func(i, j int) bool {
		if dedupEdges[i].from != dedupEdges[j].from {
			return dedupEdges[i].from < dedupEdges[j].from
		}
		return dedupEdges[i].to < dedupEdges[j].to
	})

	switch normFormat {
	case GraphFormatMermaid:
		return renderMermaidCallGraph(orderedNodes, nodeIDs, dedupEdges), nil
	case GraphFormatDOT:
		return renderDOTCallGraph(orderedNodes, nodeIDs, dedupEdges), nil
	default:
		return "", fmt.Errorf("unsupported call-graph format %q", format)
	}
}

func renderMermaidCallGraph(orderedNodes []string, nodeIDs map[string]string, edges []normalizedGraphEdge) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	for _, sym := range orderedNodes {
		id := nodeIDs[sym]
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", id, escapeMermaidLabel(sym))
	}
	for _, e := range edges {
		fmt.Fprintf(&b, "  %s --> %s\n", nodeIDs[e.from], nodeIDs[e.to])
	}
	return b.String()
}

func renderDOTCallGraph(orderedNodes []string, nodeIDs map[string]string, edges []normalizedGraphEdge) string {
	var b strings.Builder
	b.WriteString("digraph CallGraph {\n")
	b.WriteString("  rankdir=LR;\n")
	for _, sym := range orderedNodes {
		id := nodeIDs[sym]
		fmt.Fprintf(&b, "  %s [label=\"%s\"];\n", id, escapeDOTLabel(sym))
	}
	for _, e := range edges {
		fmt.Fprintf(&b, "  %s -> %s;\n", nodeIDs[e.from], nodeIDs[e.to])
	}
	b.WriteString("}\n")
	return b.String()
}

var mermaidLabelReplacer = strings.NewReplacer(
	"&", "&amp;",
	"\"", "&quot;",
	"<", "&lt;",
	">", "&gt;",
	"\r\n", " ",
	"\n", " ",
	"\r", " ",
)

func escapeMermaidLabel(s string) string {
	return mermaidLabelReplacer.Replace(s)
}

var dotLabelReplacer = strings.NewReplacer(
	"\\", "\\\\",
	"\"", "\\\"",
	"\r\n", " ",
	"\n", " ",
	"\r", " ",
)

func escapeDOTLabel(s string) string {
	return dotLabelReplacer.Replace(s)
}
