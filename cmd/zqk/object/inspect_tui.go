package object

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/tui"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ANSI terminal escape control constants.
const (
	ansiAltBufferEnter = "\033[?1049h"
	ansiAltBufferExit  = "\033[?1049l"
	ansiClearScreen    = "\033[2J"
	ansiHomeCursor     = "\033[H"
	ansiHideCursor     = "\033[?25l"
	ansiShowCursor     = "\033[?25h"
	ansiClearToEOL     = "\033[K"
	ansiClearToBottom  = "\033[J"
	crlf               = "\r\n"
)

// Filter pill options.
var filterPillOptions = []string{"all", "active", "draft", "blocked", "complete", "mine"}

// Sort key options.
var sortKeyOptions = []string{"updated_at", "created_at", "id", "priority", "status"}

// InspectTUIModel manages interactive full-screen TUI state for Object Inspector.
type InspectTUIModel struct {
	Storage            storage.ObjectStorageProvider
	SecCtx             *pkgctx.SecurityContext
	StorageCtx         *storage.StorageContext
	Ctx                context.Context
	ActiveKind         string
	AvailableKinds     []string
	KindIndex          int
	AllObjects         []map[string]any
	VisibleProjections []SemanticAgentProjection
	RawVisibleObjects  []map[string]any
	SelectedIndex      int
	ScrollOffset       int
	Width              int
	Height             int
	Fields             []string
	SortBy             string
	SortAsc            bool
	SortIndex          int
	FilterPill         string
	FilterIndex        int
	SearchQuery        string
	IsSearching        bool
	SearchBuffer       string
	DetailModalOpen    bool
	PolicyStudioOpen   bool
	PolicyRules        []PolicyRule
	ActiveRuleIndex    int
	DSLEditMode        bool
	DSLInputBuffer     string
	DSLSuggestions     []DSLTokenSuggestion
	DSLSuggestionIndex int
	DryRunResults      []RuleEvaluationResult
	ActionPaletteOpen  bool
	ActionIndex        int
	EditorProfile      string // "newb", "pro", "jedi"
	StatusMessage      string
	StatusExpiresAt    time.Time
}

// NewInspectTUIModel constructs a new interactive Object Inspector model.
func NewInspectTUIModel(ctx context.Context, initialKind string, fields, filters []string, sortBy string, sortAsc bool, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, storageCtx *wave2StorageContext) *InspectTUIModel {
	profile := "newb"
	if envProfile := zqkenv.EditorProfile().Get(); envProfile != "" {
		switch strings.ToLower(envProfile) {
		case "pro":
			profile = "pro"
		case "jedi":
			profile = "jedi"
		}
	}

	m := &InspectTUIModel{
		Ctx:           ctx,
		Storage:       sp,
		SecCtx:        secCtx,
		StorageCtx:    storageCtx,
		Fields:        fields,
		SortBy:        sortBy,
		SortAsc:       sortAsc,
		FilterPill:    "all",
		EditorProfile: profile,
		Width:         100,
		Height:        30,
	}

	if m.SortBy == "" {
		m.SortBy = "updated_at"
	}
	for i, sk := range sortKeyOptions {
		if sk == m.SortBy {
			m.SortIndex = i
			break
		}
	}

	m.DiscoverAvailableKinds(initialKind)
	m.RefreshObjects()
	return m
}

// CycleEditorProfile toggles between newb, pro, and jedi editor profiles.
func (m *InspectTUIModel) CycleEditorProfile() {
	switch m.EditorProfile {
	case "newb", "":
		m.EditorProfile = "pro"
		m.SetStatus("Profile: PRO (compact header & property card)", 2*time.Second)
	case "pro":
		m.EditorProfile = "jedi"
		m.SetStatus("Profile: JEDI (zen mode — maximum table view)", 2*time.Second)
	case "jedi":
		m.EditorProfile = "newb"
		m.SetStatus("Profile: NEWB (full help & property card)", 2*time.Second)
	default:
		m.EditorProfile = "newb"
	}
}

// SetEditorProfile safely sets the profile to a valid preset.
func (m *InspectTUIModel) SetEditorProfile(profile string) {
	switch strings.ToLower(profile) {
	case "pro":
		m.EditorProfile = "pro"
	case "jedi":
		m.EditorProfile = "jedi"
	default:
		m.EditorProfile = "newb"
	}
}

