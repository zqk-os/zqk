package bundle

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestManifestValidate_BackslashTraversalAndDoubleDotFilename(t *testing.T) {
	t.Parallel()

	// Backslash traversal must be rejected on Unix as well as Windows.
	bad := LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "test-bundle",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{Path: `..\outside\rule.md`},
		},
	}
	assert.Error(t, bad.Validate())

	// Legitimate filename starting with ".." inside workspace must not false-positive.
	good := LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "test-bundle",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{Path: "..notes.md"},
		},
	}
	assert.NoError(t, good.Validate())
}
