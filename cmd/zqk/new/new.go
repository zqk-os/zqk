package newcmd

import (
	"context"
	"fmt"
	"github.com/zqk-os/zqk/pkg/quick"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/cmd/zqk/workflow"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scenario"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	"github.com/zqk-os/zqk/pkg/telemetry"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	emptyValue          = ""
	commandSpecFilePerm = paths.FilePerm644

	// criteriaCategoryFlag is the --category flag bound on `zqk new criteria`.
	criteriaCategoryFlag = "category"
	// defaultCriteriaCategory is applied when criteria are minted without an
	// explicit category (GH-949; criteria ontology requires category).
	defaultCriteriaCategory = "functional"
)

func newRootIntro() string {
	return "Mint instances (`new object --title`) onto the draft plane; command DNA: `new command-spec`; YAML scaffolds: `" + paths.CLIUsage("object", "template") + " <kind>`. Bundles/object-specs/swarms still use .zqk/drafts/."
}

// NewNewCmd is the `zqk new` command tree. Root long/short help and subcommands are spec-driven;
// see .zqk/cli/specs/new/root_command.yaml and sibling *_command.yaml files;
// pkg/cli/bldr_cli_cmd_v1/new_*_command_builder.go (zqk system generate-command-builders --overwrite).
func NewNewCmd() *cobra.Command {
	root := bldr_cli_cmd_v1.NewNewRootCommandBuilder()
	// retire stale internal-create help until new_* builders regenerate from specs.
	root.Long = strings.ReplaceAll(root.Long,
		paths.CLIUsage("internal", "create")+" <kind>",
		paths.CLIUsage("object", "create")+" <kind> --internal",
	)
	root.Long = strings.ReplaceAll(root.Long,
		"(privileged kinds; same last-draft pointer)",
		"(elevated kinds; Enterprise license or zqk-admin)",
	)
	if root.Long != "" {
		root.Long = newRootIntro() + "\n\n" + root.Long
	} else {
		root.Long = newRootIntro()
	}
	root.PersistentPreRunE = runNewKindValidatePreRun
	root.AddCommand(newObjectCmd())
	root.AddCommand(newObjectSpecKindCmd())
	root.AddCommand(newCommandSpecCmd())
	root.AddCommand(newBundleCmd())
	root.AddCommand(newSwarmCmd())

	// First-class kind convenience commands: zqk new <kind> [--title "..."]
	root.AddCommand(newKindConvenienceCmd(objects.KindGoal))
	root.AddCommand(newKindConvenienceCmd(objects.KindVision, "vis"))
	root.AddCommand(newKindConvenienceCmd(objects.KindMission, "mis"))
	root.AddCommand(newKindConvenienceCmd(objects.KindRoadmap))
	root.AddCommand(newKindConvenienceCmd(objects.KindWorkstream, "ws"))
	root.AddCommand(newKindConvenienceCmd(objects.KindEpic))
	root.AddCommand(newKindConvenienceCmd(objects.KindPriorityPlan, "plan", "pri"))
	root.AddCommand(newKindConvenienceCmd(objects.KindRequirement, "req"))
	root.AddCommand(newKindConvenienceCmd(objects.KindCriteria, "crit"))
	root.AddCommand(newKindConvenienceCmd(objects.KindTestCase, "tst", "tc"))
	root.AddCommand(newKindConvenienceCmd(objects.KindBacklogItem, "bli"))
	root.AddCommand(newKindConvenienceCmd(objects.KindMilestone, "mil"))
	root.AddCommand(newKindConvenienceCmd(objects.KindTechnicalDebt, "td", "techdebt"))
	root.AddCommand(newKindConvenienceCmd(objects.KindPolicy))
	root.AddCommand(newKindConvenienceCmd(objects.KindQuestion, "que"))
	root.AddCommand(newKindConvenienceCmd(objects.KindDecision, "dec"))
	return root
}

func newKindConvenienceCmd(kind string, aliases ...string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     kind,
		Aliases: aliases,
		Short:   fmt.Sprintf("Mint a %s object onto the draft plane", kind),
	}
	cli.BindAsyncProgress(cmd, func(c *cobra.Command, args []string) error {
		return runNewObject(c, append([]string{kind}, args...))
	})
	cmd.Flags().StringP("output", "o", "", "Also write the minted object YAML to this path, or '-' for stdout")
	cmd.Flags().StringP("title", "t", "", "Object title")
	cmd.Flags().StringP("description", "d", "", "Object description")
	cmd.Flags().StringP("content", "c", "", "Inline content/body for description")
	cmd.Flags().String("file", "", "File to read title/description from")
	if kind == objects.KindCriteria {
		cmd.Flags().String("category", "functional", "Criteria category (default: functional)")
	}
	if kind == objects.KindPolicy {
		cmd.Flags().String("body", "", "Policy body content (defaults to --description/--content or --title)")
		cmd.Flags().String("category", "code_quality", "Policy category (default: code_quality)")
		cmd.Flags().String("policy-type", "standard", "Policy type (default: standard)")
	}
	if kind == objects.KindVision {
		cmd.Flags().String("narrative", "", "Vision narrative statement (defaults to --description/--content or --title)")
	}
	if kind == objects.KindMission {
		cmd.Flags().String("mission-statement", "", "Mission statement (defaults to --description/--content or --title)")
	}
	if kind == objects.KindWorkstream {
		cmd.Flags().String("owner", "", "Owner account ID (ACC-*; defaults to active account or ACC-SYSTEM)")
		cmd.Flags().String("entry-point", "", "Canonical doc or entry point describing the workstream")
	}
	cmd.Flags().String("req", "", "Parent requirement id (sets requirement_refs; required for backlog_item with --promote/--cas unless --goal)")
	cmd.Flags().String("goal", "", "Parent goal id (sets goal_refs; required for backlog_item with --promote/--cas unless --req)")
	if cmd.Flags().Lookup("estimated-effort") == nil {
		cmd.Flags().String("estimated-effort", "", "Estimated effort duration (e.g. 2h, 30m; required when effort-aware objects enter in_progress)")
	}
	if cmd.Flags().Lookup("effort") == nil {
		cmd.Flags().String("effort", "", "Alias for --estimated-effort")
	}
	cmd.Flags().Bool("promote", false, "Enqueue background object promote after mint")
	cmd.Flags().Bool("cas", false, "Directly materialize the object into CAS storage")
	cmd.Flags().Bool("trace-pipeline", false, "Auto-run workflow gen-trace-pipeline after mint (opt-in)")
	cmd.Flags().Bool("skip-trace-pipeline", false, "Deprecated: auto-run is disabled by default; trace pipeline is opt-in via --trace-pipeline")
	ensureRelationalFlags(cmd)
	hideUnsupportedRelationalFlags(cmd, kind)
	return cmd
}

func runNewKindValidatePreRun(cmd *cobra.Command, args []string) error {
	if cmd == nil || cmd.Annotations == nil {
		return nil
	}
	if strings.TrimSpace(cmd.Annotations[cli.AnnotationKeyObjectKindValidate]) != "" {
		return cli.ValidateAnnotatedKind(cli.KindAnnotKeysObject, cmd, args, nil)
	}
	return nil
}

func newObjectCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewNewObjectCommandBuilder()
	ensureRelationalFlags(cmd)
	cli.BindAsyncProgress(cmd, runNewObject)
	cli.EnsureCmdAnnotations(cmd)
	cmd.Annotations[cli.AnnotationKeyObjectKindValidate] = cli.KindValidatePositional0
	if cmd.Flags().Lookup("req") == nil {
		cmd.Flags().String("req", "", "Parent requirement id (sets requirement_refs; required for backlog_item with --promote/--cas unless --goal)")
	}
	if cmd.Flags().Lookup("goal") == nil {
		cmd.Flags().String("goal", "", "Parent goal id (sets goal_refs; required for backlog_item with --promote/--cas unless --req)")
	}
	if cmd.Flags().Lookup("estimated-effort") == nil {
		cmd.Flags().String("estimated-effort", "", "Estimated effort duration (e.g. 2h, 30m; required when effort-aware objects enter in_progress)")
	}
	if cmd.Flags().Lookup("effort") == nil {
		cmd.Flags().String("effort", "", "Alias for --estimated-effort")
	}
	if cmd.Flags().Lookup("output") == nil {
		cmd.Flags().StringP("output", "o", "", "Also write the minted object YAML to this path, or '-' for stdout")
	}
	if cmd.Flags().Lookup("narrative") == nil {
		cmd.Flags().String("narrative", "", "Vision narrative statement (defaults to --description/--content or --title)")
	}
	if cmd.Flags().Lookup("mission-statement") == nil {
		cmd.Flags().String("mission-statement", "", "Mission statement (defaults to --description/--content or --title)")
	}
	if cmd.Flags().Lookup("owner") == nil {
		cmd.Flags().String("owner", "", "Owner account ID (ACC-*; defaults to active account or ACC-SYSTEM for workstream)")
	}
	if cmd.Flags().Lookup("entry-point") == nil {
		cmd.Flags().String("entry-point", "", "Canonical doc or entry point describing the workstream")
	}
	return cmd
}

