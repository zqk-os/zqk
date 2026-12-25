package system

import (
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const defaultPromptTemplatesRelDir = "scripts/default_prompt_templates"

// SeedDefaultPromptTemplatesPack creates community-default CAP stage prompt_template
// objects (PROMPT-CAP-STAGE-*) after greenfield init so CAP stage wakes resolve
// canonical kernel templates rather than relying only on inline fallbacks.
// Idempotent: skips when a prompt_template with the same stable ID already exists.
func SeedDefaultPromptTemplatesPack(projectRoot string, logger logging.Logger) (created int, err error) {
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	sp, secCtx, err := initSeedingStorage(ctx, projectRoot, "default prompt templates")
	if err != nil {
		return 0, err
	}
	defer shutdownSeedingStorage(sp, true)
	if storage.GetCacheOperationHandler() == nil {
		storage.SetCacheOperationHandler(func(cacheCtx *pkgctx.CacheContext) error {
			if cacheCtx.Operation == pkgctx.CacheOperationUpdate || cacheCtx.Operation == pkgctx.CacheOperationInvalidateAndUpdate {
				if err := UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath); err != nil {
					logging.LogSwallowedError(err)
				}
			}
			return nil
		})
	}

	tmpls, terr := loadYAMLTemplates(projectRoot, defaultPromptTemplatesRelDir, func() []map[string]any { return nil })
	if terr != nil {
		return 0, terr
	}
	if len(tmpls) == 0 {
		return 0, nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	created, err = seedKindTemplates(ctx, sp, secCtx, tmpls, objects.KindPromptTemplate, objects.ObjectStatusActive, now, logger)
	if err != nil {
		return created, err
	}
	if logger != nil {
		if created > 0 {
			logging.Fluent(logger).Info("Seeded default prompt templates pack").
				Int("created", created).
				Log()
		} else {
			logging.Fluent(logger).Info("Default prompt templates pack already satisfied; zero objects created").
				Log()
		}
	}
	return created, nil
}
