package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

type failingListSource struct{ err error }

func (f failingListSource) List(context.Context, ListOptions) ([]map[string]any, int, error) {
	return nil, 0, f.err
}

type failingTraitExpander struct{ err error }

func (f failingTraitExpander) ExpandTraits([]string) ([]string, error) { return nil, f.err }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		return len(p) - 1, nil
	}
	return 0, nil
}

type stubUpdateLogger struct{}

func (stubUpdateLogger) LogError(string, error, ...logging.Field) {}
func (stubUpdateLogger) LogDebug(string, ...logging.Field)        {}
func (stubUpdateLogger) LogWarning(string, ...logging.Field)      {}

type failingMetricsReadStore struct {
	MetricsStore
	err error
}

func (f failingMetricsReadStore) GetAllMetrics() (map[string]*CommandMetrics, error) {
	return nil, f.err
}

type storageCtxPtr = *pkgctx.StorageContext

type failingAutoExecStore struct {
	*autoExecMemStore
	failListKind string
	failUpdateID map[string]bool
}

func (f *failingAutoExecStore) List(ctx context.Context, sec *pkgctx.SecurityContext, storageContext storageCtxPtr, filter storage.ListFilter) (*storage.QueryResult, error) {
	if f.failListKind != "" && filter.Kind == f.failListKind {
		return nil, errfmt.Errorf("injected list failure for %s", filter.Kind)
	}
	return f.autoExecMemStore.List(ctx, sec, storageContext, filter)
}

func (f *failingAutoExecStore) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if f.failUpdateID[id] {
		return errfmt.Errorf("injected update failure for %s", id)
	}
	return f.autoExecMemStore.Update(ctx, sec, id, updates)
}

func mustSetFlag(t *testing.T, cmd *cobra.Command, name, value string) {
	t.Helper()
	if err := cmd.Flags().Set(name, value); err != nil {
		t.Fatalf("set flag --%s=%q: %v", name, value, err)
	}
}

func withPipedStdin(t *testing.T, payload string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if payload != "" {
		if _, err := w.Write([]byte(payload)); err != nil {
			t.Fatalf("write pipe: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close write pipe: %v", err)
	}
	orig := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = orig
		if err := r.Close(); err != nil {
			t.Fatalf("close read pipe: %v", err)
		}
	}()
	fn()
}

func TestDataLoader_BoundaryAndStdinPaths(t *testing.T) {
	orig := map[string]any{"k": "v"}
	if got := ApplyFieldUpdates(orig, nil); got["k"] != "v" {
		t.Fatalf("ApplyFieldUpdates(orig, nil) = %v", got)
	}

	tmpFile := filepath.Join(t.TempDir(), "obj.yaml")
	mustWriteFile(t, tmpFile, []byte("title: ok\n"))
	if m, _, err := loadBaseObjectData(tmpFile, "", false, stubUpdateLogger{}); err != nil || m["title"] != "ok" {
		t.Fatalf("loadBaseObjectData file = (%v, %v)", m, err)
	}
	if m, _, err := loadBaseObjectData("", "", true, nil); err != nil || len(m) != 0 {
		t.Fatalf("loadBaseObjectData fields-only = (%v, %v)", m, err)
	}

	badFlagCmd := &cobra.Command{Use: "test"}
	badFlagCmd.Flags().Int("file", 1, "")
	if _, _, err := LoadObjectData(badFlagCmd, nil); err == nil {
		t.Fatal("expected flag type mismatch error in LoadObjectData")
	}
	emptyDataCmd := &cobra.Command{Use: "test"}
	emptyDataCmd.Flags().String("file", "", "")
	emptyDataCmd.Flags().String("data", "{}", "")
	emptyDataCmd.Flags().StringArray("field", nil, "")
	if _, _, err := LoadObjectData(emptyDataCmd, nil); err == nil {
		t.Fatal("expected no-data error for empty YAML map")
	}

	for _, tc := range []struct {
		name    string
		payload string
		wantErr bool
	}{
		{"empty", "", true},
		{"bad_yaml", ":::\t[\n", true},
		{"multi_chunk", "title: " + strings.Repeat("a", 1200) + "\n", false},
	} {
		withPipedStdin(t, tc.payload, func() {
			_, _, loadErr := LoadObjectDataFromStdin(stubUpdateLogger{})
			if (loadErr != nil) != tc.wantErr {
				t.Fatalf("LoadObjectDataFromStdin(%s) err=%v wantErr=%v", tc.name, loadErr, tc.wantErr)
			}
		})
	}
}

