package system

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/migration"
	"github.com/zqk-os/zqk/pkg/systemcheck/snapshot"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Greenfield init anchors to CWD when neither ZQK_PROJECT_ROOT nor ZQK_TEST_ROOT is set,
// preventing upward directory discovery from walking into parent/HOME .zqk markers.
func determineProjectRoot() string {
	// Check ZQK_PROJECT_ROOT first (explicit override)
	if root := zqkenv.ProjectRoot().Get(); root != emptyValue {
		if _, err := fileutil.Stat(root); err == nil {
			return root
		}
	}

	// Check ZQK_TEST_ROOT (for test scenarios)
	if root := zqkenv.TestRoot().Get(); root != emptyValue {
		if _, err := fileutil.Stat(root); err == nil {
			return root
		}
	}

	// Greenfield init anchors to CWD (handled by caller when empty)
	return ""
}

// greenfield init registers shipped docs via RegisterShippedDocs.
func registerShippedDocsHelper(projectRoot string, logger logging.Logger) error {
	reg, skip, err := docman.RegisterShippedDocs(context.Background(), projectRoot, logger)
	if err != nil {
		return errfmt.Newf("failed to register shipped documentation in kernel graph").Wrap(err)
	}
	if reg > 0 || skip > 0 {
		logging.Fluent(logger).Info("Shipped documentation registered in graph").
			Int("registered", reg).
			Int("skipped", skip).
			Log()
	}
	return nil
}

func seedInitialSystemAndKernelGraph(projectRoot string, noStarter bool, logger logging.Logger) {
	if err := writeSystemAccount(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to create system account").WithError(err).Log()
	}
	if noStarter {
		writeInitialWhatsNextLiteView(projectRoot, false)
		return
	}
	if err := seedStarterKernelGraph(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to seed starter kernel graph").WithError(err).Log()
	}
}

func collectMCPInstallFailures(projectRoot string, mcpRes *mcp.InstallResult, mcpErr error, logger logging.Logger) []string {
	var failures []string
	if mcpErr != nil {
		logging.Fluent(logger).Warn("Failed to auto-install MCP server configuration").
			WithError(mcpErr).
			Log()
		failures = append(failures, fmt.Sprintf("MCP configuration: %v", mcpErr))
	}
	for _, failed := range mcpRes.FailedTargets() {
		relPath := failed.Path
		if rel, rErr := filepath.Rel(projectRoot, failed.Path); rErr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
		failures = append(failures, fmt.Sprintf("MCP config %s (%s): %s", relPath, failed.IDE, failed.Detail))
	}
	return failures
}

func collectAgentOnboardFailures(onboardRes *agentonboard.Result, onboardErr error, logger logging.Logger) []string {
	var failures []string
	if onboardErr != nil {
		logging.Fluent(logger).Warn("Automatic agent onboarding pass encountered issues").WithError(onboardErr).Log()
		failures = append(failures, fmt.Sprintf("agent onboarding: %v", onboardErr))
		return failures
	}
	if onboardRes != nil && (onboardRes.Status == agentonboard.ResultBlocked || onboardRes.Status == agentonboard.ResultFailed) {
		for stageName, st := range onboardRes.Stages {
			if st.Status != agentonboard.StageFailed {
				continue
			}
			// Prefer explicit multi-target write_failures detail when present (GH-2989).
			if detailFailures := writeFailureStrings(st.Detail["write_failures"]); len(detailFailures) > 0 {
				for _, f := range detailFailures {
					failures = append(failures, fmt.Sprintf("agent-onboard stage %s: %s", stageName, f))
				}
				continue
			}
			if strings.TrimSpace(st.Error) == "" {
				continue
			}
			// Split joined multi-target errors so the init summary lists every blocked path.
			parts := splitJoinedWriteFailures(st.Error)
			for _, part := range parts {
				failures = append(failures, fmt.Sprintf("agent-onboard stage %s: %s", stageName, part))
			}
		}
		if len(failures) == 0 {
			failures = append(failures, fmt.Sprintf("agent-onboard finished with status %s", onboardRes.Status))
		}
		logging.Fluent(logger).Warn("Automatic agent onboarding pass did not complete cleanly").
			String("status", onboardRes.Status).
			Log()
	}
	return failures
}

