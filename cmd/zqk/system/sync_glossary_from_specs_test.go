package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/acronyms"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestScanCommandSpecCandidates_TitleOmitsCLICommandPrefix(t *testing.T) {
	root := t.TempDir()
	cmdSpecs := filepath.Join(root, "cmd_specs")
	if err := fileutil.EnsureDir(cmdSpecs); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(cmdSpecs, "agent_command.yaml")
	raw := []byte("name: agent\nshort: Orchestrate agents\n")
	if err := fileutil.WriteSecureFile(specPath, raw); err != nil {
		t.Fatal(err)
	}

	cands, err := scanCommandSpecCandidates(root, cmdSpecs)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("candidates len = %d want 1", len(cands))
	}
	got := cands[0]
	if got.Title != "agent" {
		t.Fatalf("title = %q want %q (no CLI Command: prefix)", got.Title, "agent")
	}
	if strings.HasPrefix(got.Title, "CLI Command:") {
		t.Fatalf("title still carries redundant prefix: %q", got.Title)
	}
	if got.Category != "cli" {
		t.Fatalf("category = %q want cli", got.Category)
	}
}

func TestScanSpecCandidates_BuildsObjectKindCandidates(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "specs")
	if err := fileutil.EnsureDir(specDir); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "widget.yaml")
	raw := []byte("ontology: widget\ndescription: Test widget object kind\n")
	if err := fileutil.WriteSecureFile(specPath, raw); err != nil {
		t.Fatal(err)
	}

	cands, err := scanSpecCandidates(root, specDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("candidates len = %d want 1", len(cands))
	}
	got := cands[0]
	if got.Title != "Object kind: widget" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.SourceType != "object_spec" {
		t.Fatalf("source_type = %q", got.SourceType)
	}
	if got.SourcePath != filepath.Join("specs", "widget.yaml") {
		t.Fatalf("source_path = %q", got.SourcePath)
	}
}

func TestScanSpecCandidates_KindFallbackAndSkipsNilOntology(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "specs")
	if err := fileutil.EnsureDir(specDir); err != nil {
		t.Fatal(err)
	}
	// Stub shape historically used by qa_success.yaml (kind only).
	if err := fileutil.WriteSecureFile(filepath.Join(specDir, "qa_success.yaml"), []byte("kind: qa_success\ndescription: QA token\n")); err != nil {
		t.Fatal(err)
	}
	// Explicit null ontology must not become title "Object kind: <nil>".
	if err := fileutil.WriteSecureFile(filepath.Join(specDir, "broken.yaml"), []byte("ontology: null\n")); err != nil {
		t.Fatal(err)
	}

	cands, err := scanSpecCandidates(root, specDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("candidates len = %d want 1 (kind fallback only)", len(cands))
	}
	if cands[0].Title != "Object kind: qa_success" {
		t.Fatalf("title = %q want Object kind: qa_success", cands[0].Title)
	}
}

func TestStrFromAny_NilIsEmpty(t *testing.T) {
	if got := strFromAny(nil); got != "" {
		t.Fatalf("strFromAny(nil) = %q want empty", got)
	}
}

func TestCollectGlossaryCandidates_DedupesByTitle(t *testing.T) {
	root := t.TempDir()
	specs := filepath.Join(root, "specs")
	cmdSpecs := filepath.Join(root, "cmd_specs")
	lifs := filepath.Join(root, "lifs")
	cfgs := filepath.Join(root, "cfgs")
	for _, d := range []string{specs, cmdSpecs, lifs, cfgs} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := fileutil.WriteSecureFile(filepath.Join(specs, "alpha.yaml"), []byte("ontology: alpha\n")); err != nil {
		t.Fatal(err)
	}
	// Config name intentionally does not collide with spec title; count check still verifies stable behavior.
	if err := fileutil.WriteSecureFile(filepath.Join(cfgs, "alpha.yaml"), []byte("dummy: true\n")); err != nil {
		t.Fatal(err)
	}
	cands, err := collectGlossaryCandidates(root, specs, cmdSpecs, lifs, cfgs)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("candidates len = %d want 2", len(cands))
	}
}