// DiscoverAvailableKinds populates available kinds from FieldRegistry and known schemas.
func (m *InspectTUIModel) DiscoverAvailableKinds(initialKind string) {
	kindSet := make(map[string]bool)
	commonKinds := []string{
		objects.KindBacklogItem,
		objects.KindRequirement,
		objects.KindCriteria,
		objects.KindTestCase,
		objects.KindMilestone,
		objects.KindPriorityPlan,
		objects.KindStrategicPlan,
		objects.KindPolicy,
		objects.KindWorkstream,
		objects.KindAgentTask,
	}
	for _, k := range commonKinds {
		kindSet[k] = true
	}

	reg := objects.GetGlobalFieldRegistry()
	if reg != nil {
		if allKinds, err := reg.GetAllKinds(); err == nil {
			for _, k := range allKinds {
				if !strings.HasPrefix(k, "_") {
					kindSet[k] = true
				}
			}
		}
	}

	m.AvailableKinds = strutil.SortedStringKeys(kindSet)

	m.ActiveKind = objects.KindBacklogItem
	if initialKind != "" {
		for i, k := range m.AvailableKinds {
			if strings.EqualFold(k, initialKind) {
				m.ActiveKind = k
				m.KindIndex = i
				return
			}
		}
		// If initialKind was specified but not in list, prepend it
		m.AvailableKinds = append([]string{initialKind}, m.AvailableKinds...)
		m.ActiveKind = initialKind
		m.KindIndex = 0
		return
	}

	for i, k := range m.AvailableKinds {
		if k == m.ActiveKind {
			m.KindIndex = i
			break
		}
	}
}

// RefreshObjects reloads objects of the active kind from storage and applies filtering/sorting.
func (m *InspectTUIModel) RefreshObjects() {
	if m.Storage == nil {
		return
	}

	res, err := m.Storage.List(m.Ctx, m.SecCtx, m.StorageCtx, storage.ListFilter{
		Kind: m.ActiveKind,
	})
	if err != nil || res == nil {
		m.AllObjects = nil
		m.VisibleProjections = nil
		m.RawVisibleObjects = nil
		m.SelectedIndex = 0
		return
	}

	m.AllObjects = res.Objects

	// 1. Filter
	filtered := make([]map[string]any, 0, len(m.AllObjects))
	for _, obj := range m.AllObjects {
		if m.matchesCurrentFilter(obj) && m.matchesSearch(obj) {
			filtered = append(filtered, obj)
		}
	}

	// 2. Sort
	sort.Slice(filtered, func(i, j int) bool {
		vi := fmt.Sprintf("%v", filtered[i][m.SortBy])
		vj := fmt.Sprintf("%v", filtered[j][m.SortBy])
		if m.SortAsc {
			return vi < vj
		}
		return vi > vj
	})

	m.RawVisibleObjects = filtered
	m.VisibleProjections = make([]SemanticAgentProjection, 0, len(filtered))
	for _, obj := range filtered {
		m.VisibleProjections = append(m.VisibleProjections, buildSemanticProjection(m.Ctx, m.Storage, m.SecCtx, obj, m.ActiveKind, m.Fields))
	}

	if m.SelectedIndex >= len(m.VisibleProjections) {
		m.SelectedIndex = len(m.VisibleProjections) - 1
	}
	if m.SelectedIndex < 0 {
		m.SelectedIndex = 0
	}
}

func (m *InspectTUIModel) matchesCurrentFilter(obj map[string]any) bool {
	status := strings.ToLower(fmt.Sprintf("%v", obj[objects.FieldKeyStatus]))
	claimed := fmt.Sprintf("%v", obj["claimed_by"])

	switch m.FilterPill {
	case "active":
		return status == "active" || status == "in_progress" || status == "testing" || status == "exploring" || status == "planned"
	case "draft":
		return status == "draft" || status == "conceptual" || status == "originated"
	case "blocked":
		return status == "blocked" || status == "error"
	case "complete":
		return status == "complete" || status == "validated" || status == "satisfied" || status == "archived"
	case "mine":
		return claimed != "" && claimed != "<nil>" && claimed != "-"
	default: // "all"
		return true
	}
}

func (m *InspectTUIModel) matchesSearch(obj map[string]any) bool {
	if m.SearchQuery == "" {
		return true
	}
	q := strings.ToLower(m.SearchQuery)
	id := strings.ToLower(fmt.Sprintf("%v", obj[objects.FieldKeyID]))
	title := strings.ToLower(fmt.Sprintf("%v", obj[objects.FieldKeyTitle]))
	return strings.Contains(id, q) || strings.Contains(title, q)
}

// CycleKind moves active kind index forward or backward.
func (m *InspectTUIModel) CycleKind(forward bool) {
	if len(m.AvailableKinds) == 0 {
		return
	}
	if forward {
		m.KindIndex = (m.KindIndex + 1) % len(m.AvailableKinds)
	} else {
		m.KindIndex = (m.KindIndex - 1 + len(m.AvailableKinds)) % len(m.AvailableKinds)
	}
	m.ActiveKind = m.AvailableKinds[m.KindIndex]
	m.SelectedIndex = 0
	m.ScrollOffset = 0
	m.DetailModalOpen = false
	m.RefreshObjects()
}

// CycleFilter advances the filter pill to the next option.
func (m *InspectTUIModel) CycleFilter() {
	m.FilterIndex = (m.FilterIndex + 1) % len(filterPillOptions)
	m.FilterPill = filterPillOptions[m.FilterIndex]
	m.SelectedIndex = 0
	m.ScrollOffset = 0
	m.RefreshObjects()
}

