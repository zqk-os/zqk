package search

import (
	"strings"
	"testing"
)

func TestCallGraphEdgesFromCallersAndCallees(t *testing.T) {
	if got := EdgesFromCallers(nil); got != nil {
		t.Fatalf("expected nil edges for nil CallerResult, got %v", got)
	}
	if got := EdgesFromCallers(&CallerResult{Symbol: "   ", Callers: []CallerMatch{{CallerName: "A"}}}); got != nil {
		t.Fatalf("expected nil edges for blank target symbol, got %v", got)
	}
	if got := EdgesFromCallers(&CallerResult{Symbol: "pkg.Target"}); got != nil {
		t.Fatalf("expected nil edges for empty callers, got %v", got)
	}

	callerRes := &CallerResult{
		Symbol: "pkg.Target",
		Callers: []CallerMatch{
			{
				File:       "service.go",
				CallerName: "pkg.HandleRequest",
				CallerLine: 10,
				CallLine:   18,
				Language:   "go",
			},
			{
				File:       "engine.cpp",
				CallerName: "Core::Engine::Run",
				CallerLine: 42,
				CallLine:   0, // should fall back to CallerLine
				Language:   "cpp",
			},
			{
				File:       "lib.rs",
				CallerName: "impl::dispatch",
				CallerLine: 7,
				CallLine:   12,
				Language:   "rust",
			},
			{
				File:       "App.tsx",
				CallerName: "<DashboardPanel>",
				CallerLine: 20,
				CallLine:   25,
				Language:   "react",
			},
			{
				File:       "ignored.go",
				CallerName: "   ", // blank caller skipped
				CallLine:   99,
				Language:   "go",
			},
		},
	}

	callerEdges := EdgesFromCallers(callerRes)
	if len(callerEdges) != 4 {
		t.Fatalf("expected 4 caller edges, got %d: %+v", len(callerEdges), callerEdges)
	}
	if callerEdges[0].From != "pkg.HandleRequest" || callerEdges[0].To != "pkg.Target" || callerEdges[0].Line != 18 || callerEdges[0].Language != "go" {
		t.Errorf("unexpected first caller edge: %+v", callerEdges[0])
	}
	if callerEdges[1].From != "Core::Engine::Run" || callerEdges[1].To != "pkg.Target" || callerEdges[1].Line != 42 || callerEdges[1].Language != "cpp" {
		t.Errorf("unexpected second caller edge (CallerLine fallback): %+v", callerEdges[1])
	}
	if callerEdges[2].From != "impl::dispatch" || callerEdges[2].To != "pkg.Target" || callerEdges[2].Language != "rust" {
		t.Errorf("unexpected third caller edge: %+v", callerEdges[2])
	}
	if callerEdges[3].From != "<DashboardPanel>" || callerEdges[3].To != "pkg.Target" || callerEdges[3].Language != "react" {
		t.Errorf("unexpected fourth caller edge: %+v", callerEdges[3])
	}

	if got := EdgesFromCallees(nil); got != nil {
		t.Fatalf("expected nil edges for nil CalleeResult, got %v", got)
	}
	if got := EdgesFromCallees(&CalleeResult{Symbol: "", Callees: []CalleeEntry{{CalleeName: "B"}}}); got != nil {
		t.Fatalf("expected nil edges for blank source symbol, got %v", got)
	}
	if got := EdgesFromCallees(&CalleeResult{Symbol: "pkg.Target"}); got != nil {
		t.Fatalf("expected nil edges for empty callees, got %v", got)
	}

	calleeRes := &CalleeResult{
		Symbol: "pkg.Target",
		Callees: []CalleeEntry{
			{
				CalleeName: "store.Save",
				File:       "target.go",
				Line:       31,
				Language:   "go",
			},
			{
				CalleeName: "std::move",
				File:       "target.cpp",
				Line:       55,
				Language:   "cpp",
			},
			{
				CalleeName: "", // blank callee skipped
				File:       "target.go",
				Line:       60,
				Language:   "go",
			},
		},
	}

	calleeEdges := EdgesFromCallees(calleeRes)
	if len(calleeEdges) != 2 {
		t.Fatalf("expected 2 callee edges, got %d: %+v", len(calleeEdges), calleeEdges)
	}
	if calleeEdges[0].From != "pkg.Target" || calleeEdges[0].To != "store.Save" || calleeEdges[0].Line != 31 || calleeEdges[0].File != "target.go" {
		t.Errorf("unexpected first callee edge: %+v", calleeEdges[0])
	}
	if calleeEdges[1].From != "pkg.Target" || calleeEdges[1].To != "std::move" || calleeEdges[1].Line != 55 || calleeEdges[1].Language != "cpp" {
		t.Errorf("unexpected second callee edge: %+v", calleeEdges[1])
	}
}

