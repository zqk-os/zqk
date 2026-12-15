// Package vds implements the Verifiable Decomposition Spine evaluator (POL-WORKFLOW-VDS).
package vds

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	spineProfiles  stampmemo.Table[*SpineProfile]  // keyed by resolved path
	customizations stampmemo.Table[*Customization] // keyed by resolved path
)

func resolveProfilePath(projectRoot, relPath, defaultRel string) string {
	rel := strings.TrimSpace(relPath)
	if rel == "" {
		rel = defaultRel
	}
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(projectRoot, rel)
}

// Default relative paths (portable across projects using zqk).
const (
	DefaultSpineProfileRel         = "docs/quality/verifiable_decomposition_spine_profile.yaml"
	DefaultCustomizationProfileRel = "docs/quality/verifiable_decomposition_customization.yaml"
	DefaultChunksRel               = "docs/quality/vds_chunks.yaml"
	SchemaEvaluate                 = "zqk_vds_evaluate_v1"
	SchemaChecklist                = "zqk_vds_checklist_v1"
	// PolicyID is the durable policy id (stable across projects that adopt VDS).
	// Glossary GLS-* CAS ids are project-local — pin them in customization.glossary or resolve by title.
	PolicyID = "POL-WORKFLOW-VDS"
)

// DefaultEmbeddedSpineProfileYAML contains the canonical rigid spine profile template.
const DefaultEmbeddedSpineProfileYAML = `# Dest first-run VDS spine (rigid stages). Project prefs live in the customization file.
schema_version: 1
profile_id: verifiable_decomposition_spine_v1
customization_profile_path: docs/quality/verifiable_decomposition_customization.yaml
stages:
  - id: intent_capture
    label: Intent capture
    purpose: Persist goals, plans, and constraints.
  - id: design
    label: Design
    purpose: Requirements, criteria, test cases, backlog items.
  - id: implement
    label: Implement
    purpose: Code/docs change with re-runnable evidence.
  - id: integrate_verify
    label: Integrate and verify
    purpose: Integration/smoke evidence.
  - id: operate_release
    label: Operate and release
    purpose: First-run operate gates (not a public Helm/k8s install).
completion:
  done_values:
    - "yes"
    - "na"
  hard_gates:
    - independent_verify
chunk_contract:
  required_fields:
    - chunk_id
    - stage
    - claim
    - rubric_ref
    - dsl_checks
    - evidence_refs
    - independent_verify
`

// DefaultEmbeddedCustomizationProfileYAML contains the portable community VDS customization template.
// It keeps rigid spine stages intact and carries zero studio or pack-ontology leakage.
const DefaultEmbeddedCustomizationProfileYAML = `# Default community VDS customization profile. Project prefs live here; rigid spine stages stay intact.
schema_version: 1
profile_id: verifiable_decomposition_customization_v1
project_id: default
glossary: {}
vendor_providers:
  default: cursor
  providers: []
code_style:
  lint_commands: []
  formatter: gofmt
test_execution:
  mode: foreground
  foreground_probe_max_timeout_seconds: 60
  foreground_probe_allowed: true
process_data:
  mutation: cli_only
  instance_data_roots:
    - .zqk/process/
security:
  required_for_stages: []
  scan_commands: []
performance:
  required_for_stages: []
  budget_doc: ""
ci_cd:
  required_checks: []
  publish_requires_ack: true
stage_dsl_templates: {}
`

// StageIDs is the rigid ordered spine.
var StageIDs = []string{
	"intent_capture",
	"design",
	"implement",
	"integrate_verify",
	"operate_release",
}

// SpineProfile is the rigid matrix profile.
type SpineProfile struct {
	SchemaVersion            int           `yaml:"schema_version" json:"schema_version"`
	ProfileID                string        `yaml:"profile_id" json:"profile_id"`
	CustomizationProfilePath string        `yaml:"customization_profile_path" json:"customization_profile_path"`
	Stages                   []StageDef    `yaml:"stages" json:"stages"`
	Completion               CompletionDef `yaml:"completion" json:"completion"`
	ChunkContract            ChunkContract `yaml:"chunk_contract" json:"chunk_contract"`
}

// StageDef describes one rigid stage.
type StageDef struct {
	ID      string `yaml:"id" json:"id"`
	Label   string `yaml:"label" json:"label"`
	Purpose string `yaml:"purpose" json:"purpose"`
}

// CompletionDef holds gate done values.
type CompletionDef struct {
	DoneValues []string `yaml:"done_values" json:"done_values"`
	HardGates  []string `yaml:"hard_gates" json:"hard_gates"`
}

// ChunkContract is the mandatory chunk field set.
type ChunkContract struct {
	RequiredFields []string `yaml:"required_fields" json:"required_fields"`
}