func runNewObject(cmd *cobra.Command, args []string) (err error) {
	_, endSpan := telemetry.GlobalManager().StartSpan(cmd.Context(), "zqk_new_object", map[string]string{"args": strings.Join(args, " ")})
	defer func() { endSpan(err) }()

	kind, ok := cli.KindCanonicalFromPRERun(cli.KindAnnotKeysObject, cmd)
	if !ok {
		var err error
		kind, err = objects.ResolveAndValidateKindForProject(cli.ResolveProjectRoot("."), args[0])
		if err != nil {
			return errfmt.Newf("invalid object kind").Wrap(err)
		}
	}
	title, _ := cmd.Flags().GetString("title")
	title = strings.TrimSpace(title)
	file, _ := cmd.Flags().GetString("file")
	content, _ := cmd.Flags().GetString("content")
	desc, _ := cmd.Flags().GetString("description")

	var body string
	if file != emptyValue || content != emptyValue {
		var err error
		body, title, err = readTitleAndBody(file, content, title)
		if err != nil {
			return err
		}
	}
	if body == emptyValue && desc != emptyValue {
		body = strings.TrimSpace(desc)
	}

	if kind == objects.KindCommandSpec {
		return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations("command_spec is file-authored CLI DNA; use `zqk new command-spec <command-path> --short ... --description ...`"))
	}
	if title == emptyValue {
		return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("title is required (pass --title, --file, or --content). For printable YAML only: zqk object template %s", kind)))
	}

	projectRoot := cli.ResolveProjectRoot(".")
	objData := map[string]any{
		objects.FieldKeyKind:  kind,
		objects.FieldKeyTitle: title,
	}
	if body != emptyValue {
		objData[objects.FieldKeyDescription] = body
	}
	applyCriteriaDefaultCategory(cmd, kind, objData)
	applyPolicyDefaults(cmd, kind, title, body, objData)
	applyStrategicStatementDefaults(cmd, kind, title, body, objData)
	if err := applyWorkstreamDefaults(cmd, kind, title, objData); err != nil {
		return err
	}
	// --req/--goal lineage refs are persisted by applyRelationalFlags, which
	// honours per-kind forbidden fields (GH-946); here they only gate CAS crossing.
	reqID, _ := cmd.Flags().GetString("req")
	goalID, _ := cmd.Flags().GetString("goal")
	reqID = strings.TrimSpace(reqID)
	goalID = strings.TrimSpace(goalID)
	effort, _ := cmd.Flags().GetString("estimated-effort")
	effort = strings.TrimSpace(effort)
	if effort == emptyValue {
		effort, _ = cmd.Flags().GetString("effort")
		effort = strings.TrimSpace(effort)
	}
	if effort != emptyValue {
		objData[objects.FieldKeyEstimatedEffort] = effort
	} else if kind == objects.KindAgentTask {
		objData[objects.FieldKeyEstimatedEffort] = "2h"
	}
	wantPromote, _ := cmd.Flags().GetBool("promote")
	wantCAS, _ := cmd.Flags().GetBool("cas")
	if kind == objects.KindBacklogItem && (wantPromote || wantCAS) && reqID == emptyValue && goalID == emptyValue {
		return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(
			"backlog_item crossing CAS requires a hierarchical parent: pass --req <REQ-*> or --goal <GOAL-*> (GH#963)"))
	}
	if kind == objects.KindAgentTask {
		if _, ok := objData[objects.FieldKeyArtifacts]; !ok {
			objData[objects.FieldKeyArtifacts] = []any{}
		}
	}
	inverseLinks, err := applyRelationalFlags(cmd, kind, objData)
	if err != nil {
		return err
	}
	if err := validateMintObjectQuality(cmd.Context(), kind, objData, wantCAS || wantPromote); err != nil {
		return err
	}
	if err := object.RunCreateWithData(cmd, kind, objData); err != nil {
		return err
	}
	id, _ := objData[objects.FieldKeyID].(string)
	if id == emptyValue {
		return errfmt.Errorf("mint succeeded but object id is empty")
	}
	if err := writeMintedObjectOutput(cmd, objData); err != nil {
		return err
	}

	if wantCAS || shouldAutoTracePipeline(cmd, kind) {
		if flushErr := FlushAndRefreshCASIndex(projectRoot, kind, id); flushErr != nil {
			return errfmt.Newf("flush CAS index for %s failed", id).Wrap(flushErr)
		}
	}

	if len(inverseLinks) > 0 {
		if linkErr := applyPendingInverseLinks(cmd, id, kind, inverseLinks); linkErr != nil {
			return linkErr
		}
	}

	if shouldAutoTracePipeline(cmd, kind) {
		if pipeErr := workflow.ApplyGeneratedTracePipelineFromCmd(cmd, id); pipeErr != nil {
			return errfmt.Newf("minted %s but trace pipeline failed; promote will fail closed without traceability links", id).Wrap(pipeErr)
		}
	}

	emitJITGuidanceTip(cmd, kind)

	return handleMintPromote(cmd, projectRoot, id, kind)
}

// validateMintObjectQuality runs the same Tier 2 universal quality invariants at
// mint time that storage.Update enforces at mutation time (#1310), preventing
// `zqk new <kind>` from minting objects that immediately fail on `object ref add`
// or `object update` (e.g. description shorter than 10 characters, placeholder title).
// On draft-plane mints (strictCAS == false), omitted criteria descriptions remain
// allowed so draft scaffolds without -d can still be fleshed out before promotion.
func validateMintObjectQuality(ctx context.Context, kind string, objData map[string]any, strictCAS bool) error {
	if objData == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	handler := validation.NewUniversalQualityValidationHandler()
	valErrs := handler.Validate(ctx, objData, nil)
	if len(valErrs) == 0 {
		return nil
	}
	var blocking []string
	for _, ve := range valErrs {
		if !strictCAS && ve.Rule == "criteria_description_required" {
			continue
		}
		blocking = append(blocking, fmt.Sprintf("%s: %s", ve.Field, ve.Message))
	}
	if len(blocking) == 0 {
		return nil
	}
	return errfmt.Errorf("validation errors block mint (%s): %s", kind, strings.Join(blocking, "; "))
}

// writeMintedObjectOutput writes the minted object when --output is set.
// "-" prints YAML to stdout. An empty flag leaves the mint as the only result.
func writeMintedObjectOutput(cmd *cobra.Command, objData map[string]any) error {
	if cmd == nil || cmd.Flags().Lookup("output") == nil || objData == nil {
		return nil
	}
	out, err := cmd.Flags().GetString("output")
	if err != nil {
		return err
	}
	out = strings.TrimSpace(out)
	if out == emptyValue {
		return nil
	}
	raw, err := yaml.Marshal(objData)
	if err != nil {
		return errfmt.Newf("marshal minted object").Wrap(err)
	}
	if out == "-" {
		_, err = fmt.Fprint(cmd.OutOrStdout(), string(raw))
		return err
	}
	if err := paths.EnsureDir(filepath.Dir(out), paths.DirPerm755); err != nil {
		return err
	}
	return fileutil.WriteFile(out, raw, commandSpecFilePerm)
}

