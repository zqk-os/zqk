package bootstrap

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadEmbeddedFile(t *testing.T) {
	t.Parallel()

	// Test reading a scheduler job template
	data, err := ReadEmbeddedFile("scripts/scheduler_jobs/maintenance_wal_trigger.yaml")
	if err != nil {
		t.Fatalf("expected to read maintenance_wal_trigger.yaml from archive: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty data for maintenance_wal_trigger.yaml")
	}

	// Test reading with alternative path formats
	data2, err := ReadEmbeddedFile("scheduler_jobs/maintenance_wal_trigger.yaml")
	if err != nil {
		t.Fatalf("expected to read scheduler_jobs/maintenance_wal_trigger.yaml from archive: %v", err)
	}
	if len(data2) == 0 {
		t.Fatal("expected non-empty data for scheduler_jobs/maintenance_wal_trigger.yaml")
	}

	// Test reading with dot-slash prefix
	data3, err := ReadEmbeddedFile("./scripts/scheduler_jobs/maintenance_wal_trigger.yaml")
	if err != nil || len(data3) == 0 {
		t.Fatalf("expected to read with ./ prefix: %v", err)
	}

	// Test reading by suffix only
	data4, err := ReadEmbeddedFile("maintenance_wal_trigger.yaml")
	if err != nil || len(data4) == 0 {
		t.Fatalf("expected to read by suffix: %v", err)
	}

	// Test non-existent file
	_, err = ReadEmbeddedFile("non_existent_file_xyz.yaml")
	if err == nil {
		t.Fatal("expected error reading non-existent file")
	}

	// Test reading directory entry (should not match as regular file)
	_, err = ReadEmbeddedFile("scripts")
	if err == nil {
		t.Fatal("expected error reading directory entry as file")
	}

	// Test reading empty path
	_, err = ReadEmbeddedFile("")
	if err == nil {
		t.Fatal("expected error reading empty path")
	}
}

func TestManifestPaths_Properties(t *testing.T) {
	t.Parallel()
	paths := ManifestPaths()
	if paths == nil {
		t.Skip("no embedded manifest")
	}
	if len(paths) == 0 {
		t.Fatal("manifest paths should not be empty")
	}
	for _, p := range paths {
		if p == "" {
			t.Fatal("manifest should not contain empty entries")
		}
	}
}

// TestEmbeddedBootstrapArchive_PersonaLifecycleDemoteFromImplemented guards against
// issue #1571 regressing when packs/agent/lifecycles/persona_lifecycle.yaml changes
// without rebuilding pkg/bootstrap/archive/bootstrap.tar.gz.
func TestEmbeddedBootstrapArchive_PersonaLifecycleDemoteFromImplemented(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
	if err := ExtractTo(projectRoot, logger, true); err != nil {
		t.Fatalf("ExtractTo temp project: %v", err)
	}

	lifecyclesDir := filepath.Join(projectRoot, paths.ProcessInternalDir, "lifecycles")

	topBytes, err := fileutil.ReadFile(filepath.Join(lifecyclesDir, "persona_lifecycle.yaml"))
	if err != nil {
		t.Fatalf("read extracted lifecycles/persona_lifecycle.yaml: %v", err)
	}
	agentBytes, err := fileutil.ReadFile(filepath.Join(lifecyclesDir, "agent", "persona_lifecycle.yaml"))
	if err != nil {
		t.Fatalf("read extracted lifecycles/agent/persona_lifecycle.yaml: %v", err)
	}
	if !bytes.Equal(topBytes, agentBytes) {
		t.Fatal("extracted lifecycles/persona_lifecycle.yaml and lifecycles/agent/persona_lifecycle.yaml differ")
	}

	loader := objects.NewLifecycleLoader(lifecyclesDir)
	lc, err := loader.LoadLifecycle("persona")
	if err != nil {
		t.Fatalf("LoadLifecycle(persona) from extracted archive: %v", err)
	}

	targets := objects.DemoteTransitionTargets(lc, "implemented")
	if !slices.Contains(targets, "approved") {
		t.Fatalf("DemoteTransitionTargets(persona, implemented) = %v, want to include %q", targets, "approved")
	}

	gotPath, ok := objects.DemotePath(lc, "implemented", "proposed")
	wantPath := []string{"approved", "proposed"}
	if !ok || !slices.Equal(gotPath, wantPath) {
		t.Fatalf("DemotePath(persona, implemented, proposed) = (%v, %v), want (%v, true)", gotPath, ok, wantPath)
	}
}

// TestEmbeddedBootstrapArchive_QuestionLifecyclePromoteAndPark_GH2722 guards against
// issue #2722 regressing if packs/decision/lifecycles/question_lifecycle.yaml changes
// without rebuilding pkg/bootstrap/archive/bootstrap.tar.gz.
func TestEmbeddedBootstrapArchive_QuestionLifecyclePromoteAndPark_GH2722(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
	if err := ExtractTo(projectRoot, logger, true); err != nil {
		t.Fatalf("ExtractTo temp project: %v", err)
	}

	lifecyclesDir := filepath.Join(projectRoot, paths.ProcessInternalDir, "lifecycles")
	loader := objects.NewLifecycleLoader(lifecyclesDir)
	lc, err := loader.LoadLifecycle("question")
	if err != nil {
		t.Fatalf("LoadLifecycle(question) from extracted archive: %v", err)
	}

	origPct := objects.LifecycleProgressPercent("originated", lc.PercentComplete)
	openPct := objects.LifecycleProgressPercent("open", lc.PercentComplete)
	if !(origPct < openPct) {
		t.Fatalf("expected embedded question percent_complete originated(%v) < open(%v)", origPct, openPct)
	}

	hasOrigToDeferred := false
	for _, tr := range lc.Transitions {
		if tr.From == "originated" && tr.To == "deferred" {
			hasOrigToDeferred = true
			break
		}
	}
	if !hasOrigToDeferred {
		t.Fatal("expected embedded question lifecycle to include originated -> deferred transition")
	}
}
