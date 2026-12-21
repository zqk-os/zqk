package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAuditEventBufferReleaseCoverage_BuffersMergesAndFlushesEvents(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.audit.buffer",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	if got := mergeMetadata(map[string]any{"a": 1}, nil); got["a"] != 1 {
		t.Errorf("merge with nil source = %v", got)
	}
	if got := mergeMetadata(nil, map[string]any{"b": 2}); got["b"] != 2 {
		t.Errorf("merge into nil destination = %v", got)
	}

	ResetAuditEventBuffer()
	ctx := cli.ContextForProjectRoot(project.Root)
	buf := GetAuditEventBuffer(ctx)
	if buf == nil {
		t.Fatal("audit buffer is nil")
	}
	if GetAuditEventBuffer(ctx) != buf {
		t.Error("audit buffer should be a singleton")
	}
	if buf.generateKey("", "cache_event") != "cache_event" || buf.generateKey("BLI-1", "update") != "BLI-1:update" {
		t.Error("buffer key generation is wrong")
	}

	buf.Add("object_update", "BLI-AUD-001", objects.KindBacklogItem, "path.yaml", "updated", "low", map[string]any{"first": true})
	buf.Add("object_update", "BLI-AUD-001", objects.KindBacklogItem, "path.yaml", "updated", "low", map[string]any{"second": true})
	buf.Add("cache_refresh", "", "cache", "", "refresh", "low", nil)
	obj := &parser.ParsedObject{ID: "BLI-AUD-002", Kind: objects.KindBacklogItem}
	hashPath := filepath.Join(project.Root, "hash.yaml")
	if err := fileutil.WriteFile(hashPath, []byte("id: BLI-AUD-002\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.AddHashMismatchFix(obj, hashPath, objects.KindBacklogItem, "old", "new1")
	buf.AddHashMismatchFix(obj, hashPath, objects.KindBacklogItem, "old", "new2")

	if got := buf.GetBufferCount(); got != 3 {
		t.Errorf("buffer count = %d, want 3", got)
	}
	summary := buf.GetBufferSummary()
	if summary["object_update"] != 2 || summary["hash_mismatch_fix"] != 2 || summary["cache_refresh"] != 1 {
		t.Errorf("buffer summary = %v", summary)
	}
	if ev := buf.buffer["BLI-AUD-001:object_update"]; ev.Metadata["first"] != true || ev.Metadata["second"] != true {
		t.Errorf("merged metadata = %v", ev.Metadata)
	}
	if ev := buf.buffer["BLI-AUD-002:hash_mismatch_fix"]; ev.NewValue != "new2" || ev.OriginalValue != "old" || ev.TargetPath != "hash.yaml" {
		t.Errorf("hash mismatch event = %+v", ev)
	}

	flushed, err := buf.Flush()
	if err != nil {
		t.Logf("flush reported: %v", err)
	}
	if flushed < 1 {
		t.Errorf("flushed events = %d", flushed)
	}
	if got := buf.GetBufferCount(); got != 0 {
		t.Errorf("buffer count after flush = %d", got)
	}

	buf.Add("object_update", "BLI-AUD-001", objects.KindBacklogItem, "path.yaml", "updated again", "low", map[string]any{"third": true})
	if _, err := buf.Flush(); err != nil {
		t.Logf("second flush reported: %v", err)
	}
	existing, path, err := buf.findExistingAuditEvent("BLI-AUD-001", "object_update")
	if err == nil && existing != nil && path == "" {
		t.Error("existing audit event should have a path")
	}
	if flushed, err := buf.Flush(); err != nil || flushed != 0 {
		t.Errorf("empty flush = %d, %v", flushed, err)
	}

	if err := createHashMismatchFixAuditEvent(ctx, obj, hashPath, objects.KindBacklogItem, "old"); err != nil {
		t.Logf("hash mismatch audit event: %v", err)
	}
	createCacheAuditEvent("cache_refresh", "CACHE-1", "cache", "", "refresh", "low", "system")
	if !isObjectKind(objects.KindBacklogItem) {
		t.Error("backlog_item should be recognized as an object kind")
	}
	if isObjectKind("not a kind!") {
		t.Error("invalid string should not be an object kind")
	}
	ResetAuditEventBuffer()
}

func incrementalOutputCommand() (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	return cmd, &buf
}

func TestIncrementalCheckReleaseCoverage_RendersCleanAndIssueResults(t *testing.T) {
	if got := deduplicateIssues([]Issue{{Tier: 1, Message: "one"}}); len(got) != 1 {
		t.Errorf("single issue = %v", got)
	}
	got := deduplicateIssues([]Issue{
		{Tier: 1, Category: "a", Message: "dup"},
		{Tier: 1, Category: "a", Message: "dup"},
		{Tier: 2, Category: "a", Message: "dup"},
	})
	if len(got) != 2 {
		t.Errorf("deduplicated issues = %v", got)
	}
	for format, want := range map[string]cli.OutputFormat{"JSON": cli.FormatJSON, " yaml ": cli.FormatYAML, "yml": cli.FormatYAML} {
		if f, ok := parseStructuredOutputFormat(format); !ok || f != want {
			t.Errorf("format %q = %q, %v", format, f, ok)
		}
	}
	if _, ok := parseStructuredOutputFormat("table"); ok {
		t.Error("table is not a structured format")
	}

	for _, format := range []string{"json", "yaml"} {
		cmd, buf := incrementalOutputCommand()
		if err := renderIncrementalClean(cmd, format, true, time.Second); err != nil {
			t.Fatalf("structured clean output: %v", err)
		}
		if !strings.Contains(buf.String(), "membrane_clean") && !strings.Contains(strings.ToLower(buf.String()), "membraneclean") {
			t.Errorf("%s clean output:\n%s", format, buf.String())
		}
		if format == "json" {
			var decoded map[string]any
			if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
				t.Errorf("clean JSON invalid: %v", err)
			}
		}
	}
	for _, stagedOnly := range []bool{true, false} {
		cmd, buf := incrementalOutputCommand()
		if err := renderIncrementalClean(cmd, "text", stagedOnly, 10*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		want := "staged/dirty"
		if stagedOnly {
			want = "0 staged objects"
		}
		if !strings.Contains(buf.String(), want) || !strings.Contains(buf.String(), "System check complete.") {
			t.Errorf("clean text output:\n%s", buf.String())
		}
	}

	ctx := cli.ContextForProjectRoot(t.TempDir())
	cmd, buf := incrementalOutputCommand()
	if err := renderIncrementalResults(cmd, ctx, nil, []systemcheck.DirtyProcessFile{{}}, []string{"deleted.yaml"}, "text", 0, true, time.Second); err != nil {
		t.Errorf("clean incremental results = %v", err)
	}
	if !strings.Contains(buf.String(), "Validated 2 dirty/staged file(s)") || !strings.Contains(buf.String(), "All dirty objects passed validation") {
		t.Errorf("clean results output:\n%s", buf.String())
	}

	results := []CheckResult{
		{ObjectID: "BLI-INC-001", ObjectKind: objects.KindBacklogItem, FilePath: "a.yaml", Issues: []Issue{
			{Tier: 1, Category: "registration", Message: "blocking issue"},
			{Tier: 2, Category: "reference", Message: "warning issue"},
		}},
		{ObjectID: "BLI-INC-002", ObjectKind: objects.KindBacklogItem, FilePath: "b.yaml"},
	}
	cmd, buf = incrementalOutputCommand()
	_ = renderIncrementalResults(cmd, ctx, results, nil, nil, "text", 0, true, time.Second)
	for _, want := range []string{"Object: BLI-INC-001", "Tier 1 (BLOCKING)", "blocking issue", "Tier 2", "BLI-INC-002 (backlog_item) - clean", "1 blocking violation(s)"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("issue output missing %q:\n%s", want, buf.String())
		}
	}

	cmd, buf = incrementalOutputCommand()
	_ = renderIncrementalResults(cmd, ctx, results, nil, nil, "json", 0, false, time.Second)
	var summary map[string]any
	if err := json.Unmarshal(buf.Bytes(), &summary); err != nil {
		t.Errorf("incremental JSON invalid: %v\n%s", err, buf.String())
	}
	if !reflect.DeepEqual(summary["blocking_issues"], float64(1)) {
		t.Errorf("blocking issues in JSON = %v", summary["blocking_issues"])
	}
	_ = context.Background()
}