func TestEnsureParentVocabularySchemes(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	sf, err := storage.NewStorageFactory(context.Background(), proj.Root)
	if err != nil {
		t.Fatalf("NewStorageFactory: %v", err)
	}
	sp := sf.GetStorage()
	testkit.RegisterStorageTestCleanup(t, proj.Root, sp)

	ctx := context.Background()
	if err := ensureParentVocabularySchemes(ctx, sp); err != nil {
		t.Fatalf("ensureParentVocabularySchemes failed: %v", err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	for _, id := range []string{"VOC-KERNEL-ARCHITECTURE", "VOC-KERNEL-CLI", "VOC-KERNEL-PROCESS", "VOC-KERNEL-ACRONYMS"} {
		obj, err := sp.Read(ctx, secCtx, id)
		if err != nil {
			t.Fatalf("failed to read created scheme %s: %v", id, err)
		}
		if obj[objects.FieldKeyStatus] != "active" {
			t.Fatalf("expected status active for %s, got %v", id, obj[objects.FieldKeyStatus])
		}
	}

	// Idempotency: second run should succeed without error
	if err := ensureParentVocabularySchemes(ctx, sp); err != nil {
		t.Fatalf("idempotent second run failed: %v", err)
	}
}

func executeSyncGlossaryCmd(t *testing.T, projectRoot string, args ...string) (syncGlossaryFromSpecsReport, error) {
	t.Helper()
	cmd := NewSyncGlossaryFromSpecsCmd()
	if cmd.Flags().Lookup("format") == nil {
		cmd.Flags().String("format", "json", "output format")
	}
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	cmd.SetContext(ctx)
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	cmd.SetArgs(append([]string{"--format", "json"}, args...))
	err := cmd.Execute()
	if err != nil {
		return syncGlossaryFromSpecsReport{}, err
	}
	var rep syncGlossaryFromSpecsReport
	if decErr := json.Unmarshal(buf.Bytes(), &rep); decErr != nil {
		t.Fatalf("decode sync-glossary-from-specs json output %q: %v", buf.String(), decErr)
	}
	return rep, nil
}

func setupSyncGlossaryFixtureDirs(t *testing.T, projRoot, subdir string) (specsDir, lifsDir, cfgsDir string) {
	t.Helper()
	base := filepath.Join(projRoot, subdir)
	specsDir = filepath.Join(base, "specs")
	lifsDir = filepath.Join(base, "lifs")
	cfgsDir = filepath.Join(base, "cfgs")
	cmdSpecsDir := filepath.Join(projRoot, paths.CLICommandSpecsDir)
	if err := fileutil.RemoveAll(cmdSpecsDir); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{specsDir, lifsDir, cfgsDir, cmdSpecsDir} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatal(err)
		}
	}
	return specsDir, lifsDir, cfgsDir
}

