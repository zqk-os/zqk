package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/testrunner"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ErrInvalidValidationCommand reports an agent.validation_command project setting
// that the command_exit_code verifier cannot run as written.
var ErrInvalidValidationCommand = errors.New("invalid agent.validation_command")

// The command_exit_code verifier splits the command on whitespace and runs it
// without a shell, so quoting, pipes, redirects, and expansions never work.
const validationCommandShellSyntax = ";|&<>()$`'\"\\\n\r"

const goModuleFileName = "go.mod"

type orchestrationValidationSource string

const (
	validationSourceTestCases      orchestrationValidationSource = "bound_test_cases"
	validationSourceProjectSetting orchestrationValidationSource = "project_setting"
	validationSourceGoModule       orchestrationValidationSource = "go_module"
)

// orchestrationValidation is the Validation Phase command resolved for one
// backlog item. An empty command means no validation is configured.
type orchestrationValidation struct {
	command     string
	source      orchestrationValidationSource
	testCaseIDs []string
	// skippedTestCases lists linked test cases that cannot run here, with reasons.
	skippedTestCases []string
}

func (v orchestrationValidation) configured() bool {
	return v.command != ""
}

func (v orchestrationValidation) description() string {
	switch v.source {
	case validationSourceTestCases:
		return fmt.Sprintf("Must pass the bound test case(s) %s.", strings.Join(v.testCaseIDs, ", "))
	case validationSourceProjectSetting:
		return "Must pass the project validation command (agent.validation_command)."
	default:
		return "Must pass targeted validation script."
	}
}

// orchestrationTestCaseIndex lists test cases once per orchestrate run so each
// backlog item can find the test cases bound to it. Draft-plane test cases are
// kept apart: `zqk test bind` can bind them, but they never gate a task.
type orchestrationTestCaseIndex struct {
	once  sync.Once
	cases validationTestCaseSet
	err   error
}

type validationTestCaseSet struct {
	listed []map[string]any
	drafts []map[string]any
}

func (idx *orchestrationTestCaseIndex) load(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string) (validationTestCaseSet, error) {
	idx.once.Do(func() {
		listed, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindTestCase})
		if err != nil {
			idx.err = errfmt.Newf("list test cases for task validation").Wrap(err)
			return
		}
		if listed != nil {
			idx.cases.listed = listed.Objects
		}
		draftIDs, err := storage.ListObjectDraftPlaneIDs(projectRoot, objects.KindTestCase)
		if err != nil {
			idx.err = errfmt.Newf("list draft test cases for task validation").Wrap(err)
			return
		}
		for _, id := range draftIDs {
			if tc, readErr := sp.Read(ctx, secCtx, id); readErr == nil && tc != nil {
				idx.cases.drafts = append(idx.cases.drafts, tc)
			}
		}
	})
	return idx.cases, idx.err
}

func (s *orchestratorState) validationTestCases(ctx context.Context) (validationTestCaseSet, error) {
	idx := s.testCases
	if idx == nil {
		idx = &orchestrationTestCaseIndex{}
	}
	return idx.load(ctx, s.sp, s.secCtx, s.proc.ProjectRoot())
}

// orchestratedPersonaRunsValidation keeps the historical persona split: TPM and
// design personas get no Validation Phase step.
func orchestratedPersonaRunsValidation(personaID string) bool {
	lower := strings.ToLower(personaID)
	return !strings.Contains(lower, "tpm") && !strings.Contains(lower, "design")
}

// validationTestCaseSkipReason returns why tc cannot serve as the task's
// validation in projectRoot, or "" when `zqk test run` can execute it.
func validationTestCaseSkipReason(tc map[string]any, projectRoot string) string {
	if tc == nil {
		return "not found"
	}
	if strings.EqualFold(objects.GetString(tc, objects.FieldKeyScope), "manual") {
		return "manual scope"
	}
	switch status := strings.ToLower(koi.Status(tc)); status {
	case objects.ObjectStatusArchived, objects.ObjectStatusDeprecated, objects.ObjectStatusSuperseded,
		objects.ObjectStatusRejected, objects.ObjectStatusCancelled:
		return "status " + status
	}
	invocations, err := testrunner.ResolveInvocations(tc, projectRoot)
	if err != nil {
		return err.Error()
	}
	return testrunner.UnresolvedInvocationReason(invocations)
}