// Customization is project-local preferences (never deletes spine gates).
type Customization struct {
	SchemaVersion     int                 `yaml:"schema_version" json:"schema_version"`
	ProfileID         string              `yaml:"profile_id" json:"profile_id"`
	ProjectID         string              `yaml:"project_id" json:"project_id"`
	CodeStyle         CodeStylePrefs      `yaml:"code_style" json:"code_style"`
	TestExecution     TestExecutionPrefs  `yaml:"test_execution" json:"test_execution"`
	ProcessData       ProcessDataPrefs    `yaml:"process_data" json:"process_data"`
	Security          StageGatePrefs      `yaml:"security" json:"security"`
	Performance       StageGatePrefs      `yaml:"performance" json:"performance"`
	CICD              CICDPrefs           `yaml:"ci_cd" json:"ci_cd"`
	StageDSLTemplates map[string][]string `yaml:"stage_dsl_templates" json:"stage_dsl_templates"`
	// Glossary optionally pins this kernel's GLS-* ids (not portable; prefer title resolve).
	Glossary GlossaryBinding `yaml:"glossary" json:"glossary"`
	// VendorProviders configures instruction export targets (ide, etc.) — CLI stays generic.
	VendorProviders VendorProvidersConfig `yaml:"vendor_providers" json:"vendor_providers"`
}

// CodeStylePrefs holds lint/format preferences.
type CodeStylePrefs struct {
	LintCommands []string `yaml:"lint_commands" json:"lint_commands"`
	Formatter    string   `yaml:"formatter" json:"formatter"`
}

// TestExecutionPrefs holds how tests are verified.
type TestExecutionPrefs struct {
	Mode                             string `yaml:"mode" json:"mode"`
	SchedulerSubmitExample           string `yaml:"scheduler_submit_example" json:"scheduler_submit_example"`
	ForegroundProbeMaxTimeoutSeconds int    `yaml:"foreground_probe_max_timeout_seconds" json:"foreground_probe_max_timeout_seconds"`
	ForegroundProbeAllowed           bool   `yaml:"foreground_probe_allowed" json:"foreground_probe_allowed"`
}

// ProcessDataPrefs holds process mutation preferences.
type ProcessDataPrefs struct {
	Mutation          string   `yaml:"mutation" json:"mutation"`
	InstanceDataRoots []string `yaml:"instance_data_roots" json:"instance_data_roots"`
}

// StageGatePrefs lists stages and optional scan commands.
type StageGatePrefs struct {
	RequiredForStages []string `yaml:"required_for_stages" json:"required_for_stages"`
	ScanCommands      []string `yaml:"scan_commands" json:"scan_commands"`
	BudgetDoc         string   `yaml:"budget_doc" json:"budget_doc"`
}

// CICDPrefs holds CI/publish preferences.
type CICDPrefs struct {
	RequiredChecks     []string `yaml:"required_checks" json:"required_checks"`
	PublishRequiresAck bool     `yaml:"publish_requires_ack" json:"publish_requires_ack"`
}

// LoadSpine loads the spine profile from project root.
func LoadSpine(projectRoot, relPath string) (*SpineProfile, error) {
	path := resolveProfilePath(projectRoot, relPath, DefaultSpineProfileRel)
	return spineProfiles.Load(path, stampmemo.Of(path), func() (*SpineProfile, error) {
		b, err := fileutil.ReadFile(path)
		if err != nil {
			isDefault := strings.TrimSpace(relPath) == "" || strings.TrimSpace(relPath) == DefaultSpineProfileRel || path == resolveProfilePath(projectRoot, "", DefaultSpineProfileRel)
			if isDefault && (errors.Is(err, os.ErrNotExist) || fileutil.IsNotExist(err) || strings.Contains(err.Error(), "no such file")) {
				// Fall back to embedded default spine YAML!
				var p SpineProfile
				if unmarshalErr := yaml.Unmarshal([]byte(DefaultEmbeddedSpineProfileYAML), &p); unmarshalErr == nil {
					return &p, nil
				}
			}
			return nil, errfmt.Errorf("vds: read spine profile %s: %w", path, err)
		}
		var p SpineProfile
		if err := yaml.Unmarshal(b, &p); err != nil {
			return nil, errfmt.Errorf("vds: parse spine profile %s: %w", path, err)
		}
		if len(p.Stages) == 0 {
			return nil, errfmt.Errorf("vds: spine profile has no stages: %s", path)
		}
		return &p, nil
	})
}

