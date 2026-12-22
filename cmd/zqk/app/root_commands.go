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

// registerCommands registers all implemented commands
// Commands are organized into logical groups with common and specialized subcommands
func registerCommands() {
	includeAdmin := includeAdminCommands(os.Args, testing.Testing())
	// getting_started must be registered before any subcommand uses GroupID
	// "getting_started" (e.g. quickstart) — cobra panics on Execute otherwise.
	// quickstart GroupID registration.
	rootCmd.AddGroup(&cobra.Group{ID: "getting_started", Title: "Getting Started:"})
	rootCmd.AddGroup(&cobra.Group{ID: "everyday", Title: "Everyday Commands:"})
	rootCmd.AddGroup(&cobra.Group{ID: "integrations", Title: "Integrations & Automation:"})
	rootCmd.AddGroup(&cobra.Group{ID: "advanced", Title: "Advanced Knowledge Kernel:"})
	if includeAdmin {
		rootCmd.AddGroup(&cobra.Group{ID: "admin", Title: "Administration:"})
	}

	// Ensure field registry is loaded before adding object command so dynamic kind commands
	// are available (e.g. when ZQK_TEST_ROOT was set by test before NewRootCommand()).
	// _ = reg.LoadFields() // PERF: Deferred to RegisterDynamicKindCommands
	objects.GetGlobalFieldRegistry()
	// Object operations group (CRUD, query, and management)
	objCmd := object.NewObjectCmd()
	object.RegisterDynamicKindCommands(objCmd)
	objCmd.GroupID = "everyday"
	objCmd.AddCommand(mutatecmd.NewMutateCmd())
	objCmd.AddCommand(rollbackcmd.NewRollbackCmd())
	objCmd.AddCommand(newcmd.NewNewCmd())
	rootCmd.AddCommand(objCmd)

	// Top-level autonomous execution loop (zqk do / zqk auto-exec)
	doCmdInst := do.NewDoCmd()
	doCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(doCmdInst)

	// Top-level one-signal TPM boot alias (zqk go -> zqk agent boot)
	goCmdInst := agent.NewGoCmd()
	clipkg.DeclareAliasOf(goCmdInst, "agent boot")
	goCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(goCmdInst)

	// Priority plan git-branch lifecycle primitives (zqk plan branch <PRI-ID>)
	planCmdInst := plancmd.NewPlanCmd()
	planCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(planCmdInst)

	// Turnkey autopilot convergence runner (zqk autopilot / zqk pilot)
	autopilotCmdInst := autopilot.NewAutopilotCmd()
	autopilotCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(autopilotCmdInst)

	// Top-level inspect command (declared hidden alias for canonical `object inspect`)
	inspectCmdInst := object.NewInspectCmd()
	clipkg.RewriteSubcommandHelpPath(inspectCmdInst, "object inspect", "inspect")
	clipkg.MarkDeclaredAlias(inspectCmdInst, "object inspect")
	inspectCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(inspectCmdInst)

	// Top-level get command (shortcut for object get)
	getCmdInst := object.NewGetCmd()
	getCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(getCmdInst)

	// Progressive disclosure acronym and ontology explain command (zqk explain / zqk glossary)
	explainCmdInst := explain.NewExplainCmd()
	explainCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(explainCmdInst)

	// System operations group (health, validation, and maintenance)
	systemCmdInst := system.NewSystemCmd()
	systemCmdInst.GroupID = "everyday"
	systemCmdInst.AddCommand(precommit.NewPreCommitCmd())
	systemCmdInst.AddCommand(reports.NewReportsCmd())
	systemCmdInst.AddCommand(NewCompletionCmd(rootCmd))
	rootCmd.AddCommand(systemCmdInst)

	// In-process code search engine (grep / zgrep)
	grepCmdInst := grep.NewGrepCmd()
	grepCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(grepCmdInst)

	// Native AST refactor and impact engine
	refactorCmdInst := refactorcmd.NewRefactorCmd()
	refactorCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(refactorCmdInst)
	impactCmdInst := refactorcmd.NewImpactCmd()
	impactCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(impactCmdInst)

	// Declarative ZPARQL graph query engine
	queryCmdInst := querycmd.NewQueryCmd()
	queryCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(queryCmdInst)

	// Declarative ZQL mutation and transaction engine
	mutateCmdInst := mutatecmd.NewMutateCmd()
	mutateCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(mutateCmdInst)

	// Health check registry (list, enable/disable, run monitors)
	if includeAdmin {
		healthchkCmdInst := healthchk.NewHealthchkCmd()
		healthchkCmdInst.GroupID = "admin"
		rootCmd.AddCommand(healthchkCmdInst)
	}

	// Documentation management group
	docmanCmdInst := docman.NewDocmanCmd()
	docmanCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(docmanCmdInst)

	// Learn curriculum — onboarding adjacent, not core everyday CRUD
	learnCmdInst := learn.NewLearnCmd()
	learnCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(learnCmdInst)

	// Graph operations group (reasoning and raw queries; graph.NewGraphCmd already registers 'query')
	graphCmdInst := graph.NewGraphCmd()
	graphCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(graphCmdInst)

	// Ambient operations group
	ambientCmdInst := ambient.NewAmbientCmd()
	ambientCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(ambientCmdInst)

	// Internal operations group (admin-only, for managing built-in and internal objects)
	internalCmdInst := internal.NewInternalCmd()
	if includeAdmin {
		internalCmdInst.GroupID = "admin"
		rootCmd.AddCommand(internalCmdInst)
	}

	// Utility operations group (version, migration, and helpers)
	if includeAdmin {
		utilityCmdInst := utility.NewUtilityCmd()
		utilityCmdInst.GroupID = "admin"
		rootCmd.AddCommand(utilityCmdInst)
	}
	// Top-level `version` — spec `.zqk/cli/specs/root/version_command.yaml` (same Run as utility version).
	versionCmdInst := utility.NewRootVersionCmd()
	clipkg.DeclareAliasOf(versionCmdInst, "utility version")
	versionCmdInst.GroupID = "everyday" // Give it a more appropriate group
	rootCmd.AddCommand(versionCmdInst)

	// Automation and integration group (hooks, CI/CD, and scripts)
	automationCmdInst := automation.NewAutomationCmd()
	automationCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(automationCmdInst)

	// Pre-commit background results (hook reads single file; jobs write category files)
	precommitCmdInst := precommit.NewPreCommitCmd()
	clipkg.DeclareAliasOf(precommitCmdInst, "system pre-commit")
	precommitCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(precommitCmdInst)

	// Quick create — shortcut; canonical draft path is object template (community CLI friction)
	quickstartCmdInst := system.NewQuickstartCmd()
	quickstartCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(quickstartCmdInst)

	// Top-level onboard command (multi-host AI agent onboarding wizard)
	onboardCmdInst := system.NewAgentOnboardCmd()
	onboardCmdInst.Use = "onboard"
	onboardCmdInst.Aliases = []string{"agent-onboard"}
	onboardCmdInst.Short = "Interactive and headless multi-host onboarding wizard for Cursor, Claude Code, Cline, and Windsurf"
	clipkg.DeclareAliasOf(onboardCmdInst, "system agent-onboard")
	onboardCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(onboardCmdInst)

	// Top-level init command (zero-friction Day-0 onboarding)
	initCmdInst := system.NewInitCmd()
	clipkg.DeclareAliasOf(initCmdInst, "system init")
	initCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(initCmdInst)

	// Top-level run command for portable swarm packages
	runCmdInst := swarm.NewTopLevelRunCmd()
	clipkg.DeclareAliasOf(runCmdInst, "swarm run")
	runCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(runCmdInst)

	// Top-level prime command (1-command brownfield repo priming)
	primeCmdInst := prime.NewPrimeCmd()
	primeCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(primeCmdInst)

	// Top-level demo command (interactive terminal showcase)
	demoCmdInst := demo.NewDemoCmd()
	demoCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(demoCmdInst)

	// Cold episodic snapshot/recall (CONTEXT_PAGING_DESIGN v0.2)
	// TRACK: https://github.com/zqk-os/zqk/pull/1215
	contextCmdInst := contextcmd.NewContextCmd()
	contextCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(contextCmdInst)

	// Top-level test-drive command (interactive developer onboarding walkthrough)
	testDriveCmdInst := system.NewTestDriveCmd()
	testDriveCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(testDriveCmdInst)

	// Tray: named shortcuts to zqk argv (.zqk/tray.yaml over embedded defaults)
	trayCmdInst := tray.NewTrayCmd()
	clipkg.DeclareAliasOf(trayCmdInst, "service tray")
	trayCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(trayCmdInst)

	// Draft templates (new) — shortcut; prefer object template for community orientation
	newcmdCmdInst := newcmd.NewNewCmd()
	clipkg.DeclareAliasOf(newcmdCmdInst, "object new")
	newcmdCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(newcmdCmdInst)

	// Reports group (AI metrics: PCS, EDD, D&B)
	reportsCmdInst := reports.NewReportsCmd()
	clipkg.DeclareAliasOf(reportsCmdInst, "system reports")
	reportsCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(reportsCmdInst)

	// Traceability matrices (vetting CSVs, registry; see docs/architecture/MATRIX_CLI_STRATEGY.md)
	matrixcmdCmdInst := matrixcmd.NewMatrixCmd()
	matrixcmdCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(matrixcmdCmdInst)

	// MCP server group
	mcpCmdInst := mcp.NewMCPCmd()
	mcpCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(mcpCmdInst)

	// Cryptographic Human-in-the-Loop Mutation Approval Gate (zqk gate)
	gateCmdInst := gatecmd.NewGateCmd()
	gateCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(gateCmdInst)

	// Protected-path write grants (zqk grant issue|list|revoke)
	grantCmdInst := grantcmd.NewGrantCmd()
	grantCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(grantCmdInst)

	// Privileged capability broker diagnostics (zqk broker doctor)
	brokerCmdInst := brokercmd.NewBrokerCmd()
	brokerCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(brokerCmdInst)

	// Change attestation and signed override verification (zqk attest record|verify|disparity)
	attestCmdInst := attestcmd.NewAttestCmd()
	attestCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(attestCmdInst)

	// Universal External Respiration Gateway and CAS Scraping Cache (zqk io)
	ioCmdInst := iocmd.NewIOCmd()
	ioCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(ioCmdInst)

	// External issue tracker sync (GitHub, Linear)
	syncCmdInst := synccmd.NewSyncCmd()
	syncCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(syncCmdInst)

	// Kernel skill pack seal & verification (zqk skill verify|seal)
	skillCmdInst := skillcmd.NewSkillCmd()
	skillCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(skillCmdInst)

	// Observer agent (AST extraction, knowledge kernel)
	observerCmdInst := observer.NewObserverCmd()
	observerCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(observerCmdInst)

	// Keystore operations group
	keystoreCmdInst := keystore.NewKeystoreCmd()
	keystoreCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(keystoreCmdInst)

	// Scheduler — operator tooling; keep near everyday but not orientation clutter
	schedulerCmdInst := scheduler.NewSchedulerCmd()
	schedulerCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(schedulerCmdInst)

	// Daemon process group overseer and lifecycle management
	daemonCmdInst := daemon.NewDaemonCmd()
	daemonCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(daemonCmdInst)

	// Kernel steward and runtime lifecycle
	kernelCmdInst := kernel.NewKernelCmd()
	kernelCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(kernelCmdInst)

	// Local CI — commit locally, checkout SHA elsewhere, run tests
	ciCmdInst := cicmd.NewCICmd()
	ciCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(ciCmdInst)

	// Callback operations group
	callbackCmdInst := callback.NewCallbackCmd()
	callbackCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(callbackCmdInst)

	// Rollback (lifecycle/maintenance snapshots: list, apply, reconstruct)
	rollbackcmdCmdInst := rollbackcmd.NewRollbackCmd()
	clipkg.DeclareAliasOf(rollbackcmdCmdInst, "object rollback")
	rollbackcmdCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(rollbackcmdCmdInst)

	// Semantic operations group
	semanticCmdInst := semantic.NewSemanticCmd()
	semanticCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(semanticCmdInst)

	// Spec operations group (programmatic spec management, CRIT-9036)
	specCmdInst := spec.NewSpecCmd()
	clipkg.DeclareAliasOf(specCmdInst, "object spec")
	specCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(specCmdInst)

	// Organizational operations group
	organizationalCmdInst := organizational.NewOrganizationalCmd()
	organizationalCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(organizationalCmdInst)

	// Domain ontology discovery and registration
	domainCmdInst := domain.NewDomainCmd()
	domainCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(domainCmdInst)

	// Ontology import and translation
	ontologyCmdInst := ontology.NewOntologyCmd()
	ontologyCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(ontologyCmdInst)

	// Workflow guidance commands
	workflowCmdInst := workflow.NewWorkflowCmd()
	validateCmdInst := validate.NewValidateCmd()
	workflowCmdInst.GroupID = "everyday"
	validateCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(workflowCmdInst)
	rootCmd.AddCommand(validateCmdInst)

	// Auth (login, logout) for session lifecycle
	authCmdInst := NewAuthCmd()
	authCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(authCmdInst)

	// Join: connect to a peer kernel in the Sovereign Mesh
	joinCmdInst := NewJoinCmd()
	joinCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(joinCmdInst)

	// Mesh: manage the federated economy (canonical `sync` lives at top level; do not duplicate under `mesh`)
	meshCmdInst := mesh.NewMeshCmd()
	meshCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(meshCmdInst)

	// Autonomy Inbox: human-in-the-loop proposal review
	inboxCmdInst := inbox.NewInboxCmd()
	inboxCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(inboxCmdInst)

	// Agent correspondence feed (steer / emit-status) — Go-only ship path
	feedCmdInst := feed.NewFeedCmd()
	feedCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(feedCmdInst)

	// Swarm throughput dashboard (MMORCH)
	swarmCmdInst := swarm.NewSwarmCmd()
	swarmCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(swarmCmdInst)

	// Holonic Swarm Package management (init, seal, validate)
	packCmdInst := packcmd.NewPackCmd()
	packCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(packCmdInst)

	kindPackCmd := kindpack.NewKindPackCmd()
	kindPackCmd.GroupID = "advanced"
	rootCmd.AddCommand(kindPackCmd)

	// Modular Language Bundles & Dynamic Process Packs (zqk bundle)
	bundleCmdInst := bundlecmd.NewBundleCmd()
	bundleCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(bundleCmdInst)

	// Core Generic Scenario Evaluation Framework (zqk eval)
	evalCmdInst := evalcmd.NewEvalCmd()
	evalCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(evalCmdInst)

	// Semantic Intake Pipeline
	intakeCmdInst := intake.NewIntakeCmd()
	intakeCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(intakeCmdInst)

	// Vendor: vendor-specific integrations and IDE adapters
	vendorCmdInst := vendor.NewVendorCmd()
	vendorCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(vendorCmdInst)

	// Rules: Multi-host IDE directives and rules generator
	rulesCmdInst := bldr_cli_cmd_v1.NewRulesCommandBuilder()
	rulesCmdInst.AddCommand(bldr_cli_cmd_v1.NewRulesGenerateCommandBuilder())
	rulesCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(rulesCmdInst)

	// Ops commands
	opsCmdInst := ops.NewOpsCmd()
	opsCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(opsCmdInst)

	// Service management: background supervisor, host units, and daemon lifecycles
	serviceCmdInst := scheduler.NewServiceCmd()
	clipkg.DeclareAliasOf(serviceCmdInst, "scheduler service")
	serviceCmdInst.GroupID = "advanced"
	serviceCmdInst.AddCommand(tray.NewTrayCmd())
	rootCmd.AddCommand(serviceCmdInst)

	// Job management: declared hidden alias for canonical `scheduler`
	jobCmdInst := job.NewJobCmd()
	clipkg.MarkDeclaredAlias(jobCmdInst, "scheduler")
	jobCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(jobCmdInst)

	// Policy management

	// TRACK: doctor command (2026-09-02)

	// Shell completion (bash, zsh, fish)
	completionCmd := NewCompletionCmd(rootCmd)
	completionCmd.GroupID = "integrations"
	rootCmd.AddCommand(completionCmd)

	// Priority plan shortcuts (pplan add/remove/current/next/prev):
	// stranger/community default excludes — same opt-in as MCP IsStudioPackToolsEnabled.
	// TRACK: stranger-cli-surface (open-core)
	if shouldRegisterStudioPackCLI() {
		pplanCmdInst := object.NewRootPPlanCmd()
		pplanCmdInst.GroupID = "everyday"
		rootCmd.AddCommand(pplanCmdInst)
	}

	// Multi-agent orchestration
	agentCmdInst := agent.NewAgentCmd()
	agentCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(agentCmdInst)

	// Live kernel state tree and mutation journal
	stateCmdInst := state.NewStateCmd()
	stateCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(stateCmdInst)

	// Interactive full-screen terminal mission control
	uiCmdInst := ui.NewUICmd()
	uiCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(uiCmdInst)

	// Executable test case runner and criteria verification
	testCmdInst := testcmd.NewTestCmd()
	testCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(testCmdInst)
	system.RegisterTestDashboardWarmer(testcmd.WarmLiteFile)

	// Top-level convergence measurement & nest management
	convergenceCmdInst := convergence.NewConvergenceCmd()
	convergenceCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(convergenceCmdInst)

	// Single-command natural language steering metabolizer (zqk steer)
	steerCmdInst := steercmd.NewSteerCmd()
	steerCmdInst.GroupID = "everyday"
	rootCmd.AddCommand(steerCmdInst)

	// Deny-by-default capability surface (zqk capability)
	capabilityCmdInst := capabilitycmd.NewCapabilityCmd()
	capabilityCmdInst.GroupID = "getting_started"
	rootCmd.AddCommand(capabilityCmdInst)

	// Native N-Vector evaluation registry & steering signal stream (zqk vector)
	vectorCmdInst := vectorcmd.NewVectorCmd()
	vectorCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(vectorCmdInst)

	// Universal Tool & Model Gradient Router (zqk router)
	routerCmdInst := routercmd.NewRouterCmd()
	routerCmdInst.GroupID = "advanced"
	rootCmd.AddCommand(routerCmdInst)

	// First-class model provider profiles, selection, and probes (zqk llm)
	llmCmdInst := llmcmd.NewLLMCmd()
	llmCmdInst.GroupID = "integrations"
	rootCmd.AddCommand(llmCmdInst)

	// Only available in zqk-admin binary
	isAdminBinary := len(os.Args) > 0 && (strings.HasSuffix(os.Args[0], "zqk-admin") || strings.HasSuffix(os.Args[0], "zqk-admin.exe"))

	if isAdminBinary {
		rootCmd.AddCommand(ambientCmdInst)
		rootCmd.AddCommand(internalCmdInst)
		rootCmd.AddCommand(ontologyCmdInst)
		rootCmd.AddCommand(matrixcmdCmdInst)
		rootCmd.AddCommand(organizationalCmdInst)
		rootCmd.AddCommand(callbackCmdInst)
		rootCmd.AddCommand(intakeCmdInst)
		rootCmd.AddCommand(keystoreCmdInst)
		rootCmd.AddCommand(domainCmdInst)
		rootCmd.AddCommand(observerCmdInst)
		rootCmd.AddCommand(semanticCmdInst)
		rootCmd.AddCommand(specCmdInst)
		rootCmd.AddCommand(meshCmdInst)
	}

	// Domain-specific commands (future)
	// rootCmd.AddCommand(domain.NewBacklogCmd())
	// rootCmd.AddCommand(domain.NewGoalCmd())
	// rootCmd.AddCommand(domain.NewMilestoneCmd())
	// rootCmd.AddCommand(domain.NewWorkstreamCmd())
	// rootCmd.AddCommand(domain.NewPriorityPlanCmd())

	// Admin group and commands are only registered when includeAdmin is true.
}
