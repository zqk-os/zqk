package object

import (
	"context"
	"testing"
)

func newInspectInputModel() *InspectTUIModel {
	return &InspectTUIModel{
		Ctx:        context.Background(),
		ActiveKind: "backlog_item",
		VisibleProjections: []SemanticAgentProjection{
			{ID: "BLI-001", Kind: "backlog_item"},
			{ID: "BLI-002", Kind: "backlog_item"},
			{ID: "BLI-003", Kind: "backlog_item"},
		},
		EditorProfile: "newb",
	}
}

func TestInspectTUIHandleInput_EmptyAndExitKeys(t *testing.T) {
	m := newInspectInputModel()
	if m.HandleInput(nil) {
		t.Fatal("empty input must not request exit")
	}
	for _, key := range [][]byte{[]byte("q"), []byte("Q"), {3}, {27}} {
		if !m.HandleInput(key) {
			t.Errorf("key %v should request exit", key)
		}
	}
}

func TestInspectTUIHandleInput_SearchMode(t *testing.T) {
	m := newInspectInputModel()
	m.IsSearching = true

	m.HandleInput([]byte("a"))
	m.HandleInput([]byte("b"))
	if m.SearchBuffer != "ab" || m.SearchQuery != "ab" {
		t.Fatalf("typed search = buffer %q query %q, want ab", m.SearchBuffer, m.SearchQuery)
	}

	m.HandleInput([]byte{127})
	if m.SearchBuffer != "a" || m.SearchQuery != "a" {
		t.Fatalf("backspace left buffer %q query %q, want a", m.SearchBuffer, m.SearchQuery)
	}

	m.HandleInput([]byte{1})
	if m.SearchBuffer != "a" {
		t.Fatalf("control character changed search buffer to %q", m.SearchBuffer)
	}

	if m.HandleInput([]byte{27, '[', 'A'}) {
		t.Fatal("multi-byte key in search mode must not exit")
	}
	if !m.IsSearching {
		t.Fatal("multi-byte key should leave search mode active")
	}

	m.HandleInput([]byte{13})
	if m.IsSearching {
		t.Fatal("enter should confirm and leave search mode")
	}
	if m.SearchQuery != "a" {
		t.Fatalf("confirmed query = %q, want a", m.SearchQuery)
	}

	m.IsSearching = true
	m.SearchBuffer = "discard"
	m.HandleInput([]byte{27})
	if m.IsSearching || m.SearchBuffer != "" {
		t.Fatalf("escape should cancel search, searching=%v buffer=%q", m.IsSearching, m.SearchBuffer)
	}
}

func TestInspectTUIHandleInput_ActionPaletteNavigation(t *testing.T) {
	m := newInspectInputModel()
	m.ActionPaletteOpen = true

	m.HandleInput([]byte("j"))
	if m.ActionIndex != 1 {
		t.Fatalf("j moved action index to %d, want 1", m.ActionIndex)
	}
	m.HandleInput([]byte{27, '[', 'B'})
	if m.ActionIndex != 2 {
		t.Fatalf("down arrow moved action index to %d, want 2", m.ActionIndex)
	}
	m.HandleInput([]byte("k"))
	if m.ActionIndex != 1 {
		t.Fatalf("k moved action index to %d, want 1", m.ActionIndex)
	}
	m.HandleInput([]byte{27, '[', 'A'})
	if m.ActionIndex != 0 {
		t.Fatalf("up arrow moved action index to %d, want 0", m.ActionIndex)
	}
	m.HandleInput([]byte{27, '[', 'A'})
	if m.ActionIndex != 0 {
		t.Fatalf("up arrow at first action moved index to %d", m.ActionIndex)
	}

	m.HandleInput([]byte("p"))
	if m.ActionPaletteOpen || !m.PolicyStudioOpen {
		t.Fatalf("p should open policy studio and close palette: palette=%v studio=%v", m.ActionPaletteOpen, m.PolicyStudioOpen)
	}

	m = newInspectInputModel()
	m.ActionPaletteOpen = true
	if !m.HandleInput([]byte{3}) {
		t.Fatal("ctrl+c in action palette should request exit")
	}
	m.ActionPaletteOpen = true
	m.HandleInput([]byte("q"))
	if m.ActionPaletteOpen {
		t.Fatal("q should close the action palette")
	}
}