// boundTestCaseOnDraftPlane reports a test case that List now returns but that
// has not crossed into CAS. Bound draft-plane test cases never gate a task.
func boundTestCaseOnDraftPlane(projectRoot, id string, tc map[string]any) bool {
	if id != "" && storage.IsDraftPlaneOnly(projectRoot, objects.KindTestCase, id) {
		return true
	}
	return koi.GetBoolOr(tc, "draft", false)
}

func testCaseBoundToItem(tc map[string]any, itemID string, criteriaRefs []string) bool {
	if itemID != "" && slices.Contains(koi.GetStringSlice(tc, objects.FieldKeyBacklogItemRefs), itemID) {
		return true
	}
	for _, critID := range koi.GetStringSlice(tc, objects.FieldKeyCriteriaRefs) {
		if slices.Contains(criteriaRefs, critID) {
			return true
		}
	}
	return false
}

// boundValidationTestCases splits the test cases linked to item (its
// test_case_refs, its criteria's test_case_refs, and test cases bound back to the
// item or its criteria by `zqk test bind`) into runnable IDs and skipped
// "<id> (<reason>)" entries. Bound draft-plane test cases are always skipped.
func boundValidationTestCases(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string, item map[string]any, set validationTestCaseSet) (ids, skipped []string) {
	itemID := koi.ID(item)
	criteriaRefs := koi.GetStringSlice(item, objects.FieldKeyCriteriaRefs)
	byID := make(map[string]map[string]any, len(set.listed))
	draftIDs := make(map[string]bool, len(set.drafts))
	candidates := slices.Clone(koi.GetStringSlice(item, objects.FieldKeyTestCaseRefs))
	for _, tc := range set.listed {
		id := koi.ID(tc)
		if boundTestCaseOnDraftPlane(projectRoot, id, tc) {
			continue
		}
		byID[id] = tc
		if testCaseBoundToItem(tc, itemID, criteriaRefs) {
			candidates = append(candidates, id)
		}
	}
	for _, tc := range set.drafts {
		id := koi.ID(tc)
		if _, onCAS := byID[id]; onCAS || !testCaseBoundToItem(tc, itemID, criteriaRefs) {
			continue
		}
		draftIDs[id] = true
		candidates = append(candidates, id)
	}
	for _, critID := range criteriaRefs {
		if crit, err := sp.Read(ctx, secCtx, critID); err == nil && crit != nil {
			candidates = append(candidates, koi.GetStringSlice(crit, objects.FieldKeyTestCaseRefs)...)
		}
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)

	for _, id := range candidates {
		if draftIDs[id] || boundTestCaseOnDraftPlane(projectRoot, id, byID[id]) {
			skipped = append(skipped, fmt.Sprintf("%s (draft plane; promote it with `%s`)", id, paths.CLIInvocation("object promote "+id)))
			continue
		}
		tc, ok := byID[id]
		if !ok {
			if read, readErr := sp.Read(ctx, secCtx, id); readErr == nil {
				tc = read
			}
		}
		if reason := validationTestCaseSkipReason(tc, projectRoot); reason != "" {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", id, reason))
			continue
		}
		ids = append(ids, id)
	}
	return ids, skipped
}

// projectValidationCommand reads agent.validation_command from config/zqk.yaml
// (or config/zqk-local.yaml). It fails closed on shell syntax the verifier would
// pass through literally.
func projectValidationCommand(projectRoot string) (string, error) {
	cfg := config.LoadForRoot(projectRoot)
	if cfg == nil || cfg.Agent.ValidationCommand == nil {
		return "", nil
	}
	raw := *cfg.Agent.ValidationCommand
	if i := strings.IndexAny(raw, validationCommandShellSyntax); i >= 0 {
		return "", errfmt.Newf(
			"agent.validation_command %q uses shell syntax %q; the command is split on whitespace and run without a shell, so put pipelines or quoting in a script and name the script",
			raw, string(raw[i]),
		).Wrap(ErrInvalidValidationCommand)
	}
	return strings.Join(strings.Fields(raw), " "), nil
}

