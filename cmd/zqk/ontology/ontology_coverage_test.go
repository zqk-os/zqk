package ontology

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/translation"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingOntologyStore struct {
	storage.ObjectStorageProvider
	listErr   error
	createErr error
}

func (f *failingOntologyStore) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func (f *failingOntologyStore) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func TestDetectImportFormat_PlainJSONFallback(t *testing.T) {
	key, label := detectImportFormat("plain.json", `{"hello": "world"}`, "")
	if key != "jsonld" || label != "JSON-LD" {
		t.Fatalf("expected (jsonld, JSON-LD) for plain.json fallback, got (%q, %q)", key, label)
	}
}

func TestOntologyImport_TranslationErrorBranch(t *testing.T) {
	testRoot := setupOntologyIsolatedProject(t)

	badPath := filepath.Join(testRoot, "broken.json")
	if err := fileutil.WriteFile(badPath, []byte("not-valid-json"), paths.FilePerm600); err != nil {
		t.Fatalf("write broken file: %v", err)
	}

	cmd := NewImportCmd()
	cmd.SetArgs([]string{})
	_ = cmd.Flags().Set("file", badPath)
	_ = cmd.Flags().Set("input-format", "unknown_unsupported_fmt")
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))

	var execErr error
	out := captureStdoutOntology(t, func() { execErr = cmd.Execute() })
	if execErr != nil {
		t.Fatalf("expected non-fatal translation error to exit 0, got: %v", execErr)
	}
	if !strings.Contains(out, "Format detected: unknown_unsupported_fmt") {
		t.Errorf("expected format detected line, got:\n%s", out)
	}
	if !strings.Contains(out, "Translation:") {
		t.Errorf("expected Translation line in output, got:\n%s", out)
	}
}

func TestOntologyImport_PersistTranslatedObjectsErrorAndFallbackBranches(t *testing.T) {
	testRoot := setupOntologyIsolatedProject(t)

	cmd := NewImportCmd()
	cmd.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("NewProcessor failed: %v", err)
	}
	ctx, secCtx, realStore := proc.StorageTuple()

	// 1. Empty tobj.Kind falls back to data["kind"] and persists cleanly.
	fallbackItems := []translation.TranslatedObject{
		{
			Kind: "",
			Data: map[string]any{
				"kind":  "domain_registry",
				"id":    "DOMAIN-REG-000",
				"title": "Inferred Kind Domain Registry",
			},
		},
	}
	if got := persistTranslatedObjects(ctx, secCtx, realStore, fallbackItems, proc); got != 1 {
		t.Errorf("expected 1 persisted when Kind inferred from data, got %d", got)
	}

	// 2. store.List error when resolving DOMAIN-REG-000 placeholder skips item.
	listErrStore := &failingOntologyStore{
		ObjectStorageProvider: realStore,
		listErr:               errors.New("injected list failure"),
	}
	if got := persistTranslatedObjects(ctx, secCtx, listErrStore, fallbackItems, proc); got != 0 {
		t.Errorf("expected 0 persisted on store.List error, got %d", got)
	}

	// 3. store.Create error logs warning and continues without incrementing persisted count.
	createErrStore := &failingOntologyStore{
		ObjectStorageProvider: realStore,
		createErr:             errors.New("injected create failure"),
	}
	explicitItems := []translation.TranslatedObject{
		{
			Kind: "domain_registry",
			Data: map[string]any{
				"id":    "DOMAIN-REG-999",
				"title": "Failing Create",
			},
		},
	}
	if got := persistTranslatedObjects(ctx, secCtx, createErrStore, explicitItems, proc); got != 0 {
		t.Errorf("expected 0 persisted on store.Create error, got %d", got)
	}
}
