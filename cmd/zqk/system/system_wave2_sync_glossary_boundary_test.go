package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemSyncGlossary_OptsScannersAndReportOutput(t *testing.T) {
	cmd := NewSyncGlossaryFromSpecsCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	root := t.TempDir()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))

	opts, err := wave5ReadSyncGlossaryOpts(cmd, root)
	if err != nil || !opts.dryRun || opts.apply || !filepath.IsAbs(opts.specsDir) {
		t.Fatalf("unexpected wave5ReadSyncGlossaryOpts: %+v err=%v", opts, err)
	}

	// Build minimal specs, command specs, lifecycles, configs dirs
	specsDir := filepath.Join(root, "specs")
	cmdDir := filepath.Join(root, "cmds", "system")
	lifeDir := filepath.Join(root, "lifecycles")
	cfgDir := filepath.Join(root, "configs")
	for _, d := range []string{specsDir, cmdDir, lifeDir, cfgDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	files := map[string]string{
		filepath.Join(specsDir, "goal.yaml"):    "ontology: goal\ndescription: High level\n  strategic goal\n",
		filepath.Join(specsDir, "stub.yaml"):    "kind: custom_stub\n",
		filepath.Join(cmdDir, "check.yaml"):     "name: check\nshort: Run system check\n",
		filepath.Join(lifeDir, "goal.yaml"):     "object_type: goal\n",
		filepath.Join(cfgDir, "retention.yaml"): "enabled: true\n",
	}
	for p, body := range files {
		if err := fileutil.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	cands, err := collectGlossaryCandidates(root, specsDir, filepath.Join(root, "cmds"), lifeDir, cfgDir)
	if err != nil || len(cands) != 5 {
		t.Fatalf("expected 5 glossary candidates, got %d err=%v", len(cands), err)
	}
	if objectSpecOntologyName(nil) != "" || strFromAny(nil) != "" || strFromAny((*string)(nil)) != "" || oneLine("a \n  b") != "a b" {
		t.Fatal("unexpected glossary string/ontology helpers")
	}
	if normalizeIngestSourcePath(`a\b/c.yaml`) != "a/b/c.yaml" || mustJSON(make(chan int)) != "{}" {
		t.Fatal("unexpected normalizeIngestSourcePath/mustJSON")
	}
	if toAbs(root, "/abs/path") != "/abs/path" {
		t.Fatal("unexpected toAbs")
	}

	// outputSyncGlossaryReport table and json formats
	rep := syncGlossaryFromSpecsReport{
		DryRun: true, ExistingGLS: 2, DetectedCandidates: 5, MissingCandidates: 1,
		CreatedCount: 1, SkippedDupIngest: 1, AcronymsSynced: 1, CLITitlesRewritten: 1,
		Created: cands[:1], Missing: cands[1:2],
	}
	if err := outputSyncGlossaryReport(cmd, rep); err != nil || !strings.Contains(out.String(), "Missing glossary candidates") {
		t.Fatalf("outputSyncGlossaryReport(table): out=%q err=%v", out.String(), err)
	}
}

func TestWave2SystemSyncGlossary_DedupeIndexAndHintExtraction(t *testing.T) {
	cmd := NewSyncGlossaryFromSpecsCmd()
	cmd.SetContext(context.Background())

	if _, _, err := loadGlossaryIngestDedupeIndex(nil, cmd); err == nil {
		t.Fatal("expected nil storage error")
	}
	errStub := &systemWave2UpgradeStubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list fail")
		},
	}
	if _, _, err := loadGlossaryIngestDedupeIndex(errStub, cmd); err == nil {
		t.Fatal("expected list error")
	}
	okStub := &systemWave2UpgradeStubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyTitle: "Object kind: goal", objects.FieldKeyMachineHints: `{"spec_path":"specs\\goal.yaml","lifecycle_path":"life/goal.yaml","config_path":"cfg/a.yaml"}`},
				{objects.FieldKeyTitle: "Bad hints", objects.FieldKeyMachineHints: "{invalid"},
				{objects.FieldKeyTitle: "Empty hints", objects.FieldKeyMachineHints: "   "},
			}}, nil
		},
	}
	titles, sourceKeys, err := loadGlossaryIngestDedupeIndex(okStub, cmd)
	if err != nil || len(titles) != 3 || len(sourceKeys) != 3 {
		t.Fatalf("unexpected dedupe index: titles=%v sourceKeys=%v err=%v", titles, sourceKeys, err)
	}
	if _, ok := sourceKeys["specs/goal.yaml"]; !ok {
		t.Fatalf("expected normalized spec_path in sourceKeys: %v", sourceKeys)
	}
}