// applyCriteriaDefaultCategory sets category on criteria drafts: an explicit
// non-blank --category wins; otherwise defaultCriteriaCategory (GH-949).
func applyCriteriaDefaultCategory(cmd *cobra.Command, kind string, objData map[string]any) {
	if kind != objects.KindCriteria || objData == nil {
		return
	}
	category := defaultCriteriaCategory
	if cmd != nil && cmd.Flags().Lookup(criteriaCategoryFlag) != nil {
		if flagCat, _ := cmd.Flags().GetString(criteriaCategoryFlag); strings.TrimSpace(flagCat) != emptyValue {
			category = strings.TrimSpace(flagCat)
		}
	}
	objData[objects.FieldKeyCategory] = category
}

// applyPolicyDefaults ensures policy objects minted via `zqk new policy` always
// carry required schema fields (body, category, policy_type) (#1310).
func applyPolicyDefaults(cmd *cobra.Command, kind, title, body string, objData map[string]any) {
	if kind != objects.KindPolicy || objData == nil {
		return
	}
	policyBody := strings.TrimSpace(body)
	if cmd != nil && cmd.Flags().Lookup("body") != nil {
		if flagBody, _ := cmd.Flags().GetString("body"); strings.TrimSpace(flagBody) != emptyValue {
			policyBody = strings.TrimSpace(flagBody)
		}
	}
	if policyBody == emptyValue {
		policyBody = strings.TrimSpace(title)
	}
	if policyBody != emptyValue {
		objData["body"] = policyBody
	}

	category := "code_quality"
	if cmd != nil && cmd.Flags().Lookup("category") != nil {
		if flagCat, _ := cmd.Flags().GetString("category"); strings.TrimSpace(flagCat) != emptyValue {
			category = strings.TrimSpace(flagCat)
		}
	}
	objData[objects.FieldKeyCategory] = category

	policyType := "standard"
	if cmd != nil && cmd.Flags().Lookup("policy-type") != nil {
		if flagType, _ := cmd.Flags().GetString("policy-type"); strings.TrimSpace(flagType) != emptyValue {
			policyType = strings.TrimSpace(flagType)
		}
	}
	objData["policy_type"] = policyType
}

// applyStrategicStatementDefaults ensures vision (narrative) and mission
// (mission_statement) objects always carry their required statement fields
// when minted via `zqk new vision|mission [--cas]` (GH-1213).
func applyStrategicStatementDefaults(cmd *cobra.Command, kind, title, body string, objData map[string]any) {
	if objData == nil {
		return
	}
	var flagName, fieldKey string
	switch kind {
	case objects.KindVision:
		flagName = "narrative"
		fieldKey = "narrative"
	case objects.KindMission:
		flagName = "mission-statement"
		fieldKey = "mission_statement"
	default:
		return
	}
	var val string
	if cmd != nil && cmd.Flags().Lookup(flagName) != nil {
		if flagVal, _ := cmd.Flags().GetString(flagName); strings.TrimSpace(flagVal) != emptyValue {
			val = strings.TrimSpace(flagVal)
		}
	}
	if val == emptyValue {
		if strings.TrimSpace(body) != emptyValue {
			val = strings.TrimSpace(body)
		} else {
			val = strings.TrimSpace(title)
		}
	}
	if val != emptyValue {
		objData[fieldKey] = val
	}
}

const (
	defaultWorkstreamOwnerRef   = "ACC-SYSTEM"
	defaultWorkstreamEntryPoint = "TBD — set via object update"
)

// applyWorkstreamDefaults ensures workstream objects minted via `zqk new workstream`
// carry a valid ACC-* owner_ref and a non-empty entry_point so they can be promoted
// without hitting an update/ref-add deadlock (#1347).
func applyWorkstreamDefaults(cmd *cobra.Command, kind, _ string, objData map[string]any) error {
	if kind != objects.KindWorkstream || objData == nil {
		return nil
	}
	var ownerRef string
	if cmd != nil && cmd.Flags().Lookup("owner") != nil {
		if flagOwner, _ := cmd.Flags().GetString("owner"); strings.TrimSpace(flagOwner) != emptyValue {
			ownerRef = strings.TrimSpace(flagOwner)
		}
	}
	if ownerRef == emptyValue {
		if cmd != nil {
			if proc, err := cli.NewProcessor(cmd); err == nil && proc != nil && proc.SecurityContext() != nil {
				acct := strings.TrimSpace(proc.SecurityContext().AccountID)
				if acct != emptyValue && authcred.ValidateOwnerRefProduction(acct) == nil {
					ownerRef = acct
				}
			}
		}
		if ownerRef == emptyValue {
			ownerRef = defaultWorkstreamOwnerRef
		}
	}
	if err := authcred.ValidateOwnerRefProduction(ownerRef); err != nil {
		return errfmt.Errorf("invalid --owner for workstream: %w", err)
	}
	objData[objects.FieldKeyOwnerRef] = ownerRef

	var entryPoint string
	if cmd != nil && cmd.Flags().Lookup("entry-point") != nil {
		if flagEP, _ := cmd.Flags().GetString("entry-point"); strings.TrimSpace(flagEP) != emptyValue {
			entryPoint = strings.TrimSpace(flagEP)
		}
	}
	if entryPoint == emptyValue {
		entryPoint = defaultWorkstreamEntryPoint
	}
	objData[objects.FieldKeyEntryPoint] = entryPoint
	return nil
}

func handleMintPromote(cmd *cobra.Command, projectRoot, id, kind string) error {
	wantPromote, _ := cmd.Flags().GetBool("promote")
	if !wantPromote {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Info("minted onto draft plane; promote not enqueued (pass --promote to opt in)").
			ObjectID(id).
			Kind(kind).
			Log()
		return nil
	}
	jobID, enqErr := enqueueMintPromoteJob(projectRoot, id)
	if enqErr != nil {
		return errfmt.Newf("minted %s on draft plane but failed to enqueue background promote", id).Wrap(enqErr)
	}
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Info("minted onto draft plane; background promote enqueued").
		ObjectID(id).
		Kind(kind).
		JobID(jobID).
		Log()
	return nil
}

func emitJITGuidanceTip(cmd *cobra.Command, kind string) {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONRPC || format == cli.FormatStream {
		return
	}
	var tip string
	switch kind {
	case objects.KindGoal:
		tip = "💡 Shift-Left Tip: Goals represent timeless strategic compass themes (outside of sprint/time boundaries) and decompose into 3–5 requirements (child requirement.goal_refs). Goals do NOT declare criteria_refs directly."
	case objects.KindRequirement:
		tip = "💡 Shift-Left Tip: Requirements are timeless functional contracts (never bound to time or priority plans). They own criteria_refs (>= 3 satisfying three-fold proof: static invariant, operational proof, negative boundary) verified 1:1 by a test_case."
	case objects.KindMilestone:
		tip = "💡 Shift-Left Tip: Milestones introduce chronological and time constraints — acting as time-bounded subgoals across delivered reality that priority plans aim toward."
	case objects.KindTestCase:
		tip = "💡 Shift-Left Tip: Test cases verify the criteria bundle for 1 requirement (1:1 feature contract verification)."
	case objects.KindBacklogItem:
		tip = "💡 Shift-Left Tip: Backlog items are atomic units of effort satisfying 1–3 criteria. Decompose work across 2–5 BLIs per plan to avoid scope-stacking."
	case objects.KindPriorityPlan:
		tip = "💡 Shift-Left Tip: Priority plans bound exactly 1 cycle of work (sprint/kanban batch, 2–5 BLIs aiming toward a milestone). Plans scope-lock upon entering in_progress to prevent drift."
	case objects.KindEpic:
		tip = "💡 Shift-Left Tip: Epics give human-legible semantic shape to the overall initiative (e.g. 'Interior Home Remodel' vs confusing abstract 'Phase 2/4'), grouping 2–5+ priority plans under a recognizable umbrella. Permissive by default (plans can be added in progress unless execution_locked=true)."
	case objects.KindTechnicalDebt:
		tip = "💡 Shift-Left Tip: Technical debt provides a tactical entry point into the non-functional behavior plane (code smells, test flakes, performance hotpaths, bug rollups). Rollups of tech debt items tell the anti-pattern story to institute lasting architectural and coding best practices."
	}
	if tip != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), color.CyanString(tip))
	}
}