func writeFailureStrings(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func splitJoinedWriteFailures(errText string) []string {
	trimmed := strings.TrimSpace(errText)
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "; ")
	if len(parts) <= 1 {
		return []string{trimmed}
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{trimmed}
	}
	return out
}

// dirHasEntries reports whether dir exists and contains at least one entry.
// An empty .zqk/process skeleton directory is treated as uninitialized (#2808).
func dirHasEntries(dir string) bool {
	entries, err := fileutil.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// isKernelInitialized reports whether projectRoot already contains an initialized ZQK kernel
// (config/zqk.yaml or non-empty .zqk/process), distinguishing a full kernel from a partial .zqk/
// directory left by pre-init `agent-onboard` or `mcp install` (#2701, #2808).
func isKernelInitialized(projectRoot string) bool {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)); err == nil {
		return true
	}
	if dirHasEntries(datacell.ProcessPrimaryDir(projectRoot)) {
		return true
	}
	return false
}

// checkGreenfieldAlreadyInitialized guards greenfield init against overwriting an existing
// initialized kernel while allowing clean non-destructive resume from a partial .zqk/ directory (#2701, #2808).
func checkGreenfieldAlreadyInitialized(projectRoot string, force bool, logger logging.Logger) error {
	if force {
		return nil
	}
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if dirHasEntries(processDir) {
		return errfmt.Errorf("project already initialized (found %s directory). Use --force to overwrite or --legacy for existing project", paths.ProcessDir)
	}
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)); err == nil {
		return errfmt.Errorf("project already initialized (found %s directory). Use --force to overwrite or --legacy for existing project", paths.ProjectDataDir)
	}
	if _, err := fileutil.Stat(projectDataDir); err == nil {
		logging.Fluent(logger).Info("Detected partial .zqk directory without an initialized kernel; resuming initialization non-destructively").
			String(initLogFieldDirectory, projectRoot).
			Log()
	}
	return nil
}

type discoveryDraft struct {
	ProjectType         string `json:"project_type"`
	CustomerType        string `json:"customer_type"`
	Domain              string `json:"domain"`
	Vision              string `json:"vision"`
	Mission             string `json:"mission"`
	Stakeholder         string `json:"stakeholder"`
	Expectations        string `json:"expectations"`
	ImportantDate       string `json:"important_date"`
	ImportantDateReason string `json:"important_date_reason"`
}

func readDiscoveryDraft(projectRoot string) *discoveryDraft {
	draft := &discoveryDraft{}
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if data, err := fileutil.ReadFile(draftPath); err == nil {
		if unmarshalErr := json.Unmarshal(data, draft); unmarshalErr != nil {
			return &discoveryDraft{}
		}
	}
	return draft
}

func saveDiscoveryDraft(projectRoot string, draft *discoveryDraft) {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if err := fileutil.MkdirAll(filepath.Dir(draftPath), paths.DirPerm755); err != nil {
		return
	}
	data, err := json.Marshal(draft)
	if err != nil {
		return
	}
	if writeErr := fileutil.WriteFile(draftPath, data, paths.FilePerm644); writeErr != nil {
		return
	}
}

func hasDiscoveryDraft(projectRoot string) bool {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if _, err := fileutil.Stat(draftPath); err == nil {
		return true
	}
	return false
}

func clearDiscoveryDraft(projectRoot string) {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if err := fileutil.Remove(draftPath); err != nil {
		return
	}
}

func promptWizard(reader *bufio.Reader, out *fileutil.File, promptText, defaultVal string) string {
	if defaultVal != "" {
		fmt.Fprintf(out, "%s [%s]: ", promptText, defaultVal)
	} else {
		fmt.Fprintf(out, "%s: ", promptText)
	}
	input, err := reader.ReadString('\n')
	if err != nil && input == "" {
		return defaultVal
	}
	input = strings.TrimSpace(input)
	if input == "" {
		return defaultVal
	}
	return input
}

