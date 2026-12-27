package strutil

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"text/tabwriter"
)

type layoutCase struct {
	name   string
	got    func() string
	legacy func() string
	want   string
}

func runLayoutCases(t *testing.T, cases []layoutCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if legacy := tc.legacy(); legacy != tc.want {
				t.Fatalf("captured legacy output drifted:\n got: %q\nwant: %q", legacy, tc.want)
			}
			if got := tc.got(); got != tc.want {
				t.Errorf("render mismatch:\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func tabwriterLines(minWidth, padding int, lines ...string) string {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, minWidth, 2, padding, ' ', 0)
	for _, line := range lines {
		fmt.Fprintln(tw, line)
	}
	if err := tw.Flush(); err != nil {
		return "flush: " + err.Error()
	}
	return buf.String()
}

func tabwriterRows(minWidth, padding int, rows [][]string) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = strings.Join(row, "\t")
	}
	return tabwriterLines(minWidth, padding, lines...)
}

func TestTable_TabwriterPresets(t *testing.T) {
	t.Parallel()
	doctorRows := [][]string{
		{"daemons", "PASS", "3 running", "-"},
		{"broker", "WARN", "socket stale", "zqk daemon restart"},
	}
	meshRows := [][]string{{"a/p1", "b/p2", "", "false", "clock skew"}}
	runLayoutCases(t, []layoutCase{
		{
			name: "padding two (doctor, router, skill, refactor, overseer, search, grep, agent usage)",
			got: func() string {
				return Table{Headers: []string{"CHECK", "STATUS", "DETAIL", "REMEDIATION"}, Rows: doctorRows}.String()
			},
			legacy: func() string {
				return tabwriterRows(0, 2, append([][]string{{"CHECK", "STATUS", "DETAIL", "REMEDIATION"}}, doctorRows...))
			},
			want: "CHECK    STATUS  DETAIL        REMEDIATION\n" +
				"daemons  PASS    3 running     -\n" +
				"broker   WARN    socket stale  zqk daemon restart\n",
		},
		{
			name: "minwidth two keeps padding-two layout with empty cells (mesh quorum)",
			got: func() string {
				return Table{Headers: []string{"LEFT", "RIGHT", "RELATION", "EQUIVOCATION", "REASON"}, Rows: meshRows}.String()
			},
			legacy: func() string {
				return tabwriterRows(2, 2, append([][]string{{"LEFT", "RIGHT", "RELATION", "EQUIVOCATION", "REASON"}}, meshRows...))
			},
			want: "LEFT  RIGHT  RELATION  EQUIVOCATION  REASON\n" +
				"a/p1  b/p2             false         clock skew\n",
		},
		{
			name: "padding three with dashed header underline (system metrics llm)",
			got: func() string {
				return Table{
					Headers:         []string{"RANK", "MODEL", "SCORE"},
					HeaderUnderline: "-",
					Rows:            [][]string{{"#1", "claude", "92.0/100"}, {"#2", "gpt-5-codex", "88.5/100"}},
					Separator:       WideColumnSeparator,
				}.String()
			},
			legacy: func() string {
				return tabwriterLines(0, 3, "RANK\tMODEL\tSCORE", "----\t-----\t-----", "#1\tclaude\t92.0/100", "#2\tgpt-5-codex\t88.5/100")
			},
			want: "RANK   MODEL         SCORE\n" +
				"----   -----         -----\n" +
				"#1     claude        92.0/100\n" +
				"#2     gpt-5-codex   88.5/100\n",
		},
		{
			name: "rune widths match tabwriter for multi-byte cells",
			got: func() string {
				return Table{Headers: []string{"NAME", "STATE"}, Rows: [][]string{{"日本語", "✓ ok"}, {"ab", "✗"}}}.String()
			},
			legacy: func() string {
				return tabwriterLines(0, 2, "NAME\tSTATE", "日本語\t✓ ok", "ab\t✗")
			},
			want: "NAME  STATE\n日本語   ✓ ok\nab    ✗\n",
		},
	})
}

