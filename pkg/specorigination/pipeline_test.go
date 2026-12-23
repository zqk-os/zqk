package specorigination

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func testModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := fileutil.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Skip("go.mod not found")
		}
		dir = parent
	}
}

func TestRun_auditable_dryRun_softFinalize(t *testing.T) {
	t.Parallel()
	root := testModuleRoot(t)
	srcSpecPath := filepath.Join(root, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel", "auditable.yaml")
	specBytes, err := fileutil.ReadFile(srcSpecPath)
	if err != nil {
		t.Fatalf("required spec file missing at %s: %v", srcSpecPath, err)
	}
	tmpRoot := t.TempDir()
	dstSpecPath := filepath.Join(tmpRoot, paths.ProcessInternalObjectSpecsDir, "auditable.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(dstSpecPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir temp specs dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(dstSpecPath, specBytes); err != nil {
		t.Fatalf("write temp auditable spec: %v", err)
	}
	baseSpecSrc := filepath.Join(root, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel", "base_object.yaml")
	if baseBytes, readErr := fileutil.ReadFile(baseSpecSrc); readErr == nil {
		baseDst := filepath.Join(tmpRoot, paths.ProcessInternalObjectSpecsDir, "base_object.yaml")
		if err := fileutil.WriteSecureFile(baseDst, baseBytes); err != nil {
			t.Fatalf("write temp base_object spec: %v", err)
		}
	}
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewTextFormatter(pkgctx.NewSystemContext()))
	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}
	st, err := Run(pctx, logger, Options{
		ProjectRoot:            tmpRoot,
		Ontology:               "auditable",
		DryRun:                 true,
		SkipFinalizeValidation: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.SpecPath == "" || st.Spec == nil {
		t.Fatal("expected spec path and loaded spec")
	}
	if pctx.Outcome[pipeline.OutcomeKeyFinalizeValidationSoft] != true {
		t.Fatalf("expected soft finalize: %#v", pctx.Outcome)
	}
	if v, ok := pctx.Outcome[pipeline.OutcomeKeyTriggerExecuted]; ok && v == true {
		t.Fatalf("dry-run must not execute trigger subprocesses: %#v", pctx.Outcome)
	}
}

func TestBuildSpecOriginationPipeline_invalidOptions(t *testing.T) {
	t.Parallel()
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewTextFormatter(pkgctx.NewSystemContext()))
	_, err := BuildSpecOriginationPipeline(logger, Options{})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestYAMLConfigDocSchemaHeaderIsIdempotent(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.yaml")
	const source = "$schema: schema.json\n\nversion: 1.0.0\n"
	if err := fileutil.WriteFile(path, []byte(source), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		doc, err := loadYAMLConfigDoc(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeYAMLConfigDoc(path, doc); err != nil {
			t.Fatal(err)
		}
	}

	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(data), "$schema:"); count != 1 {
		t.Fatalf("schema header count = %d, want 1:\n%s", count, data)
	}
}
