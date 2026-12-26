package bootstrap

import (
	"io/fs"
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

func mustModuleRoot(t *testing.T) string {
	t.Helper()
	moduleRoot, err := findModuleRoot()
	if err != nil || moduleRoot == emptyValue {
		t.Fatalf("could not find module root (go.mod): %v", err)
	}
	return moduleRoot
}

// TestArchiveGenerationIncludesNewObjectSpec ensures that when we add a new object spec
// under .zqk/specs and run the bootstrap archive build script, the new file
// is included in the archive and listed in the manifest. This validates that "every new
// build" (which runs bootstrap-archive) picks up the latest _internal content.
func TestArchiveGenerationIncludesNewObjectSpec(t *testing.T) {
	t.Parallel()
	moduleRoot := mustModuleRoot(t)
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

func embeddedManifestSet(t *testing.T) map[string]bool {
	t.Helper()
	manifest := ManifestPaths()
	if len(manifest) == 0 {
		t.Fatal("embedded bootstrap manifest is empty; run scripts/build-bootstrap-archive.sh")
	}
	present := make(map[string]bool, len(manifest))
	for _, p := range manifest {
		norm := strings.TrimPrefix(strings.TrimSpace(p), "./")
		present[norm] = true
	}
	return present
}

func findMissingCommunityCLISpecs(cliSpecsRoot string, manifestSet map[string]bool) ([]string, int, error) {
	var missing []string
	checked := 0
	walkErr := filepath.WalkDir(cliSpecsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
			return nil
		}
		rel, relErr := filepath.Rel(cliSpecsRoot, path)
		if relErr != nil {
			return relErr
		}
		archivePath := "cli_specs/" + filepath.ToSlash(rel)
		if shouldExcludeCommunityCommandSpec(archivePath) {
			return nil
		}
		checked++
		if !manifestSet[archivePath] {
			missing = append(missing, archivePath)
		}
		return nil
	})
	return missing, checked, walkErr
}

// TestEmbeddedManifest_IncludesAllRequiredMaintenanceJobTemplates ensures every
// required_jobs[].template_file declared in .zqk/specs/configs/scheduler_maintenance_config.yaml
// is shipped in the embedded bootstrap archive (issue #2713).
func TestEmbeddedManifest_IncludesAllRequiredMaintenanceJobTemplates(t *testing.T) {
	t.Parallel()
	present := embeddedManifestSet(t)
	cfgPath := filepath.Join(mustModuleRoot(t), ".zqk", "specs", "configs", "scheduler_maintenance_config.yaml")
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
	for _, job := range cfg.RequiredJobs {
		if job.TemplateFile == "" {
			continue
		}
		if !present[job.TemplateFile] {
			t.Errorf("required_jobs entry %s references %q which is missing from pkg/bootstrap/archive/manifest.txt", job.ID, job.TemplateFile)
		}
	}
}

// TestEmbeddedManifest_IncludesAllCommunityCLISpecs fails closed if any non-denied
// tracked .zqk/cli/specs YAML file is missing from pkg/bootstrap/archive/manifest.txt.
func TestEmbeddedManifest_IncludesAllCommunityCLISpecs(t *testing.T) {
	t.Parallel()
	cliSpecsRoot := filepath.Join(mustModuleRoot(t), ".zqk", "cli", "specs")
	missing, checked, err := findMissingCommunityCLISpecs(cliSpecsRoot, embeddedManifestSet(t))
	if err != nil {
		t.Fatalf("walk %s: %v", cliSpecsRoot, err)
	}
	if checked == 0 {
		t.Fatalf("expected non-zero community CLI specs under %s", cliSpecsRoot)
	}
	if len(missing) > 0 {
		t.Errorf("pkg/bootstrap/archive/manifest.txt is missing %d community CLI spec(s) (run scripts/build-bootstrap-archive.sh): %v", len(missing), missing)
	}
}

