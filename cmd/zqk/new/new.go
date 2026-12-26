package newcmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/quick"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/cmd/zqk/workflow"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scenario"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	"github.com/zqk-os/zqk/pkg/telemetry"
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
	ensureEffortFlags(cmd)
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

func ensureEffortFlags(cmd *cobra.Command) {
	if cmd.Flags().Lookup("estimated-effort") == nil {
		cmd.Flags().String("estimated-effort", "", "Estimated effort duration (e.g. 2h, 30m; required when effort-aware objects enter in_progress)")
	}
	if cmd.Flags().Lookup("effort") == nil {
		cmd.Flags().String("effort", "", "Alias for --estimated-effort")
	}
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
	ensureEffortFlags(cmd)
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

	kind, err := resolveNewObjectKind(cmd, args)
	if err != nil {
		return err
	}
	projectRoot := cli.ResolveProjectRoot(".")
	objData, inverseLinks, wantCAS, err := buildNewObjectPayload(cmd, kind)
	if err != nil {
		return err
	}
	if err := object.RunCreateWithData(cmd, kind, objData); err != nil {
		return err
	}
	id, _ := objData[objects.FieldKeyID].(string)
	if id == emptyValue {
		return errfmt.Errorf("mint succeeded but object id is empty")
	}
	return finalizeMintedObject(cmd, projectRoot, kind, id, objData, inverseLinks, wantCAS)
}

func resolveNewObjectKind(cmd *cobra.Command, args []string) (string, error) {
	if kind, ok := cli.KindCanonicalFromPRERun(cli.KindAnnotKeysObject, cmd); ok {
		return kind, nil
	}
	kind, err := objects.ResolveAndValidateKindForProject(cli.ResolveProjectRoot("."), args[0])
	if err != nil {
		return "", errfmt.Newf("invalid object kind").Wrap(err)
	}
	return kind, nil
}

func buildNewObjectPayload(cmd *cobra.Command, kind string) (map[string]any, []pendingInverseLink, bool, error) {
	title := getTrimmedStringFlag(cmd, "title")
	file := getStringFlagSafe(cmd, "file")
	content := getStringFlagSafe(cmd, "content")
	desc := getStringFlagSafe(cmd, "description")

	var body string
	if file != emptyValue || content != emptyValue {
		var err error
		body, title, err = readTitleAndBody(file, content, title)
		if err != nil {
			return nil, nil, false, err
		}
	}
	if body == emptyValue && desc != emptyValue {
		body = strings.TrimSpace(desc)
	}
	if kind == objects.KindCommandSpec {
		return nil, nil, false, errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations("command_spec is file-authored CLI DNA; use `zqk new command-spec <command-path> --short ... --description ...`"))
	}
	if title == emptyValue {
		return nil, nil, false, errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("title is required (pass --title, --file, or --content). For printable YAML only: zqk object template %s", kind)))
	}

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
		return nil, nil, false, err
	}
	// --req/--goal lineage refs are persisted by applyRelationalFlags, which
	// honours per-kind forbidden fields (GH-946); here they only gate CAS crossing.
	reqID := getTrimmedStringFlag(cmd, "req")
	goalID := getTrimmedStringFlag(cmd, "goal")
	effort := getTrimmedStringFlag(cmd, "estimated-effort")
	if effort == emptyValue {
		effort = getTrimmedStringFlag(cmd, "effort")
	}
	if effort != emptyValue {
		objData[objects.FieldKeyEstimatedEffort] = effort
	} else if kind == objects.KindAgentTask {
		objData[objects.FieldKeyEstimatedEffort] = "2h"
	}
	wantPromote := getBoolFlagSafe(cmd, "promote")
	wantCAS := getBoolFlagSafe(cmd, "cas")
	if kind == objects.KindBacklogItem && (wantPromote || wantCAS) && reqID == emptyValue && goalID == emptyValue {
		return nil, nil, false, errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(
			"backlog_item crossing CAS requires a hierarchical parent: pass --req <REQ-*> or --goal <GOAL-*> (GH#963)"))
	}
	if kind == objects.KindAgentTask {
		if _, ok := objData[objects.FieldKeyArtifacts]; !ok {
			objData[objects.FieldKeyArtifacts] = []any{}
		}
	}
	inverseLinks, err := applyRelationalFlags(cmd, kind, objData)
	if err != nil {
		return nil, nil, false, err
	}
	if err := validateMintObjectQuality(cmd.Context(), kind, objData, wantCAS || wantPromote); err != nil {
		return nil, nil, false, err
	}
	return objData, inverseLinks, wantCAS, nil
}

