package object

import (
	stdctx "context"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInspectTUIModelReleaseCoverage_LoadsFiltersAndSortsStoredObjects(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-TUI-001", "Alpha inspect"), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-TUI-002", "Beta inspect", map[string]any{"claimed_by": "ACC-OPERATOR"}), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "BLI-TUI-003",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Gamma draft",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")

	t.Setenv(zqkenv.EditorProfile().Name(), "JEDI")
	m := NewInspectTUIModel(stdctx.Background(), objects.KindBacklogItem, nil, nil, "", true, provider, secCtx, pkgctx.NewStorageContext())
	if m.EditorProfile != "jedi" || m.SortBy != "updated_at" {
		t.Errorf("model profile = %q, sort = %q", m.EditorProfile, m.SortBy)
	}
	if m.ActiveKind != objects.KindBacklogItem {
		t.Errorf("active kind = %q", m.ActiveKind)
	}
	if len(m.VisibleProjections) < 2 {
		t.Fatalf("visible projections = %d, want stored backlog items", len(m.VisibleProjections))
	}

	filterCases := []struct {
		pill   string
		match  map[string]any
		reject map[string]any
	}{
		{"active", map[string]any{"status": "planned"}, map[string]any{"status": "originated"}},
		{"draft", map[string]any{"status": "originated"}, map[string]any{"status": "planned"}},
		{"blocked", map[string]any{"status": "error"}, map[string]any{"status": "planned"}},
		{"complete", map[string]any{"status": "archived"}, map[string]any{"status": "planned"}},
		{"mine", map[string]any{"claimed_by": "ACC-1"}, map[string]any{}},
	}
	for _, c := range filterCases {
		m.FilterPill = c.pill
		if !m.matchesCurrentFilter(c.match) || m.matchesCurrentFilter(c.reject) {
			t.Errorf("%s filter is wrong", c.pill)
		}
	}
	m.FilterPill = "all"
	if !m.matchesCurrentFilter(map[string]any{"status": "anything"}) {
		t.Error("all filter should match everything")
	}

	m.FilterPill = "draft"
	m.RefreshObjects()
	for _, p := range m.VisibleProjections {
		if p.ID == "BLI-TUI-001" {
			t.Error("draft filter should hide planned item")
		}
	}
	m.FilterPill = "all"
	m.SearchQuery = "beta"
	m.RefreshObjects()
	if len(m.VisibleProjections) != 1 || m.VisibleProjections[0].ID != "BLI-TUI-002" {
		t.Errorf("search results = %+v", m.VisibleProjections)
	}
	m.SearchQuery = ""
	m.SortBy = "id"
	m.SortAsc = true
	m.RefreshObjects()
	for i := 1; i < len(m.VisibleProjections); i++ {
		if m.VisibleProjections[i-1].ID > m.VisibleProjections[i].ID {
			t.Errorf("ascending sort by id is wrong: %+v", m.VisibleProjections)
		}
	}
	m.SortAsc = false
	m.SelectedIndex = 99
	m.RefreshObjects()
	if m.SelectedIndex != len(m.VisibleProjections)-1 {
		t.Errorf("selected index = %d after refresh", m.SelectedIndex)
	}

	m.DiscoverAvailableKinds("custom_unknown_kind")
	if m.ActiveKind != "custom_unknown_kind" || m.AvailableKinds[0] != "custom_unknown_kind" {
		t.Errorf("unknown initial kind = %q, kinds start %q", m.ActiveKind, m.AvailableKinds[0])
	}
	m.DiscoverAvailableKinds("REQUIREMENT")
	if m.ActiveKind != objects.KindRequirement {
		t.Errorf("case-insensitive initial kind = %q", m.ActiveKind)
	}
	m.CycleKind(true)
	forward := m.ActiveKind
	m.CycleKind(false)
	if m.ActiveKind == forward && len(m.AvailableKinds) > 1 {
		t.Error("cycling backward should change the kind")
	}
	empty := &InspectTUIModel{}
	empty.CycleKind(true)
	if empty.ActiveKind != "" {
		t.Error("cycling without kinds should do nothing")
	}

	m.FilterIndex = 0
	m.CycleFilter()
	if m.FilterPill != filterPillOptions[1] {
		t.Errorf("filter pill = %q", m.FilterPill)
	}
	m.SortIndex = 0
	m.CycleSort()
	if m.SortBy != sortKeyOptions[1] {
		t.Errorf("sort key = %q", m.SortBy)
	}

	profiles := []struct{ from, to string }{{"newb", "pro"}, {"pro", "jedi"}, {"jedi", "newb"}, {"unknown", "newb"}}
	for _, p := range profiles {
		m.EditorProfile = p.from
		m.CycleEditorProfile()
		if m.EditorProfile != p.to {
			t.Errorf("cycle profile from %s = %s, want %s", p.from, m.EditorProfile, p.to)
		}
	}
	for input, want := range map[string]string{"PRO": "pro", "jedi": "jedi", "other": "newb"} {
		m.SetEditorProfile(input)
		if m.EditorProfile != want {
			t.Errorf("set profile %s = %s", input, m.EditorProfile)
		}
	}

	cancelled, cancel := stdctx.WithCancel(stdctx.Background())
	cancel()
	failing := NewInspectTUIModel(cancelled, objects.KindBacklogItem, nil, nil, "id", false, provider, secCtx, pkgctx.NewStorageContext())
	_ = failing

	t.Setenv(zqkenv.EditorProfile().Name(), "pro")
	if got := NewInspectTUIModel(stdctx.Background(), "", nil, nil, "title", true, nil, secCtx, nil); got.EditorProfile != "pro" {
		t.Errorf("pro profile from environment = %q", got.EditorProfile)
	}
}