func ensureRelationalFlags(cmd *cobra.Command) {
	if cmd == nil || cmd.Flags() == nil {
		return
	}
	flags := cmd.Flags()
	if flags.Lookup("plan") == nil {
		flags.String("plan", "", "Link priority plan reference")
	}
	if flags.Lookup("req") == nil {
		flags.String("req", "", "Link parent requirement")
	}
	if flags.Lookup("goal") == nil {
		flags.String("goal", "", "Link root goal")
	}
	if flags.Lookup("bli") == nil {
		flags.String("bli", "", "Link backlog item reference")
	}
	if flags.Lookup("criteria") == nil {
		flags.String("criteria", "", "Link criteria reference")
	}
}

var allRelationalFlagNames = []string{"plan", "req", "goal", "bli", "criteria"}

func kindSupportsRelationalFlag(kind, flagName string) bool {
	switch flagName {
	case "plan":
		return kind == objects.KindPriorityPlan ||
			kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) ||
			kindSupportsField(kind, objects.FieldKeyPriorityPlanRefs)
	case "req":
		return kind == objects.KindPriorityPlan ||
			kind == objects.KindCriteria ||
			kindSupportsField(kind, objects.FieldKeyRequirementRefs) ||
			kindSupportsField(kind, "requirement_ref")
	case "goal":
		return kind == objects.KindPriorityPlan ||
			kindSupportsField(kind, objects.FieldKeyGoalRefs) ||
			kindSupportsField(kind, "goal_ref") ||
			kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs) ||
			kindSupportsField(kind, objects.FieldKeyLinkedGoalRefs)
	case "bli":
		return kind == objects.KindCriteria ||
			kindSupportsField(kind, objects.FieldKeyBacklogItemRefs) ||
			kindSupportsField(kind, objects.FieldKeyBacklogItemRef) ||
			kindSupportsField(kind, "backlog_ref")
	case "criteria":
		return kindSupportsField(kind, objects.FieldKeyCriteriaRefs) ||
			kindSupportsField(kind, "criteria_ref") ||
			kindSupportsField(kind, objects.FieldKeyValidationCriteriaRefs)
	default:
		return false
	}
}

func supportedRelationalFlags(kind string) []string {
	var supported []string
	for _, name := range allRelationalFlagNames {
		if kindSupportsRelationalFlag(kind, name) {
			supported = append(supported, "--"+name)
		}
	}
	return supported
}

func hideUnsupportedRelationalFlags(cmd *cobra.Command, kind string) {
	if cmd == nil || cmd.Flags() == nil {
		return
	}
	for _, name := range allRelationalFlagNames {
		if !kindSupportsRelationalFlag(kind, name) {
			_ = cmd.Flags().MarkHidden(name)
		}
	}
}

func unsupportedRelationalFlagError(kind, flagName string) error {
	refAddCmd := paths.CLIUsage("object", "ref", "add")
	supported := supportedRelationalFlags(kind)
	if len(supported) == 0 {
		return errfmt.Errorf("flag --%s is not supported for kind %q (no relational link flags supported; use '%s' for links)", flagName, kind, refAddCmd)
	}
	return errfmt.Errorf("flag --%s is not supported for kind %q (supported link flags: %s; use '%s' for other links)", flagName, kind, strings.Join(supported, ", "), refAddCmd)
}

func parseRelationalRefs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	var result []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			result = append(result, s)
		}
	}
	return result
}

func appendUniqueStrings(slice []string, items ...string) []string {
	seen := make(map[string]struct{})
	for _, s := range slice {
		seen[s] = struct{}{}
	}
	for _, it := range items {
		if _, ok := seen[it]; !ok && it != "" {
			seen[it] = struct{}{}
			slice = append(slice, it)
		}
	}
	return slice
}

func appendRefToObjData(objData map[string]any, field string, refs ...string) {
	if len(refs) == 0 {
		return
	}
	existing, ok := objData[field]
	if !ok || existing == nil {
		objData[field] = refs
		return
	}
	switch v := existing.(type) {
	case []string:
		objData[field] = appendUniqueStrings(v, refs...)
	case []any:
		var asStrings []string
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				asStrings = append(asStrings, s)
			}
		}
		objData[field] = appendUniqueStrings(asStrings, refs...)
	default:
		objData[field] = refs
	}
}

var coreKindRefFields = map[string]map[string]struct{}{
	objects.KindBacklogItem: {
		objects.FieldKeyPriorityPlanRef: {},
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyWorkstreamRefs:  {},
	},
	objects.KindRequirement: {
		objects.FieldKeyGoalRefs:     {},
		objects.FieldKeyCriteriaRefs: {},
	},
	objects.KindTestCase: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindCriteria: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindPriorityPlan: {
		objects.FieldKeyWorkstreamRefs:    {},
		objects.FieldKeyRelatedObjectRefs: {},
		objects.FieldKeyRequirementRefs:   {},
	},
	objects.KindGoal: {},
	objects.KindMilestone: {
		objects.FieldKeyGoalRefs:     {},
		objects.FieldKeyCriteriaRefs: {},
	},
	objects.KindEpic: {
		objects.FieldKeyPriorityPlanRefs: {},
		objects.FieldKeyRequirementRefs:  {},
		objects.FieldKeyGoalRefs:         {},
		objects.FieldKeyBacklogItemRefs:  {},
	},
	objects.KindTechnicalDebt: {
		objects.FieldKeyGoalRefs: {},
		"backlog_ref":            {},
	},
	objects.KindAgentTask: {
		objects.FieldKeyPriorityPlanRef:        {},
		objects.FieldKeyRequirementRefs:        {},
		objects.FieldKeyValidationCriteriaRefs: {},
	},
	objects.KindDecision: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindQuestion: {
		objects.FieldKeyBlockingGoalRefs: {},
	},
	objects.KindDocEntry: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindRelease: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindPipeline: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindCodeReference: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindRoadmap: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindVision: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindMission: {
		objects.FieldKeyGoalRefs: {},
	},
}

func isForbiddenRelField(kind, field string) bool {
	switch kind {
	case objects.KindGoal:
		if field == objects.FieldKeyCriteriaRefs || field == objects.FieldKeyPriorityPlanRef || field == objects.FieldKeyPriorityPlanRefs {
			return true
		}
	case objects.KindRequirement:
		if field == objects.FieldKeyPriorityPlanRef || field == objects.FieldKeyPriorityPlanRefs {
			return true
		}
	case objects.KindPriorityPlan:
		if field == objects.FieldKeyBacklogItemRefs || field == objects.FieldKeyBacklogItemRef {
			return true
		}
	case objects.KindCriteria:
		if field == objects.FieldKeyRequirementRefs || field == "requirement_ref" || field == objects.FieldKeyMilestoneRefs {
			return true
		}
	}
	return false
}

func kindSupportsField(kind, field string) bool {
	if isForbiddenRelField(kind, field) {
		return false
	}
	if fields, ok := coreKindRefFields[kind]; ok {
		if _, has := fields[field]; has {
			return true
		}
	}
	if kf, ok := objects.GetGlobalFieldRegistry().GetFieldsForKindIfLoaded(kind); ok && kf != nil {
		for _, f := range kf.AllFields {
			if f.Name == field {
				return true
			}
		}
	}
	specLoader := objects.GetGlobalSpecLoader()
	if spec, err := specLoader.LoadSpecWithInheritance(kind + ".yaml"); err == nil && spec != nil {
		if spec.ResolvedFields != nil {
			if _, ok := spec.ResolvedFields[field]; ok {
				return true
			}
		}
		if spec.Fields != nil {
			if _, ok := spec.Fields[field]; ok {
				return true
			}
		}
	}
	return false
}

