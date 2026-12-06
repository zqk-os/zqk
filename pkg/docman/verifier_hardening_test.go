package docman

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchesDocSubtree_EnforcesDirectoryBoundary(t *testing.T) {
	t.Parallel()

	assert.True(t, matchesDocSubtree("docs/guides/intro.md", []string{"docs/guides"}))
	assert.True(t, matchesDocSubtree("docs/guides/intro.md", []string{"./docs/guides/"}))
	assert.True(t, matchesDocSubtree("docs/guides", []string{"docs/guides"}))

	// Sibling prefix must NOT match
	assert.False(t, matchesDocSubtree("docs/guides-private/secret.md", []string{"docs/guides"}))
	assert.False(t, matchesDocSubtree("docs/guides2/foo.md", []string{"docs/guides"}))
	// Blank subtree entries must NOT match everything
	assert.False(t, matchesDocSubtree("docs/guides/intro.md", []string{"", "   ", "/"}))
	assert.False(t, matchesDocSubtree("", []string{"docs/guides"}))
}

func TestVerifier_NilProviderFailsClosed(t *testing.T) {
	t.Parallel()

	v := NewVerifier(nil, t.TempDir())
	_, err := v.Verify(context.Background(), "", VerifyOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage provider unavailable")

	var nilVerifier *Verifier
	_, err = nilVerifier.Verify(context.Background(), "", VerifyOptions{})
	require.Error(t, err)
}
