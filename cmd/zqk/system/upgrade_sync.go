package system

import (
	"context"
	"maps"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SyncSeededJobsResult summarizes built-in scheduler_job refresh status on upgrade.
type SyncSeededJobsResult struct {
	Updated  []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	Outdated []string `json:"outdated,omitempty" yaml:"outdated,omitempty"`
	UpToDate []string `json:"up_to_date,omitempty" yaml:"up_to_date,omitempty"`
	Skipped  []string `json:"skipped,omitempty" yaml:"skipped,omitempty"`
}

// SyncSeededObjectsResult summarizes missing built-in policy and prompt_template backfill status.
type SyncSeededObjectsResult struct {
	PoliciesBackfilled []string `json:"policies_backfilled,omitempty" yaml:"policies_backfilled,omitempty"`
	PoliciesMissing    []string `json:"policies_missing,omitempty" yaml:"policies_missing,omitempty"`
	PromptsBackfilled  []string `json:"prompts_backfilled,omitempty" yaml:"prompts_backfilled,omitempty"`
	PromptsMissing     []string `json:"prompts_missing,omitempty" yaml:"prompts_missing,omitempty"`
}

// readUpgradeTemplateData prefers the embedded bootstrap archive from the running binary so
// upgraded workspaces receive refreshed built-in templates even when project-local scripts/
// still hold an older release's files. Falls back to disk when the archive omits the file.
func readUpgradeTemplateData(templatePath, templateFile string) ([]byte, error) {
	if data, err := bootstrap.ReadEmbeddedFile(templateFile); err == nil && len(data) > 0 {
		return data, nil
	}
	return fileutil.ReadFile(templatePath)
}

func hasInitializedProcessDir(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return false
	}
	st, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProcessDir))
	return err == nil && st.IsDir()
}

func shutdownSeedingStorage(sp storage.ObjectStorageProvider, flushCaches bool) {
	if sp != nil {
		logging.LogSwallowedError(sp.Shutdown(context.Background()))
	}
	if flushCaches {
		FlushPendingObjectIDCachePersist()
		storage.FlushPendingReverseReferenceIndexPersist()
		storage.FlushPendingHighVolumeEventCachePersist()
	}
}

func storageObjectExistsBestEffort(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) bool {
	exists, err := sp.Exists(ctx, secCtx, id)
	if err != nil {
		logging.LogSwallowedError(err)
	}
	return exists
}

// SyncSeededSchedulerJobs compares existing built-in seeded scheduler_job objects in projectRoot
// against the embedded bootstrap definitions and refreshes stale built-in command_args
// (e.g. SCH-autofix-run missing --auto-remedy --ignore-warnings, SCH-improvement-report with
// deprecated --emit-events). User-customized jobs are never clobbered.
func SyncSeededSchedulerJobs(projectRoot string, dryRun bool) (*SyncSeededJobsResult, error) {
	if !hasInitializedProcessDir(projectRoot) {
		return &SyncSeededJobsResult{}, nil
	}
	if abs, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = abs
	}
	storage.BuildPathAliasCacheForProject(projectRoot)
	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, projectRoot, "sync seeded scheduler jobs")
	if err != nil {
		return nil, err
	}
	defer shutdownSeedingStorage(sp, !dryRun)

	return syncSeededSchedulerJobsWithProvider(ctx, sp, secCtx, projectRoot, dryRun)
}

