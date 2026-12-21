package traversal

func pathBindings(p PathPattern, currentPaths [][]string) []map[string]string {
	var bindings []map[string]string
	for _, path := range currentPaths {
		b := make(map[string]string)
		for i, n := range p.Nodes {
			if n.Variable != "" {
				b[n.Variable] = path[i]
			}
		}
		bindings = append(bindings, b)
	}
	return bindings
}