// LoadCustomization loads project customization; missing file yields empty prefs (not an error).
func LoadCustomization(projectRoot, relPath string) (*Customization, string, error) {
	path := resolveProfilePath(projectRoot, relPath, DefaultCustomizationProfileRel)
	cfg, err := customizations.Load(path, stampmemo.Of(path), func() (*Customization, error) {
		b, err := fileutil.ReadFile(path)
		if err != nil {
			if fileutil.IsNotExist(err) {
				return &Customization{}, nil
			}
			return nil, errfmt.Errorf("vds: read customization %s: %w", path, err)
		}
		var c Customization
		if err := yaml.Unmarshal(b, &c); err != nil {
			return nil, errfmt.Errorf("vds: parse customization: %w", err)
		}
		return &c, nil
	})
	return cfg, path, err
}

// ResolveProfiles loads spine then customization path from spine (or defaults).
func ResolveProfiles(projectRoot, spineRel, customRel string) (*SpineProfile, *Customization, error) {
	spine, err := LoadSpine(projectRoot, spineRel)
	if err != nil {
		return nil, nil, err
	}
	custRel := strings.TrimSpace(customRel)
	if custRel == "" {
		custRel = strings.TrimSpace(spine.CustomizationProfilePath)
	}
	if custRel == "" {
		custRel = DefaultCustomizationProfileRel
	}
	cust, _, err := LoadCustomization(projectRoot, custRel)
	if err != nil {
		return nil, nil, err
	}
	return spine, cust, nil
}

// QualityDir returns docs/quality under project root.
func QualityDir(projectRoot string) string {
	return filepath.Join(projectRoot, paths.DocsQualityDir)
}

// DefaultProfilePackResult reports which default VDS profile files were created or preserved.
type DefaultProfilePackResult struct {
	SpinePath            string `json:"spine_path"`
	SpineCreated         bool   `json:"spine_created"`
	CustomizationPath    string `json:"customization_path"`
	CustomizationCreated bool   `json:"customization_created"`
	ChunksPath           string `json:"chunks_path"`
	ChunksCreated        bool   `json:"chunks_created"`
}

// EnsureSpineProfile writes the default spine profile if missing.
func EnsureSpineProfile(projectRoot string) (string, bool, error) {
	return InitSpineProfileFile(projectRoot, false)
}

// InitSpineProfileFile writes the default spine profile if missing (or force).
func InitSpineProfileFile(projectRoot string, force bool) (path string, created bool, err error) {
	return initEmbeddedProfileFile(projectRoot, DefaultSpineProfileRel, DefaultEmbeddedSpineProfileYAML, "spine profile", force)
}

// EnsureCustomizationProfile writes the default community customization profile if missing.
func EnsureCustomizationProfile(projectRoot string) (string, bool, error) {
	return InitCustomizationProfileFile(projectRoot, false)
}

// InitCustomizationProfileFile writes the default community customization profile if missing (or force).
func InitCustomizationProfileFile(projectRoot string, force bool) (path string, created bool, err error) {
	return initEmbeddedProfileFile(projectRoot, DefaultCustomizationProfileRel, DefaultEmbeddedCustomizationProfileYAML, "customization profile", force)
}

// EnsureDefaultProfilePack seeds the default spine profile, customization profile,
// and starter chunks file under docs/quality/ if any are missing.
func EnsureDefaultProfilePack(projectRoot string) (*DefaultProfilePackResult, error) {
	return InitDefaultProfilePack(projectRoot, false)
}

// InitDefaultProfilePack writes the default VDS profile pack (spine, customization, and starter chunks).
// Existing files are preserved unless force is true.
func InitDefaultProfilePack(projectRoot string, force bool) (*DefaultProfilePackResult, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, errfmt.Errorf("vds: project root is required")
	}
	spinePath, spineCreated, err := InitSpineProfileFile(projectRoot, force)
	if err != nil {
		return nil, err
	}
	custPath, custCreated, err := InitCustomizationProfileFile(projectRoot, force)
	if err != nil {
		return nil, err
	}
	chunksPath, chunksCreated, err := InitChunksFile(projectRoot, force)
	if err != nil {
		return nil, err
	}
	return &DefaultProfilePackResult{
		SpinePath:            spinePath,
		SpineCreated:         spineCreated,
		CustomizationPath:    custPath,
		CustomizationCreated: custCreated,
		ChunksPath:           chunksPath,
		ChunksCreated:        chunksCreated,
	}, nil
}

func initEmbeddedProfileFile(projectRoot, relPath, content, label string, force bool) (path string, created bool, err error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", false, errfmt.Errorf("vds: project root is required")
	}
	path = filepath.Join(projectRoot, relPath)
	if !force {
		if _, statErr := fileutil.Stat(path); statErr == nil {
			return path, false, nil
		}
	}
	if mkErr := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); mkErr != nil {
		return path, false, errfmt.Errorf("vds: mkdir: %w", mkErr)
	}
	if wrErr := fileutil.WriteFile(path, []byte(content), paths.FilePerm644); wrErr != nil {
		return path, false, errfmt.Errorf("vds: write %s: %w", label, wrErr)
	}
	return path, true, nil
}