func syncSeededSchedulerJobsWithProvider(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	dryRun bool,
) (*SyncSeededJobsResult, error) {
	cfg, err := config.NewSchedulerMaintenanceLoader(projectRoot).Load()
	if err != nil {
		return nil, errfmt.Newf("load scheduler maintenance config").Wrap(err)
	}

	listCtx, cancel := context.WithTimeout(ctx, ensureJobsListTimeout)
	defer cancel()
	qr, err := sp.List(listCtx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: objects.KindSchedulerJob, Limit: 0})
	if err != nil {
		return nil, errfmt.Newf("list scheduler_job").Wrap(err)
	}
	existingByID := make(map[string]map[string]any, len(qr.Objects))
	for _, obj := range qr.Objects {
		if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
			existingByID[id] = obj
		}
	}

	res := &SyncSeededJobsResult{}
	for _, entry := range cfg.RequiredJobs {
		if entry.ID == emptyValue || entry.TemplateFile == emptyValue {
			continue
		}
		existing, ok := existingByID[entry.ID]
		if !ok {
			continue
		}
		templatePath := filepath.Join(projectRoot, entry.TemplateFile)
		data, rerr := readUpgradeTemplateData(templatePath, entry.TemplateFile)
		if rerr != nil {
			continue
		}
		_, _, _, tmplCmd, tmplCmdArgs, perr := parseTemplateSyncFields(data)
		if perr != nil || len(tmplCmdArgs) == 0 {
			continue
		}
		existingCmd := objects.StringField(existing, objects.FieldKeyCommand)
		existingArgs := stringSliceFromAny(existing[objects.FieldKeyCommandArgs])
		if existingCmd == tmplCmd && commandArgsEqual(existingArgs, tmplCmdArgs) {
			res.UpToDate = append(res.UpToDate, entry.ID)
			continue
		}
		if !isRefreshableBuiltinJob(entry.ID, existingCmd, existingArgs, tmplCmd, tmplCmdArgs) {
			res.Skipped = append(res.Skipped, entry.ID)
			continue
		}
		if dryRun {
			res.Outdated = append(res.Outdated, entry.ID)
			continue
		}
		updateCtx, updateCancel := context.WithTimeout(ctx, 20*time.Second)
		uerr := sp.Update(updateCtx, secCtx, entry.ID, map[string]any{
			objects.FieldKeyCommandArgs: tmplCmdArgs,
		})
		updateCancel()
		if uerr != nil {
			return res, errfmt.Newf("refresh scheduler_job %s", entry.ID).Wrap(uerr)
		}
		res.Updated = append(res.Updated, entry.ID)
	}

	sort.Strings(res.Updated)
	sort.Strings(res.Outdated)
	sort.Strings(res.UpToDate)
	sort.Strings(res.Skipped)
	return res, nil
}

// isRefreshableBuiltinJob returns true only when existingCmd/existingArgs match a known built-in
// shell wrapper invocation for the same zqk subcommand as the embedded template, ensuring
// user-customized commands, extra shell lines, or custom scripts are never overwritten.
func isRefreshableBuiltinJob(jobID, existingCmd string, existingArgs []string, tmplCmd string, tmplCmdArgs []string) bool {
	if existingCmd != tmplCmd || len(existingArgs) != 2 || len(tmplCmdArgs) != 2 {
		return false
	}
	if existingArgs[0] != "-c" || tmplCmdArgs[0] != "-c" {
		return false
	}
	existingLine, ok := extractSingleBuiltinCommandLine(existingArgs[1])
	if !ok {
		return false
	}
	tmplLine, ok := extractSingleBuiltinCommandLine(tmplCmdArgs[1])
	if !ok {
		return false
	}
	if hasShellChaining(existingLine) {
		return false
	}
	existingNorm := normalizeBuiltinZQKCommand(existingLine)
	tmplNorm := normalizeBuiltinZQKCommand(tmplLine)
	subcmdPrefix := extractSubcommandPrefix(tmplNorm)
	if subcmdPrefix == emptyValue {
		return false
	}
	if existingNorm != subcmdPrefix && !strings.HasPrefix(existingNorm, subcmdPrefix+" ") {
		return false
	}
	if jobID == "SCH-autofix-run" && !strings.Contains(existingNorm, "--auto-fix") {
		return false
	}
	return true
}

func extractSingleBuiltinCommandLine(script string) (string, bool) {
	var cmdLines []string
	for _, raw := range strings.Split(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == emptyValue || strings.HasPrefix(line, "#") {
			continue
		}
		if line == "set -e" || line == `ZQK="${ZQK_BIN:-zqk}"` || line == "ZQK=${ZQK_BIN:-zqk}" {
			continue
		}
		cmdLines = append(cmdLines, line)
	}
	if len(cmdLines) != 1 {
		return "", false
	}
	return cmdLines[0], true
}