// CycleSort advances the sort key to the next option.
func (m *InspectTUIModel) CycleSort() {
	m.SortIndex = (m.SortIndex + 1) % len(sortKeyOptions)
	m.SortBy = sortKeyOptions[m.SortIndex]
	m.RefreshObjects()
}

// SetStatus displays a temporary notification message in the TUI header/footer.
func (m *InspectTUIModel) SetStatus(msg string, dur time.Duration) {
	m.StatusMessage = msg
	m.StatusExpiresAt = time.Now().Add(dur)
}

// ActionPaletteItem represents an executable action within the Role-Gated Action Palette.
type ActionPaletteItem struct {
	Key         rune
	Label       string
	Description string
	Gated       bool
	GateReason  string
}

func (m *InspectTUIModel) prepareActionItems() []ActionPaletteItem {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return nil
	}
	p := m.VisibleProjections[m.SelectedIndex]

	canDel, delReason := canDelete(m.SecCtx, p.Kind)
	canEd, edReason := canEdit(m.SecCtx, p.Kind)

	claimLabel := "Claim Work"
	claimDesc := "Assign current operator to object"
	if p.ClaimedBy != "" {
		claimLabel = "Unclaim Work"
		claimDesc = "Release assignment back to pool"
	}

	nextState := getNextLifecycleState(p.Kind, p.Status)

	return []ActionPaletteItem{
		{
			Key:         'c',
			Label:       claimLabel,
			Description: claimDesc,
			Gated:       false,
		},
		{
			Key:         't',
			Label:       "Transition Status",
			Description: fmt.Sprintf("Progress lifecycle state to: %s", nextState),
			Gated:       false,
		},
		{
			Key:         'e',
			Label:       "Edit in $EDITOR",
			Description: "Edit YAML properties with schema validation",
			Gated:       !canEd,
			GateReason:  edReason,
		},
		{
			Key:         'p',
			Label:       "Open Policy Studio",
			Description: "Inspect and test DSL validation rules",
			Gated:       false,
		},
		{
			Key:         'd',
			Label:       "Delete Object",
			Description: "Delete object permanently from CAS store",
			Gated:       !canDel,
			GateReason:  delReason,
		},
	}
}

func (m *InspectTUIModel) executeCurrentAction() {
	items := m.prepareActionItems()
	if m.ActionIndex < 0 || m.ActionIndex >= len(items) {
		return
	}
	item := items[m.ActionIndex]
	if item.Gated {
		m.SetStatus(fmt.Sprintf("Action '%s' is locked: %s", item.Label, item.GateReason), 3*time.Second)
		return
	}
	switch item.Key {
	case 'c':
		m.executeClaimToggle()
	case 't':
		m.executeStatusTransition()
	case 'e':
		m.executeEditObject()
	case 'p':
		m.ActionPaletteOpen = false
		m.PolicyStudioOpen = true
	case 'd':
		m.executeDeleteObject()
	}
}

func (m *InspectTUIModel) executeClaimToggle() {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return
	}
	p := m.VisibleProjections[m.SelectedIndex]
	actor := "ACC-OPERATOR"
	if m.SecCtx != nil && m.SecCtx.AccountID != "" {
		actor = m.SecCtx.AccountID
	}

	var updates map[string]any
	var statusMsg string
	if p.ClaimedBy != "" {
		updates = map[string]any{"claimed_by": ""}
		statusMsg = "Work unclaimed: " + p.ID
	} else {
		updates = map[string]any{"claimed_by": actor}
		statusMsg = fmt.Sprintf("Work claimed by %s for %s", actor, p.ID)
	}

	if err := m.Storage.Update(m.Ctx, m.SecCtx, p.ID, updates); err != nil {
		m.SetStatus("Claim update failed: "+err.Error(), 3*time.Second)
		return
	}

	m.SetStatus(statusMsg, 3*time.Second)
	m.ActionPaletteOpen = false
	m.RefreshObjects()
}

func (m *InspectTUIModel) executeStatusTransition() {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return
	}
	p := m.VisibleProjections[m.SelectedIndex]
	nextStatus := getNextLifecycleState(p.Kind, p.Status)

	updates := map[string]any{"status": nextStatus}
	if err := m.Storage.Update(m.Ctx, m.SecCtx, p.ID, updates); err != nil {
		m.SetStatus("Transition failed: "+err.Error(), 3*time.Second)
		return
	}

	m.SetStatus(fmt.Sprintf("Status transitioned: %s ➔ %s for %s", p.Status, nextStatus, p.ID), 3*time.Second)
	m.ActionPaletteOpen = false
	m.RefreshObjects()
}