func TestInspectTUIHandleInput_PolicyStudioNavigationAndEditing(t *testing.T) {
	m := newInspectInputModel()
	m.PolicyStudioOpen = true
	m.PolicyRules = []PolicyRule{
		{ID: "POL-1", Expression: "status == planned"},
		{ID: "POL-2", Expression: "status == active"},
	}

	m.HandleInput([]byte("j"))
	if m.ActiveRuleIndex != 1 {
		t.Fatalf("j selected rule %d, want 1", m.ActiveRuleIndex)
	}
	m.HandleInput([]byte("j"))
	if m.ActiveRuleIndex != 1 {
		t.Fatalf("j past last rule selected %d", m.ActiveRuleIndex)
	}
	m.HandleInput([]byte{27, '[', 'A'})
	if m.ActiveRuleIndex != 0 {
		t.Fatalf("up arrow selected rule %d, want 0", m.ActiveRuleIndex)
	}
	m.HandleInput([]byte{27, '[', 'B'})
	if m.ActiveRuleIndex != 1 {
		t.Fatalf("down arrow selected rule %d, want 1", m.ActiveRuleIndex)
	}
	m.HandleInput([]byte("k"))
	if m.ActiveRuleIndex != 0 {
		t.Fatalf("k selected rule %d, want 0", m.ActiveRuleIndex)
	}

	m.HandleInput([]byte("c"))
	if !m.DSLEditMode || m.DSLInputBuffer != "status == planned" {
		t.Fatalf("c should edit active rule: edit=%v buffer=%q", m.DSLEditMode, m.DSLInputBuffer)
	}

	m.DSLInputBuffer = "sta"
	m.DSLSuggestions = []DSLTokenSuggestion{{Token: "status"}, {Token: "title"}}
	m.DSLSuggestionIndex = 0
	m.HandleInput([]byte{9})
	if m.DSLInputBuffer != "status " {
		t.Fatalf("tab completion produced %q, want %q", m.DSLInputBuffer, "status ")
	}

	m.DSLSuggestions = []DSLTokenSuggestion{{Token: "status"}, {Token: "title"}}
	m.DSLSuggestionIndex = 0
	m.HandleInput([]byte{27, '[', 'A'})
	if m.DSLSuggestionIndex != 1 {
		t.Fatalf("up arrow wrapped suggestion index to %d, want 1", m.DSLSuggestionIndex)
	}
	m.HandleInput([]byte{27, '[', 'B'})
	if m.DSLSuggestionIndex != 0 {
		t.Fatalf("down arrow wrapped suggestion index to %d, want 0", m.DSLSuggestionIndex)
	}

	m.DSLInputBuffer = "title"
	m.HandleInput([]byte{8})
	if m.DSLInputBuffer != "titl" {
		t.Fatalf("backspace produced %q, want titl", m.DSLInputBuffer)
	}
	m.HandleInput([]byte("e"))
	if m.DSLInputBuffer != "title" {
		t.Fatalf("typing produced %q, want title", m.DSLInputBuffer)
	}

	m.DSLInputBuffer = "  title != \"\"  "
	m.HandleInput([]byte{13})
	if m.DSLEditMode {
		t.Fatal("enter should leave DSL edit mode")
	}
	if m.PolicyRules[0].Expression != `title != ""` {
		t.Fatalf("applied expression = %q", m.PolicyRules[0].Expression)
	}

	m.ActiveRuleIndex = len(m.PolicyRules)
	m.DSLEditMode = true
	m.DSLInputBuffer = "kind == backlog_item"
	m.HandleInput([]byte{10})
	if len(m.PolicyRules) != 3 || m.PolicyRules[2].Expression != "kind == backlog_item" {
		t.Fatalf("enter beyond existing rules should append a custom rule, got %#v", m.PolicyRules)
	}
	if m.PolicyRules[2].ID != "POL-CUSTOM-003" {
		t.Fatalf("custom rule id = %q", m.PolicyRules[2].ID)
	}

	m.DSLEditMode = true
	m.DSLSuggestions = []DSLTokenSuggestion{{Token: "status"}}
	m.HandleInput([]byte{27})
	if m.DSLEditMode || m.DSLSuggestions != nil {
		t.Fatalf("escape should exit edit mode and clear suggestions: edit=%v suggestions=%v", m.DSLEditMode, m.DSLSuggestions)
	}

	m.DSLEditMode = true
	if !m.HandleInput([]byte{3}) {
		t.Fatal("ctrl+c during DSL editing should request exit")
	}

	m.DSLEditMode = false
	m.HandleInput([]byte("t"))
	if len(m.DryRunResults) == 0 {
		t.Fatal("t should re-evaluate policy rules and record dry-run results")
	}

	if !m.HandleInput([]byte{3}) {
		t.Fatal("ctrl+c in policy studio should request exit")
	}
	m.HandleInput([]byte("q"))
	if m.PolicyStudioOpen {
		t.Fatal("q should close policy studio")
	}
	if m.StatusMessage != "Closed Policy Studio" {
		t.Fatalf("status after closing = %q", m.StatusMessage)
	}
}

