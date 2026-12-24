package vector

import (
	"context"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
)

// Evaluator is a function that evaluates a vector within the repository context.
type Evaluator func(ctx context.Context, projectRoot string, vec *Vector) (EvaluationResult, error)

const (
	maxWalkEntries = 5000
)

type projectSignals struct {
	sourceFiles     int
	testFiles       int
	docFiles        int
	configFiles     int
	governanceFiles int
	hasGitignore    bool
	hasSecurityDoc  bool
	hasLockfile     bool
	hasEnvFile      bool
	hasCIWorkflow   bool
	hasAgentsMD     bool
	hasReadme       bool
	hasLicense      bool
	hasBuildTool    bool
}

func (s projectSignals) hasAnyProjectContent() bool {
	return s.sourceFiles > 0 || s.testFiles > 0 || s.docFiles > 0 || s.configFiles > 0 || s.governanceFiles > 0
}

var (
	projectSignalSkipDirs = map[string]bool{
		".git":               true,
		paths.ProjectDataDir: true,
		"node_modules":       true,
		"vendor":             true,
		"bin":                true,
		"dist":               true,
		"build":              true,
		"target":             true,
		".venv":              true,
		"__pycache__":        true,
	}
	projectSignalSourceExts = map[string]bool{
		".go": true, ".py": true, ".ts": true, ".tsx": true,
		".js": true, ".jsx": true, ".rs": true, ".java": true,
		".c": true, ".cc": true, ".cpp": true, ".h": true,
		".hpp": true, ".rb": true, ".cs": true, ".swift": true,
		".kt": true, ".sh": true,
	}
)

func collectProjectSignals(projectRoot string) projectSignals {
	var sig projectSignals
	if strings.TrimSpace(projectRoot) == "" {
		return sig
	}

	visited := 0
	if err := filepath.WalkDir(projectRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if visited >= maxWalkEntries {
			return filepath.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if path != projectRoot && projectSignalSkipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		visited++
		recordProjectFileSignal(&sig, projectRoot, path, name)
		return nil
	}); err != nil {
		logging.LogSwallowedError(err)
	}

	return sig
}

func recordProjectFileSignal(sig *projectSignals, projectRoot, path, name string) {
	rel, relErr := filepath.Rel(projectRoot, path)
	if relErr != nil {
		rel = name
	}
	relSlash := filepath.ToSlash(rel)
	lowerName := strings.ToLower(name)
	ext := strings.ToLower(filepath.Ext(name))

	if strings.HasPrefix(relSlash, ".github/workflows/") && (ext == ".yml" || ext == ".yaml") {
		sig.hasCIWorkflow = true
		sig.configFiles++
	}

	switch lowerName {
	case ".gitignore":
		sig.hasGitignore = true
	case "security.md":
		sig.hasSecurityDoc = true
		sig.governanceFiles++
		sig.docFiles++
	case ".env":
		sig.hasEnvFile = true
	case "go.sum", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "cargo.lock", "poetry.lock":
		sig.hasLockfile = true
		sig.configFiles++
	case "go.mod", "package.json", "cargo.toml", "pyproject.toml", "setup.py", "pom.xml", "build.gradle":
		sig.configFiles++
		sig.hasBuildTool = true
	case "makefile", "justfile", "dockerfile", "taskfile.yml":
		sig.configFiles++
		sig.hasBuildTool = true
	case "agents.md", "claude.md", ".cursorrules":
		sig.hasAgentsMD = true
		sig.governanceFiles++
	case "readme.md", "readme.txt", "readme":
		sig.hasReadme = true
		sig.docFiles++
	case "license", "license.md", "license.txt":
		sig.hasLicense = true
		sig.governanceFiles++
	}

	if ext == ".md" || ext == ".rst" || ext == ".adoc" {
		sig.docFiles++
	}

	if projectSignalSourceExts[ext] {
		if isTestFile(lowerName) {
			sig.testFiles++
		} else {
			sig.sourceFiles++
		}
	}
}

func isTestFile(lowerName string) bool {
	return strings.HasSuffix(lowerName, "_test.go") ||
		strings.Contains(lowerName, ".test.") ||
		strings.Contains(lowerName, ".spec.") ||
		strings.HasPrefix(lowerName, "test_") ||
		strings.HasSuffix(lowerName, "_test.py") ||
		strings.HasSuffix(lowerName, "_test.rs")
}

// DefaultEvaluator evaluates the given vector using real repository signals.
// When no source files or project artifacts are present (e.g. an empty or freshly
// initialized project), it reports 0.0 with no_metrics_available=true instead of
// fabricating a healthy score.
func DefaultEvaluator(ctx context.Context, projectRoot string, vec *Vector) (EvaluationResult, error) {
	now := time.Now().UTC()
	sig := collectProjectSignals(projectRoot)
	details := map[string]any{
		"source_files": sig.sourceFiles,
		"test_files":   sig.testFiles,
		"doc_files":    sig.docFiles,
		"config_files": sig.configFiles,
	}

	if !sig.hasAnyProjectContent() {
		details["no_metrics_available"] = true
		details["reason"] = "no source files or project metrics found"
		return buildEvaluationResult(vec, 0.0, details, now), nil
	}

	rawScore := scoreDimensionSignals(vec.Dimension, sig, details)
	score := math.Round(math.Min(1.0, math.Max(0.0, rawScore))*100) / 100
	return buildEvaluationResult(vec, score, details, now), nil
}