// runInteractiveWizard runs the interactive Project Discovery Wizard.
func runInteractiveWizard(projectRoot string, logger logging.Logger) error {
	reader := bufio.NewReader(os.Stdin)
	out := os.Stdout

	draft := readDiscoveryDraft(projectRoot)
	promptDiscoveryWizardFields(projectRoot, reader, out, draft)

	if err := persistDiscoveryWizardObjects(projectRoot, draft, logger); err != nil {
		return err
	}

	clearDiscoveryDraft(projectRoot)
	fmt.Fprintln(out, "\n✓ Discovery complete. Mission, vision, strategic context, stakeholder profile, and important date objects created.")
	return nil
}

func promptDiscoveryWizardFields(projectRoot string, reader *bufio.Reader, out *fileutil.File, draft *discoveryDraft) {
	fmt.Fprintln(out, "\n--- Project Discovery Wizard ---")
	fmt.Fprintln(out, "Let's configure the strategic alignment for this project. (Your progress is auto-saved)")
	fmt.Fprintln(out)

	draft.ProjectType = promptWizard(reader, out, "Project Type (e.g., prototype, new product, enterprise initiative)", draft.ProjectType)
	saveDiscoveryDraft(projectRoot, draft)

	draft.CustomerType = promptWizard(reader, out, "Customer Type (e.g., individual, small team, enterprise)", draft.CustomerType)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Domain = promptWizard(reader, out, "Domain (e.g., Technology, Finance)", draft.Domain)
	saveDiscoveryDraft(projectRoot, draft)

	fmt.Fprintln(out)
	draft.Vision = promptWizard(reader, out, "Vision (What is the desired future state?)", draft.Vision)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Mission = promptWizard(reader, out, "Mission (Why does this project exist?)", draft.Mission)
	saveDiscoveryDraft(projectRoot, draft)

	fmt.Fprintln(out)
	draft.Stakeholder = promptWizard(reader, out, "Primary Stakeholder (e.g., Executive Team, Customers)", draft.Stakeholder)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Expectations = promptWizard(reader, out, "Stakeholder Expectations (comma-separated)", draft.Expectations)
	saveDiscoveryDraft(projectRoot, draft)

	fmt.Fprintln(out)
	draft.ImportantDate = promptWizard(reader, out, "Important Date (e.g., 2026-12-31)", draft.ImportantDate)
	saveDiscoveryDraft(projectRoot, draft)

	draft.ImportantDateReason = promptWizard(reader, out, "Important Date Reason (e.g., Product Launch)", draft.ImportantDateReason)
	saveDiscoveryDraft(projectRoot, draft)
}