func inheritFromPriorityPlan(cmd *cobra.Command, kind, planID string, objData map[string]any) {
	if planID == "" {
		return
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return
	}
	resolvedPlanID, err := proc.ResolveSemanticArgument(proc.OperationContext(), objects.KindPriorityPlan, planID)
	if err != nil || resolvedPlanID == "" {
		resolvedPlanID = planID
	}
	planObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), resolvedPlanID)
	if err != nil || planObj == nil {
		return
	}

	if kindSupportsField(kind, objects.FieldKeyGoalRefs) {
		var goalRefs []string
		if gRefs, ok := planObj[objects.FieldKeyGoalRefs].([]any); ok {
			for _, g := range gRefs {
				if s, ok := g.(string); ok && s != "" {
					goalRefs = append(goalRefs, s)
				}
			}
		} else if gRefs, ok := planObj[objects.FieldKeyGoalRefs].([]string); ok {
			goalRefs = append(goalRefs, gRefs...)
		}
		if relRefs, ok := planObj[objects.FieldKeyRelatedObjectRefs].([]any); ok {
			for _, r := range relRefs {
				if s, ok := r.(string); ok && (strings.HasPrefix(strings.ToUpper(s), "GOAL-") || strings.HasPrefix(strings.ToLower(s), "goal:")) {
					goalRefs = append(goalRefs, s)
				}
			}
		} else if relRefs, ok := planObj[objects.FieldKeyRelatedObjectRefs].([]string); ok {
			for _, s := range relRefs {
				if strings.HasPrefix(strings.ToUpper(s), "GOAL-") || strings.HasPrefix(strings.ToLower(s), "goal:") {
					goalRefs = append(goalRefs, s)
				}
			}
		}
		if len(goalRefs) > 0 {
			appendRefToObjData(objData, objects.FieldKeyGoalRefs, goalRefs...)
		}
	}

	if kindSupportsField(kind, objects.FieldKeyWorkstreamRefs) {
		var wsRefs []string
		if wRefs, ok := planObj[objects.FieldKeyWorkstreamRefs].([]any); ok {
			for _, w := range wRefs {
				if s, ok := w.(string); ok && s != "" {
					wsRefs = append(wsRefs, s)
				}
			}
		} else if wRefs, ok := planObj[objects.FieldKeyWorkstreamRefs].([]string); ok {
			wsRefs = append(wsRefs, wRefs...)
		}
		if relRefs, ok := planObj[objects.FieldKeyRelatedObjectRefs].([]any); ok {
			for _, r := range relRefs {
				if s, ok := r.(string); ok && (strings.HasPrefix(strings.ToUpper(s), "WS-") || strings.HasPrefix(strings.ToLower(s), "workstream:")) {
					wsRefs = append(wsRefs, s)
				}
			}
		} else if relRefs, ok := planObj[objects.FieldKeyRelatedObjectRefs].([]string); ok {
			for _, s := range relRefs {
				if strings.HasPrefix(strings.ToUpper(s), "WS-") || strings.HasPrefix(strings.ToLower(s), "workstream:") {
					wsRefs = append(wsRefs, s)
				}
			}
		}
		if len(wsRefs) > 0 {
			appendRefToObjData(objData, objects.FieldKeyWorkstreamRefs, wsRefs...)
		}
	} else if kindSupportsField(kind, objects.FieldKeyWorkstreamRef) {
		if wRefs, ok := planObj[objects.FieldKeyWorkstreamRefs].([]any); ok && len(wRefs) > 0 {
			if s, ok := wRefs[0].(string); ok && s != "" {
				if _, exists := objData[objects.FieldKeyWorkstreamRef]; !exists {
					objData[objects.FieldKeyWorkstreamRef] = s
				}
			}
		} else if wRefs, ok := planObj[objects.FieldKeyWorkstreamRefs].([]string); ok && len(wRefs) > 0 {
			if _, exists := objData[objects.FieldKeyWorkstreamRef]; !exists {
				objData[objects.FieldKeyWorkstreamRef] = wRefs[0]
			}
		}
	}
}

// pendingInverseLink represents a relational link from a target parent object
// back to the newly minted object (e.g. `zqk new criteria --bli BLI-1` appends
// the minted CRIT-* ID to BLI-1's criteria_refs) (#1346).
type pendingInverseLink struct {
	flagName    string
	targetIDs   []string
	targetField string
}

func resolveAndValidateRelationalRefs(cmd *cobra.Command, rawRefs []string) ([]string, error) {
	if len(rawRefs) == 0 {
		return nil, nil
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, errfmt.Errorf("failed to initialize processor for relational reference validation: %w", err)
	}
	resolved := make([]string, 0, len(rawRefs))
	for _, rawTarget := range rawRefs {
		targetID, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", rawTarget)
		if err != nil {
			return nil, errfmt.Errorf("failed to resolve target ID %s: %w", rawTarget, err)
		}
		if _, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), targetID); err != nil {
			return nil, errfmt.Errorf("target object %s not found: %w", targetID, err)
		}
		resolved = append(resolved, targetID)
	}
	return resolved, nil
}

func applyRelationalFlags(cmd *cobra.Command, kind string, objData map[string]any) ([]pendingInverseLink, error) {
	if cmd == nil || cmd.Flags() == nil {
		return nil, nil
	}

	getFlag := func(name string) string {
		if cmd.Flags().Lookup(name) != nil {
			v, _ := cmd.Flags().GetString(name)
			return v
		}
		return ""
	}

	planFlag := getFlag("plan")
	reqFlag := getFlag("req")
	goalFlag := getFlag("goal")
	bliFlag := getFlag("bli")
	critFlag := getFlag("criteria")

	var inverseLinks []pendingInverseLink

	if kind == objects.KindPriorityPlan {
		planRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(planFlag))
		if err != nil {
			return nil, err
		}
		reqRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(reqFlag))
		if err != nil {
			return nil, err
		}
		goalRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(goalFlag))
		if err != nil {
			return nil, err
		}
		applyPriorityPlanRelationalFlags(objData, planRefs, reqRefs, goalRefs)
	} else {
		// 1. --plan (string): Link priority plan reference
		planRefs := parseRelationalRefs(planFlag)
		if len(planRefs) > 0 {
			if !kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) && !kindSupportsField(kind, objects.FieldKeyPriorityPlanRefs) {
				return nil, unsupportedRelationalFlagError(kind, "plan")
			}
			var err error
			if planRefs, err = resolveAndValidateRelationalRefs(cmd, planRefs); err != nil {
				return nil, err
			}
			if kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) {
				objData[objects.FieldKeyPriorityPlanRef] = planRefs[0]
			} else {
				appendRefToObjData(objData, objects.FieldKeyPriorityPlanRefs, planRefs...)
			}
			inheritFromPriorityPlan(cmd, kind, planRefs[0], objData)
		}

		// 2. --req (string): Link parent requirement
		reqRefs := parseRelationalRefs(reqFlag)
		if len(reqRefs) > 0 {
			if !kindSupportsField(kind, objects.FieldKeyRequirementRefs) && !kindSupportsField(kind, "requirement_ref") && kind != objects.KindCriteria {
				return nil, unsupportedRelationalFlagError(kind, "req")
			}
			var err error
			if reqRefs, err = resolveAndValidateRelationalRefs(cmd, reqRefs); err != nil {
				return nil, err
			}
			if kindSupportsField(kind, objects.FieldKeyRequirementRefs) {
				appendRefToObjData(objData, objects.FieldKeyRequirementRefs, reqRefs...)
			} else if kindSupportsField(kind, "requirement_ref") {
				objData["requirement_ref"] = reqRefs[0]
			} else {
				// Requirements own criteria_refs; link inversely after mint.
				inverseLinks = append(inverseLinks, pendingInverseLink{
					flagName:    "req",
					targetIDs:   reqRefs,
					targetField: objects.FieldKeyCriteriaRefs,
				})
			}
		}

		// 3. --goal (string): Link root goal
		goalRefs := parseRelationalRefs(goalFlag)
		if len(goalRefs) > 0 {
			if !kindSupportsField(kind, objects.FieldKeyGoalRefs) &&
				!kindSupportsField(kind, "goal_ref") &&
				!kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs) &&
				!kindSupportsField(kind, objects.FieldKeyLinkedGoalRefs) {
				return nil, unsupportedRelationalFlagError(kind, "goal")
			}
			var err error
			if goalRefs, err = resolveAndValidateRelationalRefs(cmd, goalRefs); err != nil {
				return nil, err
			}
			if kindSupportsField(kind, objects.FieldKeyGoalRefs) {
				appendRefToObjData(objData, objects.FieldKeyGoalRefs, goalRefs...)
			} else if kindSupportsField(kind, "goal_ref") {
				objData["goal_ref"] = goalRefs[0]
			} else if kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs) {
				appendRefToObjData(objData, objects.FieldKeyBlockingGoalRefs, goalRefs...)
			} else {
				appendRefToObjData(objData, objects.FieldKeyLinkedGoalRefs, goalRefs...)
			}
		}
	}

	// 4. --bli (string): Link backlog item reference
	bliRefs := parseRelationalRefs(bliFlag)
	if len(bliRefs) > 0 {
		if !kindSupportsField(kind, objects.FieldKeyBacklogItemRefs) &&
			!kindSupportsField(kind, objects.FieldKeyBacklogItemRef) &&
			!kindSupportsField(kind, "backlog_ref") &&
			kind != objects.KindCriteria {
			return nil, unsupportedRelationalFlagError(kind, "bli")
		}
		var err error
		if bliRefs, err = resolveAndValidateRelationalRefs(cmd, bliRefs); err != nil {
			return nil, err
		}
		if kindSupportsField(kind, objects.FieldKeyBacklogItemRefs) {
			appendRefToObjData(objData, objects.FieldKeyBacklogItemRefs, bliRefs...)
		} else if kindSupportsField(kind, objects.FieldKeyBacklogItemRef) {
			objData[objects.FieldKeyBacklogItemRef] = bliRefs[0]
		} else if kindSupportsField(kind, "backlog_ref") {
			objData["backlog_ref"] = bliRefs[0]
		} else {
			// Backlog items own criteria_refs; link inversely after mint (#1346).
			inverseLinks = append(inverseLinks, pendingInverseLink{
				flagName:    "bli",
				targetIDs:   bliRefs,
				targetField: objects.FieldKeyCriteriaRefs,
			})
		}
	}

	// 5. --criteria (string): Link criteria reference
	critRefs := parseRelationalRefs(critFlag)
	if len(critRefs) > 0 {
		if !kindSupportsField(kind, objects.FieldKeyCriteriaRefs) &&
			!kindSupportsField(kind, "criteria_ref") &&
			!kindSupportsField(kind, objects.FieldKeyValidationCriteriaRefs) {
			return nil, unsupportedRelationalFlagError(kind, "criteria")
		}
		var err error
		if critRefs, err = resolveAndValidateRelationalRefs(cmd, critRefs); err != nil {
			return nil, err
		}
		if kindSupportsField(kind, objects.FieldKeyCriteriaRefs) {
			appendRefToObjData(objData, objects.FieldKeyCriteriaRefs, critRefs...)
		} else if kindSupportsField(kind, "criteria_ref") {
			objData["criteria_ref"] = critRefs[0]
		} else {
			appendRefToObjData(objData, objects.FieldKeyValidationCriteriaRefs, critRefs...)
		}
	}

	return inverseLinks, nil
}

