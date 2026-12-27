package specorigination

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// originationConfigFiles are the configs a non-dry-run origination mutates.
var originationConfigFiles = []string{
	paths.KindMappingsConfigFile,
	paths.IdPrefixesConfigFile,
	paths.NamespacesConfigFile,
}

func snapshotOriginationConfigs(t *testing.T, root string) map[string]string {
	t.Helper()
	out := make(map[string]string, len(originationConfigFiles))
	for _, name := range originationConfigFiles {
		data, err := fileutil.ReadFile(filepath.Join(root, paths.ProcessInternalConfigsDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		out[name] = string(data)
	}
	return out
}

func assertNothingRegistered(t *testing.T, root string, before map[string]string) {
	t.Helper()
	after := snapshotOriginationConfigs(t, root)
	for name, content := range before {
		if after[name] != content {
			t.Errorf("%s changed after refused origination:\n%s", name, after[name])
		}
	}
	idx := filepath.Join(root, paths.ProcessInternalDir, "spec_index.json")
	if _, err := fileutil.Stat(idx); err == nil {
		t.Errorf("spec index %s written after refused origination", idx)
	}
}

func writeOriginationSpec(t *testing.T, root, ontology, idPrefixesYAML string) {
	t.Helper()
	spec := `schema_version: "2.0.0"
ontology: "` + ontology + `"
visibility: "public"
namespace: "zqk:sample"
` + idPrefixesYAML + `description: "Project-local kind"
traits: []
fields: {}
`
	mustWriteSpecTestFile(t, filepath.Join(root, paths.ProcessInternalObjectSpecsDir, ontology+".yaml"), spec)
}

// runRegistration runs a non-dry-run origination; opts.DryRun is always forced to false.
func runRegistration(opts Options) error {
	opts.DryRun = false
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewTextFormatter(pkgctx.NewSystemContext()))
	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}
	_, err := Run(pctx, logger, opts)
	return err
}

func TestRun_RefusesInvalidRegistrationBeforeAnyWrite_GH3527(t *testing.T) {
	cases := []struct {
		name           string
		ontology       string
		idPrefixesYAML string
		skipValidation bool
		wantSubstrs    []string
	}{
		{
			name:        "invalid authored spec",
			ontology:    "sample_item",
			wantSubstrs: []string{"refusing to register sample_item", "spec validation failed", "nothing was registered"},
		},
		{
			name:           "no resolvable id prefix",
			ontology:       "my_observation",
			skipValidation: true,
			wantSubstrs:    []string{"refusing to register my_observation", "id_prefixes", `"MOB-"`},
		},
		{
			name:           "id prefix owned by another kind",
			ontology:       "dup_item",
			idPrefixesYAML: "id_prefixes:\n  - \"EXI-\"\n",
			skipValidation: true,
			wantSubstrs:    []string{`id prefix "EXI-" is already registered to kind "existing_kind"`},
		},
		{
			name:           "malformed id prefix",
			ontology:       "odd_item",
			idPrefixesYAML: "id_prefixes:\n  - \"odd\"\n",
			skipValidation: true,
			wantSubstrs:    []string{`invalid id prefix "odd"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := newOriginationTestRoot(t)
			if tc.ontology != "sample_item" {
				writeOriginationSpec(t, root, tc.ontology, tc.idPrefixesYAML)
			}
			before := snapshotOriginationConfigs(t, root)

			err := runRegistration(Options{ProjectRoot: root, Ontology: tc.ontology, SkipFinalizeValidation: tc.skipValidation})

			if err == nil {
				t.Fatal("expected origination to be refused, got nil error")
			}
			for _, want := range tc.wantSubstrs {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
			assertNothingRegistered(t, root, before)
		})
	}
}

// newOriginationTestRoot returns a temp project seeded with the sample_item spec.
func newOriginationTestRoot(t *testing.T) string {
	t.Helper()
	root, specPath := setupSpecOriginationTestRepo(t)
	if _, err := fileutil.Stat(specPath); err != nil {
		t.Fatalf("seeded sample_item spec: %v", err)
	}
	return root
}

func TestRun_ReRegisteringSameKindIsIdempotent_GH3527(t *testing.T) {
	root := newOriginationTestRoot(t)
	opts := Options{ProjectRoot: root, Ontology: "sample_item", SkipFinalizeValidation: true, SkipMaterializeSpecIndex: true}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := runRegistration(opts); err != nil {
			t.Fatalf("registration attempt %d: %v", attempt, err)
		}
	}
	idp := snapshotOriginationConfigs(t, root)[paths.IdPrefixesConfigFile]
	if strings.Count(idp, "SMP-") != 1 {
		t.Fatalf("expected SMP- registered exactly once:\n%s", idp)
	}
}

func TestFormatSpecValidationErrors_GroupsRepeatedChecklistErrors_GH3527(t *testing.T) {
	missingChecklist := "Field reading missing checklist (all items required)"
	got := formatSpecValidationErrors([]objects.ValidationError{
		{Field: "reading", MissingItem: "purpose", Message: missingChecklist},
		{Message: "spec has no description"},
		{Field: "reading", MissingItem: "authority", Message: missingChecklist},
	})
	want := "reading: " + missingChecklist + " (missing: purpose, authority); spec has no description"
	if got != want {
		t.Fatalf("formatSpecValidationErrors:\n got %q\nwant %q", got, want)
	}
}
