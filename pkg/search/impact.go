package search

import (
	"fmt"
	"sort"
	"strings"
)

const (
	defaultImpactMaxDepth = 2
	maxImpactMaxDepth     = 5
	defaultImpactMaxNodes = 100
)

// ImpactOptions configures a bounded multi-hop transitive caller impact analysis.
type ImpactOptions struct {
	Root     string   `json:"root,omitempty" yaml:"root,omitempty"`
	Symbol   string   `json:"symbol" yaml:"symbol"`
	Paths    []string `json:"paths,omitempty" yaml:"paths,omitempty"`
	Lang     string   `json:"lang,omitempty" yaml:"lang,omitempty"`
	MaxDepth int      `json:"max_depth,omitempty" yaml:"max_depth,omitempty"`
	MaxNodes int      `json:"max_nodes,omitempty" yaml:"max_nodes,omitempty"`
}

// ImpactNode represents a single direct or transitive caller in the impact graph.
type ImpactNode struct {
	Symbol    string `json:"symbol" yaml:"symbol"`
	File      string `json:"file" yaml:"file"`
	Line      int    `json:"line" yaml:"line"`
	Depth     int    `json:"depth" yaml:"depth"`
	ViaSymbol string `json:"via_symbol" yaml:"via_symbol"`
	Language  string `json:"language" yaml:"language"`
	Snippet   string `json:"snippet" yaml:"snippet"`
}

// ImpactResult aggregates the bounded transitive caller graph for a root symbol.
type ImpactResult struct {
	RootSymbol      string       `json:"root_symbol" yaml:"root_symbol"`
	MaxDepth        int          `json:"max_depth" yaml:"max_depth"`
	Nodes           []ImpactNode `json:"nodes" yaml:"nodes"`
	AffectedFiles   []string     `json:"affected_files" yaml:"affected_files"`
	DirectCount     int          `json:"direct_count" yaml:"direct_count"`
	TransitiveCount int          `json:"transitive_count" yaml:"transitive_count"`
	Truncated       bool         `json:"truncated" yaml:"truncated"`
}

type impactQueueItem struct {
	displaySymbol string
	querySymbol   string
	depth         int
}

// FindImpact computes a bounded, cycle-safe BFS transitive caller impact graph
// for opts.Symbol across all supported polyglot AST languages.
func FindImpact(opts ImpactOptions) (*ImpactResult, error) {
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = "."
	}
	engine := NewEngine(root)
	return engine.FindImpact(opts)
}

// FindImpact computes a bounded, cycle-safe BFS transitive caller impact graph
// rooted at e.projectRoot (or opts.Root when non-empty on a standalone call).
func (e *Engine) FindImpact(opts ImpactOptions) (*ImpactResult, error) {
	if e == nil {
		return nil, fmt.Errorf("search engine is nil")
	}
	rootSym := strings.TrimSpace(opts.Symbol)
	if rootSym == "" {
		return nil, fmt.Errorf("symbol name required for impact analysis")
	}

	maxDepth, maxNodes := normalizeImpactBounds(opts.MaxDepth, opts.MaxNodes)
	fileExts, err := extensionsForImpactLang(opts.Lang)
	if err != nil {
		return nil, err
	}

	nodes, truncated, err := e.expandImpactCallerGraph(opts.Paths, fileExts, rootSym, maxDepth, maxNodes)
	if err != nil {
		return nil, err
	}
	return summarizeImpactResult(rootSym, maxDepth, nodes, truncated), nil
}

func normalizeImpactBounds(maxDepth, maxNodes int) (int, int) {
	if maxDepth <= 0 {
		maxDepth = defaultImpactMaxDepth
	} else if maxDepth > maxImpactMaxDepth {
		maxDepth = maxImpactMaxDepth
	}
	if maxNodes <= 0 {
		maxNodes = defaultImpactMaxNodes
	}
	return maxDepth, maxNodes
}

func (e *Engine) expandImpactCallerGraph(
	paths []string,
	fileExts []string,
	rootSym string,
	maxDepth, maxNodes int,
) ([]ImpactNode, bool, error) {
	rootQuery := extractImpactQuerySymbol(rootSym, "")
	visited := map[string]bool{
		normalizeImpactSymbol(rootSym): true,
	}
	queried := map[string]bool{
		normalizeImpactSymbol(rootQuery): true,
	}
	queue := []impactQueueItem{
		{
			displaySymbol: rootSym,
			querySymbol:   rootQuery,
			depth:         0,
		},
	}

	nodes := make([]ImpactNode, 0)
	truncated := false

	for len(queue) > 0 && !truncated {
		curr := queue[0]
		queue = queue[1:]

		if curr.depth >= maxDepth {
			continue
		}

		normCurrQuery := normalizeImpactSymbol(curr.querySymbol)
		if curr.depth > 0 {
			if normCurrQuery == "" || queried[normCurrQuery] {
				continue
			}
			queried[normCurrQuery] = true
		}

		callers, err := e.findCallersForImpact(paths, fileExts, curr.querySymbol)
		if err != nil {
			return nil, false, err
		}

		nextDepth := curr.depth + 1
		for _, c := range callers {
			normCaller := normalizeImpactSymbol(c.CallerName)
			if normCaller == "" || visited[normCaller] {
				continue
			}

			nextQuery := extractImpactQuerySymbol(c.CallerName, c.CallerKind)
			normNextQuery := normalizeImpactSymbol(nextQuery)
			if normNextQuery != "" && queried[normNextQuery] {
				// Avoid cycling back into a symbol family that has already been
				// expanded (e.g., Receiver.rootSym calling back to rootSym).
				continue
			}

			if len(nodes) >= maxNodes {
				truncated = true
				break
			}

			visited[normCaller] = true
			nodes = append(nodes, ImpactNode{
				Symbol:    c.CallerName,
				File:      c.File,
				Line:      c.CallLine,
				Depth:     nextDepth,
				ViaSymbol: curr.displaySymbol,
				Language:  c.Language,
				Snippet:   c.CallText,
			})

			if nextDepth < maxDepth && normNextQuery != "" {
				queue = append(queue, impactQueueItem{
					displaySymbol: c.CallerName,
					querySymbol:   nextQuery,
					depth:         nextDepth,
				})
			}
		}
	}

	return nodes, truncated, nil
}

