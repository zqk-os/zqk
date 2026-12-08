package context

import (
	stdctx "context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenBudget_NilReceiverAndBoundaryClamping(t *testing.T) {
	var nilBudget *TokenBudget
	assert.Equal(t, 0, nilBudget.SoftLimit())
	assert.Equal(t, 0, nilBudget.HardLimit())
	assert.Equal(t, int64(0), nilBudget.Current())
	assert.Equal(t, int64(0), nilBudget.Add(100))
	nilBudget.SetCurrent(50)
	assert.False(t, nilBudget.AtSoftLimit())
	assert.False(t, nilBudget.AtHardLimit())
	assert.False(t, nilBudget.ShouldEvict())

	def := DefaultTokenBudget()
	require.NotNil(t, def)
	assert.Equal(t, DefaultTokenSoftLimit, def.SoftLimit())
	assert.Equal(t, DefaultTokenHardLimit, def.HardLimit())

	def.SetCurrent(-42)
	assert.Equal(t, int64(0), def.Current())
	def.SetCurrent(int64(DefaultTokenHardLimit))
	assert.True(t, def.AtSoftLimit())
	assert.True(t, def.AtHardLimit())
	assert.True(t, def.ShouldEvict())
}

func TestValidationContext_SetPrecedenceAndDepth(t *testing.T) {
	vc := NewValidationContext("test-vc")
	vc.SetPrecedence(7)
	vc.SetDepth(3)
	// ValidationContext enforces fixed precedence (50) and depth (0)
	assert.Equal(t, 50, vc.GetPrecedence())
	assert.Equal(t, 0, vc.GetDepth())
}

func TestChainBuilder_EmptyAndNestedLookupBoundaries(t *testing.T) {
	emptyBuilder := NewChainBuilder()
	assert.Nil(t, emptyBuilder.findChainByContext(NewValidationContext("missing")))
	merged, errs := emptyBuilder.Build()
	assert.Nil(t, merged)
	require.Len(t, errs, 1)
	assert.Equal(t, validationErrFieldChain, errs[0].Field)

	parent := NewValidationContext("parent")
	parent.SetPrecedence(1)
	child := NewValidationContext("child")
	child.SetPrecedence(2)
	grandchild := NewValidationContext("grandchild")
	grandchild.SetPrecedence(3)
	orphanParent := NewValidationContext("orphan-parent")
	orphanParent.SetPrecedence(0)
	orphanChild := NewValidationContext("orphan-child")
	orphanChild.SetPrecedence(4)

	// AddNestedContext on empty builder initializes root with child
	b1 := NewChainBuilder()
	b1.AddNestedContext(parent, child)
	require.NotNil(t, b1.GetChain())
	assert.Len(t, b1.GetChain().Children, 1)

	// AddNestedContext when parent is a nested child (exercises findInChain child recursion)
	b1.AddNestedContext(child, grandchild)
	foundChild := b1.findChainByContext(child)
	require.NotNil(t, foundChild)
	assert.Len(t, foundChild.Children, 1)

	// AddNestedContext when parent is not in chain creates a new root linked to existing chain
	b1.AddNestedContext(orphanParent, orphanChild)
	assert.Equal(t, orphanParent, b1.GetChain().Context)
	assert.NotNil(t, b1.findChainByContext(grandchild))
	assert.Nil(t, b1.findInChain(nil, parent))
}

func TestContextChain_PrependHeadTailBoundaries(t *testing.T) {
	var nilChain *ContextChain
	assert.Nil(t, nilChain.GetChainHead())
	assert.Nil(t, nilChain.GetChainTail())

	rootCtx := NewValidationContext("root")
	rootCtx.SetPrecedence(10)
	siblingCtx := NewValidationContext("sibling")
	siblingCtx.SetPrecedence(2)
	childCtx := NewValidationContext("child")
	childCtx.SetPrecedence(5)
	prependedCtx := NewValidationContext("prepended")
	prependedCtx.SetPrecedence(1)
	grandChildCtx := NewValidationContext("grandchild")
	grandChildCtx.SetPrecedence(8)

	root := NewContextChain(rootCtx)
	tail := root.Append(siblingCtx)
	assert.Equal(t, tail, root.GetChainTail())

	// Out-of-order precedence head resolution
	tail.Precedence = 2
	head := root.GetChainHead()
	assert.Equal(t, tail, head)

	// Prepend on child updates parent.Children pointer
	childNode := root.AddChild(childCtx)
	prepended := childNode.Prepend(prependedCtx)
	assert.Equal(t, prepended, root.Children[0])

	// Nested grandchild GetChainHead traverses parent hierarchy
	grandNode := childNode.AddChild(grandChildCtx)
	assert.NotNil(t, grandNode.GetChainHead())
}

func TestStdContextNilGuards(t *testing.T) {
	var nilCtx stdctx.Context
	assert.Equal(t, CacheMode(""), GetCacheMode(nilCtx))
	assert.Nil(t, GetSecurityContext(nilCtx))
	assert.Nil(t, GetLoggingContext(nilCtx))
	assert.False(t, GetPromoteOnCreate(nilCtx))
	assert.False(t, GetAllowCoreObjectDelete(nilCtx))
	assert.False(t, GetBypassCache(nilCtx))
	assert.False(t, HasListCountSlotHeld(nilCtx))
	assert.Equal(t, "", GetLifecycleProjectRoot(nilCtx))

	// Nil payload guards
	base := stdctx.Background()
	assert.Equal(t, base, WithSecurityContext(base, nil))
	assert.Equal(t, base, WithLoggingContext(base, nil))
}
