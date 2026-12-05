package workflow

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubBuiltinsStorage struct {
	objs map[string]map[string]any
}

func (s *stubBuiltinsStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, errfmt.Errorf("object not found: %s", id)
}

func (s *stubBuiltinsStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return &storage.QueryResult{}, nil
}

func (s *stubBuiltinsStorage) Count(_ context.Context, _ *pkgctx.SecurityContext, _ storage.ListFilter) (int, error) {
	return 0, nil
}

func (s *stubBuiltinsStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return nil
}

func TestAppendMissingBuiltinsSyncHint(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755))

	ctx := pkgctx.NewSystemContext()
	sp := &stubBuiltinsStorage{objs: map[string]map[string]any{}}

	// 1. Missing built-in policies, prompt template, and specs triggers actionable `sync all` hint.
	out := &whatsNextOut{Schema: whatsNextSchema}
	appendMissingBuiltinsSyncHint(ctx, sp, root, out)
	expectedCmd := paths.CLIUsage("sync", "all")
	require.Len(t, out.RemedyRecipes, 1)
	assert.Contains(t, out.RemedyRecipes[0], expectedCmd)
	assert.Contains(t, out.RemedyRecipes[0], "built-in policy object(s)")
	assert.Contains(t, out.RemedyRecipes[0], "built-in prompt template(s)")
	assert.Contains(t, out.RemedyRecipes[0], "built-in specs")

	// 2. Seed all required built-in policies, prompt template, and specs dir -> hint disappears.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProcessInternalDir), paths.DirPerm755))
	for _, polID := range []string{
		interactionpolicy.PolicyCAPProductAlignment,
		interactionpolicy.PolicyTPMTracePipeline,
		interactionpolicy.PolicyTPMGroomAhead,
		interactionpolicy.PolicyTPMProcessAdmin,
	} {
		sp.objs[polID] = map[string]any{
			objects.FieldKeyID:     polID,
			objects.FieldKeyKind:   objects.KindPolicy,
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		}
	}
	sp.objs[agentprompt.CapStagePreambleTemplateID] = map[string]any{
		objects.FieldKeyID:     agentprompt.CapStagePreambleTemplateID,
		objects.FieldKeyKind:   objects.KindPromptTemplate,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}

	cleanOut := &whatsNextOut{Schema: whatsNextSchema}
	appendMissingBuiltinsSyncHint(ctx, sp, root, cleanOut)
	assert.Empty(t, cleanOut.RemedyRecipes)
}
