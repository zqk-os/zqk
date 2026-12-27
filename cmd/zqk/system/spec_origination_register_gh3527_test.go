package system

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

const gh3527Kind = "my_observation"

// gh3527ReadingField is a complete authored field (REQ-019 checklist) for the project-local kind.
const gh3527ReadingField = `
access:
  requires:
    - access:confidential
checklist:
  authority: QA/owner.
  automation_hooks: none.
  cardinality: zero_or_one
  criticality: association
  default: none
  dependencies: none.
  field_profile_code: MOB-001
  lifecycle: mutable.
  observability: yes.
  purpose: Observed reading.
  security: non-sensitive.
  system_usage:
    - analysis
  validation: Free-form string.
field_profile_code: MOB-001
permissions: rwx
semantic_type: statement
traits:
  - readable
  - writable
type: string
validation:
  required: false
`

// prepareGH3527Project seeds a project whose spec index predates the project-local spec,
// matching an initialized kernel where `sync specs` reports the index up to date.
func prepareGH3527Project(t *testing.T) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "gh3527",
		SeedSchemaPlane: true,
		SkipFileStorage: true,
	})
	if _, err := objects.RefreshMaterializedSpecIndex(proj.Root); err != nil {
		t.Fatalf("materialize seed spec index: %v", err)
	}
	// Match a CLI run from the project root: configs resolve from the working directory and
	// the path alias cache is pre-warmed so the project spec index resolves.
	t.Chdir(proj.Root)
	paths.ReplacePathCache(proj.Root, paths.DefaultPathAliases())
	return proj.Root
}

// writeGH3527Spec scaffolds ontology extending base_metric (as `zqk new object-spec` does)
// and adds one authored field parsed from fieldYAML.
func writeGH3527Spec(t *testing.T, root, ontology, fieldYAML string) {
	t.Helper()
	draft, err := objects.GenerateObjectSpecKindDraft(objects.NewSpecLoader(root), ontology, "base_metric")
	if err != nil {
		t.Fatalf("scaffold %s: %v", ontology, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(draft), &doc); err != nil {
		t.Fatalf("parse scaffold: %v", err)
	}
	var field map[string]any
	if err := yaml.Unmarshal([]byte(fieldYAML), &field); err != nil {
		t.Fatalf("parse field: %v", err)
	}
	doc["fields"] = map[string]any{"reading": field}
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	specPath := filepath.Join(root, paths.ProcessInternalObjectSpecsDir, ontology+".yaml")
	if err := fileutil.WriteSecureFile(specPath, out); err != nil {
		t.Fatalf("write spec: %v", err)
	}
}

func runGH3527Registration(t *testing.T, root, ontology string) error {
	t.Helper()
	cmd := NewSpecOriginationCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	for name, value := range map[string]string{"ontology": ontology, "dry-run": "false"} {
		if err := cmd.Flags().Set(name, value); err != nil {
			t.Fatalf("set --%s: %v", name, err)
		}
	}
	return runSpecOriginationAsync(cmd, nil)
}

func createGH3527Observation(t *testing.T, root string) map[string]any {
	t.Helper()
	// A CLI invocation starts with empty process caches; drop the ones primed before registration.
	objects.ResetGlobalKindMappingsConfig()
	objects.ResetGlobalKindMapperForTesting()
	objects.ResetGlobalFieldRegistryForTesting()
	validation.ResetGlobalIDPrefixesConfig()
	fs, err := storage.GetFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("file storage: %v", err)
	}
	testkit.RegisterTempProjectTeardown(t, root, fs)
	ctx := storage.WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyKind:            gh3527Kind,
		objects.FieldKeyTitle:           "First reading",
		objects.FieldKeyDescription:     "Observed reading for the project-local metric kind.",
		objects.FieldKeyMetricType:      "custom",
		objects.FieldKeyCollectionCount: 1,
		objects.FieldKeyFirstSeen:       "2026-12-26T00:00:00Z",
		objects.FieldKeyLastSeen:        "2026-12-26T00:00:00Z",
		"reading":                       "42",
	}
	if err := fs.Create(ctx, secCtx, obj); err != nil {
		t.Fatalf("create %s: %v", gh3527Kind, err)
	}
	id := objects.GetString(obj, objects.FieldKeyID)
	stored, err := fs.Read(ctx, secCtx, id)
	if err != nil {
		t.Fatalf("read %s %q: %v", gh3527Kind, id, err)
	}
	return stored
}