func TestUpdateDataLoader_BoundaryAndStdinPaths(t *testing.T) {
	origStdin := os.Stdin
	os.Stdin = nil
	if m, err := LoadUpdatesFromStdin(stubUpdateLogger{}); err != nil || m != nil {
		os.Stdin = origStdin
		t.Fatalf("LoadUpdatesFromStdin(nil) = (%v, %v)", m, err)
	}
	os.Stdin = origStdin

	if _, err := loadUpdatesFromReader(bytes.NewReader(bytes.Repeat([]byte("a"), maxUpdateStdinBytes+2)), stubUpdateLogger{}); err == nil {
		t.Fatal("expected oversized stdin error")
	}
	noFlagCmd := &cobra.Command{Use: "u"}
	if m, err := BuildUpdatesFromFieldFlags(noFlagCmd, stubUpdateLogger{}); err != nil || len(m) != 0 {
		t.Fatalf("BuildUpdatesFromFieldFlags missing flag = (%v, %v)", m, err)
	}
	updCmd := &cobra.Command{Use: "u"}
	updCmd.Flags().StringArray("field", []string{"badformat"}, "")
	if _, err := BuildUpdatesMap(updCmd, stubUpdateLogger{}); err == nil {
		t.Fatal("expected invalid field error in BuildUpdatesMap")
	}
	updFileCmd := &cobra.Command{Use: "u"}
	updFileCmd.Flags().StringArray("field", nil, "")
	updFileCmd.Flags().String("file", filepath.Join(t.TempDir(), "missing.yaml"), "")
	if _, err := BuildUpdatesMap(updFileCmd, stubUpdateLogger{}); err == nil {
		t.Fatal("expected missing file error in BuildUpdatesMap")
	}
	updDataCmd := &cobra.Command{Use: "u"}
	updDataCmd.Flags().StringArray("field", nil, "")
	updDataCmd.Flags().String("file", "", "")
	updDataCmd.Flags().String("data", ":::[bad", "")
	if _, err := BuildUpdatesMap(updDataCmd, stubUpdateLogger{}); err == nil {
		t.Fatal("expected bad --data YAML error in BuildUpdatesMap")
	}
	mustSetFlag(t, updDataCmd, "data", "status: open")
	if m, err := BuildUpdatesMap(updDataCmd, stubUpdateLogger{}); err != nil || m["status"] != "open" {
		t.Fatalf("BuildUpdatesMap --data = (%v, %v)", m, err)
	}
	mustSetFlag(t, updDataCmd, "data", "")
	withPipedStdin(t, ":::[bad", func() {
		if _, err := BuildUpdatesMap(updDataCmd, stubUpdateLogger{}); err == nil {
			t.Fatal("expected malformed stdin YAML error in BuildUpdatesMap")
		}
	})
}