func (m *InspectTUIModel) executeEditObject() {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return
	}
	p := m.VisibleProjections[m.SelectedIndex]
	allowed, reason := canEdit(m.SecCtx, p.Kind)
	if !allowed {
		m.SetStatus("Permission denied for edit: "+reason, 3*time.Second)
		m.ActionPaletteOpen = false
		return
	}

	rawObj, err := m.Storage.Read(m.Ctx, m.SecCtx, p.ID)
	if err != nil || rawObj == nil {
		m.SetStatus("Failed to read object for edit: "+p.ID, 3*time.Second)
		return
	}

	data, err := yaml.Marshal(rawObj)
	if err != nil {
		m.SetStatus("Failed to serialize object: "+err.Error(), 3*time.Second)
		return
	}

	tmpFile, err := os.CreateTemp("", fmt.Sprintf("zqk-edit-%s-*.yaml", p.ID))
	if err != nil {
		m.SetStatus("Failed to create temp file: "+err.Error(), 3*time.Second)
		return
	}
	tmpPath := tmpFile.Name()
	defer fileutil.Remove(tmpPath)

	if _, err := tmpFile.Write(data); err != nil {
		wave2LogBestEffortErr(tmpFile.Close())
		m.SetStatus("Failed to write temp file: "+err.Error(), 3*time.Second)
		return
	}
	wave2LogBestEffortErr(tmpFile.Close())

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	if term.IsTerminal(int(os.Stdin.Fd())) { //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
		cmd := exec.Command(editor, tmpPath) //nolint:gosec // G702: exec.Command runs the user-selected program directly without a shell
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		wave2LogBestEffortErr(cmd.Run())
	}

	editedBytes, err := fileutil.ReadFile(tmpPath)
	if err != nil {
		m.SetStatus("Failed to read edited file", 3*time.Second)
		return
	}

	var updatedObj map[string]any
	if err := yaml.Unmarshal(editedBytes, &updatedObj); err != nil {
		m.SetStatus("Invalid YAML: "+err.Error(), 3*time.Second)
		return
	}

	if err := m.Storage.Update(m.Ctx, m.SecCtx, p.ID, updatedObj); err != nil {
		m.SetStatus("Update failed: "+err.Error(), 3*time.Second)
		return
	}

	m.SetStatus("Successfully updated: "+p.ID, 3*time.Second)
	m.ActionPaletteOpen = false
	m.RefreshObjects()
}

func (m *InspectTUIModel) executeDeleteObject() {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return
	}
	p := m.VisibleProjections[m.SelectedIndex]
	allowed, reason := canDelete(m.SecCtx, p.Kind)
	if !allowed {
		m.SetStatus("Permission denied for delete: "+reason, 3*time.Second)
		m.ActionPaletteOpen = false
		return
	}

	if err := m.Storage.Delete(m.Ctx, m.SecCtx, p.ID, false); err != nil {
		m.SetStatus("Failed to delete "+p.ID+": "+err.Error(), 3*time.Second)
		return
	}

	m.SetStatus("Object deleted from CAS: "+p.ID, 3*time.Second)
	m.ActionPaletteOpen = false
	m.DetailModalOpen = false
	m.RefreshObjects()
}

func canDelete(secCtx *pkgctx.SecurityContext, kind string) (bool, string) {
	if secCtx == nil {
		return false, "unauthenticated"
	}
	for _, r := range secCtx.Roles {
		if r == "admin" || r == "test" || r == "system" {
			return true, ""
		}
	}
	for _, p := range secCtx.Permissions {
		if p == "delete:*" || p == "delete:"+kind || p == "access:*" || p == "write:*" {
			return true, ""
		}
	}
	return false, "requires role:admin or permission:delete:object"
}

func canEdit(secCtx *pkgctx.SecurityContext, kind string) (bool, string) {
	if secCtx == nil {
		return false, "unauthenticated"
	}
	for _, r := range secCtx.Roles {
		if r == "admin" || r == "test" || r == "system" || r == "developer" || r == "operator" {
			return true, ""
		}
	}
	for _, p := range secCtx.Permissions {
		if p == "write:*" || p == "write:"+kind || p == "access:*" {
			return true, ""
		}
	}
	if secCtx.AccountID != "" {
		return true, ""
	}
	return false, "requires authenticated operator"
}

func getNextLifecycleState(kind, currentStatus string) string {
	switch kind {
	case objects.KindBacklogItem:
		switch currentStatus {
		case "originated", "planned":
			return "in_progress"
		case "in_progress":
			return "review"
		case "review":
			return "complete"
		case "complete":
			return "originated"
		default:
			return "in_progress"
		}
	case objects.KindPriorityPlan:
		switch currentStatus {
		case "planned":
			return "in_progress"
		case "in_progress":
			return "complete"
		default:
			return "in_progress"
		}
	default:
		switch currentStatus {
		case "draft", "originated":
			return "in_progress"
		case "in_progress":
			return "complete"
		case "complete":
			return "draft"
		default:
			return "in_progress"
		}
	}
}

