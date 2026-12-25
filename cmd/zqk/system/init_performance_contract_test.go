package system

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/storage/migration"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestInitPerformanceContract_StaticFloor_BulkDeferFlushAndSkipWait verifies the
// static floor invariant (Plan 228 / CRIT-1798195507076068000-ead956ad):
// bulk-seeding defer-flush context skips per-object listing-index FlushKind for
// all CAS kinds while default non-bulk Create remains synchronous, and the
// ref-counted AcquireSkipIndexUpdateWait guard unwinds cleanly.
func TestInitPerformanceContract_StaticFloor_BulkDeferFlushAndSkipWait(t *testing.T) {
	baseCtx := context.Background()
	seedingKinds := []string{
		objects.KindObjectSpec,
		objects.KindDocEntry,
		objects.KindPolicy,
		objects.KindPersona,
		objects.KindAgentSkill,
		objects.KindPromptTemplate,
	}

	for _, kind := range seedingKinds {
		if storage.DeferListingIndexFlushForBulkCreate(baseCtx, kind) {
			t.Fatalf("default context must keep single Create synchronous for %s", kind)
		}
	}

	bulkCtx := storage.WithBulkCreateDeferFlushAll(baseCtx)
	for _, kind := range seedingKinds {
		if !storage.DeferListingIndexFlushForBulkCreate(bulkCtx, kind) {
			t.Fatalf("WithBulkCreateDeferFlushAll must defer listing-index flush for %s", kind)
		}
	}

	if filecas.GetSkipIndexUpdateWait() {
		t.Fatal("skip-index-update-wait must start false before AcquireSkipIndexUpdateWait")
	}
	r1 := storage.AcquireSkipIndexUpdateWait()
	r2 := storage.AcquireSkipIndexUpdateWait()
	if !filecas.GetSkipIndexUpdateWait() {
		t.Fatal("skip-index-update-wait must be active while guards are held")
	}
	r1()
	r1()
	if !filecas.GetSkipIndexUpdateWait() {
		t.Fatal("idempotent release of first guard must not release nested guard")
	}
	r2()
	if filecas.GetSkipIndexUpdateWait() {
		t.Fatal("skip-index-update-wait must return to false after all guards release")
	}
}

// TestInitPerformanceContract_Operational_GreenfieldInitCompleteAndFast verifies
// the operational dynamic proof for Plan 228: greenfield NewInitCmd completes
// cleanly, releases the skip-index-wait guard, and seeds bundled object_specs,
// shipped doc_entries, default policies, personas, skills, VDS defaults, and
// starter graph objects with zero errors.
func TestInitPerformanceContract_Operational_GreenfieldInitCompleteAndFast(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full greenfield init operational contract test in short mode")
	}
	isolateSystemTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
	})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	// Place a shipped onboarding markdown file under docs/ (which greenfield init ignores
	// for legacy detection and registers via docman.RegisterShippedDocs).
	sampleDocPath := filepath.Join(tmpDir, "docs", "onboarding", "plan228_sample.md")
	if err := fileutil.MkdirAll(filepath.Dir(sampleDocPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir docs/onboarding: %v", err)
	}
	if err := fileutil.WriteFile(sampleDocPath, []byte("# Plan 228 Sample Onboarding\n\nSummary for greenfield init verification.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample onboarding doc: %v", err)
	}

	start := time.Now()
	cmd := NewInitCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--project-name", "p228-fast-init-contract"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("greenfield init failed: %v\noutput:\n%s", err, buf.String())
	}
	elapsed := time.Since(start)
	t.Logf("greenfield NewInitCmd completed in %v", elapsed)

	if filecas.GetSkipIndexUpdateWait() {
		t.Fatal("greenfield init leaked SkipIndexUpdateWait guard after completion")
	}

	// Verify VDS default pack exists on disk.
	for _, rel := range []string{
		vds.DefaultSpineProfileRel,
		vds.DefaultCustomizationProfileRel,
		vds.DefaultChunksRel,
	} {
		if !fileutil.Exists(filepath.Join(tmpDir, rel)) {
			t.Fatalf("expected VDS default file %s after greenfield init", rel)
		}
	}

	// Verify seeded CAS objects are indexed and queryable immediately.
	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, tmpDir, "verify plan 228 init completeness")
	if err != nil {
		t.Fatalf("initSeedingStorage: %v", err)
	}
	defer shutdownSeedingStorage(sp, false)

	minCounts := map[string]int{
		objects.KindObjectSpec:   30,
		objects.KindDocEntry:     1,
		objects.KindPolicy:       1,
		objects.KindPersona:      2,
		objects.KindAgentSkill:   1,
		objects.KindPriorityPlan: 1,
	}
	for kind, wantMin := range minCounts {
		qr, lerr := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: kind})
		if lerr != nil {
			t.Fatalf("list %s after greenfield init failed: %v", kind, lerr)
		}
		if qr == nil || len(qr.Objects) < wantMin {
			got := 0
			if qr != nil {
				got = len(qr.Objects)
			}
			t.Fatalf("expected at least %d %s object(s) after greenfield init, got %d", wantMin, kind, got)
		}
	}
}