func TestAutoExecAndHarness_BoundaryPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	base := newAutoExecMemStore(
		map[string]any{objects.FieldKeyID: "BLI-LOW", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "planned", "priority": "low"},
		map[string]any{objects.FieldKeyID: "BLI-HIGH", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "planned", "priority": "p0", "criteria_refs": []string{"CRIT-1"}},
		map[string]any{objects.FieldKeyID: "CRIT-1", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: "in_progress"},
		map[string]any{objects.FieldKeyID: "TST-UNMATCH", objects.FieldKeyKind: objects.KindTestCase, "criteria_refs": []string{"CRIT-OTHER"}},
		map[string]any{objects.FieldKeyID: "TST-BLIREF", objects.FieldKeyKind: objects.KindTestCase, "backlog_item_refs": []string{"BLI-HIGH"}, "criteria_refs": []string{"CRIT-1"}, "path_or_id": "pkg/cli"},
		map[string]any{objects.FieldKeyID: "TST-ONLYBLI", objects.FieldKeyKind: objects.KindTestCase, "backlog_item_refs": []string{"BLI-HIGH"}, "path_or_id": "pkg/cli"},
	)
	if _, err := NewAutoExecPipeline(&failingAutoExecStore{autoExecMemStore: base, failListKind: objects.KindBacklogItem}).Execute(ctx, sec, AutoExecOptions{}); err == nil {
		t.Fatal("expected discovery List error")
	}
	if _, err := NewAutoExecPipeline(&failingAutoExecStore{autoExecMemStore: base, failListKind: objects.KindTestCase}).Execute(ctx, sec, AutoExecOptions{TargetID: "BLI-HIGH", RunVerify: true}); err == nil {
		t.Fatal("expected verifyAndLatch List error")
	}
	pipe := NewAutoExecPipeline(&failingAutoExecStore{
		autoExecMemStore: base,
		failUpdateID:     map[string]bool{"TST-BLIREF": true, "CRIT-1": true},
	})
	pipe.Verifier = func(context.Context, string, string) (bool, string, error) { return true, "ok", nil }
	res, err := pipe.Execute(ctx, sec, AutoExecOptions{RunVerify: true})
	if err != nil || res.TargetBLIID != "BLI-HIGH" {
		t.Fatalf("AutoExec Execute = (%+v, %v)", res, err)
	}

	cmd := &cobra.Command{Use: "list"}
	AddListFlags(cmd)
	var out bytes.Buffer
	if err := Run(ctx, cmd, failingListSource{err: errors.New("boom")}, &ListConfig{
		TraitGroups:   []string{"g"},
		TraitExpander: failingTraitExpander{err: errors.New("expand err")},
	}, &out); err == nil {
		t.Fatal("expected trait expander error")
	}
	if err := Run(ctx, cmd, failingListSource{err: errors.New("src err")}, &ListConfig{}, &out); err == nil {
		t.Fatal("expected source.List error")
	}
	mustSetFlag(t, cmd, "filter", "badfilterwithoutop")
	if err := Run(ctx, cmd, failingListSource{}, &ListConfig{}, &out); err == nil {
		t.Fatal("expected invalid filter error")
	}
	badLimitCmd := &cobra.Command{Use: "bad"}
	badLimitCmd.Flags().String("limit", "x", "")
	if _, err := ParseListFlagsFromCommand(badLimitCmd); err == nil {
		t.Fatal("expected ParseListFlagsFromCommand type mismatch error")
	}
	if matchFilters(map[string]any{"a": 1}, map[string]any{"missing": 1}) || !matchValue("x", map[string]any{"$eq": "x"}) {
		t.Fatal("unexpected filter/value match behavior")
	}
	sorted := applySort([]map[string]any{{"k": "b"}, {"k": "a"}}, "k", true)
	if sorted[0]["k"] != "a" || groupKey("") != "(none)" {
		t.Fatalf("unexpected sort/groupKey: %v", sorted)
	}
	if err := writeListJSON(&out, []map[string]any{{"fn": func() {}}}, nil, false); err == nil {
		t.Fatal("expected JSON marshal error for func value")
	}
	low := &listOutputWriter{w: shortWriter{}}
	if _, err := low.Write([]byte("abc")); err != nil {
		t.Fatalf("shortWriter Write returned unexpected err: %v", err)
	}
	if !errors.Is(low.err, io.ErrShortWrite) {
		t.Fatalf("expected io.ErrShortWrite, got %v", low.err)
	}
	var tblBuf bytes.Buffer
	groups := map[string][]map[string]any{"(none)": {{"a": nil}}, "alpha": {{"a": "1"}}}
	if err := writeListTable(&tblBuf, nil, groups, true, []string{"a"}); err != nil {
		t.Fatalf("writeListTable grouped with (none) & nil: %v", err)
	}
}

func TestCodegen_BoundaryAndErrorPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	specYAML := `$schema: non_existent.schema.json
builder_name: custom-demo
name: demo
short: demo cmd
builder_run_e: runDemo
args:
  type: exact
  exact: 2
flags:
  - name: count64
    type: int64
    default: 42
    description: big count
  - name: verbose
    short: v
    type: bool
`
	specPath := filepath.Join(tmp, "demo.yaml")
	mustWriteFile(t, specPath, []byte(specYAML))
	if err := GenerateCommandBuilderFromYAML(specPath, tmp); err != nil {
		t.Fatalf("GenerateCommandBuilderFromYAML: %v", err)
	}
	fileOut := filepath.Join(tmp, "not-a-dir")
	mustWriteFile(t, fileOut, []byte("x"))
	if err := GenerateCommandBuilderFromYAML(specPath, fileOut); err == nil {
		t.Fatal("expected EnsureDir error when outputDir is a file")
	}
	numPath := filepath.Join(tmp, "123456_abcdef12.yaml")
	mustWriteFile(t, numPath, []byte("short: no name\n"))
	if err := GenerateCommandBuilderFromYAML(numPath, tmp); err == nil {
		t.Fatal("expected empty commandName error for numeric CAS file")
	}
	badCRUD := filepath.Join(tmp, "bad_crud.yaml")
	mustWriteFile(t, badCRUD, []byte("name: bc\noperation_type: create\nflags: not_a_list\n"))
	if err := GenerateCommandBuilderFromYAML(badCRUD, tmp); err == nil {
		t.Fatal("expected CRUD unmarshal error")
	}
	badCmd := filepath.Join(tmp, "bad_cmd.yaml")
	mustWriteFile(t, badCmd, []byte("name: bm\nflags: not_a_list\n"))
	if err := GenerateCommandBuilderFromYAML(badCmd, tmp); err == nil {
		t.Fatal("expected CommandSpec unmarshal error")
	}
}