func finalizeMintedObject(cmd *cobra.Command, projectRoot, kind, id string, objData map[string]any, inverseLinks []pendingInverseLink, wantCAS bool) error {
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
	emitFirstPromotionReadinessHint(cmd, kind, id, objData, wantCAS)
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

type commandSpecOptions struct {
	force          bool
	fromCmd        bool
	use            string
	short          string
	description    string
	aliasesStr     string
	argsType       string
	argsCount      int
	argsMin        int
	argsMax        int
	flagDefs       []string
	exampleDefs    []string
	runEName       string
	commonFlagsVal bool
	asyncVal       bool
}

func readCommandSpecOptions(cmd *cobra.Command) commandSpecOptions {
	return commandSpecOptions{
		force:          getBoolFlagSafe(cmd, "force"),
		fromCmd:        getBoolFlagSafe(cmd, "from-cmd"),
		use:            getStringFlagSafe(cmd, "use"),
		short:          getStringFlagSafe(cmd, "short"),
		description:    getStringFlagSafe(cmd, "description"),
		aliasesStr:     getStringFlagSafe(cmd, "aliases"),
		argsType:       getStringFlagSafe(cmd, "args-type"),
		argsCount:      getIntFlagSafe(cmd, "args-count"),
		argsMin:        getIntFlagSafe(cmd, "args-min"),
		argsMax:        getIntFlagSafe(cmd, "args-max"),
		flagDefs:       getStringArrayFlagSafe(cmd, "flag"),
		exampleDefs:    getStringArrayFlagSafe(cmd, "example"),
		runEName:       getStringFlagSafe(cmd, "run-e"),
		commonFlagsVal: getBoolFlagWithDefault(cmd, "common-flags", true),
		asyncVal:       getBoolFlagSafe(cmd, "async"),
	}
}

func runNewCommandSpec(cmd *cobra.Command, args []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	specsDir := resolveCommandSpecsDir(projectRoot)

	outputPath, defaultUse, err := commandSpecOutputPath(specsDir, args[0])
	if err != nil {
		return err
	}
	opts := readCommandSpecOptions(cmd)
	if !opts.force {
		if _, statErr := fileutil.Stat(outputPath); statErr == nil {
			return errfmt.Errorf("command spec already exists: %s (pass --force to replace)", outputPath)
		} else if !fileutil.IsNotExist(statErr) {
			return errfmt.Newf("inspect command spec path").Wrap(statErr)
		}
	}

	segments := parsePathSegments(args[0])
	foundCmd := findCobraCommand(cmd.Root(), segments)
	if opts.fromCmd && foundCmd == nil {
		return errfmt.Errorf("command %q not found in registered CLI command tree", args[0])
	}

	spec, err := buildCommandSpecFile(opts, defaultUse, segments, foundCmd)
	if err != nil {
		return err
	}
	if err := paths.EnsureDir(filepath.Dir(outputPath), paths.DirPerm755); err != nil {
		return errfmt.Newf("create command spec directory").Wrap(err)
	}
	schemaRef, err := resolveCommandSpecSchemaRef(specsDir, outputPath)
	if err != nil {
		return err
	}
	spec.Schema = schemaRef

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
		objects.FieldKeyUse:  spec.Name,
		"flags_count":        len(spec.Flags),
		"examples_count":     len(spec.Help.Examples),
	})
}

