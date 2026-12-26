package ontology

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/translation"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOntologyImport_MissingFlagDefinitionFailsClosed(t *testing.T) {
	testRoot := setupOntologyIsolatedProject(t)

	// Invoke runOntologyImport with a bare command missing registered flags so
	// FlagBag.Err() returns an error and fails closed before file I/O.
	bareCmd := &cobra.Command{Use: "import"}
	cli.SetContext(bareCmd, cli.ContextForProjectRoot(testRoot))

	err := runOntologyImport(bareCmd, nil)
	if err == nil {
		t.Fatal("expected error when --file/--input-format flags are undefined on command")
	}
}

func TestOntologyImport_TurtleTranslateAndPersistDeterministic(t *testing.T) {
	testRoot := setupOntologyIsolatedProject(t)

	ttlPath := filepath.Join(testRoot, "boundary_sample.ttl")
	if err := fileutil.WriteFile(ttlPath, []byte(strings.TrimSpace(sampleTurtle)), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile boundary_sample.ttl: %v", err)
	}

	cmd := NewImportCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Flags().Set("file", ttlPath); err != nil {
		t.Fatalf("Set file flag: %v", err)
	}
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))

	var execErr error
	out := captureStdoutOntology(t, func() { execErr = cmd.Execute() })
	if execErr != nil {
		t.Fatalf("Execute ontology import: %v", execErr)
	}
	if !strings.Contains(out, "Format detected: Turtle") {
		t.Errorf("expected Turtle format detection in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Translation:") {
		t.Errorf("expected Translation summary in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Persisted:") {
		t.Errorf("expected Persisted summary in output, got:\n%s", out)
	}
}

func TestOntologyImport_PersistTranslatedObjects_BoundaryPaths(t *testing.T) {
	testRoot := setupOntologyIsolatedProject(t)

	cmd := NewImportCmd()
	cmd.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("NewProcessor failed: %v", err)
	}
	t.Cleanup(func() {
		_ = proc.Close()
	})
	ctx, secCtx, realStore := proc.StorageTuple()

	t.Run("NilProcessorFallsBackToDefaultStorageContext", func(t *testing.T) {
		items := []translation.TranslatedObject{
			{
				Kind: objects.KindDomainRegistry,
				Data: map[string]any{
					objects.FieldKeyID:    "DOMAIN-REG-000",
					objects.FieldKeyTitle: "Nil Processor Placeholder",
				},
			},
		}
		if got := persistTranslatedObjects(ctx, secCtx, realStore, items, nil); got != 1 {
			t.Fatalf("expected 1 persisted with nil processor, got %d", got)
		}
	})

	t.Run("PlaceholderListErrorSkipsItemCleanly", func(t *testing.T) {
		// Use a fresh placeholder map (not previously mutated to a sequential ID)
		// so store.List is genuinely invoked and its error branch is exercised.
		listErrStore := &failingOntologyStore{
			ObjectStorageProvider: realStore,
			listErr:               errors.New("injected placeholder list error"),
		}
		items := []translation.TranslatedObject{
			{
				Kind: objects.KindDomainRegistry,
				Data: map[string]any{
					objects.FieldKeyID:    "DOMAIN-REG-000",
					objects.FieldKeyTitle: "Placeholder List Failure",
				},
			},
		}
		if got := persistTranslatedObjects(ctx, secCtx, listErrStore, items, proc); got != 0 {
			t.Fatalf("expected 0 persisted when placeholder store.List fails, got %d", got)
		}
	})

	t.Run("EmptyPlaceholderIDTriggersListErrorPath", func(t *testing.T) {
		listErrStore := &failingOntologyStore{
			ObjectStorageProvider: realStore,
			listErr:               errors.New("injected empty id list error"),
		}
		items := []translation.TranslatedObject{
			{
				Kind: objects.KindDomainRegistry,
				Data: map[string]any{
					objects.FieldKeyTitle: "Empty ID Domain Registry",
				},
			},
		}
		if got := persistTranslatedObjects(ctx, secCtx, listErrStore, items, proc); got != 0 {
			t.Fatalf("expected 0 persisted when empty-ID domain_registry store.List fails, got %d", got)
		}
	})
}