func hasShellChaining(line string) bool {
	for _, tok := range []string{"&&", "||", ";", "|", ">", "<", "`", "$("} {
		if strings.Contains(line, tok) {
			return true
		}
	}
	return false
}

func normalizeBuiltinZQKCommand(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	first := strings.Trim(fields[0], `"'`)
	switch {
	case first == "$ZQK", first == "${ZQK}", first == "zqk", strings.HasSuffix(first, "/zqk"):
		fields[0] = "zqk"
	default:
		return ""
	}
	return strings.Join(fields, " ")
}

func extractSubcommandPrefix(normCmd string) string {
	fields := strings.Fields(normCmd)
	if len(fields) < 2 || fields[0] != "zqk" {
		return ""
	}
	var prefix []string
	for _, f := range fields {
		if strings.HasPrefix(f, "-") {
			break
		}
		prefix = append(prefix, f)
	}
	if len(prefix) < 2 {
		return ""
	}
	return strings.Join(prefix, " ")
}

// SyncSeededPoliciesAndPrompts backfills any missing built-in policy (scripts/default_policies/*.yaml)
// and prompt_template (scripts/default_prompt_templates/*.yaml) objects on upgraded projects without
// overwriting existing or user-modified objects.
func SyncSeededPoliciesAndPrompts(projectRoot string, dryRun bool) (*SyncSeededObjectsResult, error) {
	if !hasInitializedProcessDir(projectRoot) {
		return &SyncSeededObjectsResult{}, nil
	}
	if abs, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = abs
	}
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	sp, secCtx, err := initSeedingStorage(ctx, projectRoot, "sync seeded policies and prompts")
	if err != nil {
		return nil, err
	}
	defer shutdownSeedingStorage(sp, !dryRun)

	if !dryRun && storage.GetCacheOperationHandler() == nil {
		storage.SetCacheOperationHandler(func(cacheCtx *pkgctx.CacheContext) error {
			if cacheCtx.Operation == pkgctx.CacheOperationUpdate || cacheCtx.Operation == pkgctx.CacheOperationInvalidateAndUpdate {
				logging.LogSwallowedError(UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath))
			}
			return nil
		})
	}

	res := &SyncSeededObjectsResult{}
	now := time.Now().UTC().Format(time.RFC3339)

	if err := syncMissingPolicies(ctx, sp, secCtx, projectRoot, dryRun, now, res); err != nil {
		return res, err
	}
	if err := syncMissingPrompts(ctx, sp, secCtx, projectRoot, dryRun, now, res); err != nil {
		return res, err
	}

	sort.Strings(res.PoliciesBackfilled)
	sort.Strings(res.PoliciesMissing)
	sort.Strings(res.PromptsBackfilled)
	sort.Strings(res.PromptsMissing)
	return res, nil
}

func syncMissingPolicies(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	dryRun bool,
	now string,
	res *SyncSeededObjectsResult,
) error {
	templates, err := loadEmbeddedFirstYAMLTemplates(projectRoot, defaultPoliciesRelDir, loadDefaultPolicyTemplates)
	if err != nil {
		return err
	}
	existingTitles, err := listExistingPolicyTitles(ctx, sp, secCtx)
	if err != nil {
		existingTitles = map[string]bool{}
	}

	for _, tmpl := range templates {
		title := objects.GetString(tmpl, objects.FieldKeyTitle)
		if title == emptyValue {
			continue
		}
		id := objects.GetString(tmpl, objects.FieldKeyID)
		if id == emptyValue {
			id = stableDefaultPolicyID(title)
		}
		if existingTitles[strings.ToLower(title)] || storage.DraftPlaneHasTitle(projectRoot, objects.KindPolicy, title) {
			continue
		}
		if storageObjectExistsBestEffort(ctx, sp, secCtx, id) {
			continue
		}
		if dryRun {
			res.PoliciesMissing = append(res.PoliciesMissing, id)
			continue
		}
		obj := cloneTemplateWithDefaults(tmpl, objects.KindPolicy, id, objects.ObjectStatusActive, now)
		ensureDefaultPolicyDescription(obj)
		if cerr := sp.Create(ctx, secCtx, obj); cerr != nil {
			errLower := strings.ToLower(cerr.Error())
			if strings.Contains(errLower, "already exists") || strings.Contains(errLower, "duplicate") {
				continue
			}
			return errfmt.Newf("backfill default policy %s", id).Wrap(cerr)
		}
		res.PoliciesBackfilled = append(res.PoliciesBackfilled, id)
		existingTitles[strings.ToLower(title)] = true
	}
	return nil
}