func buildEvaluationResult(vec *Vector, score float64, details map[string]any, evaluatedAt time.Time) EvaluationResult {
	breached := score < vec.Threshold
	status := "passing"
	if breached {
		status = "breached"
	}
	return EvaluationResult{
		VectorID:    vec.ID,
		Dimension:   vec.Dimension,
		Score:       score,
		Threshold:   vec.Threshold,
		Breached:    breached,
		Status:      status,
		Details:     details,
		EvaluatedAt: evaluatedAt,
	}
}

func scoreDimensionSignals(dim Dimension, sig projectSignals, details map[string]any) float64 {
	switch dim {
	case DimensionSecurity:
		return scoreSecurityDimension(sig, details)
	case DimensionGovernance:
		return scoreGovernanceDimension(sig, details)
	case DimensionReliability:
		return scoreReliabilityDimension(sig, details)
	case DimensionCapability:
		return scoreCapabilityDimension(sig, details)
	case DimensionReadability:
		return scoreReadabilityDimension(sig, details)
	case DimensionEfficiency:
		return scoreEfficiencyDimension(sig, details)
	case DimensionPortability:
		return scorePortabilityDimension(sig, details)
	default:
		return scoreCustomDimension(sig, details)
	}
}

func scoreSecurityDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.sourceFiles > 0 {
		score += 0.25
	}
	if sig.hasGitignore {
		score += 0.25
	}
	if sig.hasLockfile {
		score += 0.20
	}
	if sig.hasSecurityDoc {
		score += 0.20
	}
	if !sig.hasEnvFile {
		score += 0.10
	}
	details["gitignore_present"] = sig.hasGitignore
	details["lockfile_present"] = sig.hasLockfile
	details["security_doc_present"] = sig.hasSecurityDoc
	details["env_file_exposed"] = sig.hasEnvFile
	return score
}

func scoreGovernanceDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.hasAgentsMD {
		score += 0.35
	}
	if sig.hasReadme {
		score += 0.25
	}
	if sig.hasLicense {
		score += 0.20
	}
	if sig.hasSecurityDoc {
		score += 0.20
	}
	details["agents_md_present"] = sig.hasAgentsMD
	details["readme_present"] = sig.hasReadme
	details["license_present"] = sig.hasLicense
	return score
}

func scoreReliabilityDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.sourceFiles > 0 {
		ratio := float64(sig.testFiles) / float64(sig.sourceFiles)
		score += math.Min(0.75, ratio*0.75)
		details["test_to_source_ratio"] = math.Round(ratio*100) / 100
	} else if sig.testFiles > 0 {
		score += 0.50
	}
	if sig.hasCIWorkflow {
		score += 0.25
	}
	details["ci_workflow_present"] = sig.hasCIWorkflow
	return score
}

func scoreCapabilityDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.sourceFiles > 0 {
		score += math.Min(0.60, 0.20+0.40*(float64(sig.sourceFiles)/20.0))
	}
	if sig.hasBuildTool {
		score += 0.25
	}
	if sig.testFiles > 0 {
		score += 0.15
	}
	details["build_tool_present"] = sig.hasBuildTool
	return score
}

func scoreReadabilityDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.hasReadme {
		score += 0.40
	}
	if sig.docFiles > 0 {
		score += math.Min(0.40, float64(sig.docFiles)*0.10)
	}
	if sig.sourceFiles > 0 && sig.testFiles > 0 {
		score += 0.20
	}
	details["readme_present"] = sig.hasReadme
	return score
}

func scoreEfficiencyDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.hasBuildTool {
		score += 0.40
	}
	if sig.hasCIWorkflow {
		score += 0.30
	}
	if sig.hasGitignore {
		score += 0.20
	}
	if sig.sourceFiles > 0 {
		score += 0.10
	}
	details["build_tool_present"] = sig.hasBuildTool
	details["ci_workflow_present"] = sig.hasCIWorkflow
	return score
}

func scorePortabilityDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.hasBuildTool {
		score += 0.45
	}
	if sig.hasLockfile {
		score += 0.25
	}
	if sig.hasCIWorkflow {
		score += 0.20
	}
	if sig.sourceFiles > 0 {
		score += 0.10
	}
	details["manifest_present"] = sig.hasBuildTool
	return score
}

func scoreCustomDimension(sig projectSignals, details map[string]any) float64 {
	score := 0.0
	if sig.sourceFiles > 0 {
		score += 0.50
	}
	if sig.docFiles > 0 {
		score += 0.25
	}
	if sig.configFiles > 0 {
		score += 0.25
	}
	details["custom"] = true
	return score
}