func TestInspectTUIPolicyStudioReleaseCoverage_RendersRulesAndEditor(t *testing.T) {
	m := newInspectInputModel()
	m.PolicyStudioOpen = true
	overlay := m.renderPolicyStudioOverlay(110, 40)
	for _, want := range []string{"Target Kind: ", "Active Evaluation Rules", "Dry-Run Verification Summary"} {
		if !strings.Contains(overlay, want) {
			t.Errorf("policy studio overlay missing %q:\n%s", want, overlay)
		}
	}
	if len(m.PolicyRules) == 0 {
		t.Fatal("policy studio should load default rules")
	}
	m.DryRunResults = []RuleEvaluationResult{{Passed: false, ViolationsCount: 2, Summary: "2 violations", OffendingIDs: []string{"BLI-001", "BLI-002"}}}
	overlay = m.renderPolicyStudioOverlay(110, 40)
	if !strings.Contains(overlay, "2 violations") || !strings.Contains(overlay, "BLI-001, BLI-002") {
		t.Errorf("violation overlay:\n%s", overlay)
	}

	m.DSLEditMode = true
	m.DSLInputBuffer = "status =="
	for i := 0; i < 10; i++ {
		m.DSLSuggestions = append(m.DSLSuggestions, DSLTokenSuggestion{Token: "token" + string(rune('a'+i)), Description: "suggestion"})
	}
	m.DSLSuggestionIndex = 1
	overlay = m.renderPolicyStudioOverlay(110, 40)
	for _, want := range []string{"Live DSL Predicate Editor", "Condition > status ==", "Autocomplete Suggestions", "+2 more", "tokenb: suggestion"} {
		if !strings.Contains(overlay, want) {
			t.Errorf("DSL editor overlay missing %q:\n%s", want, overlay)
		}
	}

	m.RefreshPolicyStudioDryRun()
	if len(m.DryRunResults) != len(m.PolicyRules) {
		t.Errorf("dry run results = %d, rules = %d", len(m.DryRunResults), len(m.PolicyRules))
	}
}

func TestRunInspectTUIReleaseCoverage_RendersNonInteractiveFallback(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-TUI-RUN", "Fallback inspect"), objectStatusPlanned)

	outPath := projectRoot + "/inspect-stdout.txt"
	outFile, err := fileutil.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	originalStdout := os.Stdout
	os.Stdout = outFile
	err = RunInspectTUI(&cobra.Command{Use: "inspect"}, objects.KindBacklogItem, nil, nil, "id", true, provider, stdctx.Background(), secCtx, pkgctx.NewStorageContext())
	os.Stdout = originalStdout
	_ = outFile.Close()
	if err != nil {
		t.Fatalf("non-interactive inspect: %v", err)
	}
	data, err := fileutil.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "BLI-TUI-RUN") {
		t.Errorf("non-interactive output missing object:\n%s", data)
	}

	screenFile, err := fileutil.Create(projectRoot + "/inspect-screen.txt")
	if err != nil {
		t.Fatal(err)
	}
	originalStdout = os.Stdout
	os.Stdout = screenFile
	writeInspectScreen("line one\nline two")
	os.Stdout = originalStdout
	_ = screenFile.Close()
	screen, err := fileutil.ReadFile(projectRoot + "/inspect-screen.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(screen), "line one") || !strings.Contains(string(screen), "\r\nline two") || !strings.HasPrefix(string(screen), ansiHomeCursor) {
		t.Errorf("screen output = %q", screen)
	}
}