func TestRedactionLoaderTraitsAnalyzerAndOutput_Boundaries(t *testing.T) {
	t.Parallel()

	// Secret redaction boundaries.
	if ContainsSecret("   ") || RedactSecrets("   ") != "   " {
		t.Fatal("expected blank secret checks to be no-ops")
	}
	lowEnt := strings.Repeat("a", 40)
	if RedactSecrets(lowEnt) != lowEnt || looksLikeHighEntropySecret("short") {
		t.Fatal("expected low-entropy and short token guards")
	}
	if !looksLikeHighEntropySecret("Aa1!Bb2@Cc3#Dd4$Ee5%Ff6^Gg7&Hh8*Ii9(") {
		t.Fatal("expected 4-class high-entropy token with symbols to return true")
	}
	if got := sanitizeFlagMap(nil); len(got) != 0 {
		t.Fatalf("expected empty map from sanitizeFlagMap(nil), got %v", got)
	}

	// ProfileLoader boundaries.
	if _, _, ok := readEmbeddedProfileData(""); ok {
		t.Fatal("expected false for empty embedded profile name")
	}
	if _, _, ok := readEmbeddedProfileData("zzz-nonexistent-profile-name"); ok {
		t.Fatal("expected false for unknown embedded profile")
	}
	var nilLoader *ProfileLoader
	if nilLoader.resolveProfilePath("x") != "" {
		t.Fatal("expected empty path for nil loader")
	}
	profDir := t.TempDir()
	pl := NewProfileLoader(profDir)
	if pl.resolveProfilePath("../escape") != "" {
		t.Fatal("expected empty path for traversal name")
	}
	mustMkdir(t, filepath.Join(profDir, "dirprof.yaml"))
	if _, err := pl.LoadProfile("dirprof"); err == nil {
		t.Fatal("expected ReadFile error for directory profile")
	}
	mustWriteFile(t, filepath.Join(profDir, "bad.yaml"), []byte(":::[bad"))
	if _, err := pl.LoadProfile("bad"); err == nil {
		t.Fatal("expected YAML parse error for bad.yaml")
	}
	mustWriteFile(t, filepath.Join(profDir, "legacy.yaml"), []byte("name: legacy\nnamespace_id: acme:kernel:cli\n"))
	pLeg, err := pl.LoadProfile("legacy")
	if err != nil || pLeg.NamespaceID != paths.CLINamespaceID {
		t.Fatalf("expected legacy namespace normalized, got %+v err=%v", pLeg, err)
	}

	// Trait validation, MetricsAnalyzer, Fields/Count output boundaries.
	if err := ValidateCommandTraitsWithFlags(nil, "goal", nil); err != nil {
		t.Fatalf("expected nil for nil spec, got %v", err)
	}
	if err := ValidateCommandTraitsWithFlags(&CommandSpec{
		Name:              "x",
		ConditionalTraits: []ConditionalTrait{{Flag: "f", Traits: []string{"t"}}},
	}, "nonexistent_kind_xyz", map[string]any{"f": true}); err != nil {
		t.Fatalf("expected nil for unknown kind, got %v", err)
	}

	analyzer := NewMetricsAnalyzer(failingMetricsReadStore{err: errors.New("metrics boom")})
	if _, err := analyzer.Analyze(); err == nil {
		t.Fatal("expected MetricsAnalyzer.Analyze error from failing store")
	}
	if sev := analyzer.calculateSeverity(1, 5, 10, 20); sev != "low" {
		t.Fatalf("calculateSeverity below low = %q", sev)
	}
	churn := analyzer.detectChurnIndicators(map[string]*CommandMetrics{
		"nil":   nil,
		"obj a": {NormalizedCmd: "obj a", FailureCount: 2},
		"obj b": {NormalizedCmd: "obj b", FailureCount: 2},
		"obj c": {NormalizedCmd: "obj c", FailureCount: 2},
		"obj d": {NormalizedCmd: "obj d", FailureCount: 2},
	})
	if len(churn) != 1 {
		t.Fatalf("expected 1 churn indicator, got %+v", churn)
	}
	tbl := FormatKindFieldsSegregatedTable(&objects.KindFields{
		Kind: "goal",
		CommonFields: []objects.FieldInfo{
			{Name: "status", Type: "string", Traits: []string{"stateful"}, EnumValues: []string{"open", "closed"}},
		},
	})
	if !bytes.Contains(tbl, []byte("Valid values: open, closed")) {
		t.Fatalf("expected traits and enum values in fields table: %s", string(tbl))
	}
	outAll, err := OutputAllKindsCountTable(map[string]int{"goal": 2, "bli": 2}, "scope", map[string]any{"namespace_scope_mode": "federated"})
	if err != nil || !bytes.Contains(outAll, []byte("federated")) {
		t.Fatalf("OutputAllKindsCountTable = (%q, %v)", string(outAll), err)
	}
}