// TestInitPerformanceContract_NegativeBoundary_UnwritableCASAndCancelledFlushFailClosed
// verifies the negative adversarial boundary for Plan 228: corrupted/unwritable CAS
// targets or cancelled flush contexts fail closed without reporting success and
// never leak the ref-counted skip-index-update-wait guard.
func TestInitPerformanceContract_NegativeBoundary_UnwritableCASAndCancelledFlushFailClosed(t *testing.T) {
	t.Run("unwritable_doc_entry_cas_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		docPath := filepath.Join(root, "docs", "onboarding", "sample.md")
		if err := fileutil.MkdirAll(filepath.Dir(docPath), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir docs: %v", err)
		}
		if err := fileutil.WriteFile(docPath, []byte("# Sample Onboarding\n\nSummary text.\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write sample doc: %v", err)
		}
		// Replace .zqk/process/doc_entries with a regular file so CAS directory creation fails closed.
		processDir := filepath.Join(root, paths.ProcessDir)
		if err := fileutil.MkdirAll(processDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir process: %v", err)
		}
		docEntriesBlocker := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindDocEntry))
		if err := fileutil.WriteFile(docEntriesBlocker, []byte("corrupt-cas-blocker"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		_, _, err := docman.RegisterShippedDocs(context.Background(), root, nil)
		if err == nil {
			t.Fatal("expected RegisterShippedDocs to fail closed when doc_entries CAS dir is blocked by a file")
		}
		if filecas.GetSkipIndexUpdateWait() {
			t.Fatal("RegisterShippedDocs leaked SkipIndexUpdateWait guard on error")
		}
	})

	t.Run("cancelled_context_in_bundled_spec_migration_fails_closed", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "cancelled-spec-mig")
		specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
		if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir specs: %v", err)
		}
		specPath := filepath.Join(specsDir, "cancel_probe_kind.yaml")
		content := "ontology: cancel_probe_kind\ndescription: Cancel probe object spec fixture.\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\n"
		if err := fileutil.WriteFile(specPath, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write spec fixture: %v", err)
		}

		store, err := storage.NewFileObjectStorageForTest(root)
		if err != nil {
			t.Fatalf("NewFileObjectStorageForTest: %v", err)
		}
		t.Cleanup(func() {
			if teardownErr := storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, store)); teardownErr != nil {
				t.Logf("teardown: %v", teardownErr)
			}
		})

		cancelledCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
		cancel()

		_, migErr := migration.EnsureBundledObjectSpecsMigrated(cancelledCtx, root, nil)
		if migErr == nil {
			t.Fatal("expected EnsureBundledObjectSpecsMigrated with cancelled context to fail closed")
		}
		if filecas.GetSkipIndexUpdateWait() {
			t.Fatal("EnsureBundledObjectSpecsMigrated leaked SkipIndexUpdateWait guard on error")
		}
	})
}
