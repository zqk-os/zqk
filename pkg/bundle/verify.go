package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	// VerificationStatusPass indicates a manifest or installed bundle passed all integrity checks.
	VerificationStatusPass = "pass"
	// VerificationStatusFail indicates a manifest or installed bundle failed one or more integrity checks.
	VerificationStatusFail = "fail"

	manifestYAMLFilename = "bundle.yaml"
	manifestJSONFilename = "bundle.json"
	protectedGitDir      = ".git"
)

// ManifestValidationReport captures the deterministic validation outcome and digest for a manifest file.
type ManifestValidationReport struct {
	Path     string   `json:"path" yaml:"path"`
	Name     string   `json:"name,omitempty" yaml:"name,omitempty"`
	Language string   `json:"language,omitempty" yaml:"language,omitempty"`
	Version  string   `json:"version,omitempty" yaml:"version,omitempty"`
	SHA256   string   `json:"sha256,omitempty" yaml:"sha256,omitempty"`
	Status   string   `json:"status" yaml:"status"`
	Valid    bool     `json:"valid" yaml:"valid"`
	Errors   []string `json:"errors,omitempty" yaml:"errors,omitempty"`
}

// BundleVerificationResult captures the audit status and digest of a single installed bundle directory.
type BundleVerificationResult struct {
	Name     string `json:"name" yaml:"name"`
	Path     string `json:"path" yaml:"path"`
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
	Version  string `json:"version,omitempty" yaml:"version,omitempty"`
	SHA256   string `json:"sha256,omitempty" yaml:"sha256,omitempty"`
	Status   string `json:"status" yaml:"status"`
	Error    string `json:"error,omitempty" yaml:"error,omitempty"`
}

// WorkspaceBundleAudit summarizes integrity verification across all installed workspace bundles.
type WorkspaceBundleAudit struct {
	Total   int                        `json:"total" yaml:"total"`
	Valid   int                        `json:"valid" yaml:"valid"`
	Failed  int                        `json:"failed" yaml:"failed"`
	Bundles []BundleVerificationResult `json:"bundles" yaml:"bundles"`
}

// ValidateManifestFile loads a bundle manifest file, computes its canonical SHA-256 digest,
// and validates schema fields, dependencies, and path containment rules.
func ValidateManifestFile(path string) (*ManifestValidationReport, error) {
	report := &ManifestValidationReport{
		Path:   path,
		Status: VerificationStatusFail,
		Valid:  false,
	}

	if err := strutil.ErrorOnBlank(path, "manifest file path is required"); err != nil {
		report.Errors = []string{err.Error()}
		return report, err
	}

	data, err := fileutil.ReadFile(path)
	if err != nil {
		readErr := fmt.Errorf("read bundle manifest file: %w", err)
		report.Errors = []string{readErr.Error()}
		return report, readErr
	}

	report.SHA256 = computeSHA256Hex(data)

	manifest, err := unmarshalManifestBytes(data)
	if err != nil {
		report.Errors = []string{err.Error()}
		return report, err
	}

	report.Name = manifest.Name
	report.Language = manifest.Language
	report.Version = manifest.Version

	if issues := collectManifestValidationErrors(manifest); len(issues) > 0 {
		report.Errors = issues
		return report, errors.New(strings.Join(issues, "; "))
	}

	report.Status = VerificationStatusPass
	report.Valid = true
	return report, nil
}

// VerifyInstalled audits every entry in .zqk/bundles/ in deterministic sorted order,
// returning per-bundle verification results without silently skipping corrupted packs.
func (r *Registry) VerifyInstalled() (*WorkspaceBundleAudit, error) {
	audit := &WorkspaceBundleAudit{
		Bundles: []BundleVerificationResult{},
	}

	if _, err := fileutil.Stat(r.bundlesDir); fileutil.IsNotExist(err) {
		return audit, nil
	}

	entries, err := fileutil.ReadDir(r.bundlesDir)
	if err != nil {
		return nil, fmt.Errorf("read bundles directory: %w", err)
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		if entry.Type()&fileutil.ModeSymlink != 0 {
			audit.addResult(BundleVerificationResult{
				Name:   entry.Name(),
				Path:   filepath.Join(r.bundlesDir, entry.Name()),
				Status: VerificationStatusFail,
				Error:  "symlinked bundle directory is disallowed",
			})
			continue
		}
		if !entry.IsDir() {
			continue
		}
		audit.addResult(r.verifyBundleDir(entry.Name()))
	}

	return audit, nil
}

func (a *WorkspaceBundleAudit) addResult(res BundleVerificationResult) {
	a.Bundles = append(a.Bundles, res)
	a.Total++
	if res.Status == VerificationStatusPass {
		a.Valid++
	} else {
		a.Failed++
	}
}

