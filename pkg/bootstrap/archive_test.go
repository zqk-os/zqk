package bootstrap

import (
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// findModuleRoot returns the module root (directory containing go.mod) by walking up from cwd.
func findModuleRoot() (string, error) {
	dir, err := fileutil.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// TestArchiveGenerationIncludesNewObjectSpec ensures that when we add a new object spec
// under .zqk/specs and run the bootstrap archive build script, the new file
// is included in the archive and listed in the manifest. This validates that "every new
// build" (which runs bootstrap-archive) picks up the latest _internal content.
func TestArchiveGenerationIncludesNewObjectSpec(t *testing.T) {
	t.Parallel()
	moduleRoot, err := findModuleRoot()
	if err != nil || moduleRoot == emptyValue {
		t.Fatalf("could not find module root (go.mod): %v", err)
	}
	scriptPath := filepath.Join(moduleRoot, "scripts", "build-bootstrap-archive.sh")
	if _, err := fileutil.Stat(scriptPath); err != nil {
		t.Fatalf("build-bootstrap-archive.sh not found: %v", err)
	}

	// Temp dir as fake repo root with .zqk/specs
	tmp := t.TempDir()
	internalRoot := filepath.Join(tmp, paths.ProcessInternalDir)
	objectSpecsDir := filepath.Join(internalRoot, "objects")
	if err := fileutil.MkdirAll(objectSpecsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir objects: %v", err)
	}

	// Add a new object spec that would not exist in the real repo
	newSpecName := "test_archive_new_spec.yaml"
	newSpecPath := filepath.Join(objectSpecsDir, newSpecName)
	const minimalSpec = "kind: object_spec\nid_prefix: tst\n"
	if err := fileutil.WriteFile(newSpecPath, []byte(minimalSpec), paths.FilePerm644); err != nil {
		t.Fatalf("write new spec: %v", err)
	}

	// Run the build script with temp dir as REPO_ROOT; it will create tmp/pkg/bootstrap/archive
	cmd := execwrap.Command("sh", scriptPath, tmp)
	cmd.Dir = moduleRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build-bootstrap-archive.sh failed: %v\n%s", err, out)
	}

	manifestPath := filepath.Join(tmp, "pkg", "bootstrap", "archive", "manifest.txt")
	data, err := fileutil.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifestContent := string(data)
	expectedEntry := "objects/" + newSpecName
	if !strings.Contains(manifestContent, expectedEntry) && !strings.Contains(manifestContent, "object_specs/"+newSpecName) {
		t.Errorf("manifest should contain %q after adding new spec; manifest:\n%s", expectedEntry, manifestContent)
	}
}

// TestManifestPaths_EmbeddedArchive verifies the embedded archive (from the last build)
// has a non-empty manifest and includes at least one expected path so we know the
// binary was built with bootstrap-archive run.
func TestManifestPaths_EmbeddedArchive(t *testing.T) {
	paths := ManifestPaths()
	if paths == nil {
		t.Skip("no embedded manifest (dev build without archive?)")
	}
	if len(paths) == 0 {
		t.Error("embedded manifest should not be empty after build")
	}
	// At least one object_spec or known _internal path should be present (manifest may use "./" prefix)
	hasSpec := false
	hasCLISpecs := false
	for _, p := range paths {
		norm := strings.TrimPrefix(p, "./")
		if (strings.HasPrefix(norm, "objects/") || strings.HasPrefix(norm, "object_specs/")) && strings.HasSuffix(norm, ".yaml") {
			hasSpec = true
		}
		if strings.HasPrefix(norm, "cli_specs/") {
			hasCLISpecs = true
		}
		if hasSpec && hasCLISpecs {
			break
		}
	}
	if !hasSpec {
		t.Errorf("embedded manifest should include at least one objects/*.yaml; got %d paths", len(paths))
	}
	if !hasCLISpecs {
		t.Errorf("embedded manifest should include cli_specs/ (command specs) for clean install; got %d paths", len(paths))
	}
}

// TestEmbeddedManifest_NoDenylistHits fails closed if the embedded init seed
// still lists CAP/MMORCH/orchestrate/TPM operator ontology (seed impermeability).
func TestEmbeddedManifest_NoDenylistHits(t *testing.T) {
	t.Parallel()
	paths := ManifestPaths()
	if paths == nil {
		t.Skip("no embedded manifest (dev build without archive?)")
	}
	for _, p := range paths {
		if shouldExcludeCommunityCommandSpec(p) {
			t.Errorf("embedded bootstrap manifest contains denylisted seed path %q", p)
		}
	}
}

// TestEmbeddedManifest_IncludesAllRequiredMaintenanceJobTemplates ensures every
// required_jobs[].template_file declared in .zqk/specs/configs/scheduler_maintenance_config.yaml
// is shipped in the embedded bootstrap archive (issue #2713).
func TestEmbeddedManifest_IncludesAllRequiredMaintenanceJobTemplates(t *testing.T) {
	t.Parallel()
	manifest := ManifestPaths()
	if len(manifest) == 0 {
		t.Skip("no embedded manifest (dev build without archive?)")
	}
	moduleRoot, err := findModuleRoot()
	if err != nil || moduleRoot == emptyValue {
		t.Fatalf("could not find module root (go.mod): %v", err)
	}
	cfgPath := filepath.Join(moduleRoot, ".zqk", "specs", "configs", "scheduler_maintenance_config.yaml")
	raw, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read scheduler_maintenance_config.yaml: %v", err)
	}
	var cfg struct {
		RequiredJobs []struct {
			ID           string `yaml:"id"`
			TemplateFile string `yaml:"template_file"`
		} `yaml:"required_jobs"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal scheduler_maintenance_config.yaml: %v", err)
	}
	if len(cfg.RequiredJobs) == 0 {
		t.Fatal("scheduler_maintenance_config.yaml has no required_jobs")
	}
	present := make(map[string]bool, len(manifest))
	for _, p := range manifest {
		norm := strings.TrimPrefix(strings.TrimSpace(p), "./")
		present[norm] = true
	}
	for _, job := range cfg.RequiredJobs {
		if job.TemplateFile == "" {
			continue
		}
		if !present[job.TemplateFile] {
			t.Errorf("required_jobs entry %s references %q which is missing from pkg/bootstrap/archive/manifest.txt", job.ID, job.TemplateFile)
		}
	}
}