func TestInspectTUIHandleInput_DetailModal(t *testing.T) {
	m := newInspectInputModel()
	m.DetailModalOpen = true
	m.HandleInput([]byte("a"))
	if !m.ActionPaletteOpen || m.ActionIndex != 0 {
		t.Fatalf("a should open action palette: open=%v index=%d", m.ActionPaletteOpen, m.ActionIndex)
	}

	m.ActionPaletteOpen = false
	m.DetailModalOpen = true
	m.HandleInput([]byte("p"))
	if m.DetailModalOpen || !m.PolicyStudioOpen {
		t.Fatalf("p should switch from detail modal to policy studio: detail=%v studio=%v", m.DetailModalOpen, m.PolicyStudioOpen)
	}
	if len(m.PolicyRules) == 0 {
		t.Fatal("opening policy studio should load default rules")
	}

	m.PolicyStudioOpen = false
	m.DetailModalOpen = true
	m.HandleInput([]byte{27, '[', 'B'})
	if m.DetailModalOpen {
		t.Fatal("arrow key should dismiss the detail modal")
	}

	m.DetailModalOpen = true
	if !m.HandleInput([]byte{3}) {
		t.Fatal("ctrl+c in detail modal should request exit")
	}
	m.DetailModalOpen = true
	m.HandleInput([]byte{27})
	if m.DetailModalOpen {
		t.Fatal("escape should close the detail modal")
	}
	m.DetailModalOpen = true
	m.HandleInput([]byte("x"))
	if !m.DetailModalOpen {
		t.Fatal("unrecognized key should keep the detail modal open")
	}
}