func summarizeImpactResult(rootSym string, maxDepth int, nodes []ImpactNode, truncated bool) *ImpactResult {
	sortImpactNodes(nodes)

	affectedFiles := make([]string, 0)
	seenFiles := make(map[string]struct{}, len(nodes))
	directCount := 0
	transitiveCount := 0
	for _, n := range nodes {
		if n.Depth == 1 {
			directCount++
		} else if n.Depth > 1 {
			transitiveCount++
		}
		if n.File != "" {
			if _, ok := seenFiles[n.File]; !ok {
				seenFiles[n.File] = struct{}{}
				affectedFiles = append(affectedFiles, n.File)
			}
		}
	}
	sort.Strings(affectedFiles)

	return &ImpactResult{
		RootSymbol:      rootSym,
		MaxDepth:        maxDepth,
		Nodes:           nodes,
		AffectedFiles:   affectedFiles,
		DirectCount:     directCount,
		TransitiveCount: transitiveCount,
		Truncated:       truncated,
	}
}

func (e *Engine) findCallersForImpact(paths []string, fileExts []string, symbol string) ([]CallerMatch, error) {
	validPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			validPaths = append(validPaths, trimmed)
		}
	}

	if len(validPaths) == 0 {
		res, err := e.FindCallers(SearchOptions{
			FileExtensions: fileExts,
		}, symbol)
		if err != nil {
			return nil, err
		}
		return res.Callers, nil
	}

	var combined []CallerMatch
	for _, p := range validPaths {
		res, err := e.FindCallers(SearchOptions{
			Path:           p,
			FileExtensions: fileExts,
		}, symbol)
		if err != nil {
			return nil, err
		}
		combined = append(combined, res.Callers...)
	}
	return dedupeAndSortCallers(combined), nil
}

func sortImpactNodes(nodes []ImpactNode) {
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Depth != nodes[j].Depth {
			return nodes[i].Depth < nodes[j].Depth
		}
		if nodes[i].File != nodes[j].File {
			return nodes[i].File < nodes[j].File
		}
		if nodes[i].Line != nodes[j].Line {
			return nodes[i].Line < nodes[j].Line
		}
		return nodes[i].Symbol < nodes[j].Symbol
	})
}

func normalizeImpactSymbol(sym string) string {
	return strings.TrimSpace(sym)
}

// extractImpactQuerySymbol extracts the callable identifier to search for in
// subsequent BFS hops. For methods ("Receiver.Method"), callers invoke "Method".
// For constructors ("Type.constructor", "Type.__init__", "Type.Type"), callers
// invoke the enclosing type name ("Type").
func extractImpactQuerySymbol(symbol, callerKind string) string {
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		return ""
	}
	idx := strings.LastIndex(sym, ".")
	if idx < 0 {
		return sym
	}
	receiver := strings.TrimSpace(sym[:idx])
	member := strings.TrimSpace(sym[idx+1:])
	if strings.EqualFold(callerKind, "constructor") && receiver != "" {
		return receiver
	}
	if member != "" {
		return member
	}
	return receiver
}

func extensionsForImpactLang(lang string) ([]string, error) {
	trimmed := strings.TrimSpace(lang)
	if trimmed == "" {
		return nil, nil
	}

	seen := make(map[string]struct{})
	var exts []string
	addExts := func(list ...string) {
		for _, ext := range list {
			if _, ok := seen[ext]; !ok {
				seen[ext] = struct{}{}
				exts = append(exts, ext)
			}
		}
	}

	for _, part := range strings.Split(trimmed, ",") {
		token := strings.ToLower(strings.TrimSpace(part))
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, ".") {
			addExts(token)
			continue
		}
		switch token {
		case "go", "golang":
			addExts(".go")
		case "c":
			addExts(".c", ".h")
		case "cpp", "c++", "cxx":
			addExts(".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx")
		case "rust", "rs":
			addExts(".rs")
		case "java":
			addExts(".java")
		case "python", "py":
			addExts(".py")
		case "typescript", "ts":
			addExts(".ts")
		case "react":
			addExts(".tsx", ".jsx")
		case "tsx":
			addExts(".tsx")
		case "jsx":
			addExts(".jsx")
		case "javascript", "js":
			addExts(".js", ".mjs", ".cjs")
		case "vue", "vuejs", "vue.js":
			addExts(".vue")
		case "shell", "sh", "bash", "zsh":
			addExts(".sh", ".bash", ".zsh")
		case "ruby", "rb":
			addExts(".rb")
		case "csharp", "c#", "cs":
			addExts(".cs")
		case "php":
			addExts(".php")
		default:
			return nil, fmt.Errorf("unsupported language filter %q", part)
		}
	}

	return exts, nil
}
