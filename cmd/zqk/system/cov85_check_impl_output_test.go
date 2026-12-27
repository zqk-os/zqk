package system

import (
	"bytes"
	stdcontext "context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCov85CheckImplOutput_TypedFlagReadersRejectMismatchedFlags(t *testing.T) {
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().String("as-bool", "yes", "")
	cmd.Flags().Bool("as-string", true, "")
	cmd.Flags().String("as-int", "seven", "")
	if checkBoolFlag(cmd, "as-bool") {
		t.Fatal("string flag must not read as a true bool")
	}
	if got := checkStringFlag(cmd, "as-string"); got != "" {
		t.Fatalf("bool flag must not read as a string, got %q", got)
	}
	if got := checkIntFlag(cmd, "as-int"); got != 0 {
		t.Fatalf("string flag must not read as an int, got %d", got)
	}

	autoFixCmd := &cobra.Command{Use: "check"}
	autoFixCmd.Flags().Bool("auto-fix", true, "")
	autoFixCmd.Flags().Bool("auto-fix-scheduler", true, "")
	if !resolveEffectiveAutoFix(autoFixCmd, nil) {
		t.Fatal("scheduler batching below the threshold must keep inline auto-fix enabled")
	}
}

func TestCov85CheckImplOutput_IDsDelimiterAndJSONLFileGuards(t *testing.T) {
	var out bytes.Buffer
	idsCmd := &cobra.Command{Use: "check"}
	idsCmd.Flags().String("delimiter", `\t`, "")
	idsCmd.SetContext(pkgctx.WithCommandOutputWriter(stdcontext.Background(), &out))
	if err := outputResultsIDs(idsCmd, []CheckResult{{ObjectID: "G-A"}, {ObjectID: "G-B"}}); err != nil {
		t.Fatalf("ids output: %v", err)
	}
	if out.String() != "G-A\tG-B\n" {
		t.Fatalf("escaped tab delimiter must be expanded, got %q", out.String())
	}

	jsonlCmd := &cobra.Command{Use: "check"}
	jsonlCmd.Flags().String(cli.FlagOutput, "", "")
	emptyTarget := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := jsonlCmd.Flags().Set(cli.FlagOutput, emptyTarget); err != nil {
		t.Fatal(err)
	}
	if err := outputJSONL(jsonlCmd, nil, 0, nil); err != nil {
		t.Fatalf("empty JSONL output: %v", err)
	}
	if _, err := os.Stat(emptyTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty JSONL run must not create %s (stat err %v)", emptyTarget, err)
	}

	if err := jsonlCmd.Flags().Set(cli.FlagOutput, cov85BlockedPath(t, "out.jsonl")); err != nil {
		t.Fatal(err)
	}
	err := outputJSONL(jsonlCmd, []CheckResult{{ObjectID: "G-A", ObjectKind: objects.KindGoal}}, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "failed to create output file") {
		t.Fatalf("unwritable JSONL target must fail, got %v", err)
	}
}

func TestCov85CheckImplOutput_PostCheckActionsAndSummaryGuards(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	ctx := cli.ContextForProjectAndProfile(root, "test")
	results := []CheckResult{
		{ObjectID: "G-CLEAN", ObjectKind: objects.KindGoal},
		{ObjectID: "G-BROKEN", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: "schema", Message: "cov85 missing title"}}},
	}

	filterCmd := &cobra.Command{Use: "check"}
	filterCmd.Flags().Bool("unresolvable-only", true, "")
	filtered, err := applyPostCheckResultActions(filterCmd, ctx, results)
	if err != nil {
		t.Fatalf("unresolvable-only filter: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ObjectID != "G-BROKEN" || len(filtered[0].Issues) != 1 {
		t.Fatalf("only unresolvable violations must remain, got %+v", filtered)
	}

	actionCmd := &cobra.Command{Use: "check"}
	actionCmd.Flags().String("dispatch-to", "operator", "")
	actionCmd.Flags().Bool("auto-remedy", true, "")
	clean := results[:1]
	got, err := applyPostCheckResultActions(actionCmd, ctx, clean)
	if err != nil || len(got) != 1 || got[0].ObjectID != "G-CLEAN" || len(got[0].AutoFixed) != 0 {
		t.Fatalf("clean results must pass dispatch and auto-remedy untouched, got %+v err=%v", got, err)
	}
	if n := applyAutoRemedyWALReconciliation(root, nil); n != 0 {
		t.Fatalf("no results means nothing to reconcile, got %d", n)
	}

	var buf strings.Builder
	writeIOResourceHygieneSummaryWithContext(&buf, stdcontext.Background(), "")
	writeRemedySummaryWithContext(&buf, stdcontext.Background(), nil, root, results)
	writeRemedySummaryWithContext(&buf, stdcontext.Background(), actionCmd, "", results)
	if buf.Len() != 0 {
		t.Fatalf("summaries without a project root or command must render nothing, got %q", buf.String())
	}

	var noCtx stdcontext.Context
	writeIOResourceHygieneSummaryWithContext(&buf, noCtx, root)
	if !strings.Contains(buf.String(), "Layer 4: I/O Resource Hygiene") {
		t.Fatalf("nil context must fall back to background and render telemetry, got %q", buf.String())
	}
}
