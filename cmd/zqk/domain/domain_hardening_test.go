package domain

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestExtractDomainEntries_HandlesTypedAndAnySlicesWithoutAliasing(t *testing.T) {
	t.Parallel()

	origAny := []any{map[string]any{"id": "d1"}}
	gotAny := extractDomainEntries(origAny)
	require.Len(t, gotAny, 1)
	gotAny = append(gotAny, map[string]any{"id": "d2"})
	if len(gotAny) != 2 {
		t.Fatalf("expected appended entry, got %d entries", len(gotAny))
	}
	assert.Len(t, origAny, 1, "original slice must not be mutated")

	typed := []map[string]any{{"id": "d1"}, {"id": "d2"}}
	gotTyped := extractDomainEntries(typed)
	require.Len(t, gotTyped, 2)

	assert.Empty(t, extractDomainEntries(nil))
	assert.Empty(t, extractDomainEntries("invalid"))
}

func TestDomainRegister_RejectsWhitespaceDomainID(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.domain.hardening",
	})

	cmd := NewRegisterCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
	cmd.SetArgs([]string{"--domain-id", "   \t  "})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--domain-id is required")
}
