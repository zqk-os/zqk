package sync

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	systemcmd "github.com/zqk-os/zqk/cmd/zqk/system"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

// SyncAllResult is the unified summary emitted by `zqk sync all`.
type SyncAllResult struct {
	DryRun             bool     `json:"dry_run" yaml:"dry_run"`
	SpecsUpdated       int      `json:"specs_updated" yaml:"specs_updated"`
	SpecsOutdated      int      `json:"specs_outdated,omitempty" yaml:"specs_outdated,omitempty"`
	SpecsUpToDate      int      `json:"specs_up_to_date" yaml:"specs_up_to_date"`
	HooksUpdated       int      `json:"hooks_updated" yaml:"hooks_updated"`
	HooksOutOfSync     int      `json:"hooks_out_of_sync,omitempty" yaml:"hooks_out_of_sync,omitempty"`
	JobsUpdated        int      `json:"jobs_updated" yaml:"jobs_updated"`
	JobsOutdated       int      `json:"jobs_outdated,omitempty" yaml:"jobs_outdated,omitempty"`
	PoliciesBackfilled int      `json:"policies_backfilled" yaml:"policies_backfilled"`
	PoliciesMissing    int      `json:"policies_missing,omitempty" yaml:"policies_missing,omitempty"`
	PromptsBackfilled  int      `json:"prompts_backfilled" yaml:"prompts_backfilled"`
	PromptsMissing     int      `json:"prompts_missing,omitempty" yaml:"prompts_missing,omitempty"`
	SkillsUpdated      int      `json:"skills_updated" yaml:"skills_updated"`
	SkillsOutdated     int      `json:"skills_outdated,omitempty" yaml:"skills_outdated,omitempty"`
	UpdatedSpecs       []string `json:"updated_specs,omitempty" yaml:"updated_specs,omitempty"`
	UpdatedHooks       []string `json:"updated_hooks,omitempty" yaml:"updated_hooks,omitempty"`
	UpdatedJobs        []string `json:"updated_jobs,omitempty" yaml:"updated_jobs,omitempty"`
	OutdatedJobs       []string `json:"outdated_jobs,omitempty" yaml:"outdated_jobs,omitempty"`
	BackfilledPolicies []string `json:"backfilled_policies,omitempty" yaml:"backfilled_policies,omitempty"`
	MissingPolicies    []string `json:"missing_policies,omitempty" yaml:"missing_policies,omitempty"`
	BackfilledPrompts  []string `json:"backfilled_prompts,omitempty" yaml:"backfilled_prompts,omitempty"`
	MissingPrompts     []string `json:"missing_prompts,omitempty" yaml:"missing_prompts,omitempty"`
	UpdatedSkills      []string `json:"updated_skills,omitempty" yaml:"updated_skills,omitempty"`
	OutdatedSkills     []string `json:"outdated_skills,omitempty" yaml:"outdated_skills,omitempty"`
	OK                 bool     `json:"ok" yaml:"ok"`
}

func newSyncAllCmd() *cobra.Command {
	return configureSyncSubcommand(bldr.NewSyncAllCommandBuilder(), runSyncAll)
}

func runSyncAll(cmd *cobra.Command, _ []string) error {
	projectRoot, dryRun, err := resolveSyncRootAndDryRun(cmd)
	if err != nil {
		return err
	}

	specsRes, err := bootstrap.SyncBuiltinSpecs(projectRoot, bootstrap.SyncSpecsOptions{
		DryRun: dryRun,
	})
	if err != nil {
		return errfmt.Newf("sync built-in specs").Wrap(err)
	}

	hooksRes, hooksErr := executeSyncHooks(projectRoot, syncHooksOptions{
		dryRun: dryRun,
	})

	jobsRes, err := systemcmd.SyncSeededSchedulerJobs(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync built-in scheduler jobs").Wrap(err)
	}

	seededRes, err := systemcmd.SyncSeededPoliciesAndPrompts(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync built-in policies and prompts").Wrap(err)
	}

	skillsRes, err := systemcmd.SyncBuiltinSkills(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync built-in skills").Wrap(err)
	}

	specsOutOfSync := dryRun && len(specsRes.Outdated) > 0
	hooksOutOfSync := hooksErr != nil
	jobsOutOfSync := dryRun && len(jobsRes.Outdated) > 0
	policiesOutOfSync := dryRun && len(seededRes.PoliciesMissing) > 0
	promptsOutOfSync := dryRun && len(seededRes.PromptsMissing) > 0
	skillsOutOfSync := dryRun && len(skillsRes.Outdated) > 0
	ok := !specsOutOfSync && !hooksOutOfSync && !jobsOutOfSync && !policiesOutOfSync && !promptsOutOfSync && !skillsOutOfSync

	summary := SyncAllResult{
		DryRun:             dryRun,
		SpecsUpdated:       len(specsRes.Updated),
		SpecsOutdated:      len(specsRes.Outdated),
		SpecsUpToDate:      len(specsRes.UpToDate),
		HooksUpdated:       len(hooksRes.Updated),
		HooksOutOfSync:     len(hooksRes.OutOfSync),
		JobsUpdated:        len(jobsRes.Updated),
		JobsOutdated:       len(jobsRes.Outdated),
		PoliciesBackfilled: len(seededRes.PoliciesBackfilled),
		PoliciesMissing:    len(seededRes.PoliciesMissing),
		PromptsBackfilled:  len(seededRes.PromptsBackfilled),
		PromptsMissing:     len(seededRes.PromptsMissing),
		SkillsUpdated:      len(skillsRes.Updated),
		SkillsOutdated:     len(skillsRes.Outdated),
		UpdatedSpecs:       specsRes.Updated,
		UpdatedHooks:       hooksRes.Updated,
		UpdatedJobs:        jobsRes.Updated,
		OutdatedJobs:       jobsRes.Outdated,
		BackfilledPolicies: seededRes.PoliciesBackfilled,
		MissingPolicies:    seededRes.PoliciesMissing,
		BackfilledPrompts:  seededRes.PromptsBackfilled,
		MissingPrompts:     seededRes.PromptsMissing,
		UpdatedSkills:      skillsRes.Updated,
		OutdatedSkills:     skillsRes.Outdated,
		OK:                 ok,
	}

	if format := cli.GetFormat(cmd); isStructuredFormat(format) {
		if fmtErr := writeStructuredSyncOutput(cmd, format, summary); fmtErr != nil {
			return fmtErr
		}
	} else {
		printSyncAllTextSummary(cmd, dryRun, summary, specsOutOfSync, hooksOutOfSync, jobsOutOfSync, policiesOutOfSync, promptsOutOfSync, skillsOutOfSync)
	}

	return collectSyncAllDriftError(summary, hooksErr, specsOutOfSync, hooksOutOfSync, jobsOutOfSync, policiesOutOfSync, promptsOutOfSync, skillsOutOfSync)
}