// applyPendingInverseLinks appends mintedID to each parent target's targetField
// (e.g. BLI.criteria_refs or REQ.criteria_refs) after the child object is minted (#1346).
func applyPendingInverseLinks(cmd *cobra.Command, mintedID, mintedKind string, links []pendingInverseLink) error {
	if len(links) == 0 {
		return nil
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return errfmt.Newf("minted %s %s, but failed to initialize processor for inverse linking", mintedKind, mintedID).Wrap(err)
	}
	for _, link := range links {
		for _, rawTarget := range link.targetIDs {
			targetID, resErr := proc.ResolveSemanticArgument(proc.OperationContext(), "", rawTarget)
			if resErr != nil || targetID == emptyValue {
				targetID = rawTarget
			}
			targetObj, readErr := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), targetID)
			if readErr != nil || targetObj == nil {
				return errfmt.Errorf("minted %s %s, but failed to link --%s %s: target object not found: %v", mintedKind, mintedID, link.flagName, targetID, readErr)
			}
			var existing []string
			switch v := targetObj[link.targetField].(type) {
			case []string:
				existing = append(existing, v...)
			case []any:
				for _, item := range v {
					if s, ok := item.(string); ok && s != emptyValue {
						existing = append(existing, s)
					}
				}
			}
			updated := appendUniqueStrings(existing, mintedID)
			asAny := make([]any, len(updated))
			for i, s := range updated {
				asAny[i] = s
			}
			if updErr := proc.Storage().Update(proc.OperationContext(), proc.SecurityContext(), targetID, map[string]any{
				link.targetField: asAny,
			}); updErr != nil {
				if strings.Contains(updErr.Error(), "cross-plane") {
					return errfmt.Errorf("minted %s %s, but failed to link --%s %s (target is in CAS; pass --cas to mint %s directly into CAS): %w", mintedKind, mintedID, link.flagName, targetID, mintedKind, updErr)
				}
				return errfmt.Errorf("minted %s %s, but failed to link --%s %s: %w", mintedKind, mintedID, link.flagName, targetID, updErr)
			}
			if targetKind, _ := targetObj[objects.FieldKeyKind].(string); targetKind != emptyValue {
				_ = storage.FlushListingIndexForProjectRoot(proc.ProjectRoot(), targetKind)
			}
		}
	}
	return nil
}

// shouldAutoTracePipeline is the mint-time fail-closed for REQ/GOAL/MIL.
// Test roots skip so unit tests do not apply a full scenario bundle.
// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
func shouldAutoTracePipeline(cmd *cobra.Command, kind string) bool {
	return shouldAutoTracePipelineConfigured(cmd, kind, zqkenv.IsInTest(), strings.TrimSpace(zqkenv.TestRoot().Get()) != emptyValue)
}

func shouldAutoTracePipelineConfigured(cmd *cobra.Command, kind string, inTest bool, hasTestRoot bool) bool {
	// Auto-trace pipeline is disabled by default to prevent ghost test/criteria clutter and graph pollution (DEF-ZQK-TPM-TRACE-001).
	// Trace pipeline is opt-in via --trace-pipeline on requirements, or via `zqk workflow gen-trace-pipeline <REQ-id>`.
	if inTest || hasTestRoot {
		return false
	}
	switch kind {
	case objects.KindRequirement:
	default:
		return false
	}
	if cmd == nil || cmd.Flags() == nil {
		return false
	}
	optIn, _ := cmd.Flags().GetBool("trace-pipeline")
	if !optIn {
		return false
	}
	skip, _ := cmd.Flags().GetBool("skip-trace-pipeline")
	if skip {
		return false
	}
	return true
}

type commandSpecFile struct {
	Schema      string            `yaml:"$schema"`
	Name        string            `yaml:"name"`
	Short       string            `yaml:"short"`
	Description string            `yaml:"description"`
	Aliases     []string          `yaml:"aliases,omitempty"`
	Args        *clipkg.ArgsSpec  `yaml:"args,omitempty"`
	Flags       []clipkg.FlagSpec `yaml:"flags,omitempty"`
	Help        *clipkg.HelpSpec  `yaml:"help,omitempty"`
	RunE        string            `yaml:"run_e,omitempty"`
	Async       bool              `yaml:"async,omitempty"`
	CommonFlags *bool             `yaml:"common_flags,omitempty"`
}

func newCommandSpecCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewNewCommandSpecCommandBuilder()
	ensureCommandSpecFlags(cmd)
	cmd.RunE = runNewCommandSpec
	return cmd
}

func ensureCommandSpecFlags(cmd *cobra.Command) {
	if cmd.Flags().Lookup("from-cmd") == nil {
		cmd.Flags().Bool("from-cmd", false, "Introspect registered Cobra command tree to extract flags, args, and usage")
	}
	if cmd.Flags().Lookup("aliases") == nil {
		cmd.Flags().String("aliases", "", "Comma-separated command aliases")
	}
	if cmd.Flags().Lookup("args-type") == nil {
		cmd.Flags().String("args-type", "", "Positional argument validation type: no_args, exact, minimum, maximum, range")
	}
	if cmd.Flags().Lookup("args-count") == nil {
		cmd.Flags().Int("args-count", 0, "Argument count for exact args")
	}
	if cmd.Flags().Lookup("args-min") == nil {
		cmd.Flags().Int("args-min", 0, "Minimum argument count")
	}
	if cmd.Flags().Lookup("args-max") == nil {
		cmd.Flags().Int("args-max", 0, "Maximum argument count")
	}
	if cmd.Flags().Lookup("flag") == nil {
		cmd.Flags().StringArray("flag", nil, "Custom flag definition (name:type:default:description[:shorthand])")
	}
	if cmd.Flags().Lookup("example") == nil {
		cmd.Flags().StringArray("example", nil, "Help example in comment:command format")
	}
	if cmd.Flags().Lookup("run-e") == nil {
		cmd.Flags().String("run-e", "", "RunE execution function name")
	}
	if cmd.Flags().Lookup("common-flags") == nil {
		cmd.Flags().Bool("common-flags", true, "Include standard common flags in the spec")
	}
	if cmd.Flags().Lookup("async") == nil {
		cmd.Flags().Bool("async", false, "Wrap RunE with BindAsyncProgress")
	}
}