func syncMissingPrompts(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	dryRun bool,
	now string,
	res *SyncSeededObjectsResult,
) error {
	templates, err := loadEmbeddedFirstYAMLTemplates(projectRoot, defaultPromptTemplatesRelDir, func(root string) ([]map[string]any, error) {
		return loadYAMLTemplates(root, defaultPromptTemplatesRelDir, func() []map[string]any { return nil })
	})
	if err != nil {
		return err
	}

	for _, tmpl := range templates {
		id := objects.GetString(tmpl, objects.FieldKeyID)
		if id == emptyValue {
			continue
		}
		if storageObjectExistsBestEffort(ctx, sp, secCtx, id) {
			continue
		}
		if dryRun {
			res.PromptsMissing = append(res.PromptsMissing, id)
			continue
		}
		obj := cloneTemplateWithDefaults(tmpl, objects.KindPromptTemplate, id, objects.ObjectStatusActive, now)
		if cerr := sp.Create(ctx, secCtx, obj); cerr != nil {
			errLower := strings.ToLower(cerr.Error())
			if strings.Contains(errLower, "already exists") || strings.Contains(errLower, "duplicate") {
				continue
			}
			return errfmt.Newf("backfill default prompt_template %s", id).Wrap(cerr)
		}
		res.PromptsBackfilled = append(res.PromptsBackfilled, id)
	}
	return nil
}

func loadEmbeddedFirstYAMLTemplates(
	projectRoot, relDir string,
	fallback func(string) ([]map[string]any, error),
) ([]map[string]any, error) {
	if embedded, err := bootstrap.ReadEmbeddedDir(relDir); err == nil && len(embedded) > 0 {
		names := make([]string, 0, len(embedded))
		for name := range embedded {
			if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		out := make([]map[string]any, 0, len(names))
		for _, name := range names {
			var obj map[string]any
			if uerr := yaml.Unmarshal(embedded[name], &obj); uerr != nil {
				return nil, errfmt.Newf("parse embedded %s/%s", relDir, name).Wrap(uerr)
			}
			out = append(out, obj)
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return fallback(projectRoot)
}

func cloneTemplateWithDefaults(tmpl map[string]any, kind, id, defaultStatus, now string) map[string]any {
	obj := maps.Clone(tmpl)
	if obj == nil {
		obj = map[string]any{}
	}
	obj[objects.FieldKeyKind] = kind
	obj[objects.FieldKeyID] = id
	if objects.GetString(obj, objects.FieldKeySchemaVersion) == emptyValue {
		obj[objects.FieldKeySchemaVersion] = objects.DefaultSchemaVersion
	}
	if objects.GetString(obj, objects.FieldKeyStatus) == emptyValue {
		obj[objects.FieldKeyStatus] = defaultStatus
	}
	if objects.GetString(obj, objects.FieldKeyCreatedAt) == emptyValue {
		obj[objects.FieldKeyCreatedAt] = now
	}
	if objects.GetString(obj, objects.FieldKeyUpdatedAt) == emptyValue {
		obj[objects.FieldKeyUpdatedAt] = now
	}
	if objects.GetString(obj, objects.FieldKeyCreatedBy) == emptyValue {
		obj[objects.FieldKeyCreatedBy] = pkgctx.SystemAccountID
	}
	if objects.GetString(obj, objects.FieldKeyUpdatedBy) == emptyValue {
		obj[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
	}
	return obj
}
