package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/agent"
	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	attestcmd "github.com/zqk-os/zqk/cmd/zqk/attest"
	"github.com/zqk-os/zqk/cmd/zqk/automation"
	"github.com/zqk-os/zqk/cmd/zqk/autopilot"
	brokercmd "github.com/zqk-os/zqk/cmd/zqk/broker"
	bundlecmd "github.com/zqk-os/zqk/cmd/zqk/bundle"
	cacmd "github.com/zqk-os/zqk/cmd/zqk/ca"
	"github.com/zqk-os/zqk/cmd/zqk/callback"
	capabilitycmd "github.com/zqk-os/zqk/cmd/zqk/capability"
	cicmd "github.com/zqk-os/zqk/cmd/zqk/ci"
	contextcmd "github.com/zqk-os/zqk/cmd/zqk/contextcmd"
	"github.com/zqk-os/zqk/cmd/zqk/convergence"
	"github.com/zqk-os/zqk/cmd/zqk/daemon"
	"github.com/zqk-os/zqk/cmd/zqk/demo"
	"github.com/zqk-os/zqk/cmd/zqk/do"
	"github.com/zqk-os/zqk/cmd/zqk/docman"
	"github.com/zqk-os/zqk/cmd/zqk/domain"
	evalcmd "github.com/zqk-os/zqk/cmd/zqk/eval"
	"github.com/zqk-os/zqk/cmd/zqk/explain"
	"github.com/zqk-os/zqk/cmd/zqk/feed"
	gatecmd "github.com/zqk-os/zqk/cmd/zqk/gate"
	grantcmd "github.com/zqk-os/zqk/cmd/zqk/grant"
	"github.com/zqk-os/zqk/cmd/zqk/graph"
	"github.com/zqk-os/zqk/cmd/zqk/grep"
	"github.com/zqk-os/zqk/cmd/zqk/healthchk"
	"github.com/zqk-os/zqk/cmd/zqk/inbox"
	"github.com/zqk-os/zqk/cmd/zqk/intake"
	iocmd "github.com/zqk-os/zqk/cmd/zqk/io"
	"github.com/zqk-os/zqk/cmd/zqk/job"
	"github.com/zqk-os/zqk/cmd/zqk/kernel"
	"github.com/zqk-os/zqk/cmd/zqk/keystore"
	"github.com/zqk-os/zqk/cmd/zqk/kindpack"
	"github.com/zqk-os/zqk/cmd/zqk/learn"
	llmcmd "github.com/zqk-os/zqk/cmd/zqk/llm"
	matrixcmd "github.com/zqk-os/zqk/cmd/zqk/matrix"
	"github.com/zqk-os/zqk/cmd/zqk/mcp"
	"github.com/zqk-os/zqk/cmd/zqk/mesh"
	mutatecmd "github.com/zqk-os/zqk/cmd/zqk/mutate"
	newcmd "github.com/zqk-os/zqk/cmd/zqk/new"
	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/cmd/zqk/observer"
	"github.com/zqk-os/zqk/cmd/zqk/ontology"
	"github.com/zqk-os/zqk/cmd/zqk/ops"
	"github.com/zqk-os/zqk/cmd/zqk/organizational"
	packcmd "github.com/zqk-os/zqk/cmd/zqk/pack"
	plancmd "github.com/zqk-os/zqk/cmd/zqk/plan"
	"github.com/zqk-os/zqk/cmd/zqk/precommit"
	"github.com/zqk-os/zqk/cmd/zqk/prime"
	querycmd "github.com/zqk-os/zqk/cmd/zqk/query"
	refactorcmd "github.com/zqk-os/zqk/cmd/zqk/refactor"
	"github.com/zqk-os/zqk/cmd/zqk/reports"
	rollbackcmd "github.com/zqk-os/zqk/cmd/zqk/rollback"
	routercmd "github.com/zqk-os/zqk/cmd/zqk/router"
	"github.com/zqk-os/zqk/cmd/zqk/scheduler"
	"github.com/zqk-os/zqk/cmd/zqk/secret"
	"github.com/zqk-os/zqk/cmd/zqk/semantic"
	skillcmd "github.com/zqk-os/zqk/cmd/zqk/skill"
	"github.com/zqk-os/zqk/cmd/zqk/spec"
	"github.com/zqk-os/zqk/cmd/zqk/state"
	steercmd "github.com/zqk-os/zqk/cmd/zqk/steer"
	"github.com/zqk-os/zqk/cmd/zqk/swarm"
	synccmd "github.com/zqk-os/zqk/cmd/zqk/sync"
	"github.com/zqk-os/zqk/cmd/zqk/system"
	testcmd "github.com/zqk-os/zqk/cmd/zqk/test"
	"github.com/zqk-os/zqk/cmd/zqk/tray"
	"github.com/zqk-os/zqk/cmd/zqk/ui"
	"github.com/zqk-os/zqk/cmd/zqk/utility"
	"github.com/zqk-os/zqk/cmd/zqk/validate"
	vectorcmd "github.com/zqk-os/zqk/cmd/zqk/vector"
	"github.com/zqk-os/zqk/cmd/zqk/vendor"
	"github.com/zqk-os/zqk/cmd/zqk/workflow"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/objects"
	internal "github.com/zqk-os/zqk/pkg/zqkcli"
)

