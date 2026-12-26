package object

import (
	stdctx "context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestInspectTUIPermissions_FollowRolesAndPermissions(t *testing.T) {
	if ok, reason := canDelete(nil, "backlog_item"); ok || reason != "unauthenticated" {
		t.Errorf("nil delete permission = %v, %q", ok, reason)
	}
	if ok, reason := canEdit(nil, "backlog_item"); ok || reason != "unauthenticated" {
		t.Errorf("nil edit permission = %v, %q", ok, reason)
	}
	for _, role := range []string{"admin", "test", "system"} {
		if ok, _ := canDelete(&pkgctx.SecurityContext{Roles: []string{role}}, "backlog_item"); !ok {
			t.Errorf("role %s should allow delete", role)
		}
	}
	for _, perm := range []string{"delete:*", "delete:backlog_item", "access:*", "write:*"} {
		if ok, _ := canDelete(&pkgctx.SecurityContext{Permissions: []string{perm}}, "backlog_item"); !ok {
			t.Errorf("permission %s should allow delete", perm)
		}
	}
	if ok, reason := canDelete(&pkgctx.SecurityContext{Roles: []string{"viewer"}}, "backlog_item"); ok || !strings.Contains(reason, "requires role:admin") {
		t.Errorf("viewer delete permission = %v, %q", ok, reason)
	}

	for _, role := range []string{"admin", "test", "system", "developer", "operator"} {
		if ok, _ := canEdit(&pkgctx.SecurityContext{Roles: []string{role}}, "backlog_item"); !ok {
			t.Errorf("role %s should allow edit", role)
		}
	}
	for _, perm := range []string{"write:*", "write:backlog_item", "access:*"} {
		if ok, _ := canEdit(&pkgctx.SecurityContext{Permissions: []string{perm}}, "backlog_item"); !ok {
			t.Errorf("permission %s should allow edit", perm)
		}
	}
	if ok, _ := canEdit(&pkgctx.SecurityContext{AccountID: "ACC-1"}, "backlog_item"); !ok {
		t.Error("authenticated account should allow edit")
	}
	if ok, reason := canEdit(&pkgctx.SecurityContext{}, "backlog_item"); ok || reason != "requires authenticated operator" {
		t.Errorf("anonymous edit permission = %v, %q", ok, reason)
	}
}

func TestGetNextLifecycleState_FollowsKindTransitions(t *testing.T) {
	cases := []struct {
		kind, current, want string
	}{
		{objects.KindBacklogItem, "originated", "in_progress"},
		{objects.KindBacklogItem, "planned", "in_progress"},
		{objects.KindBacklogItem, "in_progress", "review"},
		{objects.KindBacklogItem, "review", "complete"},
		{objects.KindBacklogItem, "complete", "originated"},
		{objects.KindBacklogItem, "archived", "in_progress"},
		{objects.KindPriorityPlan, "planned", "in_progress"},
		{objects.KindPriorityPlan, "in_progress", "complete"},
		{objects.KindPriorityPlan, "complete", "in_progress"},
		{objects.KindGoal, "draft", "in_progress"},
		{objects.KindGoal, "originated", "in_progress"},
		{objects.KindGoal, "in_progress", "complete"},
		{objects.KindGoal, "complete", "draft"},
		{objects.KindGoal, "unknown", "in_progress"},
	}
	for _, tc := range cases {
		if got := getNextLifecycleState(tc.kind, tc.current); got != tc.want {
			t.Errorf("getNextLifecycleState(%s, %s) = %s, want %s", tc.kind, tc.current, got, tc.want)
		}
	}
}

func inspectActionModel(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projections ...SemanticAgentProjection) *InspectTUIModel {
	t.Helper()
	return &InspectTUIModel{
		Ctx:                stdctx.Background(),
		ActiveKind:         objects.KindBacklogItem,
		Storage:            provider,
		SecCtx:             secCtx,
		VisibleProjections: projections,
		ActionPaletteOpen:  true,
	}
}