func persistDiscoveryWizardObjects(projectRoot string, draft *discoveryDraft, logger logging.Logger) error {
	expectationsStr := strings.Split(draft.Expectations, ",")
	for i := range expectationsStr {
		expectationsStr[i] = strings.TrimSpace(expectationsStr[i])
	}

	ctx := pkgctx.NewSystemContext()
	sp, err := createSystemStorageProvider(ctx, projectRoot)
	if err != nil {
		return err
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	var createErrs []string

	createOrCollect := func(label string, obj map[string]any) string {
		if err := sp.Create(ctx, secCtx, obj); err != nil {
			logging.Fluent(logger).Warn("Failed to create " + label).WithError(err).Log()
			createErrs = append(createErrs, fmt.Sprintf("%s: %v", label, err))
			return emptyValue
		}
		return objects.GetString(obj, objects.FieldKeyID)
	}

	// 1. Mission (required field: mission_statement) — let storage assign ID
	missionTitle := draft.Mission
	if missionTitle == emptyValue {
		missionTitle = "Project mission"
	}
	missionID := createOrCollect("mission", map[string]any{
		objects.FieldKeyKind:             objects.KindMission,
		objects.FieldKeyTitle:            missionTitle,
		objects.FieldKeyMissionStatement: draft.Mission,
		objects.FieldKeyStatus:           objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:    objects.DefaultSchemaVersion,
	})

	// 2. Vision (required field: narrative)
	visionTitle := draft.Vision
	if visionTitle == emptyValue {
		visionTitle = "Project vision"
	}
	visionObj := map[string]any{
		objects.FieldKeyKind:          objects.KindVision,
		objects.FieldKeyTitle:         visionTitle,
		objects.FieldKeyNarrative:     draft.Vision,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if missionID != emptyValue {
		visionObj[objects.FieldKeyMissionRefs] = []string{missionID}
	}
	createOrCollect("vision", visionObj)

	// 3. Strategic context (aggregates wizard answers)
	createOrCollect("strategic_context", map[string]any{
		objects.FieldKeyKind:        objects.KindStrategicContext,
		objects.FieldKeyTitle:       fmt.Sprintf("Strategic Context for %s", draft.ProjectType),
		objects.FieldKeyContextType: "project_foundation",
		objects.FieldKeyContent:     fmt.Sprintf("Vision: %s\nMission: %s\nDomain: %s\nCustomer Type: %s", draft.Vision, draft.Mission, draft.Domain, draft.CustomerType),
	})

	// 4. Stakeholder profile
	createOrCollect("stakeholder_profile", map[string]any{
		objects.FieldKeyKind:            objects.KindStakeholderProfile,
		objects.FieldKeyTitle:           draft.Stakeholder,
		objects.FieldKeyStakeholderType: "decision_maker",
		objects.FieldKeyExpectations:    expectationsStr,
	})

	// 5. Important date
	createOrCollect("important_date", map[string]any{
		objects.FieldKeyKind:        objects.KindImportantDate,
		objects.FieldKeyTitle:       draft.ImportantDateReason,
		objects.FieldKeyDate:        draft.ImportantDate,
		objects.FieldKeyDateType:    "deadline",
		objects.FieldKeyImportance:  "high",
		objects.FieldKeyImpactScope: "project_wide",
	})

	if len(createErrs) > 0 {
		return errfmt.Errorf("discovery wizard failed to create foundational objects: %s (draft retained at .zqk/cache/wizard_draft.json)", strings.Join(createErrs, "; "))
	}
	return nil
}

// runLegacyDiscoverWizard discovers existing object files under .zqk/process and reports counts per kind.
// Use with "zqk system init --legacy --discover".
func runLegacyDiscoverWizard(projectRoot string, logger logging.Logger) error {
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if _, err := fileutil.Stat(processDir); fileutil.IsNotExist(err) {
		logging.Fluent(logger).Info("No "+paths.ProcessDir+" directory found; nothing to discover").
			String(initLogFieldDirectory, projectRoot).
			Log()
		return nil
	}

	kinds := discoverObjectKinds(processDir)
	if len(kinds) == 0 {
		logging.Fluent(logger).Info("Discovery found no object kinds (field registry may not be loaded)").Log()
		return nil
	}

	var total int
	type kindCount struct {
		kind  string
		count int
	}
	var counts []kindCount
	for _, kind := range kinds {
		kindDir := getKindDirectory(projectRoot, kind)
		if kindDir == emptyValue {
			continue
		}
		if _, err := fileutil.Stat(kindDir); fileutil.IsNotExist(err) {
			continue
		}
		var n int
		if walkErr := walkYAMLFiles(kindDir, func(_ string, _ fileutil.FileInfo) error {
			n++
			return nil
		}); walkErr != nil {
			logging.Fluent(logger).Warn("Failed to scan kind directory during legacy discovery").
				String(initLogFieldKind, kind).
				WithError(walkErr).
				Log()
		}
		if n > 0 {
			counts = append(counts, kindCount{kind: kind, count: n})
			total += n
		}
	}

	if total == 0 {
		logging.Fluent(logger).Info("Discovery complete: no object files found under "+paths.ProcessDir).
			String(initLogFieldDirectory, processDir).
			Log()
		return nil
	}

	logging.Fluent(logger).Info("Discovery complete: existing objects by kind").
		Total(total).
		KindsWithObjects(len(counts)).
		Log()
	for _, c := range counts {
		logging.Fluent(logger).Info("  "+c.kind+": "+fmt.Sprintf("%d", c.count)+" object(s)").
			String(initLogFieldKind, c.kind).
			Int("count", c.count).
			Log()
	}
	logging.Fluent(logger).Info(paths.RewriteCanonicalCLIInvocations("To register hashes and validate discovered objects, run: zqk system check --auto-fix")).Log()
	return nil
}

func createBaseOntologies(projectRoot string) error {
	baseDir := filepath.Join(projectRoot, paths.ProjectDataDir, "ontologies", "base")
	if err := fileutil.MkdirAll(baseDir, paths.DirPerm755); err != nil {
		return err
	}

	orgContent := []byte(`ontology:
  id: organizational_base
  namespace: domain:organizational:*
  version: "1.0.0"
  description: "Base organizational structure ontology"
  maturity_level: 0

objects:
  - id: organization
    kind: organization
    fields:
      - name: organization_name
        type: string
        semantic_type: identifier
      - name: divisions
        type: list
        item_type: division_ref
  
  - id: division
    kind: division
    fields:
      - name: division_name
        type: string
        semantic_type: identifier
      - name: parent_division_ref
        type: division_ref
      - name: teams
        type: list
        item_type: team_ref
`)

	if err := fileutil.WriteFile(filepath.Join(baseDir, "organizational.yaml"), orgContent, paths.FilePerm644); err != nil {
		return err
	}

	partnerContent := []byte(`ontology:
  id: partnership_base
  namespace: domain:partnership:*
  version: "1.0.0"
  description: "Base partnership structure ontology"

objects:
  - id: partnership
    kind: partnership
    fields:
      - name: partner_organizations
        type: list
        item_type: organization_ref
      - name: partnership_type
        type: enum
        values: [code_owner_feature_builder, joint_development, service_provider]
`)

	if err := fileutil.WriteFile(filepath.Join(baseDir, "partnership.yaml"), partnerContent, paths.FilePerm644); err != nil {
		return err
	}

	return nil
}

func generateGettingStartedGuide(projectRoot string, logger logging.Logger) error {
	path := filepath.Join(projectRoot, "ZQK_GETTING_STARTED.md")
	// Only create if it doesn't already exist (e.g., in a legacy project)
	if _, err := fileutil.Stat(path); err == nil {
		return nil
	}

	exe := brand.ExecutableName()
	prod := brand.ProductName()

	template := fmt.Sprintf(`# Welcome to %s

You have successfully initialized %s Community Edition. This is not another prompt wrapper—it is a local, content-addressed **Knowledge Kernel** that coordinates humans and AI agent mesh with mathematical rigor.

## Core Mental Model: Objects Over Prompt Promiscuity
Most multi-agent setups pass ungrounded context through brittle markdown files ('.cursorrules', 'prompt.txt'), leading to context rot, loop hallucination, and uncontained blast radiuses.

%s anchors all cognition in **typed, cryptographically-hashed kernel objects** stored locally in '.zqk/process':
- **Missions & Goals:** Strategic intent anchored from the top of the hierarchy.
- **Workstreams & Priority Plans:** Isolated lanes of execution with explicit ownership.
- **Requirements & Criteria:** Verifiable acceptance criteria and test cases.
- **Backlog Items (BLIs):** Atomic, shovel-ready work units that agents claim with CAS locks.

## Policies & Invariant Gates
When an agent or tool attempts to mutate state (claiming work, modifying code, or promoting tasks), %s enforces deterministic policies and validation gates. If an agent tries to skip verification or bypass invariants, the kernel fails closed.

## Quickstart: Up and Running in 2 Commands

### 1. Launch the Visual Web Studio
Inspect your workstreams, milestones, and real-time Gantt timeline:
`+"```bash"+`
%s ui -w
`+"```"+`
Open [http://127.0.0.1:8080](http://127.0.0.1:8080) in your browser.

### 2. Paired Onboarding & Autonomous Execution
Start a paired interactive session with your AI assistant:
> *"You are paired with the ZQK Knowledge Kernel. Let's do a paired walkthrough to capture my project intent, objectify it into kernel objects with '%s new <kind>', and test-drive '%s do'."*

Or claim and execute directly from your terminal:
`+"```bash"+`
%s do
`+"```"+`

### 3. In-Process Code Search & Token Conservation (`+"`"+`%s grep`+"`"+`)
Search codebases with trigram indexing, Go AST structural queries, and token budgeting for LLMs:
`+"```bash"+`
%s grep "MaterializedView"
%s grep --ast --kind struct
%s grep "error" -f compact --max-tokens 2000  # compact token-budgeted output (use -f json for structured parsing)
`+"```"+`

---

## AI Agent Seating & MCP Setup (Optional / Advanced)
Your editor was automatically detected and configured during initialization. If you ever switch editors or add a new agent host, run `+"`"+`%s system agent-onboard`+"`"+` to detect and prime rules.

- **Cursor**: Pre-configured! Automatically detects '.agents/AGENTS.md' and '.cursor/mcp.json'. Prompt Cursor Composer: *"You are paired with the ZQK Knowledge Kernel. Let's do a paired walkthrough to capture my project intent, objectify it into kernel objects with '%s new <kind>', and test-drive '%s do'."*
- **Claude Desktop**: Auto-install the MCP server:
  `+"```bash"+`
  %s mcp install
  `+"```"+`
  Restart Claude Desktop; the ZQK tools icon will appear.
- **Claude Code (CLI)**: .mcp.json is already configured. Start 'claude' in the project and approve the '%s' server.
- **Windsurf (Cascade)**: Pre-configured via '.windsurfrules' and 'mcp_config.json'.
- **Cline / Roo Code**: Pre-configured via '.clinerules' and 'cline_mcp_settings.json'.
- **Gemini / Antigravity**: Native workspace directives in '.agents/AGENTS.md'. Direct CLI or MCP via '%s mcp serve'.
- **Hermes / OpenClaw / Headless Swarms**:
  - Direct CLI: Agent runs '%s workflow whats-next' and '%s do <bli-id>' via shell.
  - Loopback TCP Proxy: Expose MCP securely on localhost:
    `+"```bash"+`
    %s mcp proxy --tcp 127.0.0.1:7777
    `+"```"+`

*Need full CLI help? Run `+"`"+`%s --help`+"`"+` or consult docs/INDEX.md.*
`, prod, prod, prod, prod, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe)

	return fileutil.WriteSecureFile(path, []byte(template))
}

// detectLegacyCodebase checks if the projectRoot contains existing project assets
// (source files, manifests, etc.) that indicate an existing codebase rather than
// an empty/greenfield workspace.
func detectLegacyCodebase(projectRoot string) bool {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProjectDataDir)); !fileutil.IsNotExist(err) {
		return false
	}
	entries, err := fileutil.ReadDir(projectRoot)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !isIgnoredInitEntry(projectRoot, entry) {
			return true
		}
	}
	return false
}