func buildCommandSpecFile(opts commandSpecOptions, defaultUse string, segments []string, foundCmd *cobra.Command) (commandSpecFile, error) {
	spec := commandSpecFile{}
	use := opts.use
	short := opts.short
	description := opts.description

	introspect := opts.fromCmd || (foundCmd != nil && (short == "" || description == ""))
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
		if opts.aliasesStr == "" && len(foundCmd.Aliases) > 0 {
			spec.Aliases = foundCmd.Aliases
		}
	}

	if use = strings.TrimSpace(use); use == emptyValue {
		use = defaultUse
	}
	if strings.TrimSpace(short) == emptyValue {
		return commandSpecFile{}, errfmt.Errorf("short is required (pass --short or --from-cmd)")
	}
	if strings.TrimSpace(description) == emptyValue {
		description = short
	}

	spec.Name = use
	spec.Short = strings.TrimSpace(short)
	spec.Description = strings.TrimSpace(description)
	if opts.aliasesStr != "" {
		for _, a := range strings.Split(opts.aliasesStr, ",") {
			if a = strings.TrimSpace(a); a != "" {
				spec.Aliases = append(spec.Aliases, a)
			}
		}
	}

	spec.Args = resolveCommandSpecArgs(opts, introspect, foundCmd, use)
	spec.Flags = resolveCommandSpecFlags(opts.flagDefs, introspect, foundCmd)
	spec.Help = &clipkg.HelpSpec{
		Examples: resolveCommandSpecExamples(opts.exampleDefs, segments, introspect, foundCmd),
	}
	spec.RunE = resolveCommandSpecRunE(opts.runEName, segments)
	commonFlagsVal := opts.commonFlagsVal
	spec.CommonFlags = &commonFlagsVal
	spec.Async = opts.asyncVal
	return spec, nil
}

func resolveCommandSpecArgs(opts commandSpecOptions, introspect bool, foundCmd *cobra.Command, use string) *clipkg.ArgsSpec {
	switch {
	case opts.argsType != "":
		specArgs := &clipkg.ArgsSpec{Type: opts.argsType}
		if opts.argsCount > 0 {
			count := opts.argsCount
			specArgs.Count = &count
		}
		if opts.argsMin > 0 {
			minVal := opts.argsMin
			specArgs.Min = &minVal
		}
		if opts.argsMax > 0 {
			maxVal := opts.argsMax
			specArgs.Max = &maxVal
		}
		return specArgs
	case introspect && foundCmd != nil:
		switch {
		case strings.Contains(use, "<"):
			count := strings.Count(use, "<")
			return &clipkg.ArgsSpec{Type: "exact", Count: &count}
		case strings.Contains(use, "[") && strings.Contains(use, "..."):
			zero := 0
			return &clipkg.ArgsSpec{Type: "minimum", Min: &zero}
		default:
			return &clipkg.ArgsSpec{Type: "no_args"}
		}
	default:
		return &clipkg.ArgsSpec{Type: "no_args"}
	}
}

func resolveCommandSpecFlags(flagDefs []string, introspect bool, foundCmd *cobra.Command) []clipkg.FlagSpec {
	if len(flagDefs) > 0 {
		var flags []clipkg.FlagSpec
		for _, fDef := range flagDefs {
			parts := strings.SplitN(fDef, ":", 5)
			if len(parts) < 2 {
				continue
			}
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
			flags = append(flags, fs)
		}
		return flags
	}
	if !introspect || foundCmd == nil {
		return nil
	}
	commonFlagsMap := map[string]bool{
		"format": true, "output": true, "verbose": true, "quiet": true,
		"timeout": true, "columns": true, "context": true, "help": true,
		"ignore-scheduler-down": true, "profile": true,
	}
	var flags []clipkg.FlagSpec
	foundCmd.Flags().VisitAll(func(f *pflag.Flag) {
		if commonFlagsMap[f.Name] {
			return
		}
		fType := inferFlagType(f)
		flags = append(flags, clipkg.FlagSpec{
			Name:        f.Name,
			Shorthand:   f.Shorthand,
			Type:        fType,
			Default:     inferFlagDefault(f, fType),
			Description: f.Usage,
		})
	})
	return flags
}