func includeAdminCommands(args []string, isTest bool) bool {
	if isTest {
		return true
	}
	if len(args) == 0 {
		return false
	}
	baseArg := filepath.Base(args[0])
	return strings.HasPrefix(baseArg, "zqk-admin") || strings.HasSuffix(baseArg, ".test")
}

type adminBinaryCommands struct {
	ambient        *cobra.Command
	internal       *cobra.Command
	ontology       *cobra.Command
	matrix         *cobra.Command
	organizational *cobra.Command
	callback       *cobra.Command
	intake         *cobra.Command
	keystore       *cobra.Command
	domain         *cobra.Command
	observer       *cobra.Command
	semantic       *cobra.Command
	spec           *cobra.Command
	mesh           *cobra.Command
}

func registerRootCmd(cmd *cobra.Command, groupID string) *cobra.Command {
	cmd.GroupID = groupID
	rootCmd.AddCommand(cmd)
	return cmd
}

func registerAliasedRootCmd(cmd *cobra.Command, canonicalTarget, groupID string) *cobra.Command {
	clipkg.DeclareAliasOf(cmd, canonicalTarget)
	return registerRootCmd(cmd, groupID)
}

// registerCommands registers all implemented commands
// Commands are organized into logical groups with common and specialized subcommands
func registerCommands() {
	includeAdmin := includeAdminCommands(os.Args, testing.Testing())
	registerCommandGroups(includeAdmin)

	// Ensure field registry is loaded before adding object command so dynamic kind commands
	// are available (e.g. when ZQK_TEST_ROOT was set by test before NewRootCommand()).
	objects.GetGlobalFieldRegistry()

	adminCmds := &adminBinaryCommands{}
	registerCoreEverydayCommands()
	registerWorkflowEverydayCommands()
	registerGettingStartedCommands()
	registerIntegrationCommands(adminCmds)
	registerAdvancedCoreCommands(adminCmds)
	registerAdvancedMeshAndSwarmCommands(adminCmds)
	registerAdminCommands(includeAdmin, adminCmds)
}

func registerCommandGroups(includeAdmin bool) {
	// getting_started must be registered before any subcommand uses GroupID
	// "getting_started" (e.g. quickstart) — cobra panics on Execute otherwise.
	rootCmd.AddGroup(&cobra.Group{ID: "getting_started", Title: "Getting Started:"})
	rootCmd.AddGroup(&cobra.Group{ID: "everyday", Title: "Everyday Commands:"})
	rootCmd.AddGroup(&cobra.Group{ID: "integrations", Title: "Integrations & Automation:"})
	rootCmd.AddGroup(&cobra.Group{ID: "advanced", Title: "Advanced Knowledge Kernel:"})
	if includeAdmin {
		rootCmd.AddGroup(&cobra.Group{ID: "admin", Title: "Administration:"})
	}
}

func registerCoreEverydayCommands() {
	objCmd := object.NewObjectCmd()
	object.RegisterDynamicKindCommands(objCmd)
	objMutateCmd := mutatecmd.NewMutateCmd()
	clipkg.MarkDeclaredAlias(objMutateCmd, "mutate")
	objCmd.AddCommand(objMutateCmd)
	objCmd.AddCommand(rollbackcmd.NewRollbackCmd())
	objNewCmd := newcmd.NewNewCmd()
	clipkg.MarkDeclaredAlias(objNewCmd, "new")
	objCmd.AddCommand(objNewCmd)
	registerRootCmd(objCmd, "everyday")

	registerRootCmd(do.NewDoCmd(), "everyday")
	registerAliasedRootCmd(agent.NewGoCmd(), "agent boot", "everyday")
	registerRootCmd(plancmd.NewPlanCmd(), "everyday")
	registerRootCmd(autopilot.NewAutopilotCmd(), "everyday")

	inspectCmdInst := object.NewInspectCmd()
	clipkg.RewriteSubcommandHelpPath(inspectCmdInst, "object inspect", "inspect")
	clipkg.MarkDeclaredAlias(inspectCmdInst, "object inspect")
	registerRootCmd(inspectCmdInst, "everyday")

	registerRootCmd(object.NewGetCmd(), "everyday")
	registerRootCmd(explain.NewExplainCmd(), "everyday")

	systemCmdInst := system.NewSystemCmd()
	systemCmdInst.AddCommand(precommit.NewPreCommitCmd())
	systemCmdInst.AddCommand(reports.NewReportsCmd())
	systemCmdInst.AddCommand(NewCompletionCmd(rootCmd))
	registerRootCmd(systemCmdInst, "everyday")

	registerRootCmd(grep.NewGrepCmd(), "everyday")
	registerRootCmd(refactorcmd.NewRefactorCmd(), "everyday")
	registerRootCmd(refactorcmd.NewImpactCmd(), "everyday")
	registerRootCmd(querycmd.NewQueryCmd(), "everyday")
	registerRootCmd(mutatecmd.NewMutateCmd(), "everyday")
	registerAliasedRootCmd(utility.NewRootVersionCmd(), "utility version", "everyday")
}