func isIgnoredInitEntry(projectRoot string, entry fileutil.DirEntry) bool {
	name := entry.Name()
	if name == ".git" || strings.HasPrefix(name, paths.ProjectDataDir) {
		return true
	}
	switch name {
	case ".agent", ".agents", ".ide", ".cursor", ".vscode", ".windsurf", ".cline", ".zed", ".claude", ".codeium", ".roo":
		return true
	case ".clinerules", ".cursorrules", ".windsurfrules", ".iderules", ".mcp.json", ".claude.json":
		return true
	case "ANTIGRAVITY.md", "GEMINI.md", "CLAUDE.md", "OLLAMA.md", "ZQK_GETTING_STARTED.md", ".gitignore", ".gitattributes", ".DS_Store", ".env", ".env.example", ".editorconfig":
		return true
	case "zqk", "zqk-community", "zqk-mcp":
		return true
	// Shipped manuals under docs/ are greenfield seed content, not brownfield source.
	// Greenfield init must register these via RegisterShippedDocs.
	case "docs":
		return true
	}
	// If it's a "bin" directory, check if it only contains zqk binary artifacts (including zgrep and symlinks into zqk*) (#2701).
	if name == "bin" && entry.IsDir() {
		binDir := filepath.Join(projectRoot, "bin")
		binEntries, err := fileutil.ReadDir(binDir)
		if err == nil {
			allZQK := true
			for _, be := range binEntries {
				if !isZQKBinEntry(binDir, be) {
					allZQK = false
					break
				}
			}
			if allZQK {
				return true
			}
		}
	}
	return false
}