// TestFindMissingCommunityCLISpecs_DetectsStaleDrift verifies the negative adversarial
// boundary: stale-archive drift is caught while denylisted specs remain excluded.
func TestFindMissingCommunityCLISpecs_DetectsStaleDrift(t *testing.T) {
	t.Parallel()
	cliSpecsRoot := t.TempDir()
	fixtures := map[string]string{
		filepath.Join("object", "promote_command.yaml"):    "name: promote\n",
		filepath.Join("object", "demote_command.yaml"):     "name: demote\n",
		filepath.Join("agent", "orchestrate_command.yaml"): "name: orchestrate\n",
	}
	for rel, body := range fixtures {
		dst := filepath.Join(cliSpecsRoot, rel)
		if err := fileutil.MkdirAll(filepath.Dir(dst), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
		}
		if err := fileutil.WriteFile(dst, []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}
	staleManifest := map[string]bool{
		"cli_specs/object/promote_command.yaml": true,
	}
	missing, checked, err := findMissingCommunityCLISpecs(cliSpecsRoot, staleManifest)
	if err != nil {
		t.Fatalf("findMissingCommunityCLISpecs failed: %v", err)
	}
	if checked != 2 {
		t.Fatalf("expected 2 non-denied specs checked, got %d", checked)
	}
	if len(missing) != 1 || missing[0] != "cli_specs/object/demote_command.yaml" {
		t.Fatalf("expected missing [cli_specs/object/demote_command.yaml], got %v", missing)
	}
}

// TestPackageCommunityScript_SkipBootstrapArchiveFailClosed verifies scripts/package-community.sh
// syntax and asserts ZQK_SKIP_BOOTSTRAP_ARCHIVE=1 fails closed when bootstrap.tar.gz is missing.
func TestPackageCommunityScript_SkipBootstrapArchiveFailClosed(t *testing.T) {
	t.Parallel()
	srcScript := filepath.Join(mustModuleRoot(t), "scripts", "package-community.sh")
	syntaxCmd := execwrap.Command("bash", "-n", srcScript)
	if out, err := syntaxCmd.CombinedOutput(); err != nil {
		t.Fatalf("package-community.sh syntax check failed: %v\n%s", err, out)
	}

	raw, err := fileutil.ReadFile(srcScript)
	if err != nil {
		t.Fatalf("read package-community.sh: %v", err)
	}
	fakeRepo := t.TempDir()
	dstScript := filepath.Join(fakeRepo, "scripts", "package-community.sh")
	if err := fileutil.MkdirAll(filepath.Dir(dstScript), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir fake scripts dir: %v", err)
	}
	if err := fileutil.WriteFile(dstScript, raw, paths.FilePerm755); err != nil {
		t.Fatalf("write fake package-community.sh: %v", err)
	}
	for _, gitArgs := range [][]string{
		{"init", "-q"},
		{"add", "scripts/package-community.sh"},
		{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init"},
	} {
		gitCmd := execwrap.Command("git", gitArgs...)
		gitCmd.Dir = fakeRepo
		if out, err := gitCmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", gitArgs, err, out)
		}
	}

	distDir := filepath.Join(t.TempDir(), "dist")
	cmd := execwrap.Command("bash", dstScript, "v0.0.0-test", "--dry")
	cmd.Dir = fakeRepo
	cmd.Env = append(cmd.Environ(), "ZQK_SKIP_BOOTSTRAP_ARCHIVE=1", "ZQK_DIST_DIR="+distDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected ZQK_SKIP_BOOTSTRAP_ARCHIVE=1 without bootstrap.tar.gz to fail closed, but succeeded:\n%s", out)
	}
	outStr := string(out)
	if !strings.Contains(outStr, "ZQK_SKIP_BOOTSTRAP_ARCHIVE=1") || !strings.Contains(outStr, "bootstrap.tar.gz") {
		t.Errorf("expected actionable error mentioning ZQK_SKIP_BOOTSTRAP_ARCHIVE=1 and bootstrap.tar.gz, got:\n%s", outStr)
	}
}
