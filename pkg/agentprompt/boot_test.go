package agentprompt

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type stubBootStorage struct {
	storage.ObjectStorageProvider
	objs map[string]map[string]any
}

func (s *stubBootStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, fmt.Errorf("not found: %s", id)
}

func TestResolvePromptTemplate_CASAndFallbacks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	sp := &stubBootStorage{objs: map[string]map[string]any{}}

	t.Run("default_missing_falls_back_with_warning", func(t *testing.T) {
		res, err := ResolvePromptTemplate(ctx, sp, sec, "", false)
		require.NoError(t, err)
		assert.Equal(t, BootTPMOrchestratorTemplateID, res.TemplateID)
		assert.Equal(t, PromptTemplateSourceFallback, res.Source)
		assert.NotEmpty(t, res.Warning)
		assert.Contains(t, res.Body, BootTPMOrchestratorTemplateID)
		assert.Contains(t, res.Body, "pre-subagent")
	})

	t.Run("fanout_missing_falls_back_with_warning", func(t *testing.T) {
		res, err := ResolvePromptTemplate(ctx, sp, sec, FanoutSubagentWorkerTemplateID, false)
		require.NoError(t, err)
		assert.Equal(t, FanoutSubagentWorkerTemplateID, res.TemplateID)
		assert.Equal(t, PromptTemplateSourceFallback, res.Source)
		assert.NotEmpty(t, res.Warning)
		assert.Contains(t, res.Body, FanoutSubagentWorkerTemplateID)
		assert.Contains(t, res.Body, "pre-subagent")
	})

	t.Run("custom_unknown_non_explicit_fallback", func(t *testing.T) {
		res, err := ResolvePromptTemplate(ctx, sp, sec, "PROMPT-CUSTOM-UNSEEDED", false)
		require.NoError(t, err)
		assert.Equal(t, PromptTemplateSourceFallback, res.Source)
		assert.Contains(t, res.Title, "PROMPT-CUSTOM-UNSEEDED")
		assert.Contains(t, res.Body, "pre-subagent")
	})

	t.Run("explicit_missing_fails_closed", func(t *testing.T) {
		_, err := ResolvePromptTemplate(ctx, sp, sec, "PROMPT-DOES-NOT-EXIST", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found in CAS")
	})

	t.Run("explicit_empty_fails_closed", func(t *testing.T) {
		_, err := ResolvePromptTemplate(ctx, sp, sec, "   ", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "required")
	})

	t.Run("malformed_template_id_rejected", func(t *testing.T) {
		for _, bad := range []string{"../etc/passwd", "PROMPT BAD", "PROMPT;rm -rf"} {
			_, err := ResolvePromptTemplate(ctx, sp, sec, bad, false)
			require.Error(t, err, "expected error for %q", bad)
		}
	})

	t.Run("seeded_template_loads_from_CAS", func(t *testing.T) {
		sp.objs[BootTPMOrchestratorTemplateID] = map[string]any{
			objects.FieldKeyID:         BootTPMOrchestratorTemplateID,
			objects.FieldKeyKind:       objects.KindPromptTemplate,
			objects.FieldKeyTitle:      "Seeded TPM Boot",
			objects.FieldKeyStatus:     "active",
			objects.FieldKeyPromptBody: "SEEDED_BOOT_BODY_FROM_CAS",
		}

		res, err := ResolvePromptTemplate(ctx, sp, sec, "", false)
		require.NoError(t, err)
		assert.Equal(t, BootTPMOrchestratorTemplateID, res.TemplateID)
		assert.Equal(t, "Seeded TPM Boot", res.Title)
		assert.Equal(t, "SEEDED_BOOT_BODY_FROM_CAS", res.Body)
		assert.Equal(t, PromptTemplateSourceCAS, res.Source)
		assert.Empty(t, res.Warning)
	})

	t.Run("empty_prompt_body_behavior", func(t *testing.T) {
		sp.objs["PROMPT-EMPTY-BODY"] = map[string]any{
			objects.FieldKeyID:         "PROMPT-EMPTY-BODY",
			objects.FieldKeyKind:       objects.KindPromptTemplate,
			objects.FieldKeyStatus:     "active",
			objects.FieldKeyPromptBody: "   ",
		}

		_, err := ResolvePromptTemplate(ctx, sp, sec, "PROMPT-EMPTY-BODY", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty")

		res, err := ResolvePromptTemplate(ctx, sp, sec, "PROMPT-EMPTY-BODY", false)
		require.NoError(t, err)
		assert.Equal(t, PromptTemplateSourceFallback, res.Source)
		assert.Contains(t, res.Warning, "empty")
	})

	t.Run("wrong_kind_behavior", func(t *testing.T) {
		sp.objs["BLI-NOT-A-PROMPT"] = map[string]any{
			objects.FieldKeyID:     "BLI-NOT-A-PROMPT",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyStatus: "planned",
		}

		_, err := ResolvePromptTemplate(ctx, sp, sec, "BLI-NOT-A-PROMPT", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected")

		res, err := ResolvePromptTemplate(ctx, sp, sec, "BLI-NOT-A-PROMPT", false)
		require.NoError(t, err)
		assert.Equal(t, PromptTemplateSourceFallback, res.Source)
		assert.True(t, strings.Contains(res.Warning, "instead of"))
	})
}