func findCobraCommand(root *cobra.Command, segments []string) *cobra.Command {
	if root == nil || len(segments) == 0 {
		return nil
	}
	curr := root
	for _, seg := range segments {
		var found *cobra.Command
		for _, child := range curr.Commands() {
			if child.Name() == seg || child.HasAlias(seg) {
				found = child
				break
			}
		}
		if found == nil {
			return nil
		}
		curr = found
	}
	return curr
}

func parsePathSegments(commandPath string) []string {
	return strings.FieldsFunc(strings.TrimSpace(commandPath), func(r rune) bool {
		return r == '/' || r == '\\' || r == ' ' || r == '\t'
	})
}

func toPascalCase(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	var b strings.Builder
	for _, p := range parts {
		if len(p) > 0 {
			b.WriteString(strings.ToUpper(p[:1]) + strings.ToLower(p[1:]))
		}
	}
	return b.String()
}

func runNewCommandSpec(cmd *cobra.Command, args []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	specsDir := resolveCommandSpecsDir(projectRoot)

	outputPath, defaultUse, err := commandSpecOutputPath(specsDir, args[0])
	if err != nil {
		return err
	}
	force, _ := cmd.Flags().GetBool("force")
	if !force {
		if _, statErr := fileutil.Stat(outputPath); statErr == nil {
			return errfmt.Errorf("command spec already exists: %s (pass --force to replace)", outputPath)
		} else if !fileutil.IsNotExist(statErr) {
			return errfmt.Newf("inspect command spec path").Wrap(statErr)
		}
	}

	segments := parsePathSegments(args[0])
	fromCmd, _ := cmd.Flags().GetBool("from-cmd")
	foundCmd := findCobraCommand(cmd.Root(), segments)

	if fromCmd && foundCmd == nil {
		return errfmt.Errorf("command %q not found in registered CLI command tree", args[0])
	}

	use, _ := cmd.Flags().GetString("use")
	short, _ := cmd.Flags().GetString("short")
	description, _ := cmd.Flags().GetString("description")
	aliasesStr, _ := cmd.Flags().GetString("aliases")
	argsType, _ := cmd.Flags().GetString("args-type")
	argsCount, _ := cmd.Flags().GetInt("args-count")
	argsMin, _ := cmd.Flags().GetInt("args-min")
	argsMax, _ := cmd.Flags().GetInt("args-max")
	flagDefs, _ := cmd.Flags().GetStringArray("flag")
	exampleDefs, _ := cmd.Flags().GetStringArray("example")
	runEName, _ := cmd.Flags().GetString("run-e")
	commonFlagsVal, _ := cmd.Flags().GetBool("common-flags")
	asyncVal, _ := cmd.Flags().GetBool("async")

	spec := commandSpecFile{}

	introspect := fromCmd || (foundCmd != nil && (short == "" || description == ""))
	if introspect && foundCmd != nil {
		if use == "" {
			use = foundCmd.Use
		}
		if short == "" {
			short = foundCmd.Short
		}
		if description == "" {
			if foundCmd.Long != "" {
				description = foundCmd.Long
			} else {
				description = foundCmd.Short
			}
		}
		if aliasesStr == "" && len(foundCmd.Aliases) > 0 {
			spec.Aliases = foundCmd.Aliases
		}
	}

	if use = strings.TrimSpace(use); use == emptyValue {
		use = defaultUse
	}
	if strings.TrimSpace(short) == emptyValue {
		return errfmt.Errorf("short is required (pass --short or --from-cmd)")
	}
	if strings.TrimSpace(description) == emptyValue {
		description = short
	}

	spec.Name = use
	spec.Short = strings.TrimSpace(short)
	spec.Description = strings.TrimSpace(description)

	if aliasesStr != "" {
		for _, a := range strings.Split(aliasesStr, ",") {
			if a = strings.TrimSpace(a); a != "" {
				spec.Aliases = append(spec.Aliases, a)
			}
		}
	}

	// Positional arguments
	if argsType != "" {
		spec.Args = &clipkg.ArgsSpec{
			Type: argsType,
		}
		if argsCount > 0 {
			spec.Args.Count = &argsCount
		}
		if argsMin > 0 {
			spec.Args.Min = &argsMin
		}
		if argsMax > 0 {
			spec.Args.Max = &argsMax
		}
	} else if introspect && foundCmd != nil {
		if strings.Contains(use, "<") {
			count := strings.Count(use, "<")
			spec.Args = &clipkg.ArgsSpec{
				Type:  "exact",
				Count: &count,
			}
		} else if strings.Contains(use, "[") && strings.Contains(use, "...") {
			zero := 0
			spec.Args = &clipkg.ArgsSpec{
				Type: "minimum",
				Min:  &zero,
			}
		} else {
			spec.Args = &clipkg.ArgsSpec{
				Type: "no_args",
			}
		}
	} else {
		spec.Args = &clipkg.ArgsSpec{
			Type: "no_args",
		}
	}

	// Flags
	commonFlagsMap := map[string]bool{
		"format": true, "output": true, "verbose": true, "quiet": true,
		"timeout": true, "columns": true, "context": true, "help": true,
		"ignore-scheduler-down": true, "profile": true,
	}

	if len(flagDefs) > 0 {
		for _, fDef := range flagDefs {
			parts := strings.SplitN(fDef, ":", 5)
			if len(parts) >= 2 {
				fs := clipkg.FlagSpec{
					Name: strings.TrimSpace(parts[0]),
					Type: strings.TrimSpace(parts[1]),
				}
				if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
					fs.Default = strings.TrimSpace(parts[2])
				}
				if len(parts) >= 4 {
					fs.Description = strings.TrimSpace(parts[3])
				}
				if len(parts) >= 5 {
					fs.Shorthand = strings.TrimSpace(parts[4])
				}
				spec.Flags = append(spec.Flags, fs)
			}
		}
	} else if introspect && foundCmd != nil {
		foundCmd.Flags().VisitAll(func(f *pflag.Flag) {
			if commonFlagsMap[f.Name] {
				return
			}
			fType := "string"
			switch f.Value.Type() {
			case "bool":
				fType = "bool"
			case "int", "int32", "int64":
				fType = "int"
			case "stringSlice", "stringArray":
				fType = "string_array"
			case "duration":
				fType = "duration"
			}
			var defVal any = f.DefValue
			if fType == "bool" {
				defVal = (f.DefValue == "true")
			} else if fType == "int" {
				if iv, err := strconv.Atoi(f.DefValue); err == nil {
					defVal = iv
				}
			} else if defVal == "" {
				defVal = nil
			}
			spec.Flags = append(spec.Flags, clipkg.FlagSpec{
				Name:        f.Name,
				Shorthand:   f.Shorthand,
				Type:        fType,
				Default:     defVal,
				Description: f.Usage,
			})
		})
	}

	// Help and Examples
	var examples []clipkg.HelpExampleSpec
	if len(exampleDefs) > 0 {
		for _, exDef := range exampleDefs {
			parts := strings.SplitN(exDef, ":", 2)
			if len(parts) == 2 {
				examples = append(examples, clipkg.HelpExampleSpec{
					Comment: strings.TrimSpace(parts[0]),
					Command: strings.TrimSpace(parts[1]),
				})
			} else {
				examples = append(examples, clipkg.HelpExampleSpec{
					Comment: "Run " + strings.Join(segments, " "),
					Command: strings.TrimSpace(parts[0]),
				})
			}
		}
	} else if introspect && foundCmd != nil && foundCmd.Example != "" {
		lines := strings.Split(foundCmd.Example, "\n")
		var currentComment string
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l == "" {
				continue
			}
			if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "//") {
				currentComment = strings.TrimSpace(strings.TrimLeft(l, "#/ "))
			} else {
				if currentComment == "" {
					currentComment = "Example invocation"
				}
				examples = append(examples, clipkg.HelpExampleSpec{
					Comment: currentComment,
					Command: l,
				})
				currentComment = ""
			}
		}
	}
	if len(examples) == 0 {
		cmdInvocation := "%s " + strings.Join(segments, " ")
		examples = append(examples, clipkg.HelpExampleSpec{
			Comment: "Run " + strings.Join(segments, " "),
			Command: cmdInvocation,
		})
	}
	spec.Help = &clipkg.HelpSpec{
		Examples: examples,
	}

	// RunE
	if runEName != "" {
		spec.RunE = runEName
	} else {
		var parts []string
		for _, seg := range segments {
			parts = append(parts, toPascalCase(seg))
		}
		spec.RunE = "run" + strings.Join(parts, "")
	}

	// CommonFlags
	spec.CommonFlags = &commonFlagsVal
	spec.Async = asyncVal

	if err := paths.EnsureDir(filepath.Dir(outputPath), paths.DirPerm755); err != nil {
		return errfmt.Newf("create command spec directory").Wrap(err)
	}

	schemaPath := filepath.Join(specsDir, "schemas", "command_spec.schema.json")
	if _, statErr := fileutil.Stat(schemaPath); statErr != nil {
		altSchemaPath := filepath.Join(specsDir, "_schemas", "command_spec.schema.json")
		if _, altErr := fileutil.Stat(altSchemaPath); altErr == nil {
			schemaPath = altSchemaPath
		}
	}
	schemaRef, err := filepath.Rel(filepath.Dir(outputPath), schemaPath)
	if err != nil {
		return errfmt.Newf("resolve command spec schema").Wrap(err)
	}
	spec.Schema = filepath.ToSlash(schemaRef)

	data, err := yaml.Marshal(spec)
	if err != nil {
		return errfmt.Newf("marshal command spec").Wrap(err)
	}
	if err := fileutil.WriteFile(outputPath, data, commandSpecFilePerm); err != nil {
		return errfmt.Newf("write command spec").Wrap(err)
	}
	return cli.FormatOutput(cmd, map[string]any{
		objects.FieldKeyPath: outputPath,
		"command_path":       args[0],
		objects.FieldKeyUse:  use,
		"flags_count":        len(spec.Flags),
		"examples_count":     len(examples),
	})
}