// GH #3527: a project-local spec scaffolded with `new object-spec` registers through
// `system spec-origination --dry-run=false`, after which the kind resolves and validates.
func TestSpecOrigination_RegistersProjectLocalKind_GH3527(t *testing.T) {
	root := prepareGH3527Project(t)
	writeGH3527Spec(t, root, gh3527Kind, gh3527ReadingField)
	if _, err := objects.ResolveAndValidateKindForProject(root, gh3527Kind); err == nil {
		t.Fatal("precondition: unregistered project-local kind must be unknown to the spec index")
	}

	if err := runGH3527Registration(t, root, gh3527Kind); err != nil {
		t.Fatalf("register %s: %v", gh3527Kind, err)
	}

	if _, err := objects.ResolveAndValidateKindForProject(root, gh3527Kind); err != nil {
		t.Fatalf("registered kind not accepted: %v", err)
	}
	obj := createGH3527Observation(t, root)
	if id := objects.GetString(obj, objects.FieldKeyID); !strings.HasPrefix(id, "MOB-") {
		t.Fatalf("created id %q, want MOB- prefix", id)
	}
	specLoader := objects.NewSpecLoader(root)
	specLoader.SetBuilderRegistry(builders.NewSpecLoaderAdapter(builders.GetGlobalRegistry()))
	validator := validation.NewGoValidatorWithLoaders(
		specLoader,
		objects.NewLifecycleLoader(filepath.Join(root, paths.ProcessInternalLifecyclesDir)),
	)
	res, err := validator.Validate(context.Background(), obj, gh3527Kind, &validation.ValidationOptions{
		ProjectRoot:           root,
		ValidateSemanticTypes: true,
	})
	if err != nil {
		t.Fatalf("validate %s: %v", gh3527Kind, err)
	}
	if !res.IsValid || len(res.Errors) > 0 {
		t.Fatalf("created %s is not valid: %+v", gh3527Kind, res.Errors)
	}
}

type gh3527TimeoutRule struct {
	Pattern              string `yaml:"pattern"`
	Timeout              string `yaml:"timeout"`
	IdleShutdownDuration string `yaml:"idle_shutdown_duration"`
}

// GH #3527: registration rebuilds spec_index.json, which outlasts the default idle watchdog;
// both the repo config and the `system init` template must ship a spec-origination rule.
func TestCommandTimeouts_IncludeSpecOriginationRule_GH3527(t *testing.T) {
	repoConfig, err := fileutil.ReadFile(filepath.Join(testRepoRootFromCaller(t), paths.ConfigDir, paths.CommandTimeoutsConfigFile))
	if err != nil {
		t.Fatalf("read repo command timeouts: %v", err)
	}
	for name, raw := range map[string][]byte{"repo": repoConfig, "init template": []byte(defaultInitCommandTimeoutsYAML)} {
		var cfg struct {
			Rules []gh3527TimeoutRule `yaml:"rules"`
		}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			t.Fatalf("parse %s command timeouts: %v", name, err)
		}
		idx := slices.IndexFunc(cfg.Rules, func(r gh3527TimeoutRule) bool {
			return r.Pattern == "system spec-origination"
		})
		if idx < 0 {
			t.Fatalf("%s command timeouts lack a system spec-origination rule", name)
		}
		for field, value := range map[string]string{"timeout": cfg.Rules[idx].Timeout, "idle_shutdown_duration": cfg.Rules[idx].IdleShutdownDuration} {
			if d, err := time.ParseDuration(value); err != nil || d < 5*time.Minute {
				t.Errorf("%s spec-origination %s = %q, want >= 5m", name, field, value)
			}
		}
	}
}

// GH #3527: an invalid project-local spec is refused and leaves the kind unregistered.
func TestSpecOrigination_RefusesInvalidProjectLocalSpec_GH3527(t *testing.T) {
	root := prepareGH3527Project(t)
	const badKind = "bad_observation"
	writeGH3527Spec(t, root, badKind, "type: string\ntraits:\n  - field_mutable_group\n")
	kmPath := filepath.Join(root, paths.ProcessInternalConfigsDir, paths.KindMappingsConfigFile)
	before, err := fileutil.ReadFile(kmPath)
	if err != nil {
		t.Fatalf("read kind mappings: %v", err)
	}

	err = runGH3527Registration(t, root, badKind)

	if err == nil || !strings.Contains(err.Error(), "refusing to register "+badKind) {
		t.Fatalf("expected refusal for invalid spec, got %v", err)
	}
	after, err := fileutil.ReadFile(kmPath)
	if err != nil {
		t.Fatalf("reread kind mappings: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("kind mappings changed after a refused registration")
	}
	if _, err := objects.ResolveAndValidateKindForProject(root, badKind); err == nil {
		t.Fatal("refused kind must stay unknown to the spec index")
	}
}
