package context

import (
	"testing"
)

type stubChainCtx struct {
	name  string
	prec  int
	depth int
}

func (s *stubChainCtx) GetPrecedence() int          { return s.prec }
func (s *stubChainCtx) GetDepth() int               { return s.depth }
func (s *stubChainCtx) Validate() []ValidationError { return nil }
func (s *stubChainCtx) Merge(t ChainableContext) ChainableContext {
	if t == nil {
		return s
	}
	return s
}

func TestTokenBudget_NilReceiverAndClamping(t *testing.T) {
	var nilBudget *TokenBudget
	if nilBudget.SoftLimit() != 0 || nilBudget.HardLimit() != 0 || nilBudget.Current() != 0 {
		t.Fatal("nil TokenBudget limits/current must be 0")
	}
	if nilBudget.Add(100) != 0 {
		t.Fatal("nil TokenBudget Add must return 0")
	}
	nilBudget.SetCurrent(50)
	if nilBudget.AtSoftLimit() || nilBudget.AtHardLimit() || nilBudget.ShouldEvict() {
		t.Fatal("nil TokenBudget limit checks must be false")
	}

	def := DefaultTokenBudget()
	if def.SoftLimit() != DefaultTokenSoftLimit || def.HardLimit() != DefaultTokenHardLimit {
		t.Fatalf("unexpected DefaultTokenBudget limits: soft=%d hard=%d", def.SoftLimit(), def.HardLimit())
	}
	def.SetCurrent(-42)
	if def.Current() != 0 {
		t.Fatalf("expected negative SetCurrent to clamp to 0, got %d", def.Current())
	}
}

func TestChainBuilder_NestedAndPrecedenceEdgePaths(t *testing.T) {
	t.Run("empty_build_returns_validation_error", func(t *testing.T) {
		cb := NewChainBuilder()
		probe := &stubChainCtx{name: "probe", prec: 1}
		if cb.findChainByContext(probe) != nil {
			t.Fatal("expected nil from findChainByContext on empty builder")
		}
		if cb.findInChain(nil, probe) != nil {
			t.Fatal("expected nil from findInChain on nil node")
		}
		res, errs := cb.Build()
		if res != nil || len(errs) == 0 {
			t.Fatalf("expected empty builder validation error, got res=%v errs=%v", res, errs)
		}
	})

	t.Run("add_context_inserts_at_head_and_nested_discovery", func(t *testing.T) {
		proj := &stubChainCtx{name: "proj", prec: 2}
		user := &stubChainCtx{name: "user", prec: 1}
		sys := &stubChainCtx{name: "sys", prec: 0}
		feat := &stubChainCtx{name: "feat", prec: 3}
		sub := &stubChainCtx{name: "sub", prec: 4}

		// Add higher-number (lower-priority) first, then lower-number (higher-priority) to exercise head insertion.
		cb := NewChainBuilder().
			AddContext(proj).
			AddContext(sys)
		if cb.GetChain().Context != sys {
			t.Fatal("expected sys context inserted at chain head")
		}

		// AddNestedContext with missing parent prepends a new root.
		cb.AddNestedContext(user, feat)
		if cb.GetChain().Context != user {
			t.Fatal("expected missing parent to be prepended as new root")
		}

		// AddNestedContext targeting a sibling (proj) and a nested child (feat) exercises findInChain recursion.
		cb.AddNestedContext(proj, &stubChainCtx{name: "proj-child", prec: 5})
		cb.AddNestedContext(feat, sub)

		if found := cb.findChainByContext(sub); found == nil || found.Context != sub {
			t.Fatalf("expected to locate deeply nested child in chain, got %v", found)
		}
		if found := cb.findChainByContext(&stubChainCtx{name: "missing", prec: 9}); found != nil {
			t.Fatalf("expected nil for missing context, got %v", found)
		}
	})

	t.Run("add_nested_on_empty_builder", func(t *testing.T) {
		parent := &stubChainCtx{name: "parent", prec: 1}
		child := &stubChainCtx{name: "child", prec: 2}
		cb := NewChainBuilder().AddNestedContext(parent, child)
		if cb.GetChain() == nil || len(cb.GetChain().Children) != 1 {
			t.Fatalf("expected root with 1 child, got %#v", cb.GetChain())
		}
	})
}

func TestContextChain_PrependHeadTailAndValidationSetters(t *testing.T) {
	var nilChain *ContextChain
	if nilChain.GetChainHead() != nil || nilChain.GetChainTail() != nil {
		t.Fatal("nil ContextChain head/tail must be nil")
	}

	root := NewContextChain(&stubChainCtx{name: "root", prec: 2})
	sib := root.Append(&stubChainCtx{name: "sib", prec: 0}) // lower precedence value (0 < 2) later in list
	child := root.AddChild(&stubChainCtx{name: "child", prec: 3})
	grandchild := child.AddChild(&stubChainCtx{name: "gc", prec: 4})

	// Prepend on a child node updates parent's Children slice.
	prepended := child.Prepend(&stubChainCtx{name: "prep", prec: 1})
	if root.Children[0] != prepended {
		t.Fatalf("expected Prepend to update parent's Children[0], got %v", root.Children[0])
	}

	// GetChainHead from grandchild traverses Parent chain and finds lowest precedence node (sib).
	head := grandchild.GetChainHead()
	if head != sib {
		t.Fatalf("expected GetChainHead to find lowest precedence node, got %v (prec=%d)", head, head.Precedence)
	}

	if tail := root.GetChainTail(); tail != sib {
		t.Fatalf("expected GetChainTail to return sib, got %v", tail)
	}

	// Exercise fixed-precedence/depth setters on ValidationContext.
	vc := NewValidationContext(t.TempDir())
	vc.SetPrecedence(99)
	vc.SetDepth(5)
	if vc.GetPrecedence() != PrecedenceProject || vc.GetDepth() != DepthRoot {
		t.Fatalf("expected fixed ValidationContext precedence/depth, got %d/%d", vc.GetPrecedence(), vc.GetDepth())
	}
}