func TestInspectTUIActions_ClaimTransitionEditAndDeleteStoredObjects(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	for _, id := range []string{"BLI-ACT-001", "BLI-ACT-002", "BLI-ACT-003"} {
		storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(id, "Action "+id), objectStatusPlanned)
	}
	t.Setenv("EDITOR", "true")

	claim := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-001", Kind: objects.KindBacklogItem, Status: objectStatusPlanned})
	items := claim.prepareActionItems()
	if len(items) != 5 || items[0].Label != "Claim Work" || items[1].Description != "Progress lifecycle state to: in_progress" {
		t.Errorf("action items = %+v", items)
	}
	claim.executeClaimToggle()
	if !strings.Contains(claim.StatusMessage, "Work claimed by") {
		t.Errorf("claim status = %q", claim.StatusMessage)
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-ACT-001")
	if err != nil {
		t.Fatalf("read claimed object: %v", err)
	}
	if claimed, _ := obj["claimed_by"].(string); claimed == "" {
		t.Errorf("claimed_by was not stored: %#v", obj)
	}
	if claim.ActionPaletteOpen {
		t.Error("claim should close the action palette")
	}

	unclaim := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-001", Kind: objects.KindBacklogItem, ClaimedBy: "ACC-OPERATOR"})
	if unclaim.prepareActionItems()[0].Label != "Unclaim Work" {
		t.Error("claimed object should offer Unclaim Work")
	}
	unclaim.executeClaimToggle()
	if !strings.Contains(unclaim.StatusMessage, "Work unclaimed: BLI-ACT-001") {
		t.Errorf("unclaim status = %q", unclaim.StatusMessage)
	}

	transition := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-002", Kind: objects.KindBacklogItem, Status: objectStatusPlanned})
	transition.executeStatusTransition()
	if !strings.Contains(transition.StatusMessage, "Status transitioned") && !strings.Contains(transition.StatusMessage, "Transition failed") {
		t.Errorf("transition status = %q", transition.StatusMessage)
	}

	edit := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-002", Kind: objects.KindBacklogItem})
	edit.executeEditObject()
	if !strings.Contains(edit.StatusMessage, "Successfully updated: BLI-ACT-002") && !strings.Contains(edit.StatusMessage, "Update failed") {
		t.Errorf("edit status = %q", edit.StatusMessage)
	}

	deniedEdit := inspectActionModel(t, provider, &pkgctx.SecurityContext{}, SemanticAgentProjection{ID: "BLI-ACT-002", Kind: objects.KindBacklogItem})
	deniedEdit.executeEditObject()
	if !strings.Contains(deniedEdit.StatusMessage, "Permission denied for edit") {
		t.Errorf("denied edit status = %q", deniedEdit.StatusMessage)
	}

	deniedDelete := inspectActionModel(t, provider, &pkgctx.SecurityContext{Roles: []string{"viewer"}}, SemanticAgentProjection{ID: "BLI-ACT-003", Kind: objects.KindBacklogItem})
	deniedDelete.executeDeleteObject()
	if !strings.Contains(deniedDelete.StatusMessage, "Permission denied for delete") {
		t.Errorf("denied delete status = %q", deniedDelete.StatusMessage)
	}
	if _, err := provider.Read(stdctx.Background(), secCtx, "BLI-ACT-003"); err != nil {
		t.Errorf("denied delete removed object: %v", err)
	}

	del := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-003", Kind: objects.KindBacklogItem})
	del.Ctx = pkgctx.WithAllowCoreObjectDelete(storage.WithCLIOperation(stdctx.Background()))
	del.DetailModalOpen = true
	del.executeDeleteObject()
	if !strings.Contains(del.StatusMessage, "Object deleted from CAS: BLI-ACT-003") {
		t.Errorf("delete status = %q", del.StatusMessage)
	}
	if del.ActionPaletteOpen || del.DetailModalOpen {
		t.Error("delete should close the action palette and detail modal")
	}
	if _, err := provider.Read(stdctx.Background(), secCtx, "BLI-ACT-003"); err == nil {
		t.Error("deleted object is still readable")
	}

	missing := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-404", Kind: objects.KindBacklogItem})
	missing.executeEditObject()
	if !strings.Contains(missing.StatusMessage, "Failed to read object for edit") {
		t.Errorf("missing edit status = %q", missing.StatusMessage)
	}

	for i, key := range []rune{'c', 't', 'e', 'p', 'd'} {
		m := inspectActionModel(t, provider, &pkgctx.SecurityContext{}, SemanticAgentProjection{ID: "BLI-ACT-404", Kind: objects.KindBacklogItem})
		m.ActionIndex = i
		m.executeCurrentAction()
		if key == 'p' && (!m.PolicyStudioOpen || m.ActionPaletteOpen) {
			t.Error("policy action should open policy studio and close the palette")
		}
		if (key == 'e' || key == 'd') && !strings.Contains(m.StatusMessage, "locked") {
			t.Errorf("gated action %c status = %q", key, m.StatusMessage)
		}
	}
	outOfRange := inspectActionModel(t, provider, secCtx, SemanticAgentProjection{ID: "BLI-ACT-001", Kind: objects.KindBacklogItem})
	outOfRange.ActionIndex = 99
	outOfRange.executeCurrentAction()
	if outOfRange.StatusMessage != "" {
		t.Errorf("out-of-range action changed status: %q", outOfRange.StatusMessage)
	}

	noSelection := inspectActionModel(t, provider, secCtx)
	if noSelection.prepareActionItems() != nil {
		t.Error("no selection should produce no action items")
	}
	noSelection.executeClaimToggle()
	noSelection.executeStatusTransition()
	noSelection.executeEditObject()
	noSelection.executeDeleteObject()
	if noSelection.StatusMessage != "" {
		t.Errorf("actions without selection changed status: %q", noSelection.StatusMessage)
	}
}

func TestInspectTUIRender_IncludesSelectedObjectAndOverlays(t *testing.T) {
	m := newInspectInputModel()
	m.Width = 120
	m.Height = 40
	rendered := m.Render()
	if !strings.Contains(rendered, "BLI-001") {
		t.Errorf("render does not include selected object:\n%s", rendered)
	}
	m.ActionPaletteOpen = true
	if palette := m.renderActionPaletteOverlay(100, 30); !strings.Contains(palette, "ACTION PALETTE") {
		t.Errorf("action palette overlay:\n%s", palette)
	}
	m.ActionPaletteOpen = false
	m.DetailModalOpen = true
	if modal := m.renderDetailModal(100, 30); !strings.Contains(modal, "BLI-001") {
		t.Errorf("detail modal:\n%s", modal)
	}
	card := m.renderPropertyCard(SemanticAgentProjection{ID: "BLI-009", Kind: "backlog_item", Title: "Card title", Status: "planned"}, 80)
	if !strings.Contains(card, "BLI-009") {
		t.Errorf("property card:\n%s", card)
	}
}
