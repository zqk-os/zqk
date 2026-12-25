package metabolism

import (
	"crypto/ed25519"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// PromptTemplateObject represents an ingested prompt template ready for CAS storage.
type PromptTemplateObject struct {
	ID          string            `yaml:"id" json:"id"`
	Kind        string            `yaml:"kind" json:"kind"` // "prompt_template"
	Title       string            `yaml:"title" json:"title"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Category    string            `yaml:"category,omitempty" json:"category,omitempty"`
	Template    string            `yaml:"template" json:"template"`
	Variables   []string          `yaml:"variables,omitempty" json:"variables,omitempty"`
	Metadata    map[string]string `yaml:"metadata,omitempty" json:"metadata,omitempty"`
}

// IngestionOptions configures the metabolism engine ingestion run.
type IngestionOptions struct {
	PackDir    string
	PublicKey  ed25519.PublicKey
	SessionID  string
	OutputDir  string
	Parameters map[string]interface{}
	VerifySeal bool
	AccountID  string
}

// MetabolicDigest contains the fully decomposed kernel graph and active receptor lease.
type MetabolicDigest struct {
	URN             HolonURN
	Lease           *ReceptorLease
	Manifest        *pack.SwarmPackage
	PromptTemplates []PromptTemplateObject
	KernelObjects   []map[string]any
	Router          *DualStreamRouter
}

// MetabolismEngine coordinates the ingestion, membrane verification, and decomposition of swarm packages.
type MetabolismEngine struct {
	receptors *ReceptorRegistry
}

// NewMetabolismEngine initializes a metabolism engine.
func NewMetabolismEngine(registry *ReceptorRegistry) *MetabolismEngine {
	if registry == nil {
		registry = NewReceptorRegistry()
	}
	return &MetabolismEngine{
		receptors: registry,
	}
}

// Ingest metabolizes a swarm pack directory into CAS-ready kernel objects and dual-stream routing.
func (e *MetabolismEngine) Ingest(opts IngestionOptions) (*MetabolicDigest, error) {
	if opts.PackDir == "" {
		return nil, fmt.Errorf("pack directory is required")
	}
	if opts.SessionID == "" {
		opts.SessionID = fmt.Sprintf("session-%d", time.Now().UnixNano())
	}

	// 1. Immune Membrane & Verification Gate
	manifest, contentDigest, err := loadAndVerifyManifest(opts)
	if err != nil {
		return nil, err
	}

	// 2. Receptor Saturation & Idempotency Gate
	urn, err := ComputeHolonURN(manifest.Name, manifest.Version, contentDigest, opts.Parameters)
	if err != nil {
		return nil, fmt.Errorf("failed to compute holon URN: %w", err)
	}

	lease, err := e.receptors.Acquire(urn.String(), opts.SessionID)
	if err != nil {
		return nil, err
	}

	// 3. Dual-Stream Exhaust Setup
	router, err := NewDualStreamRouter(opts.OutputDir, nil)
	if err != nil {
		e.releaseLeaseLogged(urn.String(), lease.LeaseID)
		return nil, fmt.Errorf("failed to initialize dual-stream exhaust: %w", err)
	}

	// 4. Ingest Prompt Templates from packDir/templates/
	templates, err := ingestPackTemplates(opts.PackDir, manifest.Name, urn.String())
	if err != nil {
		e.releaseLeaseLogged(urn.String(), lease.LeaseID)
		return nil, fmt.Errorf("failed to ingest prompt templates: %w", err)
	}

	// 5. Synthesize Ontological Graph Lineage
	kernelObjects := synthesizeMetabolicGraph(opts, manifest, templates)

	return &MetabolicDigest{
		URN:             urn,
		Lease:           lease,
		Manifest:        manifest,
		PromptTemplates: templates,
		KernelObjects:   kernelObjects,
		Router:          router,
	}, nil
}

func (e *MetabolismEngine) releaseLeaseLogged(urn, leaseID string) {
	if relErr := e.receptors.Release(urn, leaseID); relErr != nil {
		logging.LogSwallowedError(relErr)
	}
}

func loadAndVerifyManifest(opts IngestionOptions) (*pack.SwarmPackage, string, error) {
	var manifest *pack.SwarmPackage
	var err error
	if opts.VerifySeal {
		manifest, err = pack.VerifyPackIntegrity(opts.PackDir, opts.PublicKey)
		if err != nil {
			return nil, "", fmt.Errorf("immune membrane rejected pack: %w", err)
		}
	} else {
		manifestPath := filepath.Join(opts.PackDir, "swarm.yaml")
		manifest, err = pack.LoadManifestFile(manifestPath)
		if err != nil {
			return nil, "", fmt.Errorf("failed to load swarm manifest: %w", err)
		}
	}

	if manifest.Integrity != nil {
		return manifest, manifest.Integrity.ContentDigest, nil
	}
	digest, digestErr := pack.ComputePackDigest(opts.PackDir)
	if digestErr != nil {
		logging.LogSwallowedError(digestErr)
	}
	return manifest, digest, nil
}

func ingestPackTemplates(packDir, packName, urnStr string) ([]PromptTemplateObject, error) {
	templatesDir := filepath.Join(packDir, "templates")
	if !fileutil.Exists(templatesDir) {
		return nil, nil
	}
	var templates []PromptTemplateObject
	cleanName := strings.ToUpper(strings.ReplaceAll(packName, "-", "_"))
	err := filepath.Walk(templatesDir, func(path string, info fileutil.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".yaml" && ext != ".yml" && ext != ".md" {
			return nil
		}

		content, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return readErr
		}

		baseName := strings.TrimSuffix(filepath.Base(path), ext)
		cleanBaseName := strings.ToUpper(strings.ReplaceAll(baseName, "-", "_"))
		tplObj := PromptTemplateObject{
			ID:       fmt.Sprintf("TPL-%s-%s", cleanName, cleanBaseName),
			Kind:     "prompt_template",
			Title:    fmt.Sprintf("Prompt Template for %s", baseName),
			Template: string(content),
			Metadata: map[string]string{
				"pack_urn": urnStr,
				"file":     filepath.Base(path),
			},
		}
		templates = append(templates, tplObj)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return templates, nil
}

func synthesizeMetabolicGraph(opts IngestionOptions, manifest *pack.SwarmPackage, templates []PromptTemplateObject) []map[string]any {
	cleanName := strings.ToUpper(strings.ReplaceAll(manifest.Name, "-", "_"))
	goalID := fmt.Sprintf("GOAL-%s", cleanName)
	milestoneID := fmt.Sprintf("MIL-%s", cleanName)
	planID := fmt.Sprintf("PRI-%s", cleanName)
	cvsID := fmt.Sprintf("CVS-%s", cleanName)
	wsID := fmt.Sprintf("WS-%s", cleanName)

	effectiveParams := collectEffectiveParams(manifest.Parameters, opts.Parameters)
	goalMetric, goalTarget, goalDesc := resolveGoalSettings(manifest, opts.Parameters)

	ownerRef := opts.AccountID
	if ownerRef == "" {
		ownerRef = pkgctx.SystemAccountID
	}

	var kernelObjects []map[string]any
	kernelObjects = append(kernelObjects, map[string]any{
		objects.FieldKeyID:          wsID,
		objects.FieldKeyKind:        "workstream",
		objects.FieldKeyTitle:       fmt.Sprintf("Workstream: %s", manifest.Name),
		objects.FieldKeyDescription: manifest.Description,
		"category":                  "feature",
		"owner_ref":                 ownerRef,
		"entry_point":               filepath.Join(opts.PackDir, "swarm.yaml"),
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	})
	kernelObjects = append(kernelObjects, map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        "goal",
		objects.FieldKeyTitle:       fmt.Sprintf("Swarm Goal: %s", manifest.Name),
		objects.FieldKeyDescription: goalDesc,
		"metric":                    goalMetric,
		"target":                    goalTarget,
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	})

	taskObjs, allCritIDs, allReqIDs := synthesizeTaskObjects(manifest, cleanName, goalID, milestoneID, planID, templates, effectiveParams)
	kernelObjects = append(kernelObjects, taskObjs...)

	kernelObjects = append(kernelObjects, map[string]any{
		objects.FieldKeyID:           milestoneID,
		objects.FieldKeyKind:         "milestone",
		objects.FieldKeyTitle:        fmt.Sprintf("Milestone: %s Execution", manifest.Name),
		objects.FieldKeyDescription:  fmt.Sprintf("Execute all tasks and evaluations declared by %s v%s", manifest.Name, manifest.Version),
		objects.FieldKeyGoalRefs:     []string{goalID},
		objects.FieldKeyCriteriaRefs: allCritIDs,
		objects.FieldKeyStatus:       objects.ObjectStatusNotStarted,
	})

	priObj := map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           "priority_plan",
		objects.FieldKeyTitle:          fmt.Sprintf("Execution Plan: %s", manifest.Name),
		objects.FieldKeyDescription:    manifest.Description,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyStatus:         objects.ObjectStatusGrooming,
	}
	teamObjs := synthesizeTeamObjects(manifest, cleanName, priObj)
	kernelObjects = append(kernelObjects, teamObjs...)
	kernelObjects = append(kernelObjects, priObj)

	kernelObjects = append(kernelObjects, map[string]any{
		objects.FieldKeyID:              cvsID,
		objects.FieldKeyKind:            "convergence_session",
		objects.FieldKeyTitle:           fmt.Sprintf("Closed-Loop Convergence for %s", manifest.Name),
		"current_phase":                 "c1_scope",
		"outcome_character":             "pending",
		objects.FieldKeyRequirementRefs: allReqIDs,
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
	})

	return kernelObjects
}

func collectEffectiveParams(defs map[string]pack.ParameterDef, overrides map[string]interface{}) map[string]string {
	effectiveParams := make(map[string]string)
	for k, def := range defs {
		if def.Default != nil {
			effectiveParams[k] = fmt.Sprintf("%v", def.Default)
		}
	}
	for k, v := range overrides {
		if v != nil {
			effectiveParams[k] = fmt.Sprintf("%v", v)
		}
	}
	return effectiveParams
}

func resolveGoalSettings(manifest *pack.SwarmPackage, params map[string]interface{}) (goalMetric, goalTarget, goalDesc string) {
	goalMetric = "completion_rate"
	goalTarget = "100"
	goalDesc = manifest.Description

	if manifest.Goal != nil {
		if manifest.Goal.Metric != "" {
			goalMetric = manifest.Goal.Metric
		}
		if manifest.Goal.Target != "" {
			goalTarget = manifest.Goal.Target
		}
		if manifest.Goal.Description != "" {
			goalDesc = manifest.Goal.Description
		}
		return goalMetric, goalTarget, goalDesc
	}

	if b, ok := params["baseline"].(float64); ok && b > 0 {
		return "quality_score", fmt.Sprintf("%.1f", b), goalDesc
	}
	if metric := objects.GetString(params, "goal_metric"); metric != "" {
		if target := objects.GetString(params, "goal_target"); target != "" {
			goalTarget = target
		}
		return metric, goalTarget, goalDesc
	}
	if b, ok := params["baseline"]; ok && b != nil {
		return "quality_score", fmt.Sprintf("%v", b), goalDesc
	}
	return goalMetric, goalTarget, goalDesc
}

func synthesizeTaskObjects(manifest *pack.SwarmPackage, cleanName, goalID, milestoneID, planID string, templates []PromptTemplateObject, effectiveParams map[string]string) ([]map[string]any, []string, []string) {
	var kernelObjects []map[string]any
	var allCritIDs, allReqIDs []string

	for _, task := range manifest.Tasks {
		taskClean := strings.ToUpper(strings.ReplaceAll(task.ID, "-", "_"))
		reqID := fmt.Sprintf("REQ-%s-%s", cleanName, taskClean)
		critInvID := fmt.Sprintf("CRIT-%s-%s-INV", cleanName, taskClean)
		critDynID := fmt.Sprintf("CRIT-%s-%s-DYN", cleanName, taskClean)
		critAdvID := fmt.Sprintf("CRIT-%s-%s-ADV", cleanName, taskClean)
		tstID := fmt.Sprintf("TST-%s-%s", cleanName, taskClean)
		bliID := fmt.Sprintf("BLI-%s-%s", cleanName, taskClean)

		allCritIDs = append(allCritIDs, critInvID, critDynID, critAdvID)
		allReqIDs = append(allReqIDs, reqID)

		kernelObjects = append(kernelObjects,
			newTaskCriteriaObj(critInvID, fmt.Sprintf("State Invariant for %s", task.ID), fmt.Sprintf("Specification schema and output structure are strictly valid for %s, with documentation recorded in doc_entry knowledge base.", task.ID)),
			newTaskCriteriaObj(critDynID, fmt.Sprintf("Dynamic Execution for %s", task.ID), fmt.Sprintf("Agent task executes successfully and generates verifiable observations for %s", task.ID)),
			newTaskCriteriaObj(critAdvID, fmt.Sprintf("Adversarial Boundary for %s", task.ID), fmt.Sprintf("Non-conforming outputs or membrane transgressions fail closed for %s", task.ID)),
			map[string]any{
				objects.FieldKeyID:           reqID,
				objects.FieldKeyKind:         "requirement",
				objects.FieldKeyTitle:        task.Title,
				objects.FieldKeyDescription:  fmt.Sprintf("Satisfy specification for task %s (%s)", task.ID, task.Title),
				objects.FieldKeyGoalRefs:     []string{goalID},
				objects.FieldKeyCriteriaRefs: []string{critInvID, critDynID, critAdvID},
				objects.FieldKeyStatus:       objects.ObjectStatusProposed,
			},
			map[string]any{
				objects.FieldKeyID:              tstID,
				objects.FieldKeyKind:            "test_case",
				objects.FieldKeyTitle:           fmt.Sprintf("Automated Confirmation for %s", task.ID),
				objects.FieldKeyPathOrID:        fmt.Sprintf("packs/%s/tasks/%s", manifest.Name, task.ID),
				objects.FieldKeyCriteriaRefs:    []string{critInvID, critDynID, critAdvID},
				objects.FieldKeyRequirementRefs: []string{reqID},
				objects.FieldKeyBacklogItemRefs: []string{bliID},
				objects.FieldKeyGoalRefs:        []string{goalID},
				objects.FieldKeyStatus:          objects.ObjectStatusDraft,
			},
		)

		bliDesc := fmt.Sprintf("Execute agent task %s in alignment with role %s", task.ID, task.Role)
		if matchedTemplate := resolveTaskTemplate(task, manifest, templates); matchedTemplate != "" {
			rendered := matchedTemplate
			for k, v := range effectiveParams {
				rendered = strings.ReplaceAll(rendered, "{{"+k+"}}", v)
			}
			bliDesc = rendered
		}

		bliObj := map[string]any{
			objects.FieldKeyID:              bliID,
			objects.FieldKeyKind:            "backlog_item",
			objects.FieldKeyTitle:           task.Title,
			objects.FieldKeyDescription:     bliDesc,
			objects.FieldKeyMilestoneRefs:   []string{milestoneID},
			objects.FieldKeyRequirementRefs: []string{reqID},
			objects.FieldKeyCriteriaRefs:    []string{critInvID, critDynID, critAdvID},
			objects.FieldKeyTestCaseRefs:    []string{tstID},
			objects.FieldKeyPriority:        "p1",
			objects.FieldKeyEstimatedEffort: "medium",
			objects.FieldKeyPriorityPlanRef: planID,
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		}
		if taskPersonas := resolveTaskPersonas(manifest.Agents, cleanName, task.Role); len(taskPersonas) > 0 {
			bliObj[objects.FieldKeyPersonaRefs] = taskPersonas
		}
		kernelObjects = append(kernelObjects, bliObj)
	}
	return kernelObjects, allCritIDs, allReqIDs
}

func newTaskCriteriaObj(id, title, desc string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        "criteria",
		objects.FieldKeyTitle:       title,
		objects.FieldKeyDescription: desc,
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
	}
}

func resolveTaskPersonas(agents []pack.AgentConfig, cleanName, role string) []string {
	var taskPersonas []string
	for _, a := range agents {
		if a.Role == role && a.Name != "" {
			pRef := a.Name
			if !strings.HasPrefix(pRef, "PER-") {
				pRef = fmt.Sprintf("PER-%s-%s", cleanName, strings.ToUpper(strings.ReplaceAll(a.Role, "-", "_")))
			}
			taskPersonas = append(taskPersonas, pRef)
		}
	}
	return taskPersonas
}

func synthesizeTeamObjects(manifest *pack.SwarmPackage, cleanName string, priObj map[string]any) []map[string]any {
	var kernelObjects []map[string]any
	var personaRefs []string

	switch {
	case manifest.TeamConfiguration != nil:
		tcfgID := manifest.TeamConfiguration.ID
		if tcfgID == "" {
			tcfgID = fmt.Sprintf("TCFG-%s", cleanName)
		}
		var allocations []map[string]any
		for _, alloc := range manifest.TeamConfiguration.PersonaAllocations {
			allocations = append(allocations, map[string]any{
				"persona_ref": alloc.PersonaRef,
				"role":        alloc.Role,
				"count":       alloc.Count,
			})
			if alloc.PersonaRef != "" {
				personaRefs = append(personaRefs, alloc.PersonaRef)
			}
		}
		kernelObjects = append(kernelObjects, map[string]any{
			objects.FieldKeyID:                 tcfgID,
			objects.FieldKeyKind:               "team_configuration",
			objects.FieldKeyTitle:              fmt.Sprintf("Team Archetype for %s", manifest.Name),
			"cell_type":                        manifest.TeamConfiguration.CellType,
			"focus_area":                       manifest.TeamConfiguration.FocusArea,
			objects.FieldKeyPersonaAllocations: allocations,
			objects.FieldKeyStatus:             objects.ObjectStatusApproved,
		})
		priObj[objects.FieldKeyTeamConfigurationRef] = tcfgID

	case len(manifest.Agents) > 0 || manifest.TeamConfigurationRef != "":
		tcfgID := manifest.TeamConfigurationRef
		if tcfgID == "" {
			tcfgID = fmt.Sprintf("TCFG-%s", cleanName)
		}
		var allocations []map[string]any
		for _, a := range manifest.Agents {
			pRef := a.Name
			if !strings.HasPrefix(pRef, "PER-") {
				pRef = fmt.Sprintf("PER-%s-%s", cleanName, strings.ToUpper(strings.ReplaceAll(a.Role, "-", "_")))
			}
			allocations = append(allocations, map[string]any{
				"persona_ref": pRef,
				"role":        a.Role,
				"count":       1,
			})
			personaRefs = append(personaRefs, pRef)
			kernelObjects = append(kernelObjects, map[string]any{
				objects.FieldKeyID:                pRef,
				objects.FieldKeyKind:              objects.KindPersona,
				objects.FieldKeyTitle:             a.Name,
				objects.FieldKeyRole:              a.Role,
				objects.FieldKeyDescription:       a.SystemPrompt,
				"system_prompt":                   a.SystemPrompt,
				objects.FieldKeyRelatedObjectRefs: a.Skills,
				objects.FieldKeyStatus:            objects.ObjectStatusApproved,
			})
		}
		kernelObjects = append(kernelObjects, map[string]any{
			objects.FieldKeyID:                 tcfgID,
			objects.FieldKeyKind:               "team_configuration",
			objects.FieldKeyTitle:              fmt.Sprintf("Team Archetype for %s", manifest.Name),
			"cell_type":                        "neuron",
			"focus_area":                       manifest.Name,
			objects.FieldKeyPersonaAllocations: allocations,
			objects.FieldKeyStatus:             objects.ObjectStatusApproved,
		})
		priObj[objects.FieldKeyTeamConfigurationRef] = tcfgID
	}

	var validPersonaRefs []string
	seenPersonas := make(map[string]bool)
	for _, p := range personaRefs {
		if p != "" && !seenPersonas[p] {
			seenPersonas[p] = true
			validPersonaRefs = append(validPersonaRefs, p)
		}
	}
	if len(validPersonaRefs) == 0 {
		validPersonaRefs = []string{objects.ConstPersonaDefaultAgent, objects.ConstPersonaDefaultOperator}
	}
	priObj[objects.FieldKeyPersonaRefs] = validPersonaRefs

	return kernelObjects
}

// CompleteIngestion marks the lease closed with the terminal outcome.
func (e *MetabolismEngine) CompleteIngestion(digest *MetabolicDigest, outcome string) error {
	if digest == nil || digest.Lease == nil {
		return nil
	}
	return e.receptors.Close(digest.URN.String(), digest.Lease.LeaseID, outcome)
}

// AbortIngestion releases the active lease without recording a completed outcome.
func (e *MetabolismEngine) AbortIngestion(digest *MetabolicDigest) error {
	if digest == nil || digest.Lease == nil {
		return nil
	}
	return e.receptors.Release(digest.URN.String(), digest.Lease.LeaseID)
}

// ExportPromptTemplate exports a prompt template to a YAML representation.
func ExportPromptTemplate(tpl PromptTemplateObject) ([]byte, error) {
	return yaml.Marshal(tpl)
}

// resolveTaskTemplate resolves the prompt template for a task through:
// 1. Explicit task template references (template_ref, template, prompt_template)
// 2. Manifest template_mapping declarations
// 3. Exact template ID / filename matches
// 4. Conventional fallback matching (for backwards compatibility)
func resolveTaskTemplate(task pack.TaskConfig, manifest *pack.SwarmPackage, templates []PromptTemplateObject) string {
	// 1. Explicit declaration on task
	explicitRef := task.TemplateRef
	if explicitRef == "" {
		explicitRef = task.Template
	}
	if explicitRef == "" {
		explicitRef = task.PromptTemplate
	}
	if explicitRef != "" {
		cleanRef := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(explicitRef), "templates/"), ".yaml")
		cleanRef = strings.TrimSuffix(cleanRef, ".yml")
		for _, t := range templates {
			fileBase := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(t.Metadata["file"]), ".yaml"), ".yml")
			if strings.EqualFold(t.ID, explicitRef) || strings.EqualFold(fileBase, cleanRef) || strings.EqualFold(t.Metadata["file"], explicitRef) {
				return t.Template
			}
		}
	}

	// 2. Manifest TemplateMapping
	if manifest != nil && manifest.TemplateMapping != nil {
		if mappingRef, ok := manifest.TemplateMapping[task.ID]; ok && mappingRef != "" {
			for _, t := range templates {
				fileBase := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(t.Metadata["file"]), ".yaml"), ".yml")
				if strings.EqualFold(t.ID, mappingRef) || strings.EqualFold(fileBase, mappingRef) || strings.Contains(strings.ToLower(t.Metadata["file"]), strings.ToLower(mappingRef)) {
					return t.Template
				}
			}
		}
	}

	// 3. Direct task ID match
	cleanTaskID := strings.ToLower(task.ID)
	for _, t := range templates {
		fileBase := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(t.Metadata["file"]), ".yaml"), ".yml"))
		if strings.EqualFold(t.ID, task.ID) || fileBase == cleanTaskID {
			return t.Template
		}
	}

	// 4. Convention fallback (supports CEF wave-* and stem matching for backwards compatibility)
	taskKey := strings.ToLower(strings.TrimPrefix(task.ID, "wave-"))
	for _, pfx := range []string{"1-", "2-", "3-", "4-", "5-"} {
		taskKey = strings.TrimPrefix(taskKey, pfx)
	}
	switch {
	case task.ID == "wave-1-preflight" || strings.Contains(taskKey, "preflight"):
		for _, t := range templates {
			if strings.Contains(strings.ToLower(t.Metadata["file"]), "kickoff") {
				return t.Template
			}
		}
	case strings.HasSuffix(taskKey, "-critique"):
		stem := strings.TrimSuffix(taskKey, "-critique")
		for _, t := range templates {
			if strings.Contains(strings.ToLower(t.Metadata["file"]), stem+"-adv") {
				return t.Template
			}
		}
	default:
		for _, t := range templates {
			if strings.Contains(strings.ToLower(t.Metadata["file"]), taskKey+"-spec") {
				return t.Template
			}
		}
	}
	if task.Role == "lead_integrator" {
		for _, t := range templates {
			if strings.Contains(strings.ToLower(t.Metadata["file"]), "integrator-spec") {
				return t.Template
			}
		}
	}

	return ""
}