func TestTable_FixedWidthPresets(t *testing.T) {
	t.Parallel()
	runLayoutCases(t, []layoutCase{
		{
			name: "narrow separator with rule and overflow (acronyms, llm, inbox, vector, eval)",
			got: func() string {
				return Table{
					Headers:         []string{"CODE", "FULL NAME", "DEF"},
					HeaderRule:      "-",
					HeaderRuleWidth: 20,
					Rows:            [][]string{{"CAS", "Content Store", "blobs"}, {"TOOLONGCODE", "x", "y"}},
					Separator:       NarrowColumnSeparator,
					Widths:          []int{6, 14},
				}.String()
			},
			legacy: func() string {
				var b strings.Builder
				fmt.Fprintf(&b, "%-6s %-14s %s\n", "CODE", "FULL NAME", "DEF")
				b.WriteString(strings.Repeat("-", 20) + "\n")
				fmt.Fprintf(&b, "%-6s %-14s %s\n", "CAS", "Content Store", "blobs")
				fmt.Fprintf(&b, "%-6s %-14s %s\n", "TOOLONGCODE", "x", "y")
				return b.String()
			},
			want: "CODE   FULL NAME      DEF\n" +
				"--------------------\n" +
				"CAS    Content Store  blobs\n" +
				"TOOLONGCODE x              y\n",
		},
		{
			name: "padded last column (gate list)",
			got: func() string {
				return Table{Headers: []string{"ID", "STATUS"}, Rows: [][]string{{"GATE-1", "open"}}, Widths: []int{8, 6}}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("%-8s  %-6s\n", "ID", "STATUS") + fmt.Sprintf("%-8s  %-6s\n", "GATE-1", "open")
			},
			want: "ID        STATUS\nGATE-1    open  \n",
		},
		{
			name: "right-aligned numeric columns (search bench)",
			got: func() string {
				return Table{
					Headers:   []string{"Metric", "Raw", "zgrep"},
					Rows:      [][]string{{"Matches", "1200", "40"}},
					Separator: NarrowColumnSeparator,
					Widths:    []int{10, 6, 6},
					Align:     []Align{AlignLeft, AlignRight, AlignRight},
				}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("%-10s %6s %6s\n", "Metric", "Raw", "zgrep") + fmt.Sprintf("%-10s %6d %6d\n", "Matches", 1200, 40)
			},
			want: "Metric        Raw  zgrep\nMatches      1200     40\n",
		},
		{
			name: "indented box separator (state tsdb, ambient telemetry)",
			got: func() string {
				return Table{
					Headers:         []string{"CMD", "N"},
					HeaderRule:      "─",
					HeaderRuleWidth: 9,
					Rows:            [][]string{{"get", "3"}},
					Indent:          "  ",
					Separator:       " │ ",
					Widths:          []int{4, 2},
				}.String()
			},
			legacy: func() string {
				var b strings.Builder
				fmt.Fprintf(&b, "  %-*s │ %-*s\n", 4, "CMD", 2, "N")
				b.WriteString("  " + strings.Repeat("─", 9) + "\n")
				fmt.Fprintf(&b, "  %-*s │ %-*s\n", 4, "get", 2, "3")
				return b.String()
			},
			want: "  CMD  │ N \n  ─────────\n  get  │ 3 \n",
		},
		{
			name: "truncated fixed column honours resolved --columns width",
			got: func() string {
				cut := Truncation{Marker: EllipsisASCII, MarkerWithinLimit: true}
				return Table{Rows: [][]string{{"abcdefgh", "tail"}}, Widths: []int{5}, Truncation: &cut}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("%-5s  %s\n", TruncateRunes("abcdefgh", 5), "tail")
			},
			want: "ab...  tail\n",
		},
		{
			name: "header rule defaults to header line width",
			got: func() string {
				return Table{Headers: []string{"KEY", "VALUE"}, HeaderRule: "="}.String()
			},
			legacy: func() string {
				return "KEY  VALUE\n" + strings.Repeat("=", len("KEY  VALUE")) + "\n"
			},
			want: "KEY  VALUE\n==========\n",
		},
	})
}