func TestSyncGlossaryFromSpecs_ApplyCleanStoreReportsZeroExistingGLS(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	specsDir, lifsDir, cfgsDir := setupSyncGlossaryFixtureDirs(t, proj.Root, "fixture_clean")

	if err := fileutil.WriteSecureFile(filepath.Join(specsDir, "widget.yaml"), []byte("ontology: widget\ndescription: Widget kind\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(specsDir, "gadget.yaml"), []byte("ontology: gadget\ndescription: Gadget kind\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(cfgsDir, "sample_cfg.yaml"), []byte("enabled: true\n")); err != nil {
		t.Fatal(err)
	}

	rep, err := executeSyncGlossaryCmd(t, proj.Root,
		"--specs-dir", specsDir,
		"--lifecycles-dir", lifsDir,
		"--configs-dir", cfgsDir,
		"--apply",
		"--dry-run=false",
	)
	if err != nil {
		t.Fatalf("executeSyncGlossaryCmd failed: %v", err)
	}

	if rep.DryRun {
		t.Fatalf("DryRun = true, want false")
	}
	if rep.ExistingGLS != 0 {
		t.Fatalf("ExistingGLS = %d, want 0 (pre-apply count on clean store)", rep.ExistingGLS)
	}
	if rep.DetectedCandidates != 3 {
		t.Fatalf("DetectedCandidates = %d, want 3", rep.DetectedCandidates)
	}
	if rep.MissingCandidates != 0 {
		t.Fatalf("MissingCandidates = %d, want 0 after apply", rep.MissingCandidates)
	}
	if rep.CreatedCount != 3 {
		t.Fatalf("CreatedCount = %d, want 3", rep.CreatedCount)
	}
	if len(rep.Created) != 3 {
		t.Fatalf("len(Created) = %d, want 3", len(rep.Created))
	}
	if rep.SkippedDupIngest != 0 {
		t.Fatalf("SkippedDupIngest = %d, want 0", rep.SkippedDupIngest)
	}
}

func TestSyncGlossaryFromSpecs_ApplyPrePopulatedStoreReportsPriorExistingGLS(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	specsDir, lifsDir, cfgsDir := setupSyncGlossaryFixtureDirs(t, proj.Root, "fixture_prepop")

	if err := fileutil.WriteSecureFile(filepath.Join(specsDir, "alpha.yaml"), []byte("ontology: alpha\ndescription: Alpha kind\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(specsDir, "beta.yaml"), []byte("ontology: beta\ndescription: Beta kind\n")); err != nil {
		t.Fatal(err)
	}

	baseArgs := []string{
		"--specs-dir", specsDir,
		"--lifecycles-dir", lifsDir,
		"--configs-dir", cfgsDir,
	}

	seedAcronyms := len(acronyms.CanonicalSeedTerms())

	// First apply on clean store: 0 existing, 2 created (+ acronym seed synced into VOC-KERNEL-ACRONYMS).
	firstRep, err := executeSyncGlossaryCmd(t, proj.Root, append(baseArgs, "--apply", "--dry-run=false")...)
	if err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if firstRep.ExistingGLS != 0 || firstRep.CreatedCount != 2 || len(firstRep.Created) != 2 {
		t.Fatalf("first apply report = {ExistingGLS:%d CreatedCount:%d len(Created):%d}, want {0, 2, 2}",
			firstRep.ExistingGLS, firstRep.CreatedCount, len(firstRep.Created))
	}
	if firstRep.AcronymsSynced != seedAcronyms {
		t.Fatalf("first apply AcronymsSynced = %d, want %d", firstRep.AcronymsSynced, seedAcronyms)
	}
	afterFirst := 2 + seedAcronyms

	// Add a 3rd spec and verify dry-run reports prior existing (specs + acronyms), 1 missing, 0 created.
	if err := fileutil.WriteSecureFile(filepath.Join(specsDir, "gamma.yaml"), []byte("ontology: gamma\ndescription: Gamma kind\n")); err != nil {
		t.Fatal(err)
	}
	dryRep, err := executeSyncGlossaryCmd(t, proj.Root, append(baseArgs, "--dry-run=true")...)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !dryRep.DryRun || dryRep.ExistingGLS != afterFirst || dryRep.DetectedCandidates != 3 || dryRep.MissingCandidates != 1 || dryRep.CreatedCount != 0 {
		t.Fatalf("dry-run report = %+v, want DryRun=true ExistingGLS=%d Detected=3 Missing=1 Created=0", dryRep, afterFirst)
	}

	// Second apply on pre-populated store: must report prior existing (not post-create), and 1 newly created.
	secondRep, err := executeSyncGlossaryCmd(t, proj.Root, append(baseArgs, "--apply", "--dry-run=false")...)
	if err != nil {
		t.Fatalf("second apply failed: %v", err)
	}
	if secondRep.DryRun {
		t.Fatalf("second apply DryRun = true, want false")
	}
	if secondRep.ExistingGLS != afterFirst {
		t.Fatalf("second apply ExistingGLS = %d, want %d (pre-apply count)", secondRep.ExistingGLS, afterFirst)
	}
	if secondRep.DetectedCandidates != 3 {
		t.Fatalf("second apply DetectedCandidates = %d, want 3", secondRep.DetectedCandidates)
	}
	if secondRep.MissingCandidates != 0 {
		t.Fatalf("second apply MissingCandidates = %d, want 0", secondRep.MissingCandidates)
	}
	if secondRep.CreatedCount != 1 || len(secondRep.Created) != 1 {
		t.Fatalf("second apply CreatedCount=%d len(Created)=%d, want 1", secondRep.CreatedCount, len(secondRep.Created))
	}
	if secondRep.Created[0].Title != "Object kind: gamma" {
		t.Fatalf("second apply Created[0].Title = %q, want %q", secondRep.Created[0].Title, "Object kind: gamma")
	}

	afterSecond := afterFirst + 1

	// Third apply (idempotent): prior existing, 0 created.
	thirdRep, err := executeSyncGlossaryCmd(t, proj.Root, append(baseArgs, "--apply", "--dry-run=false")...)
	if err != nil {
		t.Fatalf("third apply failed: %v", err)
	}
	if thirdRep.ExistingGLS != afterSecond || thirdRep.CreatedCount != 0 || len(thirdRep.Created) != 0 {
		t.Fatalf("third apply report = {ExistingGLS:%d CreatedCount:%d len(Created):%d}, want {%d, 0, 0}",
			thirdRep.ExistingGLS, thirdRep.CreatedCount, len(thirdRep.Created), afterSecond)
	}
}