func TestRenderCallGraphMermaidDeterministic(t *testing.T) {
	edgesA := []CallGraphEdge{
		{From: "impl::fn", To: "pkg.Func"},
		{From: `<Component title="Main">`, To: "pkg.Func"},
		{From: "Namespace::Method(int)", To: "pkg.Func"},
		{From: "impl::fn", To: "pkg.Func"}, // duplicate edge
		{From: "pkg.Func", To: "audit&log"},
	}
	edgesB := []CallGraphEdge{
		{From: "pkg.Func", To: "audit&log"},
		{From: "Namespace::Method(int)", To: "pkg.Func"},
		{From: `<Component title="Main">`, To: "pkg.Func"},
		{From: "impl::fn", To: "pkg.Func"},
	}

	gotA, err := RenderCallGraph("pkg.Func", edgesA, GraphFormatMermaid)
	if err != nil {
		t.Fatalf("RenderCallGraph(mermaid) failed: %v", err)
	}
	gotB, err := RenderCallGraph("pkg.Func", edgesB, GraphFormatMermaid)
	if err != nil {
		t.Fatalf("RenderCallGraph(mermaid) second call failed: %v", err)
	}
	if gotA != gotB {
		t.Fatalf("expected deterministic Mermaid output regardless of edge order:\n--- A ---\n%s\n--- B ---\n%s", gotA, gotB)
	}

	want := strings.Join([]string{
		"flowchart LR",
		`  n0["pkg.Func"]`,
		`  n1["&lt;Component title=&quot;Main&quot;&gt;"]`,
		`  n2["Namespace::Method(int)"]`,
		`  n3["audit&amp;log"]`,
		`  n4["impl::fn"]`,
		"  n1 --> n0",
		"  n2 --> n0",
		"  n4 --> n0",
		"  n0 --> n3",
		"",
	}, "\n")

	if gotA != want {
		t.Fatalf("Mermaid output mismatch.\n--- GOT ---\n%s\n--- WANT ---\n%s", gotA, want)
	}
}

func TestRenderCallGraphDOTDeterministic(t *testing.T) {
	edgesA := []CallGraphEdge{
		{From: `React.<Card label="x\y">`, To: "pkg.Func"},
		{From: "Namespace::Method(int)", To: "pkg.Func"},
		{From: "impl::fn", To: "pkg.Func"},
		{From: "impl::fn", To: "pkg.Func"}, // duplicate edge
	}
	edgesB := []CallGraphEdge{
		{From: "impl::fn", To: "pkg.Func"},
		{From: "Namespace::Method(int)", To: "pkg.Func"},
		{From: `React.<Card label="x\y">`, To: "pkg.Func"},
	}

	gotA, err := RenderCallGraph("pkg.Func", edgesA, GraphFormatDOT)
	if err != nil {
		t.Fatalf("RenderCallGraph(dot) failed: %v", err)
	}
	gotB, err := RenderCallGraph("pkg.Func", edgesB, GraphFormatDOT)
	if err != nil {
		t.Fatalf("RenderCallGraph(dot) second call failed: %v", err)
	}
	if gotA != gotB {
		t.Fatalf("expected deterministic DOT output regardless of edge order:\n--- A ---\n%s\n--- B ---\n%s", gotA, gotB)
	}

	want := strings.Join([]string{
		"digraph CallGraph {",
		"  rankdir=LR;",
		`  n0 [label="pkg.Func"];`,
		`  n1 [label="Namespace::Method(int)"];`,
		`  n2 [label="React.<Card label=\"x\\y\">"];`,
		`  n3 [label="impl::fn"];`,
		"  n1 -> n0;",
		"  n2 -> n0;",
		"  n3 -> n0;",
		"}",
		"",
	}, "\n")

	if gotA != want {
		t.Fatalf("DOT output mismatch.\n--- GOT ---\n%s\n--- WANT ---\n%s", gotA, want)
	}
}