func TestKeyValueBlock_Presets(t *testing.T) {
	t.Parallel()
	runLayoutCases(t, []layoutCase{
		{
			name: "fit keys with colon suffix and single space (router stats)",
			got: func() string {
				return KeyValueBlock{
					Pairs:     []KeyValue{{"Model Requests", "4"}, {"Tool Calls", "9"}, {"Fallback Events", "0"}},
					KeySuffix: ":",
					Separator: NarrowColumnSeparator,
				}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("Model Requests:  %d\n", 4) + fmt.Sprintf("Tool Calls:      %d\n", 9) + fmt.Sprintf("Fallback Events: %d\n", 0)
			},
			want: "Model Requests:  4\nTool Calls:      9\nFallback Events: 0\n",
		},
		{
			name: "tabwriter padding two (mesh reconcile)",
			got: func() string {
				return KeyValueBlock{Pairs: []KeyValue{{"Winner Cluster:", "a"}, {"Votes:", "2 / 3"}, {"Apply State File:", ""}}}.String()
			},
			legacy: func() string {
				return tabwriterLines(2, 2, "Winner Cluster:\ta", "Votes:\t2 / 3", "Apply State File:\t")
			},
			want: "Winner Cluster:    a\nVotes:             2 / 3\nApply State File:  \n",
		},
		{
			name: "fixed key width (llm huggingface status)",
			got: func() string {
				return KeyValueBlock{Pairs: []KeyValue{{"STATUS", "up"}, {"ENDPOINT", "http://x"}}, KeySuffix: ":", KeyWidth: 10, Separator: NarrowColumnSeparator}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("%-10s %s\n", "STATUS:", "up") + fmt.Sprintf("%-10s %s\n", "ENDPOINT:", "http://x")
			},
			want: "STATUS:    up\nENDPOINT:  http://x\n",
		},
		{
			name: "separator after padded key (reports result table)",
			got: func() string {
				return KeyValueBlock{Pairs: []KeyValue{{"count", "3"}}, KeyWidth: 8, Separator: ": ", Indent: "  "}.String()
			},
			legacy: func() string {
				return fmt.Sprintf("  %-8s: %v\n", "count", 3)
			},
			want: "  count   : 3\n",
		},
	})
}

func TestTable_MatchesTabwriterOnRaggedRows(t *testing.T) {
	t.Parallel()
	corpus := [][][]string{
		{{"a", "bb", "ccc"}, {"dddd"}, {"e", "f"}, {"gg", "h", "i", "j"}},
		{{}, {"x", "y"}, {""}, {"", "", "z"}, {"long cell", ""}},
		{{"日本", "x", "y"}, {"a", "ü", "tail"}, {"only"}},
		{{"h1", "h2"}, {"r1", "v1", "extra"}, {"r2"}, {"r3", "v3"}},
	}
	for _, padding := range []int{2, 3} {
		sep := strings.Repeat(" ", padding)
		for i, rows := range corpus {
			want := tabwriterRows(0, padding, rows)
			if got := (Table{Rows: rows, Separator: sep}).String(); got != want {
				t.Errorf("padding %d corpus %d:\n got: %q\nwant: %q", padding, i, got, want)
			}
		}
	}
}

func TestTable_EdgeCases(t *testing.T) {
	t.Parallel()
	if got := (Table{}).String(); got != "" {
		t.Errorf("empty table = %q, want empty", got)
	}
	if got := (KeyValueBlock{}).String(); got != "" {
		t.Errorf("empty key-value block = %q, want empty", got)
	}
	right := Table{Rows: [][]string{{"a", "1"}, {"b", "100"}}, Align: []Align{AlignLeft, AlignRight}}
	if got, want := right.String(), "a    1\nb  100\n"; got != want {
		t.Errorf("right-aligned fit last column = %q, want %q", got, want)
	}
	indented := Table{Rows: [][]string{{"k", "v"}, {}}, Indent: "> "}
	if got, want := indented.String(), "> k  v\n> \n"; got != want {
		t.Errorf("indented rows = %q, want %q", got, want)
	}
}

type failingWriter struct{}

var errWriteFailed = errors.New("write failed")

func (failingWriter) Write([]byte) (int, error) { return 0, errWriteFailed }

func TestTable_RenderWritesAndPropagatesErrors(t *testing.T) {
	t.Parallel()
	table := Table{Headers: []string{"A", "B"}, Rows: [][]string{{"1", "2"}}}
	var buf bytes.Buffer
	if err := table.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if buf.String() != table.String() {
		t.Errorf("Render wrote %q, want %q", buf.String(), table.String())
	}
	if err := table.Render(failingWriter{}); !errors.Is(err, errWriteFailed) {
		t.Errorf("Render error = %v, want %v", err, errWriteFailed)
	}
	block := KeyValueBlock{Pairs: []KeyValue{{"k", "v"}}}
	if err := block.Render(failingWriter{}); !errors.Is(err, errWriteFailed) {
		t.Errorf("KeyValueBlock.Render error = %v, want %v", err, errWriteFailed)
	}
}
