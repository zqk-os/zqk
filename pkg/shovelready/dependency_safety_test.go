package shovelready

import (
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDependencyGraphAnalyzer_GetNodeClonesDependencies(t *testing.T) {
	t.Parallel()

	g := NewDependencyGraphAnalyzer()
	g.AddNode("A", []string{"B", "C"}, false)

	got, ok := g.GetNode("A")
	if !ok {
		t.Fatal("expected node A")
	}
	got.Dependencies[0] = "MUTATED"

	again, ok := g.GetNode("A")
	if !ok {
		t.Fatal("expected node A on second read")
	}
	if !slices.Equal(again.Dependencies, []string{"B", "C"}) {
		t.Fatalf("caller mutation leaked into graph state: got %v", again.Dependencies)
	}
}

func TestDependencyGraphAnalyzer_GetTopologicalOrderConcurrentRace(t *testing.T) {
	t.Parallel()

	g := NewDependencyGraphAnalyzer()
	g.AddNode("A", nil, false)
	g.AddNode("B", []string{"A"}, false)

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("shovelready_topo_writer", "toggle cycle edge").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if i%2 == 0 {
				g.AddNode("A", []string{"B"}, false)
			} else {
				g.AddNode("A", nil, false)
			}
		}
	})
	goroutinelabels.NewGoroutine("shovelready_topo_reader", "read topological order").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			order, err := g.GetTopologicalOrder()
			if err == nil && len(order) == 0 {
				t.Errorf("expected non-empty topological order when acyclic")
			}
		}
	})
	wg.Wait()
}