func TestInspectTUIHandleInput_ListNavigation(t *testing.T) {
	m := newInspectInputModel()

	m.HandleInput([]byte("j"))
	if m.SelectedIndex != 1 {
		t.Fatalf("j selected %d, want 1", m.SelectedIndex)
	}
	m.HandleInput([]byte("j"))
	m.HandleInput([]byte("j"))
	if m.SelectedIndex != 2 {
		t.Fatalf("j should stop at last item, selected %d", m.SelectedIndex)
	}
	m.HandleInput([]byte("k"))
	if m.SelectedIndex != 1 {
		t.Fatalf("k selected %d, want 1", m.SelectedIndex)
	}
	m.HandleInput([]byte("n"))
	if m.SelectedIndex != 2 {
		t.Fatalf("n selected %d, want 2", m.SelectedIndex)
	}
	m.HandleInput([]byte("n"))
	if m.SelectedIndex != 0 {
		t.Fatalf("n should wrap to first item, selected %d", m.SelectedIndex)
	}
	m.HandleInput([]byte("N"))
	if m.SelectedIndex != 2 {
		t.Fatalf("N should wrap to last item, selected %d", m.SelectedIndex)
	}

	m.HandleInput([]byte("g"))
	if m.SelectedIndex != 0 {
		t.Fatalf("g selected %d, want 0", m.SelectedIndex)
	}
	m.HandleInput([]byte("g"))
	if m.SelectedIndex != 2 {
		t.Fatalf("g at top should jump to bottom, selected %d", m.SelectedIndex)
	}
	m.HandleInput([]byte("G"))
	if m.SelectedIndex != 0 {
		t.Fatalf("G at bottom should jump to top, selected %d", m.SelectedIndex)
	}
	m.HandleInput([]byte("G"))
	if m.SelectedIndex != 2 {
		t.Fatalf("G selected %d, want bottom", m.SelectedIndex)
	}

	m.HandleInput([]byte{27, '[', 'H'})
	if m.SelectedIndex != 0 {
		t.Fatalf("home selected %d, want 0", m.SelectedIndex)
	}
	m.HandleInput([]byte{27, '[', 'F'})
	if m.SelectedIndex != 2 {
		t.Fatalf("end selected %d, want 2", m.SelectedIndex)
	}
	m.HandleInput([]byte{27, '[', 'A'})
	if m.SelectedIndex != 1 {
		t.Fatalf("up arrow selected %d, want 1", m.SelectedIndex)
	}
	m.HandleInput([]byte{27, '[', 'B'})
	if m.SelectedIndex != 2 {
		t.Fatalf("down arrow selected %d, want 2", m.SelectedIndex)
	}
	m.HandleInput([]byte{27, '[', '5'})
	if m.SelectedIndex != 0 {
		t.Fatalf("page up selected %d, want 0", m.SelectedIndex)
	}
	m.HandleInput([]byte{27, '[', '6'})
	if m.SelectedIndex != 2 {
		t.Fatalf("page down should clamp to last item, selected %d", m.SelectedIndex)
	}

	m.HandleInput([]byte{13})
	if !m.DetailModalOpen {
		t.Fatal("enter should open the detail modal when an object is visible")
	}
	m.DetailModalOpen = false

	m.HandleInput([]byte("a"))
	if !m.ActionPaletteOpen {
		t.Fatal("a should open the action palette")
	}
	m.ActionPaletteOpen = false
	m.HandleInput([]byte("d"))
	if !m.ActionPaletteOpen || m.ActionIndex != 4 {
		t.Fatalf("d should open action palette at delete: open=%v index=%d", m.ActionPaletteOpen, m.ActionIndex)
	}
	m.ActionPaletteOpen = false

	m.SearchQuery = "prior"
	m.HandleInput([]byte("/"))
	if !m.IsSearching || m.SearchBuffer != "prior" {
		t.Fatalf("/ should start search from current query: searching=%v buffer=%q", m.IsSearching, m.SearchBuffer)
	}
	m.IsSearching = false

	m.HandleInput([]byte("p"))
	if !m.PolicyStudioOpen {
		t.Fatal("p should open policy studio")
	}
	m.HandleInput([]byte("q"))
	if m.PolicyStudioOpen {
		t.Fatal("q should close policy studio")
	}

	before := m.EditorProfile
	m.HandleInput([]byte("z"))
	if m.EditorProfile == before {
		t.Fatalf("z should cycle editor profile from %q", before)
	}

	m.HandleInput([]byte("r"))
	if m.StatusMessage != "Refreshed object list" {
		t.Fatalf("refresh status = %q", m.StatusMessage)
	}
}
