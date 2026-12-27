package bootstrap

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// scaffoldWithoutBaseLifecycle seeds a temp project from the embedded archive, then
// removes the base_object lifecycle so the tree matches the GH #3603 report.
// It returns the lifecycles dir and the removed file's parsed lifecycle.
func scaffoldWithoutBaseLifecycle(t *testing.T) (string, string, *objects.Lifecycle) {
	t.Helper()
	root := t.TempDir()
	if err := ExtractTo(root, testLogger(), false); err != nil {
		t.Fatalf("scaffold: %v", err)
	}
	lcDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	basePath := filepath.Join(root, paths.ProcessInternalDir, filepath.FromSlash(EmbeddedBaseLifecyclePath))
	shipped, err := objects.LoadLifecycleFile(basePath)
	if err != nil {
		t.Fatalf("scaffold did not ship %s: %v", EmbeddedBaseLifecyclePath, err)
	}
	if err := fileutil.Remove(basePath); err != nil {
		t.Fatalf("remove base lifecycle: %v", err)
	}
	return root, lcDir, shipped
}

func readInheritBaseKinds(t *testing.T, root string) []string {
	t.Helper()
	data, err := fileutil.ReadFile(filepath.Join(root, paths.ProcessInternalConfigsDir, "lifecycle_inherit_base.yaml"))
	if err != nil {
		t.Fatalf("read inherit_base config: %v", err)
	}
	var cfg struct {
		InheritBase []string `yaml:"inherit_base"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse inherit_base config: %v", err)
	}
	if len(cfg.InheritBase) == 0 {
		t.Fatal("inherit_base config lists no kinds")
	}
	return cfg.InheritBase
}

func lifecycleStatusValues(lc *objects.Lifecycle) []string {
	out := make([]string, 0, len(lc.Statuses))
	for _, s := range lc.Statuses {
		out = append(out, s.Value)
	}
	sort.Strings(out)
	return out
}

// TestInheritBaseKindsValidateWithoutBaseLifecycleFile_Issue3603 runs the lifecycle
// check system check uses for every inherit_base kind in a scaffold whose tree lost
// base_object_lifecycle.yaml. Each kind must resolve the shipped base lifecycle.
func TestInheritBaseKindsValidateWithoutBaseLifecycleFile_Issue3603(t *testing.T) {
	if ManifestPaths() == nil {
		t.Skip("no embedded manifest (archive missing from this build)")
	}
	root, lcDir, shipped := scaffoldWithoutBaseLifecycle(t)
	loader := objects.NewLifecycleLoader(lcDir)
	gv := validation.NewGoValidatorWithLoaders(nil, loader)
	origin := shipped.InitialStatus()
	want := strings.Join(lifecycleStatusValues(shipped), ",")

	for _, kind := range readInheritBaseKinds(t, root) {
		obj := map[string]any{objects.FieldKeyKind: kind, objects.FieldKeyStatus: origin}
		errs, warns := gv.ValidateLifecycleState(context.Background(), kind, origin, "", obj, nil)
		for _, w := range warns {
			t.Errorf("kind %s: unexpected lifecycle warning: %s", kind, w.Message)
		}
		for _, e := range errs {
			t.Errorf("kind %s: unexpected lifecycle error: %s", kind, e.Message)
		}
		lc, err := loader.LoadLifecycle(kind)
		if err != nil {
			t.Fatalf("kind %s: load lifecycle: %v", kind, err)
		}
		if paths.FindLifecycleFile(lcDir, kind) != "" {
			continue
		}
		if got := strings.Join(lifecycleStatusValues(lc), ","); got != want {
			t.Errorf("kind %s statuses = %s, want shipped base %s", kind, got, want)
		}
	}

	if _, err := loader.LoadLifecycle(objects.KindPriorityPlan); err != nil {
		t.Errorf("priority_plan extends base_lifecycle and must still load: %v", err)
	}
}

// TestEmbeddedBaseLifecycleIsRegistered proves the package registers the archive copy.
func TestEmbeddedBaseLifecycleIsRegistered(t *testing.T) {
	if ManifestPaths() == nil {
		t.Skip("no embedded manifest (archive missing from this build)")
	}
	data, err := embeddedBaseLifecycle()
	if err != nil {
		t.Fatalf("embedded base lifecycle: %v", err)
	}
	var lc objects.Lifecycle
	if err := yaml.Unmarshal(data, &lc); err != nil {
		t.Fatalf("parse embedded base lifecycle: %v", err)
	}
	if lc.ObjectType != objects.KindBaseObject {
		t.Fatalf("embedded base lifecycle object_type = %q, want %q", lc.ObjectType, objects.KindBaseObject)
	}
}
