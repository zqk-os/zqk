package components_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/studio/components"
)

func TestComponents_EscapeHTMLAndJSAttributesAndNilReceivers(t *testing.T) {
	// Nil receivers must not panic
	var nilDoc *components.DocumentComponent
	var nilHeader *components.HeaderComponent
	var nilDAG *components.DAGViewComponent
	var nilGantt *components.GanttViewComponent
	var nilSidebar *components.SidebarComponent
	if nilDoc.RenderHTML() != "" || nilHeader.RenderHTML() != "" || nilDAG.RenderHTML() != "" || nilGantt.RenderHTML() != "" || nilSidebar.RenderHTML() != "" {
		t.Fatal("expected empty string from nil component receivers")
	}
	components.WriteHTMLHead(nil, "ignored", "")

	xss := `<script>alert('xss')</script>`
	jsBreakout := `all');alert(1);//`

	doc := components.NewDefaultDocument(xss)
	header := components.NewDefaultHeader()
	header.Title = xss
	header.SearchPlaceholder = `" onfocus="alert(1)`
	header.WorkstreamOptions = []components.SelectOption{{Value: `" onclick="x`, Label: xss, Selected: true}}

	dag := components.NewDefaultDAGView()
	dag.PanelTitle = xss
	dag.FocusBannerText = xss
	dag.KindChips = []components.KindChip{{Kind: jsBreakout, Label: xss, Active: true}}

	gantt := components.NewDefaultGanttView()
	gantt.StatusFilters = []components.StatusFilter{{ID: "gantt-pill-" + jsBreakout, Label: xss, Active: true}}
	gantt.GroupingOptions = []components.SelectOption{{Value: `"bad`, Label: xss}}
	gantt.LegendItems = []components.LegendItem{{Icon: xss, IconColor: `red" onclick="x`, Class: `c"x`, Label: xss}}

	sidebar := components.NewDefaultSidebar()
	sidebar.Tabs = []components.SidebarTab{{ID: jsBreakout, Label: xss, CountID: `"bad`, Active: true}}
	sidebar.EmptyStateTitle = xss
	sidebar.EmptyStateSubtitle = xss

	doc.Header = header
	doc.Views = []components.Component{dag, gantt}
	doc.Sidebar = sidebar

	out := doc.RenderHTML()
	if strings.Contains(out, "<script>alert") {
		t.Fatalf("raw <script> payload leaked into rendered HTML")
	}
	if strings.Contains(out, "filterKind('all');alert(1)") {
		t.Fatalf("unescaped JS breakout leaked into filterKind onclick attribute")
	}
	if strings.Contains(out, "switchTab('all');alert(1)") {
		t.Fatalf("unescaped JS breakout leaked into switchTab onclick attribute")
	}
	if strings.Contains(out, "setGanttStatusFilter('all');alert(1)") {
		t.Fatalf("unescaped JS breakout leaked into setGanttStatusFilter onclick attribute")
	}
}
