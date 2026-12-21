package traversal

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// explicitEphemeralAccess records ephemeral kinds and object IDs that a query
// names directly. Those references keep explicit access available while an
// unlabeled node pattern omits ephemeral kinds.
type explicitEphemeralAccess struct {
	kinds map[string]bool
	ids   map[string]bool
}

func collectExplicitEphemeralAccess(ast *QueryAST) explicitEphemeralAccess {
	access := explicitEphemeralAccess{
		kinds: make(map[string]bool),
		ids:   make(map[string]bool),
	}
	access.collectQuery(ast)
	return access
}

func (a explicitEphemeralAccess) collectQuery(ast *QueryAST) {
	if ast == nil {
		return
	}
	for _, pattern := range ast.Patterns {
		a.collectPattern(pattern)
	}
	for _, pattern := range ast.OptionalPatterns {
		a.collectPattern(pattern)
	}
	a.collectExpr(ast.Where)
}

func (a explicitEphemeralAccess) collectPattern(pattern PathPattern) {
	for _, node := range pattern.Nodes {
		if storage.IsEphemeralSystemKind(node.Kind) {
			a.kinds[strings.ToLower(node.Kind)] = true
		}
		a.collectFilterMap(node.Filters)
	}
}

func (a explicitEphemeralAccess) collectFilterMap(filters map[string]any) {
	for field, value := range filters {
		switch strings.ToLower(field) {
		case objects.FieldKeyKind:
			a.addKindValue(value)
		case objects.FieldKeyID:
			a.addIDValue(value)
		}
	}
}

func (a explicitEphemeralAccess) addKindValue(value any) {
	switch v := value.(type) {
	case string:
		if storage.IsEphemeralSystemKind(v) {
			a.kinds[strings.ToLower(strings.TrimSpace(v))] = true
		}
	case []any:
		for _, item := range v {
			a.addKindValue(item)
		}
	case []string:
		for _, item := range v {
			a.addKindValue(item)
		}
	}
}

func (a explicitEphemeralAccess) addIDValue(value any) {
	switch v := value.(type) {
	case string:
		if v != "" {
			a.ids[v] = true
		}
	case []any:
		for _, item := range v {
			a.addIDValue(item)
		}
	case []string:
		for _, item := range v {
			if item != "" {
				a.ids[item] = true
			}
		}
	}
}

func (a explicitEphemeralAccess) collectExpr(expr Expr) {
	switch e := expr.(type) {
	case ComparisonExpr:
		switch strings.ToLower(e.Property.Field) {
		case objects.FieldKeyKind:
			if e.Op == OpEq || e.Op == OpIn {
				a.addKindValue(e.Value)
			}
		case objects.FieldKeyID:
			if e.Op == OpEq || e.Op == OpIn {
				a.addIDValue(e.Value)
			}
		}
	case *ComparisonExpr:
		if e != nil {
			a.collectExpr(*e)
		}
	case LogicalExpr:
		a.collectExpr(e.Left)
		a.collectExpr(e.Right)
	case *LogicalExpr:
		if e != nil {
			a.collectExpr(*e)
		}
	case NotExpr:
		a.collectExpr(e.Inner)
	case *NotExpr:
		if e != nil {
			a.collectExpr(*e)
		}
	case ExistsExpr:
		a.collectPattern(e.Pattern)
	case *ExistsExpr:
		if e != nil {
			a.collectPattern(e.Pattern)
		}
	}
}

// excludesEphemeralNode reports whether an unlabeled node pattern should omit
// this node because its kind is ephemeral and the query does not name it.
func (e *QueryExecutor) excludesEphemeralNode(nodeID string, node map[string]any, pattern NodePattern) bool {
	if pattern.Kind != "" {
		return false
	}
	kind := objects.GetString(node, objects.FieldKeyKind)
	if !storage.IsEphemeralSystemKind(kind) {
		return false
	}
	if value, ok := pattern.Filters[objects.FieldKeyKind]; ok {
		if kindValue, ok := value.(string); ok && strings.EqualFold(kindValue, kind) {
			return false
		}
	}
	if value, ok := pattern.Filters[objects.FieldKeyID]; ok {
		if idValue, ok := value.(string); ok && idValue == nodeID {
			return false
		}
	}
	if e.explicitAccess.kinds[strings.ToLower(kind)] {
		return false
	}
	if e.explicitAccess.ids[nodeID] {
		return false
	}
	return true
}