func (r *Registry) verifyBundleDir(dirName string) BundleVerificationResult {
	dirPath := filepath.Join(r.bundlesDir, dirName)
	manifestPath, err := locateBundleManifest(dirPath)
	if err != nil {
		return BundleVerificationResult{
			Name:   dirName,
			Path:   dirPath,
			Status: VerificationStatusFail,
			Error:  err.Error(),
		}
	}

	report, err := ValidateManifestFile(manifestPath)
	res := BundleVerificationResult{
		Name:     report.Name,
		Path:     manifestPath,
		Language: report.Language,
		Version:  report.Version,
		SHA256:   report.SHA256,
		Status:   VerificationStatusPass,
	}
	if res.Name == "" {
		res.Name = dirName
	}
	if err != nil {
		res.Status = VerificationStatusFail
		res.Error = err.Error()
		return res
	}

	if report.Name != dirName {
		res.Status = VerificationStatusFail
		res.Error = fmt.Sprintf("bundle directory name %q does not match manifest name %q", dirName, report.Name)
		return res
	}

	if err := r.verifyDirectiveContainment(manifestPath); err != nil {
		res.Status = VerificationStatusFail
		res.Error = err.Error()
		return res
	}

	return res
}

func (r *Registry) verifyDirectiveContainment(manifestPath string) error {
	manifest, err := LoadManifestFile(manifestPath)
	if err != nil {
		return err
	}
	for i, directive := range manifest.AgentDirectives {
		if directive.Path == "" {
			continue
		}
		if _, err := resolveSafeWorkspacePath(r.workspaceRoot, directive.Path); err != nil {
			return fmt.Errorf("agent directive %d: unsafe directive path %q: %w", i, directive.Path, err)
		}
	}
	return nil
}

func locateBundleManifest(dirPath string) (string, error) {
	yamlPath := filepath.Join(dirPath, manifestYAMLFilename)
	if _, err := fileutil.Stat(yamlPath); err == nil {
		return yamlPath, nil
	}
	jsonPath := filepath.Join(dirPath, manifestJSONFilename)
	if _, err := fileutil.Stat(jsonPath); err == nil {
		return jsonPath, nil
	}
	return "", fmt.Errorf("missing bundle manifest (expected %s or %s)", manifestYAMLFilename, manifestJSONFilename)
}

func computeSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func unmarshalManifestBytes(data []byte) (*LanguageBundleManifest, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle manifest data is empty")
	}

	var jsonManifest LanguageBundleManifest
	if err := json.Unmarshal(data, &jsonManifest); err == nil {
		return &jsonManifest, nil
	}

	var yamlManifest LanguageBundleManifest
	if err := yaml.Unmarshal(data, &yamlManifest); err != nil {
		return nil, fmt.Errorf("failed to parse manifest as YAML or JSON: %w", err)
	}

	return &yamlManifest, nil
}

func collectManifestValidationErrors(m *LanguageBundleManifest) []string {
	var issues []string
	requiredFields := []struct {
		val  string
		name string
	}{
		{m.SchemaVersion, "schema_version"},
		{m.Name, "name"},
		{m.Language, "language"},
		{m.Version, "version"},
	}
	for _, field := range requiredFields {
		if err := strutil.ErrorOnBlank(field.val, "manifest %s is required", field.name); err != nil {
			issues = append(issues, err.Error())
		}
	}

	if m.Name != "" && !isValidBundleName(m.Name) {
		issues = append(issues, fmt.Sprintf("invalid bundle name %q: directory traversal disallowed", m.Name))
	}

	issues = append(issues, collectDependencyErrors(m)...)
	issues = append(issues, collectDirectiveErrors(m.AgentDirectives)...)
	return issues
}

func collectDependencyErrors(m *LanguageBundleManifest) []string {
	var issues []string
	for _, dep := range m.Dependencies {
		if err := strutil.ErrorOnBlank(dep, "manifest contains empty dependency"); err != nil {
			issues = append(issues, err.Error())
			continue
		}
		if dep == m.Name {
			issues = append(issues, fmt.Sprintf("circular self-dependency detected: %q depends on itself", m.Name))
		}
	}
	return issues
}

func collectDirectiveErrors(directives []DirectiveSpec) []string {
	var issues []string
	for i, directive := range directives {
		if directive.Path == "" {
			continue
		}
		if err := validateDirectivePath(i, directive.Path); err != nil {
			issues = append(issues, err.Error())
		}
	}
	return issues
}

func validateDirectivePath(index int, rawPath string) error {
	if strings.ContainsRune(rawPath, '\x00') {
		return fmt.Errorf("agent directive %d: null byte in path disallowed", index)
	}
	normalized := strings.ReplaceAll(rawPath, "\\", "/")
	cleanPath := filepath.Clean(normalized)
	if cleanPath == "." || cleanPath == ".." || strings.HasPrefix(cleanPath, ".."+string(filepath.Separator)) || filepath.IsAbs(cleanPath) || strings.HasPrefix(normalized, "/") {
		return fmt.Errorf("agent directive %d: path traversal outside workspace disallowed (%q)", index, rawPath)
	}
	firstSeg := strings.ToLower(strings.Split(filepath.ToSlash(cleanPath), "/")[0])
	if firstSeg == protectedGitDir {
		return fmt.Errorf("agent directive %d: writing into protected .git directory disallowed (%q)", index, rawPath)
	}
	return nil
}
