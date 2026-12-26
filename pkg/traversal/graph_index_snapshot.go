package traversal

import "sort"

// GraphIndexNode is one node captured from a GraphIndex.
type GraphIndexNode struct {
	ID     string
	Kind   string
	Fields map[string]any
}

// GraphIndexEdge is one directed relationship captured from a GraphIndex.
type GraphIndexEdge struct {
	Source   string
	Relation string
	Target   string
}

// GraphIndexSnapshot is a serializable copy of a GraphIndex.
type GraphIndexSnapshot struct {
	Nodes     []GraphIndexNode
	Edges     []GraphIndexEdge
	KindIndex map[string][]string
}

// Snapshot copies the nodes, kind index, and edges of the index.
func (g *GraphIndex) Snapshot() GraphIndexSnapshot {
	snap := GraphIndexSnapshot{}
	if g == nil {
		return snap
	}
	g.mu.RLock()
	defer g.mu.RUnlock()

	snap.KindIndex = make(map[string][]string, len(g.kindIndex))
	for kind, ids := range g.kindIndex {
		snap.KindIndex[kind] = append([]string(nil), ids...)
	}
	ids := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		node := g.nodes[id]
		kind, _ := node["kind"].(string)
		snap.Nodes = append(snap.Nodes, GraphIndexNode{ID: id, Kind: kind, Fields: cloneNodeFields(node)})
	}

	sources := make([]string, 0, len(g.forwardEdges))
	for source := range g.forwardEdges {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		rels := make([]string, 0, len(g.forwardEdges[source]))
		for rel := range g.forwardEdges[source] {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		for _, rel := range rels {
			for _, target := range g.forwardEdges[source][rel] {
				snap.Edges = append(snap.Edges, GraphIndexEdge{Source: source, Relation: rel, Target: target})
			}
		}
	}
	return snap
}

// RestoreGraphIndex rebuilds a GraphIndex from a snapshot.
func RestoreGraphIndex(snap GraphIndexSnapshot) *GraphIndex {
	idx := NewGraphIndex()
	for _, node := range snap.Nodes {
		if node.ID == "" {
			continue
		}
		data := cloneNodeFields(node.Fields)
		data["id"] = node.ID
		data["kind"] = node.Kind
		idx.nodes[node.ID] = data
	}
	if snap.KindIndex != nil {
		for kind, ids := range snap.KindIndex {
			idx.kindIndex[kind] = append([]string(nil), ids...)
		}
	} else {
		for _, node := range snap.Nodes {
			if node.ID != "" {
				idx.kindIndex[node.Kind] = append(idx.kindIndex[node.Kind], node.ID)
			}
		}
	}
	for _, edge := range snap.Edges {
		idx.AddEdge(edge.Source, edge.Relation, edge.Target)
	}
	return idx
}

// CopyKinds returns a new index containing the nodes listed under the requested
// kinds and the edges that start at those nodes. An empty kind list copies the
// whole index.
func (g *GraphIndex) CopyKinds(kinds []string) *GraphIndex {
	if g == nil {
		return NewGraphIndex()
	}
	snap := g.Snapshot()
	if len(kinds) == 0 {
		return RestoreGraphIndex(snap)
	}
	allowed := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		allowed[kind] = struct{}{}
	}
	included := make(map[string]struct{}, len(snap.Nodes))
	filteredKinds := make(map[string][]string)
	for kind, ids := range snap.KindIndex {
		if _, ok := allowed[kind]; !ok {
			continue
		}
		filteredKinds[kind] = append([]string(nil), ids...)
		for _, id := range ids {
			included[id] = struct{}{}
		}
	}
	nodes := make([]GraphIndexNode, 0, len(included))
	for _, node := range snap.Nodes {
		if _, ok := included[node.ID]; ok {
			nodes = append(nodes, node)
		}
	}
	edges := make([]GraphIndexEdge, 0, len(snap.Edges))
	for _, edge := range snap.Edges {
		if _, ok := included[edge.Source]; ok {
			edges = append(edges, edge)
		}
	}
	return RestoreGraphIndex(GraphIndexSnapshot{Nodes: nodes, Edges: edges, KindIndex: filteredKinds})
}

// ReplaceNode replaces a node and the edges that start at it. Edges that point
// at the node from other nodes stay in place, because they belong to those
// source nodes.
func (g *GraphIndex) ReplaceNode(id, kind string, fields map[string]any) {
	if !g.beginNodeRemoval(id) {
		return
	}
	for k, ids := range g.kindIndex {
		g.kindIndex[k] = removeID(ids, id)
	}
	g.mu.Unlock()
	g.AddNode(id, kind, fields)
}

// DropNode removes a node and the edges that start at it, keeping edges that
// other nodes direct toward it.
func (g *GraphIndex) DropNode(id string) {
	if !g.beginNodeRemoval(id) {
		return
	}
	defer g.mu.Unlock()
	delete(g.nodes, id)
	for k, ids := range g.kindIndex {
		g.kindIndex[k] = removeID(ids, id)
	}
}

// DropKind removes every node listed under kind and the edges that start at
// those nodes. Edges that other kinds direct toward them stay in place.
func (g *GraphIndex) DropKind(kind string) {
	if g == nil {
		return
	}
	ids := g.GetNodesByKind(kind)
	for _, id := range ids {
		node, ok := g.GetNode(id)
		if !ok {
			continue
		}
		if nodeKind, _ := node["kind"].(string); nodeKind == kind {
			g.DropNode(id)
		}
	}
	g.mu.Lock()
	delete(g.kindIndex, kind)
	g.mu.Unlock()
}

// beginNodeRemoval removes the edges that start at id and locks the index.
// It returns false when there is no node to change. When it returns true, the
// caller holds g.mu and must unlock it.
func (g *GraphIndex) beginNodeRemoval(id string) bool {
	if g == nil || id == "" {
		return false
	}
	g.removeOutgoingEdges(id)
	g.mu.Lock()
	return true
}

func (g *GraphIndex) removeOutgoingEdges(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rels, ok := g.forwardEdges[id]
	if !ok {
		return
	}
	for rel, targets := range rels {
		for _, target := range targets {
			if back, ok := g.backwardEdges[target]; ok {
				back[rel] = removeID(back[rel], id)
			}
		}
	}
	delete(g.forwardEdges, id)
}

func removeID(ids []string, id string) []string {
	kept := make([]string, 0, len(ids))
	for _, candidate := range ids {
		if candidate != id {
			kept = append(kept, candidate)
		}
	}
	return kept
}

func cloneNodeFields(node map[string]any) map[string]any {
	out := make(map[string]any, len(node))
	for k, v := range node {
		out[k] = v
	}
	return out
}