func resolveCommandSpecsDir(projectRoot string) string {
	configPath := filepath.Join(projectRoot, paths.ProcessInternalConfigsDir, paths.PathsConfigFile)
	config, _ := validation.LoadPathsConfig(configPath)
	configuredPath := strings.TrimSpace(config.Paths[paths.PathKeyCommandSpecs])
	if configuredPath == emptyValue {
		configuredPath = paths.CLICommandSpecsDir
	}
	if filepath.IsAbs(configuredPath) {
		return configuredPath
	}
	return filepath.Join(projectRoot, configuredPath)
}

func commandSpecOutputPath(specsDir, commandPath string) (string, string, error) {
	segments := strings.FieldsFunc(strings.TrimSpace(commandPath), func(r rune) bool {
		return r == '/' || r == '\\' || r == ' ' || r == '\t'
	})
	if len(segments) == 0 {
		return emptyValue, emptyValue, errfmt.Errorf("command path is required")
	}
	diskSegments := make([]string, len(segments))
	for i, segment := range segments {
		if segment == "." || segment == ".." || !validCommandPathSegment(segment) {
			return emptyValue, emptyValue, errfmt.Errorf("invalid command path segment %q", segment)
		}
		diskSegments[i] = strings.ReplaceAll(segment, "-", "_")
	}
	filename := diskSegments[len(diskSegments)-1] + "_command.yaml"
	parent := append([]string{specsDir}, diskSegments[:len(diskSegments)-1]...)
	return filepath.Join(filepath.Join(parent...), filename), segments[len(segments)-1], nil
}

func validCommandPathSegment(segment string) bool {
	for i, r := range segment {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || ((r == '-' || r == '_') && i > 0) {
			continue
		}
		return false
	}
	return segment != emptyValue
}

func newObjectSpecKindCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewNewObjectSpecKindCommandBuilder()
	cli.BindAsyncProgress(cmd, runNewObjectSpecKind)
	return cmd
}

func runNewObjectSpecKind(cmd *cobra.Command, args []string) (err error) {
	_, endSpan := telemetry.GlobalManager().StartSpan(cmd.Context(), "zqk_new_object_spec_kind", map[string]string{"args": strings.Join(args, " ")})
	defer func() { endSpan(err) }()

	ontology := strings.TrimSpace(args[0])
	extendsName, _ := cmd.Flags().GetString("extends")
	out, _ := cmd.Flags().GetString("output")
	yamlStr, err := objects.GenerateObjectSpecKindDraft(nil, ontology, extendsName)
	if err != nil {
		return errfmt.Newf("object kind spec draft").Wrap(err)
	}
	// No last-draft pointer: this file is copied into object_specs/, not consumed by object create.
	return writeDraft(cmd, out, ontology+"-object-spec", []byte(yamlStr), "", "")
}

func newBundleCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewNewBundleCommandBuilder()
	cmd.Aliases = []string{"scenario"}
	cli.BindAsyncProgress(cmd, runNewBundle)
	return cmd
}

func runNewBundle(cmd *cobra.Command, args []string) (err error) {
	_, endSpan := telemetry.GlobalManager().StartSpan(cmd.Context(), "zqk_new_bundle", map[string]string{"args": strings.Join(args, " ")})
	defer func() { endSpan(err) }()

	name, _ := cmd.Flags().GetString("name")
	desc, _ := cmd.Flags().GetString("description")
	out, _ := cmd.Flags().GetString("output")
	data, err := scenario.DraftBundleYAML(name, desc)
	if err != nil {
		return err
	}
	base := "bundle"
	if strings.TrimSpace(name) != emptyValue {
		base = name
	}
	return writeDraft(cmd, out, base, data, cli.LastDraftScopeBundle, "scenario_bundle")
}

func newSwarmCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewNewSwarmCommandBuilder()
	cli.BindAsyncProgress(cmd, runNewSwarm)
	return cmd
}

func runNewSwarm(cmd *cobra.Command, args []string) (err error) {
	_, endSpan := telemetry.GlobalManager().StartSpan(cmd.Context(), "zqk_new_swarm", map[string]string{"args": strings.Join(args, " ")})
	defer func() { endSpan(err) }()

	name, _ := cmd.Flags().GetString("name")
	version, _ := cmd.Flags().GetString("version")
	desc, _ := cmd.Flags().GetString("description")
	author, _ := cmd.Flags().GetString("author")
	license, _ := cmd.Flags().GetString("license")
	cellType, _ := cmd.Flags().GetString("cell-type")
	goalMetric, _ := cmd.Flags().GetString("goal-metric")
	goalTarget, _ := cmd.Flags().GetString("goal-target")
	goalDesc, _ := cmd.Flags().GetString("goal-description")
	out, _ := cmd.Flags().GetString("output")

	data, err := pack.DraftSwarmManifestYAML(pack.SwarmDraftOptions{
		Name:            name,
		Version:         version,
		Description:     desc,
		Author:          author,
		License:         license,
		CellType:        cellType,
		GoalMetric:      goalMetric,
		GoalTarget:      goalTarget,
		GoalDescription: goalDesc,
	})
	if err != nil {
		return err
	}
	base := "swarm"
	if strings.TrimSpace(name) != emptyValue {
		base = name
	}
	return writeDraft(cmd, out, base, data, cli.LastDraftScopeSwarm, "swarm_package")
}

func readTitleAndBody(filePath, content, titleOverride string) (body, title string, err error) {
	if filePath != emptyValue {
		data, err := fileutil.ReadFile(filePath)
		if err != nil {
			return "", "", errfmt.Newf("read file").Wrap(err)
		}
		parsed := quick.ParseFileContent(data)
		title = parsed.Title
		body = parsed.Body
	} else if content != emptyValue {
		parsed := quick.ParseMarkdownOrText(content)
		title = parsed.Title
		body = parsed.Body
	}
	if titleOverride != emptyValue {
		title = titleOverride
	}
	return body, title, nil
}
