package cas

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestShouldUseObjectDraftPlane_PreliminaryStatuses(t *testing.T) {
	t.Parallel()
	// conceptual/identified/draft are preliminary; post-originated exploring/planned/active use CAS (#1348).
	if !shouldUseObjectDraftPlane(objects.KindBacklogItem, objects.ObjectStatusConceptual) {
		t.Fatal("backlog_item conceptual must park on draft plane")
	}
	if shouldUseObjectDraftPlane(objects.KindBacklogItem, objects.ObjectStatusOriginated) {
		t.Fatal("backlog_item originated must use CAS, not draft plane")
	}
	if shouldUseObjectDraftPlane(objects.KindBacklogItem, objects.ObjectStatusExploring) {
		t.Fatal("backlog_item exploring must stay on CAS, not demote to draft plane")
	}
	if !shouldUseObjectDraftPlane(objects.KindTechnicalDebt, "identified") {
		t.Fatal("technical_debt identified must park on draft plane")
	}
	if !shouldUseObjectDraftPlane(objects.KindDocEntry, "draft") {
		t.Fatal("doc_entry draft must park on draft plane")
	}
	if shouldUseObjectDraftPlane(objects.KindBacklogItem, objects.ObjectStatusPlanned) {
		t.Fatal("planned backlog_item must use CAS, not draft plane")
	}
	if shouldUseObjectDraftPlane("glossary_term", "active") {
		t.Fatal("glossary_term active must use CAS")
	}
}