func isZQKBinEntry(binDir string, entry fileutil.DirEntry) bool {
	bName := entry.Name()
	if strings.HasPrefix(bName, "zqk") || bName == "zgrep" {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		if target, err := fileutil.Readlink(filepath.Join(binDir, bName)); err == nil {
			if strings.HasPrefix(filepath.Base(target), "zqk") {
				return true
			}
		}
	}
	return false
}

func seedBundledSpecsAndDocs(projectRoot string, noStarter bool, logger logging.Logger, progress *initProgress) error {
	if _, err := migration.EnsureBundledObjectSpecsMigrated(context.Background(), projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Bundled object_spec migration did not complete").
			WithError(err).
			String("note", paths.RewriteCanonicalCLIInvocations("Run from repo after fixing storage, or use zqk spec list (file fallback)")).
			Log()
	}

	if _, err := vds.EnsureDefaultProfilePack(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default VDS profile pack").WithError(err).Log()
	}

	if err := registerShippedDocsHelper(projectRoot, logger); err != nil {
		return err
	}

	if noStarter {
		progress.Step(3, 7, "Skipping starter onboarding graph (--no-starter)...")
	} else {
		progress.Step(3, 7, "Seeding starter kernel graph (goals, plans, milestones)...")
	}
	seedInitialSystemAndKernelGraph(projectRoot, noStarter, logger)
	return nil
}