func inferFlagType(f *pflag.Flag) string {
	switch f.Value.Type() {
	case "bool":
		return "bool"
	case "int", "int32", "int64":
		return "int"
	case "stringSlice", "stringArray":
		return "string_array"
	case "duration":
		return "duration"
	default:
		return "string"
	}
}

func inferFlagDefault(f *pflag.Flag, fType string) any {
	switch fType {
	case "bool":
		return f.DefValue == "true"
	case "int":
		if iv, err := strconv.Atoi(f.DefValue); err == nil {
			return iv
		}
		return f.DefValue
	default:
		if f.DefValue == "" {
			return nil
		}
		return f.DefValue
	}
}

func resolveCommandSpecExamples(exampleDefs []string, segments []string, introspect bool, foundCmd *cobra.Command) []clipkg.HelpExampleSpec {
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
		examples = parseCobraExamples(foundCmd.Example)
	}
	if len(examples) == 0 {
		examples = append(examples, clipkg.HelpExampleSpec{
			Comment: "Run " + strings.Join(segments, " "),
			Command: "%s " + strings.Join(segments, " "),
		})
	}
	return examples
}

func parseCobraExamples(exampleText string) []clipkg.HelpExampleSpec {
	var examples []clipkg.HelpExampleSpec
	var currentComment string
	for _, l := range strings.Split(exampleText, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "//") {
			currentComment = strings.TrimSpace(strings.TrimLeft(l, "#/ "))
			continue
		}
		if currentComment == "" {
			currentComment = "Example invocation"
		}
		examples = append(examples, clipkg.HelpExampleSpec{
			Comment: currentComment,
			Command: l,
		})
		currentComment = ""
	}
	return examples
}

func resolveCommandSpecRunE(runEName string, segments []string) string {
	if runEName != "" {
		return runEName
	}
	var parts []string
	for _, seg := range segments {
		parts = append(parts, toPascalCase(seg))
	}
	return "run" + strings.Join(parts, "")
}

func resolveCommandSpecSchemaRef(specsDir, outputPath string) (string, error) {
	schemaPath := filepath.Join(specsDir, "schemas", "command_spec.schema.json")
	if _, statErr := fileutil.Stat(schemaPath); statErr != nil {
		altSchemaPath := filepath.Join(specsDir, "_schemas", "command_spec.schema.json")
		if _, altErr := fileutil.Stat(altSchemaPath); altErr == nil {
			schemaPath = altSchemaPath
		}
	}
	schemaRef, err := filepath.Rel(filepath.Dir(outputPath), schemaPath)
	if err != nil {
		return "", errfmt.Newf("resolve command spec schema").Wrap(err)
	}
	return filepath.ToSlash(schemaRef), nil
}

func resolveCommandSpecsDir(projectRoot string) string {
	configPath := filepath.Join(projectRoot, paths.ProcessInternalConfigsDir, paths.PathsConfigFile)
	var configuredPath string
	if config, err := validation.LoadPathsConfig(configPath); err == nil && config != nil {
		configuredPath = strings.TrimSpace(config.Paths[paths.PathKeyCommandSpecs])
	}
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
	extendsName := getStringFlagSafe(cmd, "extends")
	out := getStringFlagSafe(cmd, "output")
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

	name := getStringFlagSafe(cmd, "name")
	desc := getStringFlagSafe(cmd, "description")
	out := getStringFlagSafe(cmd, "output")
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

	name := getStringFlagSafe(cmd, "name")
	version := getStringFlagSafe(cmd, "version")
	desc := getStringFlagSafe(cmd, "description")
	author := getStringFlagSafe(cmd, "author")
	license := getStringFlagSafe(cmd, "license")
	cellType := getStringFlagSafe(cmd, "cell-type")
	goalMetric := getStringFlagSafe(cmd, "goal-metric")
	goalTarget := getStringFlagSafe(cmd, "goal-target")
	goalDesc := getStringFlagSafe(cmd, "goal-description")
	out := getStringFlagSafe(cmd, "output")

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