func TestRenderCallGraphEmptyEdgesSingleNode(t *testing.T) {
	mermaidOut, err := RenderCallGraph("Service::Init", nil, GraphFormatMermaid)
	if err != nil {
		t.Fatalf("expected single-node Mermaid output for empty edges, got err: %v", err)
	}
	wantMermaid := "flowchart LR\n  n0[\"Service::Init\"]\n"
	if mermaidOut != wantMermaid {
		t.Fatalf("unexpected single-node Mermaid output:\ngot:  %q\nwant: %q", mermaidOut, wantMermaid)
	}

	dotOut, err := RenderCallGraph("Service::Init", []CallGraphEdge{{From: "", To: "ignored"}}, GraphFormatDOT)
	if err != nil {
		t.Fatalf("expected single-node DOT output for blank edges, got err: %v", err)
	}
	wantDOT := "digraph CallGraph {\n  rankdir=LR;\n  n0 [label=\"Service::Init\"];\n}\n"
	if dotOut != wantDOT {
		t.Fatalf("unexpected single-node DOT output:\ngot:  %q\nwant: %q", dotOut, wantDOT)
	}
}

func TestRenderCallGraphValidationErrors(t *testing.T) {
	if _, err := RenderCallGraph("", nil, GraphFormatMermaid); err == nil {
		t.Fatal("expected error for empty rootSymbol, got nil")
	}
	if _, err := RenderCallGraph("   ", nil, GraphFormatDOT); err == nil {
		t.Fatal("expected error for whitespace rootSymbol, got nil")
	}
	if _, err := RenderCallGraph("pkg.Func", nil, GraphFormat("svg")); err == nil {
		t.Fatal("expected error for unsupported format 'svg', got nil")
	}
	if _, err := RenderCallGraph("pkg.Func", nil, GraphFormat("")); err == nil {
		t.Fatal("expected error for empty format, got nil")
	}

	// Case-insensitive format normalization should succeed.
	if out, err := RenderCallGraph("pkg.Func", nil, GraphFormat("  MERMAID ")); err != nil || !strings.HasPrefix(out, "flowchart LR\n") {
		t.Fatalf("expected case-insensitive mermaid format to succeed, got out=%q err=%v", out, err)
	}
	if out, err := RenderCallGraph("pkg.Func", nil, GraphFormat(" DOT ")); err != nil || !strings.HasPrefix(out, "digraph CallGraph {\n") {
		t.Fatalf("expected case-insensitive dot format to succeed, got out=%q err=%v", out, err)
	}
}

func TestRenderCallGraphRoundTripFromCallersAndCallees(t *testing.T) {
	callers := &CallerResult{
		Symbol: "pkg.Process",
		Callers: []CallerMatch{
			{CallerName: "api.Handler", File: "api.go", CallLine: 14, Language: "go"},
			{CallerName: "<AppShell>", File: "App.tsx", CallLine: 32, Language: "react"},
		},
	}
	callees := &CalleeResult{
		Symbol: "pkg.Process",
		Callees: []CalleeEntry{
			{CalleeName: "db::Query", File: "process.cpp", Line: 41, Language: "cpp"},
			{CalleeName: "metrics::record", File: "process.rs", Line: 50, Language: "rust"},
		},
	}

	combined := append(EdgesFromCallers(callers), EdgesFromCallees(callees)...)

	mermaid, err := RenderCallGraph("pkg.Process", combined, GraphFormatMermaid)
	if err != nil {
		t.Fatalf("Mermaid round-trip failed: %v", err)
	}
	if !strings.Contains(mermaid, `n0["pkg.Process"]`) {
		t.Errorf("expected root node n0 in Mermaid output:\n%s", mermaid)
	}
	if !strings.Contains(mermaid, `n1["&lt;AppShell&gt;"]`) {
		t.Errorf("expected escaped React component in Mermaid output:\n%s", mermaid)
	}
	if !strings.Contains(mermaid, "n1 --> n0") || !strings.Contains(mermaid, "n0 --> n3") {
		t.Errorf("expected caller and callee edges in Mermaid output:\n%s", mermaid)
	}

	dot, err := RenderCallGraph("pkg.Process", combined, GraphFormatDOT)
	if err != nil {
		t.Fatalf("DOT round-trip failed: %v", err)
	}
	if !strings.Contains(dot, `n0 [label="pkg.Process"];`) {
		t.Errorf("expected root node n0 in DOT output:\n%s", dot)
	}
	if !strings.Contains(dot, "n2 -> n0;") || !strings.Contains(dot, "n0 -> n4;") {
		t.Errorf("expected caller and callee edges in DOT output:\n%s", dot)
	}
}