// resolveInitSeedPath resolves a --seed snapshot path against CWD or projectRoot and verifies it exists.
func resolveInitSeedPath(projectRoot, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == emptyValue {
		return "", errfmt.Errorf("seed archive path cannot be empty")
	}
	if filepath.IsAbs(trimmed) {
		if _, err := fileutil.Stat(trimmed); err != nil {
			return "", errfmt.Errorf("seed archive %s does not exist: %w", trimmed, err)
		}
		return trimmed, nil
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		if _, statErr := fileutil.Stat(abs); statErr == nil {
			return abs, nil
		}
	}
	candidate := filepath.Join(projectRoot, trimmed)
	if _, err := fileutil.Stat(candidate); err != nil {
		return "", errfmt.Errorf("seed archive %s does not exist: %w", trimmed, err)
	}
	return candidate, nil
}

// applyInitSeedArchive expands a portable .csnap archive and merges its objects into projectRoot's CAS.
func applyInitSeedArchive(
	ctx context.Context,
	projectRoot string,
	seedPath string,
	conflictPolicy storage.ConflictPolicy,
	logger logging.Logger,
	out io.Writer,
) (*storage.SelectiveImportPlan, error) {
	_, expanded, err := snapshot.ReadAndExpandSnapshotWithHeader(seedPath)
	if err != nil {
		return nil, errfmt.Newf("read seed snapshot %s", seedPath).Wrap(err)
	}

	provider, err := openInitStorage(pkgctx.NewSystemContext(), projectRoot)
	if err != nil {
		return nil, errfmt.Newf("open storage for seed import").Wrap(err)
	}
	fileStorage := storage.UnwrapToFileObjectStorage(provider)
	if fileStorage == nil {
		return nil, errfmt.Errorf("failed to obtain FileObjectStorage for seed import")
	}

	releaseSkipWait := acquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	plan, stats, _, err := applySelectiveSnapshotToStorage(ctx, projectRoot, fileStorage, expanded, conflictPolicy, nil)
	if err != nil {
		return plan, err
	}

	if logger != nil {
		logging.Fluent(logger).Info("Applied seed archive to initialized kernel").
			String(initLogFieldPath, seedPath).
			Int("written", stats.Written).
			Int("created", len(plan.Created)).
			Int("updated", len(plan.Updated)).
			Int("skipped", len(plan.Skipped)).
			Log()
	}
	if out != nil {
		fmt.Fprintf(out, "✓ Seeded %d object(s) from %s (%d created, %d updated, %d skipped)\n",
			stats.Written, filepath.Base(seedPath), len(plan.Created), len(plan.Updated), len(plan.Skipped))
	}
	return plan, nil
}

// openInitStorage is the single storage-provider seam for init flows (dashboard
// warm-up, snapshot restore, seed import), so they share one construction path.
func openInitStorage(ctx context.Context, projectRoot string) (storage.ObjectStorageProvider, error) {
	factory, err := storage.NewStorageFactory(ctx, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}
	provider := factory.GetStorage()
	if provider == nil {
		return nil, errfmt.Errorf("storage factory returned no provider for %s", projectRoot)
	}
	return provider, nil
}
