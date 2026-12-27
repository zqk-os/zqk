package studio

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDashboardBuilder_AccessorsAndCustomAssetsDir(t *testing.T) {
	assetsDir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "style.css"), []byte("body { color: teal; }")); err != nil {
		t.Fatalf("write style.css: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "app.js"), []byte("console.log('studio-ok');")); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "dashboard.html"), []byte("<main id=\"custom-studio\">Hello</main>")); err != nil {
		t.Fatalf("write dashboard.html: %v", err)
	}

	builder := NewDashboardBuilder(t.TempDir()).WithCustomAssetsDir(assetsDir)
	if builder.Document() == nil {
		t.Fatal("expected non-nil Document")
	}
	if builder.Header() == nil {
		t.Fatal("expected non-nil Header")
	}
	if builder.DAGView() == nil {
		t.Fatal("expected non-nil DAGView")
	}
	if builder.GanttView() == nil {
		t.Fatal("expected non-nil GanttView")
	}
	if builder.Sidebar() == nil {
		t.Fatal("expected non-nil Sidebar")
	}

	rendered := builder.RenderHTML()
	for _, want := range []string{
		"body { color: teal; }",
		"console.log('studio-ok');",
		`<main id="custom-studio">Hello</main>`,
		"<script>",
		"</html>",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("RenderHTML() missing %q", want)
		}
	}

	t.Setenv("ZQK_STUDIO_ASSETS_DIR", assetsDir)
	dirs := NewDashboardBuilder("").candidateAssetDirs()
	if len(dirs) != 1 || dirs[0] != assetsDir {
		t.Fatalf("candidateAssetDirs() = %v, want [%s]", dirs, assetsDir)
	}
}

func TestCanonicalizeStructuralEdge_AllDirections(t *testing.T) {
	cases := []struct {
		name           string
		nodeID         string
		targetID       string
		rel            string
		wantSrc        string
		wantDst        string
		wantStructural bool
	}{
		{"downstream", "GOAL-1", "REQ-1", "requirement_refs", "GOAL-1", "REQ-1", true},
		{"upstream_parent_ref", "BLI-1", "PRI-1", "priority_plan_ref", "PRI-1", "BLI-1", true},
		{"depends_on", "BLI-2", "BLI-1", "depends_on", "BLI-1", "BLI-2", true},
		{"blocks", "BLI-1", "BLI-2", "blocks", "BLI-1", "BLI-2", true},
		{"related_atk_to_bli", "ATK-1", "BLI-1", "related_object_refs", "BLI-1", "ATK-1", true},
		{"related_bli_to_atk", "BLI-1", "ATK-1", "related_objects", "BLI-1", "ATK-1", true},
		{"related_other", "REQ-1", "DOC-1", "related_objects", "REQ-1", "DOC-1", false},
		{"unknown_relation", "A-1", "B-1", "mentions", "A-1", "B-1", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, dst, structural := canonicalizeStructuralEdge(tc.nodeID, tc.targetID, tc.rel)
			if src != tc.wantSrc || dst != tc.wantDst || structural != tc.wantStructural {
				t.Fatalf("canonicalizeStructuralEdge(%q, %q, %q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.nodeID, tc.targetID, tc.rel, src, dst, structural, tc.wantSrc, tc.wantDst, tc.wantStructural)
			}
		})
	}
}

func TestTruncateText(t *testing.T) {
	if got := replyAckTruncation.Apply("  short  ", 10); got != "short" {
		t.Fatalf("truncateText short = %q, want %q", got, "short")
	}
	if got := replyAckTruncation.Apply("  exact  ", 5); got != "exact" {
		t.Fatalf("truncateText exact = %q, want %q", got, "exact")
	}
	if got := replyAckTruncation.Apply("  hello world  ", 5); got != "hello..." {
		t.Fatalf("truncateText long = %q, want %q", got, "hello...")
	}
}

func TestServerOptionsAndAcronymExplainHandlers(t *testing.T) {
	assetsDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("")
	srv := NewServer(t.TempDir(),
		WithLogger(logger),
		WithCustomAssetsDir(assetsDir),
	)
	if srv.Dashboard() == nil {
		t.Fatal("expected non-nil Dashboard()")
	}

	// handleAcronyms returns full scheme list.
	rec := httptest.NewRecorder()
	srv.handleAcronyms(rec, httptest.NewRequest(http.MethodGet, "/api/acronyms", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleAcronyms status = %d, want 200", rec.Code)
	}
	var acroResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &acroResp); err != nil {
		t.Fatalf("decode acronyms response: %v", err)
	}
	if acroResp["count"] == nil || acroResp["scheme_id"] == "" {
		t.Fatalf("unexpected acronyms payload: %+v", acroResp)
	}

	// handleExplain with empty query falls back to handleAcronyms.
	recEmpty := httptest.NewRecorder()
	srv.handleExplain(recEmpty, httptest.NewRequest(http.MethodGet, "/api/explain", nil))
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("handleExplain empty status = %d, want 200", recEmpty.Code)
	}

	// handleExplain with known acronym (BLI) returns 200.
	recKnown := httptest.NewRecorder()
	srv.handleExplain(recKnown, httptest.NewRequest(http.MethodGet, "/api/explain?q=BLI", nil))
	if recKnown.Code != http.StatusOK {
		t.Fatalf("handleExplain(BLI) status = %d, want 200", recKnown.Code)
	}

	// handleExplain with unknown acronym returns 404 + suggestions payload.
	recUnknown := httptest.NewRecorder()
	srv.handleExplain(recUnknown, httptest.NewRequest(http.MethodGet, "/api/explain?q=NOT_A_REAL_ACRONYM_XYZ", nil))
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("handleExplain(unknown) status = %d, want 404", recUnknown.Code)
	}
}