func registerWorkflowEverydayCommands() {
	registerRootCmd(newcmd.NewNewCmd(), "everyday")
	registerRootCmd(gatecmd.NewGateCmd(), "everyday")
	registerRootCmd(grantcmd.NewGrantCmd(), "everyday")
	registerRootCmd(brokercmd.NewBrokerCmd(), "everyday")
	registerRootCmd(attestcmd.NewAttestCmd(), "everyday")
	registerRootCmd(workflow.NewWorkflowCmd(), "everyday")
	registerRootCmd(validate.NewValidateCmd(), "everyday")
	registerRootCmd(NewAuthCmd(), "everyday")

	// Priority plan shortcuts (pplan add/remove/current/next/prev):
	// stranger/community default excludes — same opt-in as MCP IsStudioPackToolsEnabled.
	if shouldRegisterStudioPackCLI() {
		registerRootCmd(object.NewRootPPlanCmd(), "everyday")
	}

	registerRootCmd(state.NewStateCmd(), "everyday")
	registerRootCmd(ui.NewUICmd(), "everyday")
	registerRootCmd(testcmd.NewTestCmd(), "everyday")
	system.RegisterTestDashboardWarmer(testcmd.WarmLiteFile)
	registerRootCmd(steercmd.NewSteerCmd(), "everyday")
}

func registerGettingStartedCommands() {
	registerRootCmd(system.NewQuickstartCmd(), "getting_started")

	onboardCmdInst := system.NewAgentOnboardCmd()
	onboardCmdInst.Use = "onboard"
	onboardCmdInst.Aliases = []string{"agent-onboard"}
	onboardCmdInst.Short = "Interactive and headless multi-host onboarding wizard for Cursor, Claude Code, Cline, and Windsurf"
	registerRootCmd(onboardCmdInst, "getting_started")

	registerRootCmd(system.NewInitCmd(), "getting_started")
	registerAliasedRootCmd(swarm.NewTopLevelRunCmd(), "swarm run", "getting_started")
	registerRootCmd(prime.NewPrimeCmd(), "getting_started")
	registerRootCmd(demo.NewDemoCmd(), "getting_started")
	registerRootCmd(contextcmd.NewContextCmd(), "getting_started")
	registerRootCmd(system.NewTestDriveCmd(), "getting_started")
	registerRootCmd(capabilitycmd.NewCapabilityCmd(), "getting_started")
}

func registerIntegrationCommands(adminCmds *adminBinaryCommands) {
	registerRootCmd(learn.NewLearnCmd(), "integrations")
	registerRootCmd(automation.NewAutomationCmd(), "integrations")
	registerAliasedRootCmd(precommit.NewPreCommitCmd(), "system pre-commit", "integrations")
	registerAliasedRootCmd(tray.NewTrayCmd(), "service tray", "integrations")
	registerAliasedRootCmd(reports.NewReportsCmd(), "system reports", "integrations")
	registerRootCmd(mcp.NewMCPCmd(), "integrations")
	registerRootCmd(iocmd.NewIOCmd(), "integrations")
	registerRootCmd(synccmd.NewSyncCmd(), "integrations")
	registerRootCmd(skillcmd.NewSkillCmd(), "integrations")
	adminCmds.keystore = registerRootCmd(keystore.NewKeystoreCmd(), "integrations")
	registerRootCmd(cacmd.NewCACmd(), "integrations")
	registerRootCmd(scheduler.NewSchedulerCmd(), "integrations")
	registerRootCmd(daemon.NewDaemonCmd(), "integrations")
	registerRootCmd(kernel.NewKernelCmd(), "integrations")
	registerRootCmd(cicmd.NewCICmd(), "integrations")
	adminCmds.callback = registerRootCmd(callback.NewCallbackCmd(), "integrations")
	registerRootCmd(inbox.NewInboxCmd(), "integrations")
	registerRootCmd(feed.NewFeedCmd(), "integrations")
	adminCmds.intake = registerRootCmd(intake.NewIntakeCmd(), "integrations")
	registerRootCmd(vendor.NewVendorCmd(), "integrations")

	rulesCmdInst := bldr_cli_cmd_v1.NewRulesCommandBuilder()
	rulesCmdInst.AddCommand(bldr_cli_cmd_v1.NewRulesGenerateCommandBuilder())
	registerRootCmd(rulesCmdInst, "integrations")

	registerRootCmd(NewCompletionCmd(rootCmd), "integrations")
	registerRootCmd(llmcmd.NewLLMCmd(), "integrations")
	registerRootCmd(secret.NewSecretCmd(), "integrations")
}