func (m *InspectTUIModel) RefreshPolicyStudioDryRun() {
	if len(m.PolicyRules) == 0 {
		m.PolicyRules = DefaultPolicyRulesForKind(m.ActiveKind)
	}

	var results []RuleEvaluationResult
	evalObjects := m.AllObjects
	if len(evalObjects) == 0 && m.Storage != nil {
		if qRes, err := m.Storage.List(m.Ctx, m.SecCtx, m.StorageCtx, storage.ListFilter{Kind: m.ActiveKind}); err == nil && qRes != nil {
			evalObjects = qRes.Objects
		}
	}

	for _, rule := range m.PolicyRules {
		res := RuleEvaluationResult{
			RuleID:         rule.ID,
			Name:           rule.Name,
			Expression:     rule.Expression,
			TotalEvaluated: len(evalObjects),
			Passed:         true,
		}

		for _, obj := range evalObjects {
			id, _ := obj[objects.FieldKeyID].(string)
			matches, err := EvaluateDSLExpression(rule.Expression, obj)
			if err != nil || !matches {
				res.ViolationsCount++
				res.Passed = false
				if len(res.OffendingIDs) < 5 {
					res.OffendingIDs = append(res.OffendingIDs, id)
				}
			}
		}

		if res.Passed {
			res.Summary = fmt.Sprintf("All %d %s objects satisfy rule", len(evalObjects), m.ActiveKind)
		} else {
			res.Summary = fmt.Sprintf("%d of %d objects violate rule (offenders: %s)", res.ViolationsCount, len(evalObjects), strings.Join(res.OffendingIDs, ", "))
		}

		results = append(results, res)
	}
	m.DryRunResults = results
}

// HandleInput processes keystrokes from the terminal.
func (m *InspectTUIModel) HandleInput(key []byte) bool {
	if len(key) == 0 {
		return false
	}
	if m.IsSearching {
		return m.handleSearchInput(key)
	}
	if m.ActionPaletteOpen {
		return m.handleActionPaletteInput(key)
	}
	if m.PolicyStudioOpen {
		return m.handlePolicyStudioInput(key)
	}
	if m.DetailModalOpen {
		return m.handleDetailModalInput(key)
	}
	if key[0] == 'q' || key[0] == 'Q' || key[0] == 3 || (len(key) == 1 && key[0] == 27) {
		return true
	}
	if len(key) == 1 {
		m.handleMainSingleByteInput(key[0])
		return false
	}
	if len(key) >= 3 && key[0] == 27 && key[1] == '[' {
		m.handleMainEscapeSequence(key[2])
	}
	return false
}

func (m *InspectTUIModel) handleSearchInput(key []byte) bool {
	if len(key) != 1 {
		return false
	}
	switch key[0] {
	case 13, 10: // Enter: confirm search
		m.SearchQuery = m.SearchBuffer
		m.IsSearching = false
		m.RefreshObjects()
	case 27: // Esc: cancel search
		m.IsSearching = false
		m.SearchBuffer = ""
	case 127, 8: // Backspace: delete character
		if len(m.SearchBuffer) > 0 {
			m.SearchBuffer = m.SearchBuffer[:len(m.SearchBuffer)-1]
			m.SearchQuery = m.SearchBuffer
			m.RefreshObjects()
		}
	default:
		if key[0] >= 32 && key[0] <= 126 {
			m.SearchBuffer += string(key[0])
			m.SearchQuery = m.SearchBuffer
			m.RefreshObjects()
		}
	}
	return false
}

func (m *InspectTUIModel) handleActionPaletteInput(key []byte) bool {
	if len(key) == 1 {
		switch key[0] {
		case 27, 'q', 'Q': // Esc / q closes action palette
			m.ActionPaletteOpen = false
			return false
		case 'j': // Next action
			items := m.prepareActionItems()
			if m.ActionIndex < len(items)-1 {
				m.ActionIndex++
			}
			return false
		case 'k': // Prev action
			if m.ActionIndex > 0 {
				m.ActionIndex--
			}
			return false
		case 13, 10: // Enter: execute selected action
			m.executeCurrentAction()
			return false
		case 'c', 'C': // Direct hotkey Claim/Unclaim
			m.executeClaimToggle()
			return false
		case 't', 'T': // Direct hotkey Transition Status
			m.executeStatusTransition()
			return false
		case 'e', 'E': // Direct hotkey Edit in $EDITOR
			m.executeEditObject()
			return false
		case 'p', 'P': // Direct hotkey Policy Studio
			m.ActionPaletteOpen = false
			m.PolicyStudioOpen = true
			return false
		case 'd', 'D': // Direct hotkey Delete
			m.executeDeleteObject()
			return false
		}
	} else if len(key) >= 3 && key[0] == 27 && key[1] == '[' {
		switch key[2] {
		case 'A': // Up
			if m.ActionIndex > 0 {
				m.ActionIndex--
			}
			return false
		case 'B': // Down
			items := m.prepareActionItems()
			if m.ActionIndex < len(items)-1 {
				m.ActionIndex++
			}
			return false
		}
	}
	return key[0] == 3 // Ctrl+C
}