// resolveOrchestrationValidation picks the Validation Phase command for item:
// bound test cases first, then the project setting, then `agent validate` for Go
// modules. Otherwise no validation is configured.
func resolveOrchestrationValidation(ctx context.Context, state *orchestratorState, item map[string]any) (orchestrationValidation, error) {
	set, err := state.validationTestCases(ctx)
	if err != nil {
		return orchestrationValidation{}, err
	}
	projectRoot := state.proc.ProjectRoot()
	ids, skipped := boundValidationTestCases(ctx, state.sp, state.secCtx, projectRoot, item, set)
	resolved := orchestrationValidation{skippedTestCases: skipped}
	if len(ids) > 0 {
		resolved.command = paths.RewriteCanonicalCLIInvocations("./bin/zqk test run " + strings.Join(ids, " "))
		resolved.source = validationSourceTestCases
		resolved.testCaseIDs = ids
		return resolved, nil
	}
	command, err := projectValidationCommand(projectRoot)
	if err != nil {
		return orchestrationValidation{}, err
	}
	switch {
	case command != "":
		resolved.command, resolved.source = command, validationSourceProjectSetting
	case projectRoot != "" && fileutil.Exists(filepath.Join(projectRoot, goModuleFileName)):
		resolved.command = paths.RewriteCanonicalCLIInvocations("./bin/zqk agent validate")
		resolved.source = validationSourceGoModule
	}
	return resolved, nil
}

func reportUnconfiguredValidation(ctx context.Context, state *orchestratorState, itemID, title string, skipped []string) {
	var msg strings.Builder
	fmt.Fprintf(&msg, strutil.GlyphInfo+"  No validation configured for '%s' (%s): no runnable bound test case, no agent.validation_command project setting, and no go.mod. The task has no Validation Phase step; bind a test case with `%s` or set agent.validation_command in config/zqk.yaml.\n",
		title, itemID, paths.CLIInvocation("test bind <TST-id> --bli "+itemID))
	for _, entry := range skipped {
		fmt.Fprintf(&msg, "   - skipped linked test case %s\n", entry)
	}
	if !state.output.humanFormat(state.cmd) {
		// A status line would corrupt structured output, so the notice rides in the result.
		notice := map[string]any{objects.FieldKeyID: itemID, objects.FieldKeyTitle: title}
		if len(skipped) > 0 {
			notice[validationNoticeSkippedKey] = skipped
		}
		state.validationNotices.add(notice)
		return
	}
	writeOrchestrateStatusMessage(ctx, state, msg.String())
}

func orchestrateHumanFormat(format cli.OutputFormat) bool {
	return format == "" || format == cli.FormatTable || format == "text"
}

const (
	validationNoticesKey       = "validation_not_configured"
	validationNoticeSkippedKey = "skipped_test_cases"
)

// orchestrationValidationNotices collects unconfigured-validation notices for
// structured output; workers on the execute path add to it concurrently.
type orchestrationValidationNotices struct {
	mu      sync.Mutex
	entries []map[string]any
}

func (n *orchestrationValidationNotices) add(notice map[string]any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.entries = append(n.entries, notice)
}

func (n *orchestrationValidationNotices) snapshot() []map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.entries)
}

// attachTo adds the collected notices to a structured orchestrate result.
func (n *orchestrationValidationNotices) attachTo(result map[string]any) {
	if notices := n.snapshot(); len(notices) > 0 && result != nil {
		result[validationNoticesKey] = notices
	}
}

// buildValidatedOrchestratedAgentTask resolves the item's validation and builds
// the agent_task. reuse suppresses the unconfigured-validation report because a
// reused task keeps its existing steps.
func buildValidatedOrchestratedAgentTask(
	ctx context.Context,
	state *orchestratorState,
	kItem koi.Inspector,
	itemID, personaID, title string,
	envelope *agentprompt.TaskEnvelope,
	reuse bool,
) (map[string]any, error) {
	var validation orchestrationValidation
	if orchestratedPersonaRunsValidation(personaID) {
		resolved, err := resolveOrchestrationValidation(ctx, state, kItem.Raw())
		if err != nil {
			return nil, errfmt.Newf("resolve validation for '%s'", title).Wrap(err)
		}
		validation = resolved
		if !validation.configured() && !reuse {
			reportUnconfiguredValidation(ctx, state, itemID, title, validation.skippedTestCases)
		}
	}
	return buildOrchestratedAgentTaskObject(state, kItem, itemID, personaID, fmt.Sprintf("Execute Task: %s", title), envelope, validation), nil
}