func registerAdvancedCoreCommands(adminCmds *adminBinaryCommands) {
	registerRootCmd(docman.NewDocmanCmd(), "advanced")
	registerRootCmd(graph.NewGraphCmd(), "advanced")
	adminCmds.ambient = registerRootCmd(ambient.NewAmbientCmd(), "advanced")
	adminCmds.matrix = registerRootCmd(matrixcmd.NewMatrixCmd(), "advanced")
	adminCmds.observer = registerRootCmd(observer.NewObserverCmd(), "advanced")
	registerAliasedRootCmd(rollbackcmd.NewRollbackCmd(), "object rollback", "advanced")
	adminCmds.semantic = registerRootCmd(semantic.NewSemanticCmd(), "advanced")
	adminCmds.spec = registerRootCmd(spec.NewSpecCmd(), "advanced")
	adminCmds.organizational = registerRootCmd(organizational.NewOrganizationalCmd(), "advanced")
	adminCmds.domain = registerRootCmd(domain.NewDomainCmd(), "advanced")
	adminCmds.ontology = registerRootCmd(ontology.NewOntologyCmd(), "advanced")
}

func registerAdvancedMeshAndSwarmCommands(adminCmds *adminBinaryCommands) {
	registerRootCmd(NewJoinCmd(), "advanced")
	adminCmds.mesh = registerRootCmd(mesh.NewMeshCmd(), "advanced")
	registerRootCmd(swarm.NewSwarmCmd(), "advanced")
	registerRootCmd(packcmd.NewPackCmd(), "advanced")
	registerRootCmd(kindpack.NewKindPackCmd(), "advanced")
	registerRootCmd(bundlecmd.NewBundleCmd(), "advanced")
	registerRootCmd(evalcmd.NewEvalCmd(), "advanced")
	registerRootCmd(ops.NewOpsCmd(), "advanced")

	serviceCmdInst := scheduler.NewServiceCmd()
	serviceCmdInst.AddCommand(tray.NewTrayCmd())
	registerAliasedRootCmd(serviceCmdInst, "scheduler service", "advanced")

	jobCmdInst := job.NewJobCmd()
	clipkg.MarkDeclaredAlias(jobCmdInst, "scheduler")
	registerRootCmd(jobCmdInst, "advanced")

	registerRootCmd(agent.NewAgentCmd(), "advanced")
	registerRootCmd(convergence.NewConvergenceCmd(), "advanced")
	registerRootCmd(vectorcmd.NewVectorCmd(), "advanced")
	registerRootCmd(routercmd.NewRouterCmd(), "advanced")
}

func registerAdminCommands(includeAdmin bool, adminCmds *adminBinaryCommands) {
	if includeAdmin {
		registerRootCmd(healthchk.NewHealthchkCmd(), "admin")
	}

	adminCmds.internal = internal.NewInternalCmd()
	if includeAdmin {
		registerRootCmd(adminCmds.internal, "admin")
		registerRootCmd(utility.NewUtilityCmd(), "admin")
	}

	// Only available in zqk-admin binary
	isAdminBinary := len(os.Args) > 0 && (strings.HasSuffix(os.Args[0], "zqk-admin") || strings.HasSuffix(os.Args[0], "zqk-admin.exe"))
	if isAdminBinary {
		rootCmd.AddCommand(
			adminCmds.ambient,
			adminCmds.internal,
			adminCmds.ontology,
			adminCmds.matrix,
			adminCmds.organizational,
			adminCmds.callback,
			adminCmds.intake,
			adminCmds.keystore,
			adminCmds.domain,
			adminCmds.observer,
			adminCmds.semantic,
			adminCmds.spec,
			adminCmds.mesh,
		)
	}
}