func (m *InspectTUIModel) openPolicyStudioModal(closePalette bool) {
	m.DetailModalOpen = false
	if closePalette {
		m.ActionPaletteOpen = false
	}
	m.PolicyStudioOpen = true
	m.PolicyRules = DefaultPolicyRulesForKind(m.ActiveKind)
	m.ActiveRuleIndex = 0
	m.DSLEditMode = false
	m.DSLInputBuffer = ""
	m.DSLSuggestions = nil
	m.RefreshPolicyStudioDryRun()
}

func (m *InspectTUIModel) handlePolicyStudioInput(key []byte) bool {
	if m.DSLEditMode {
		return m.handleDSLEditInput(key)
	}
	if len(key) == 1 {
		switch key[0] {
		case 27, 'q', 'Q':
			m.PolicyStudioOpen = false
			m.SetStatus("Closed Policy Studio", 2*time.Second)
			return false
		case 'j':
			if m.ActiveRuleIndex < len(m.PolicyRules)-1 {
				m.ActiveRuleIndex++
			}
			return false
		case 'k':
			if m.ActiveRuleIndex > 0 {
				m.ActiveRuleIndex--
			}
			return false
		case 'c', 'C':
			m.DSLEditMode = true
			if m.ActiveRuleIndex < len(m.PolicyRules) {
				m.DSLInputBuffer = m.PolicyRules[m.ActiveRuleIndex].Expression
			} else {
				m.DSLInputBuffer = ""
			}
			m.DSLSuggestions = SuggestDSLTokens(m.ActiveKind, m.DSLInputBuffer)
			m.DSLSuggestionIndex = 0
			m.SetStatus("DSL Edit Mode: type condition, [Tab] autocomplete, [Enter] apply", 3*time.Second)
			return false
		case 't', 'T':
			m.RefreshPolicyStudioDryRun()
			m.SetStatus(fmt.Sprintf("Re-evaluated %d policy rules against objects", len(m.PolicyRules)), 3*time.Second)
			return false
		}
	} else if len(key) >= 3 && key[0] == 27 && key[1] == '[' {
		switch key[2] {
		case 'A': // Up
			if m.ActiveRuleIndex > 0 {
				m.ActiveRuleIndex--
			}
			return false
		case 'B': // Down
			if m.ActiveRuleIndex < len(m.PolicyRules)-1 {
				m.ActiveRuleIndex++
			}
			return false
		}
	}
	return key[0] == 3
}

func (m *InspectTUIModel) handleDSLEditInput(key []byte) bool {
	if len(key) == 1 {
		switch key[0] {
		case 27: // Esc: cancel edit mode
			m.DSLEditMode = false
			m.DSLSuggestions = nil
			m.SetStatus("Exited DSL edit mode", 2*time.Second)
			return false
		case 13, 10: // Enter: commit condition
			m.commitDSLEditBuffer()
			return false
		case 9: // Tab: insert suggestion
			m.applyDSLSuggestion()
			return false
		case 127, 8: // Backspace
			if len(m.DSLInputBuffer) > 0 {
				m.DSLInputBuffer = m.DSLInputBuffer[:len(m.DSLInputBuffer)-1]
				m.DSLSuggestions = SuggestDSLTokens(m.ActiveKind, m.DSLInputBuffer)
				m.DSLSuggestionIndex = 0
			}
			return false
		default:
			if key[0] >= 32 && key[0] <= 126 {
				m.DSLInputBuffer += string(key[0])
				m.DSLSuggestions = SuggestDSLTokens(m.ActiveKind, m.DSLInputBuffer)
				m.DSLSuggestionIndex = 0
				return false
			}
		}
	} else if len(key) >= 3 && key[0] == 27 && key[1] == '[' {
		m.moveDSLSuggestionCursor(key[2])
		return false
	}
	return key[0] == 3
}

func (m *InspectTUIModel) commitDSLEditBuffer() {
	trimmed := strings.TrimSpace(m.DSLInputBuffer)
	if trimmed != "" {
		if m.ActiveRuleIndex < len(m.PolicyRules) {
			m.PolicyRules[m.ActiveRuleIndex].Expression = trimmed
		} else {
			m.PolicyRules = append(m.PolicyRules, PolicyRule{
				ID:          fmt.Sprintf("POL-CUSTOM-%03d", len(m.PolicyRules)+1),
				Name:        "Custom Policy Rule",
				Description: "User-defined DSL verification condition",
				TargetKind:  m.ActiveKind,
				Expression:  trimmed,
				Severity:    "warning",
			})
		}
		m.RefreshPolicyStudioDryRun()
		m.SetStatus("Applied DSL condition to policy rule", 3*time.Second)
	}
	m.DSLEditMode = false
	m.DSLSuggestions = nil
}

