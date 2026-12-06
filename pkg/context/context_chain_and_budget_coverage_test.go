package context

import (
	stdcontext "context"
	"testing"
	"time"
)

func TestTokenBudget_NilReceiverAndClamping(t *testing.T) {
	t.Parallel()

	var nilBudget *TokenBudget
	if nilBudget.SoftLimit() != 0 || nilBudget.HardLimit() != 0 || nilBudget.Current() != 0 {
		t.Fatal("expected zero limits/current on nil TokenBudget")
	}
	if nilBudget.Add(100) != 0 {
		t.Fatal("expected Add(100)==0 on nil TokenBudget")
	}
	nilBudget.SetCurrent(50)
	if nilBudget.AtSoftLimit() || nilBudget.AtHardLimit() || nilBudget.ShouldEvict() {
		t.Fatal("expected false eviction predicates on nil TokenBudget")
	}

	b := DefaultTokenBudget()
	if b.SoftLimit() != DefaultTokenSoftLimit || b.HardLimit() != DefaultTokenHardLimit {
		t.Fatalf("unexpected default limits: soft=%d hard=%d", b.SoftLimit(), b.HardLimit())
	}
	b.SetCurrent(-42)
	if b.Current() != 0 {
		t.Fatalf("expected negative SetCurrent clamped to 0, got %d", b.Current())
	}
	b.SetCurrent(10)
	if got := b.Add(-50); got != 0 {
		t.Fatalf("expected underflowing Add clamped to 0, got %d", got)
	}
}

func TestContextChain_BuilderPrependHeadTailAndNestedLookup(t *testing.T) {
	t.Parallel()

	// Nil receiver guards.
	var nilChain *ContextChain
	if nilChain.GetChainHead() != nil || nilChain.GetChainTail() != nil {
		t.Fatal("expected nil head/tail for nil ContextChain")
	}
	if merged, errs := nilChain.ProcessBreadthFirst(); merged != nil || errs != nil {
		t.Fatalf("expected nil result for nil ProcessBreadthFirst, got %v %v", merged, errs)
	}

	// Empty builder returns validation error.
	emptyBuilder := NewChainBuilder()
	if emptyBuilder.findChainByContext(nil) != nil {
		t.Fatal("expected nil findChainByContext on empty builder")
	}
	if merged, errs := emptyBuilder.Build(); merged != nil || len(errs) == 0 {
		t.Fatalf("expected error from empty ChainBuilder.Build, got merged=%v errs=%v", merged, errs)
	}

	// AddNestedContext when chain is initially nil, then when parent not found, then found via sibling & child.
	root1 := NewSecurityContext("acc-1", nil, nil)
	root1.SetPrecedence(20)
	child1 := NewSecurityContext("acc-child-1", nil, nil)
	child1.SetPrecedence(30)
	grandchild := NewSecurityContext("acc-grandchild", nil, nil)
	grandchild.SetPrecedence(40)
	root2 := NewSecurityContext("acc-2", nil, nil)
	root2.SetPrecedence(10)
	child2 := NewSecurityContext("acc-child-2", nil, nil)
	child2.SetPrecedence(15)

	b := NewChainBuilder()
	b.AddNestedContext(root1, child1)      // nil chain branch
	b.AddNestedContext(root2, child2)      // parent not found branch (prepends root2 before root1)
	b.AddNestedContext(child1, grandchild) // finds child1 via Next -> Children recursion
	if b.findInChain(nil, root1) != nil {
		t.Fatal("expected nil from findInChain(nil, ...)")
	}
	if merged, errs := b.Build(); merged == nil || len(errs) != 0 {
		t.Fatalf("expected clean Build on nested chain, got merged=%v errs=%v", merged, errs)
	}

	// Prepend on a child node updates parent.Children reference; GetChainHead traverses parent & siblings.
	parentNode := NewContextChain(root1)
	highPrio := NewSecurityContext("acc-high", nil, nil)
	highPrio.SetPrecedence(1)
	parentNode.Append(highPrio)
	childNode := parentNode.AddChild(child1)
	prepended := childNode.Prepend(child2)
	if len(parentNode.Children) == 0 || parentNode.Children[0] != prepended {
		t.Fatal("expected Prepend on child node to update parent.Children[0]")
	}
	if head := childNode.GetChainHead(); head == nil || head.Precedence != 1 {
		t.Fatalf("expected GetChainHead to resolve lowest precedence 1, got %+v", head)
	}
	if tail := parentNode.GetChainTail(); tail == nil || tail.Precedence != 1 {
		t.Fatalf("expected GetChainTail to resolve appended node, got %+v", tail)
	}
}

func TestContextNilSafety_GettersAndWithHelpers(t *testing.T) {
	t.Parallel()

	// Nil context getters must return safe zero/default values without panicking.
	_ = GetCacheMode(nil)
	if GetSecurityContext(nil) != nil {
		t.Error("expected nil GetSecurityContext(nil)")
	}
	if GetLoggingContext(nil) != nil {
		t.Error("expected nil GetLoggingContext(nil)")
	}
	if _, ok := GetLifecycleBreakGlassExpiry(nil); ok {
		t.Error("expected false GetLifecycleBreakGlassExpiry(nil)")
	}
	if IsLifecycleBreakGlass(nil) {
		t.Error("expected false IsLifecycleBreakGlass(nil)")
	}
	if GetPromoteOnCreate(nil) || GetAllowCoreObjectDelete(nil) || MayHardDeleteCoreWithoutReason(nil) ||
		MaySweepObjectDraftPlane(nil) || HasListCountSlotHeld(nil) || GetBypassCache(nil) {
		t.Error("expected false flags on nil context")
	}
	if GetLifecycleProjectRoot(nil) != "" {
		t.Error("expected empty GetLifecycleProjectRoot(nil)")
	}

	// With* helpers with non-nil parent and nil value guards.
	bg := stdcontext.Background()
	if GetSecurityContext(bg) != nil || GetLoggingContext(bg) != nil {
		t.Error("expected nil contexts on background ctx")
	}
	if got := WithSecurityContext(bg, nil); got != bg {
		t.Error("expected WithSecurityContext(bg, nil) to return bg unchanged")
	}
	sec := NewSecurityContext("acct-parent", []string{"admin"}, []string{"*"})
	if got := GetSecurityContext(WithSecurityContext(bg, sec)); got == nil || got.AccountID != "acct-parent" {
		t.Fatalf("WithSecurityContext(bg, ...) failed: %+v", got)
	}
	if got := WithLoggingContext(bg, nil); got != bg {
		t.Error("expected WithLoggingContext(bg, nil) to return bg unchanged")
	}
	lc := NewLoggingContext(ProfileSystem)
	if got := GetLoggingContext(WithLoggingContext(bg, lc)); got == nil {
		t.Fatal("WithLoggingContext(bg, ...) returned nil")
	}
	if trusted := WithTrustedLifecycleEvent(nil, TrustedLifecycleEvent{}); trusted == nil {
		t.Fatal("WithTrustedLifecycleEvent(nil) returned nil")
	}
	exp := time.Now().Add(5 * time.Minute)
	bgCtx := WithLifecycleBreakGlassExpiresAt(bg, "test-reason", exp)
	if gotExp, ok := GetLifecycleBreakGlassExpiry(bgCtx); !ok || !gotExp.Equal(exp) {
		t.Fatalf("expected expiry %v, got %v (ok=%v)", exp, gotExp, ok)
	}
	if got := WithLifecycleBreakGlassExpiresAt(bg, "test-reason", time.Time{}); got == nil {
		t.Fatal("expected non-nil context for zero expiry")
	}
}