func printSyncAllTextSummary(
	cmd *cobra.Command,
	dryRun bool,
	summary SyncAllResult,
	specsOutOfSync, hooksOutOfSync, jobsOutOfSync, policiesOutOfSync, promptsOutOfSync, skillsOutOfSync bool,
) {
	mode := "sync"
	if dryRun {
		mode = "dry-run"
	}
	cmd.Printf("Unified %s summary: specs_updated=%d hooks_updated=%d jobs_updated=%d policies_backfilled=%d prompts_backfilled=%d skills_updated=%d ok=%t\n",
		mode, summary.SpecsUpdated, summary.HooksUpdated, summary.JobsUpdated, summary.PoliciesBackfilled, summary.PromptsBackfilled, summary.SkillsUpdated, summary.OK)
	syncAllHint := paths.CLIInvocation("sync all")
	if specsOutOfSync {
		cmd.Printf("  specs out of date: %d (run '%s')\n", summary.SpecsOutdated, syncAllHint)
	}
	if hooksOutOfSync {
		cmd.Printf("  hooks out of sync: %d (run '%s')\n", summary.HooksOutOfSync, syncAllHint)
	}
	if jobsOutOfSync {
		cmd.Printf("  built-in scheduler jobs stale: %d (%s; run '%s')\n", summary.JobsOutdated, strings.Join(summary.OutdatedJobs, ", "), syncAllHint)
	}
	if policiesOutOfSync {
		cmd.Printf("  built-in policies missing: %d (%s; run '%s')\n", summary.PoliciesMissing, strings.Join(summary.MissingPolicies, ", "), syncAllHint)
	}
	if promptsOutOfSync {
		cmd.Printf("  built-in prompt templates missing: %d (%s; run '%s')\n", summary.PromptsMissing, strings.Join(summary.MissingPrompts, ", "), syncAllHint)
	}
	if skillsOutOfSync {
		cmd.Printf("  built-in skills outdated: %d (%s; run '%s')\n", summary.SkillsOutdated, strings.Join(summary.OutdatedSkills, ", "), syncAllHint)
	}
}

func collectSyncAllDriftError(
	summary SyncAllResult,
	hooksErr error,
	specsOutOfSync, hooksOutOfSync, jobsOutOfSync, policiesOutOfSync, promptsOutOfSync, skillsOutOfSync bool,
) error {
	var driftReasons []string
	if specsOutOfSync {
		driftReasons = append(driftReasons, fmt.Sprintf("%d built-in spec file(s) out of date", summary.SpecsOutdated))
	}
	if hooksOutOfSync {
		if len(driftReasons) == 0 && !jobsOutOfSync && !policiesOutOfSync && !promptsOutOfSync && !skillsOutOfSync {
			return hooksErr
		}
		driftReasons = append(driftReasons, "git hooks out of sync")
	}
	if jobsOutOfSync {
		driftReasons = append(driftReasons, fmt.Sprintf("%d built-in scheduler job(s) stale", summary.JobsOutdated))
	}
	if policiesOutOfSync {
		driftReasons = append(driftReasons, fmt.Sprintf("%d built-in policy object(s) missing", summary.PoliciesMissing))
	}
	if promptsOutOfSync {
		driftReasons = append(driftReasons, fmt.Sprintf("%d built-in prompt_template object(s) missing", summary.PromptsMissing))
	}
	if skillsOutOfSync {
		driftReasons = append(driftReasons, fmt.Sprintf("%d built-in skill(s) outdated", summary.SkillsOutdated))
	}
	if len(driftReasons) > 0 {
		return errfmt.Errorf("%s", strings.Join(driftReasons, "; "))
	}
	return nil
}