func (m *InspectTUIModel) applyDSLSuggestion() {
	if len(m.DSLSuggestions) == 0 {
		return
	}
	if m.DSLSuggestionIndex >= len(m.DSLSuggestions) {
		m.DSLSuggestionIndex = 0
	}
	token := m.DSLSuggestions[m.DSLSuggestionIndex].Token
	parts := strings.Fields(m.DSLInputBuffer)
	if len(parts) > 0 && !strings.HasSuffix(m.DSLInputBuffer, " ") {
		parts[len(parts)-1] = token
		m.DSLInputBuffer = strings.Join(parts, " ") + " "
	} else {
		m.DSLInputBuffer = strings.TrimSpace(m.DSLInputBuffer+" "+token) + " "
	}
	m.DSLSuggestions = SuggestDSLTokens(m.ActiveKind, m.DSLInputBuffer)
	m.DSLSuggestionIndex = 0
}

func (m *InspectTUIModel) moveDSLSuggestionCursor(dir byte) {
	if len(m.DSLSuggestions) == 0 {
		return
	}
	switch dir {
	case 'A': // Up suggestion
		if m.DSLSuggestionIndex > 0 {
			m.DSLSuggestionIndex--
		} else {
			m.DSLSuggestionIndex = len(m.DSLSuggestions) - 1
		}
	case 'B': // Down suggestion
		if m.DSLSuggestionIndex < len(m.DSLSuggestions)-1 {
			m.DSLSuggestionIndex++
		} else {
			m.DSLSuggestionIndex = 0
		}
	}
}

func (m *InspectTUIModel) handleDetailModalInput(key []byte) bool {
	if len(key) == 1 {
		switch key[0] {
		case 27, 'q', 'Q':
			m.DetailModalOpen = false
			return false
		case 'a', 'A':
			m.ActionPaletteOpen = true
			m.ActionIndex = 0
			return false
		case 't', 'T':
			m.executeStatusTransition()
			return false
		case 'e', 'E':
			m.executeEditObject()
			return false
		case 'p', 'P':
			m.openPolicyStudioModal(false)
			return false
		}
	}
	if len(key) >= 3 && key[0] == 27 && key[1] == '[' {
		m.DetailModalOpen = false
		return false
	}
	return key[0] == 3 // Ctrl+C
}

func (m *InspectTUIModel) handleMainSingleByteInput(ch byte) {
	switch ch {
	case 9: // Tab: next kind
		m.CycleKind(true)
	case 13, 10: // Enter: open drill-down modal
		if len(m.VisibleProjections) > 0 {
			m.DetailModalOpen = true
		}
	case 'a', 'A': // Open role-gated Action Palette
		if len(m.VisibleProjections) > 0 {
			m.ActionPaletteOpen = true
			m.ActionIndex = 0
		}
	case 'c', 'C': // Direct claim toggle
		if len(m.VisibleProjections) > 0 {
			m.executeClaimToggle()
		}
	case 't', 'T': // Direct status transition
		if len(m.VisibleProjections) > 0 {
			m.executeStatusTransition()
		}
	case 'e', 'E': // Direct edit
		if len(m.VisibleProjections) > 0 {
			m.executeEditObject()
		}
	case 'd', 'D': // Direct delete prompt via Action Palette
		if len(m.VisibleProjections) > 0 {
			m.ActionPaletteOpen = true
			m.ActionIndex = 4 // Index of Delete Object
		}
	case '/': // Open search
		m.IsSearching = true
		m.SearchBuffer = m.SearchQuery
	case 'f', 'F': // Cycle filter pill
		m.CycleFilter()
	case 's', 'S': // Cycle sort key
		m.CycleSort()
	case 'p', 'P': // Toggle Policy Studio
		if !m.PolicyStudioOpen {
			m.openPolicyStudioModal(true)
			m.SetStatus(fmt.Sprintf("Opened Policy Studio for %s", m.ActiveKind), 3*time.Second)
		} else {
			m.PolicyStudioOpen = false
			m.DSLEditMode = false
			m.SetStatus("Closed Policy Studio", 2*time.Second)
		}
	case 'z', 'Z', '?': // Cycle editor profile: newb -> pro -> jedi
		m.CycleEditorProfile()
	case 'r', 'R': // Force refresh
		m.RefreshObjects()
		m.SetStatus("Refreshed object list", 2*time.Second)
	case 'g', 'G', 'n', 'N', 'j', 'J', 'k', 'K':
		m.handleMainNavigationKey(ch)
	}
}

func (m *InspectTUIModel) handleMainNavigationKey(ch byte) {
	switch ch {
	case 'g': // Little gee: jump to top (or toggle to bottom if already at top: g->G)
		if len(m.VisibleProjections) > 0 {
			if m.SelectedIndex == 0 && len(m.VisibleProjections) > 1 {
				m.SelectedIndex = len(m.VisibleProjections) - 1
			} else {
				m.SelectedIndex = 0
			}
		}
	case 'G': // Big gee: jump to bottom (or toggle to top if already at bottom: G->g)
		if len(m.VisibleProjections) > 0 {
			if m.SelectedIndex == len(m.VisibleProjections)-1 && len(m.VisibleProjections) > 1 {
				m.SelectedIndex = 0
			} else {
				m.SelectedIndex = len(m.VisibleProjections) - 1
			}
		}
	case 'n': // Next item / match
		if len(m.VisibleProjections) > 0 {
			m.SelectedIndex = (m.SelectedIndex + 1) % len(m.VisibleProjections)
		}
	case 'N': // Previous item / match
		if len(m.VisibleProjections) > 0 {
			m.SelectedIndex = (m.SelectedIndex - 1 + len(m.VisibleProjections)) % len(m.VisibleProjections)
		}
	case 'j', 'J': // Cursor down
		if m.SelectedIndex < len(m.VisibleProjections)-1 {
			m.SelectedIndex++
		}
	case 'k', 'K': // Cursor up
		if m.SelectedIndex > 0 {
			m.SelectedIndex--
		}
	}
}

func (m *InspectTUIModel) handleMainEscapeSequence(code byte) {
	switch code {
	case 'H': // Home
		m.SelectedIndex = 0
	case 'F': // End
		if len(m.VisibleProjections) > 0 {
			m.SelectedIndex = len(m.VisibleProjections) - 1
		}
	case 'A': // Arrow Up
		if m.SelectedIndex > 0 {
			m.SelectedIndex--
		}
	case 'B': // Arrow Down
		if m.SelectedIndex < len(m.VisibleProjections)-1 {
			m.SelectedIndex++
		}
	case '5': // Page Up
		m.SelectedIndex -= 10
		if m.SelectedIndex < 0 {
			m.SelectedIndex = 0
		}
	case '6': // Page Down
		m.SelectedIndex += 10
		if m.SelectedIndex >= len(m.VisibleProjections) {
			m.SelectedIndex = len(m.VisibleProjections) - 1
		}
		if m.SelectedIndex < 0 {
			m.SelectedIndex = 0
		}
	case 'Z': // Shift+Tab: previous kind
		m.CycleKind(false)
	}
}

// RunInspectTUI launches the full-screen interactive Object Inspector TUI session.
func RunInspectTUI(cmd *cobra.Command, initialKind string, fields, filters []string, sortBy string, sortAsc bool, sp storage.ObjectStorageProvider, ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *wave2StorageContext) error {
	reconnect := cli.DisconnectTimeoutMonitor(func() {
		cli.TouchMeaningfulActivity()
	})
	defer reconnect()

	stdinFd := int(os.Stdin.Fd())   //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
	stdoutFd := int(os.Stdout.Fd()) //nolint:gosec // G115: file descriptors fit in int on supported platforms

	m := NewInspectTUIModel(ctx, initialKind, fields, filters, sortBy, sortAsc, sp, secCtx, storageCtx)

	// Non-interactive fallback
	if !term.IsTerminal(stdinFd) || !term.IsTerminal(stdoutFd) {
		m.Width, m.Height = 100, 30
		fmt.Fprint(os.Stdout, m.Render())
		return nil
	}

	restore, err := tui.SetupRawTerminal(stdinFd)
	if err != nil {
		return err
	}
	defer restore()

	w, h, err := term.GetSize(stdoutFd)
	if err == nil {
		m.Width, m.Height = w, h
	} else {
		m.Width, m.Height = 80, 24
	}

	writeInspectScreen(m.Render())

	keyCh := make(chan []byte, 16)
	goroutinelabels.NewGoroutine("tui_stdin_reader", "reading keyboard input for inspect TUI").
		AsControlPlane().
		StartSimple(func() {
			buf := make([]byte, 16)
			for {
				n, rErr := os.Stdin.Read(buf)
				if rErr != nil {
					return
				}
				if n > 0 {
					cp := make([]byte, n)
					copy(cp, buf[:n])
					keyCh <- cp
				}
			}
		})

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	refreshTicker := time.NewTicker(2 * time.Second)
	defer refreshTicker.Stop()

	renderScreen := func() {
		curW, curH, sErr := term.GetSize(stdoutFd)
		if sErr == nil && (curW != m.Width || curH != m.Height) {
			m.Width, m.Height = curW, curH
			wave2WriteString(os.Stdout, ansiClearScreen)
		}
		writeInspectScreen(m.Render())
	}

	for {
		select {
		case <-ctx.Done():
			if cli.IsTimeoutMonitorDisconnected() {
				continue
			}
			return nil
		case <-sigCh:
			return nil
		case rawKeys := <-keyCh:
			cli.TouchMeaningfulActivity()
			if shouldExit := m.HandleInput(rawKeys); shouldExit {
				return nil
			}
			renderScreen()
		case <-refreshTicker.C:
			cli.TouchMeaningfulActivity()
			m.RefreshObjects()
			renderScreen()
		}
	}
}
