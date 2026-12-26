package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestWave2SystemOrchestrateBatch_CascadeAndErrorPaths(t *testing.T) {
	if cmd := NewOrchestrateBatchCmd(); cmd == nil {
		t.Fatal("expected NewOrchestrateBatchCmd")
	}
	root := t.TempDir()
	created := map[string]int{}
	var failKind string
	var updateErr error
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "BLI-OK" {
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyTitle: "Build Widget"}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
			k, _ := obj[objects.FieldKeyKind].(string)
			if k == failKind {
				return errors.New("create fail " + k)
			}
			created[k]++
			obj[objects.FieldKeyID] = strings.ToUpper(k[:3]) + "-1"
			return nil
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error {
			return updateErr
		},
	}

	_, _, proc := newSystemWave2CmdWithProc(t, root, "json", stub)
	logger := logging.GetLoggerFromContext(context.Background())

	// Missing item warns & returns nil
	if err := orchestrateBatchItem(proc, logger, "PRI-1", "BLI-MISSING"); err != nil {
		t.Fatalf("missing item should return nil, got %v", err)
	}
	// Happy path creates criteria, workstream, requirement, test_case and updates item
	if err := orchestrateBatchItem(proc, logger, "PRI-1", "BLI-OK"); err != nil {
		t.Fatalf("orchestrateBatchItem happy path: %v", err)
	}
	if created[objects.KindCriteria] != 1 || created[objects.KindWorkstream] != 1 || created[objects.KindRequirement] != 1 || created[objects.KindTestCase] != 1 {
		t.Fatalf("unexpected created counts: %v", created)
	}
	for _, k := range []string{objects.KindCriteria, objects.KindWorkstream, objects.KindRequirement, objects.KindTestCase} {
		failKind = k
		if err := orchestrateBatchItem(proc, logger, "PRI-1", "BLI-OK"); err == nil {
			t.Fatalf("expected error when creating %s fails", k)
		}
	}
	failKind = ""
	updateErr = errors.New("update fail")
	if err := orchestrateBatchItem(proc, logger, "PRI-1", "BLI-OK"); err == nil {
		t.Fatal("expected update error")
	}
}

func TestWave2SystemLaunchAssessment_AndSignGovernorGuards(t *testing.T) {
	if cmd := NewLaunchAssessmentCmd(); cmd == nil {
		t.Fatal("expected NewLaunchAssessmentCmd")
	}
	root := t.TempDir()

	// Populated requirements + vitality
	popStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "R-1", objects.FieldKeyStatus: "active", objects.FieldKeyTitle: "Req One"},
			}}, nil
		},
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "system_vitality" {
				return map[string]any{objects.FieldKeyProjectConfidenceScore: 95.5, objects.FieldKeySuccessRate: 0.98}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
	cmdPop := NewLaunchAssessmentCmd()
	var outPop bytes.Buffer
	cmdPop.SetOut(&outPop)
	cmdPop.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &outPop), popStub))
	cli.SetContext(cmdPop, cli.ContextForProjectRoot(root))
	if err := runLaunchAssessment(cmdPop, nil); err != nil || !strings.Contains(outPop.String(), "98.00%") {
		t.Fatalf("runLaunchAssessment populated: err=%v out=%q", err, outPop.String())
	}

	// Empty requirements + missing vitality + list error
	cmdEmpty := NewLaunchAssessmentCmd()
	var outEmpty bytes.Buffer
	cmdEmpty.SetOut(&outEmpty)
	cmdEmpty.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &outEmpty), &systemWave2FuncStorage{}))
	cli.SetContext(cmdEmpty, cli.ContextForProjectRoot(root))
	if err := runLaunchAssessment(cmdEmpty, nil); err != nil || !strings.Contains(outEmpty.String(), "Traceability Gap") || !strings.Contains(outEmpty.String(), "No vitality telemetry") {
		t.Fatalf("runLaunchAssessment empty: err=%v out=%q", err, outEmpty.String())
	}

	// sign.go: NewSignCmd + not found, read err, wrong kind, wrong status, non-graph backend
	if cmd := NewSignCmd(); cmd == nil {
		t.Fatal("expected NewSignCmd")
	}
	signStub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "AUD-ERR":
				return nil, errors.New("io boom")
			case "AUD-KIND":
				return map[string]any{objects.FieldKeyKind: objects.KindGoal}, nil
			case "AUD-STAT":
				return map[string]any{objects.FieldKeyKind: objects.KindAuditEvent, objects.FieldKeyStatus: objects.ObjectStatusCompleted}, nil
			case "AUD-OK":
				signProposedStatus := "proposed"
				return map[string]any{objects.FieldKeyKind: objects.KindAuditEvent, objects.FieldKeyStatus: signProposedStatus}, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
	}
	signCmd := newSystemWave2CmdOnly(t, root, "table", signStub)
	for _, tc := range []struct {
		id, want string
	}{
		{"AUD-MISS", "not found"},
		{"AUD-ERR", "failed to read"},
		{"AUD-KIND", "expected audit_event"},
		{"AUD-STAT", "expected 'proposed'"},
		{"AUD-OK", "graph backend required"},
	} {
		if err := runSign(signCmd, tc.id, "sig-1"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("runSign(%s) = %v, want %q", tc.id, err, tc.want)
		}
	}
}

func TestWave2SystemMaterializeAgentChatChannel_DryRunWriteAndHelpers(t *testing.T) {
	if cmd := NewMaterializeAgentChatChannelCmd(); cmd == nil {
		t.Fatal("expected NewMaterializeAgentChatChannelCmd")
	}
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if _, err := materializeAgentChatChannelLiteFromObject(nil, now); err == nil {
		t.Fatal("expected nil object error")
	}
	if _, err := materializeAgentChatChannelLiteFromObject(map[string]any{objects.FieldKeyKind: objects.KindGoal}, now); err == nil {
		t.Fatal("expected wrong kind error")
	}
	if _, err := materializeAgentChatChannelLiteFromObject(map[string]any{objects.FieldKeyKind: objects.KindAgentFeed}, now); err == nil {
		t.Fatal("expected missing id error")
	}

	feedObj := map[string]any{
		objects.FieldKeyID:                     "AGF-1",
		objects.FieldKeyKind:                   objects.KindAgentFeed,
		objects.FieldKeyEnabled:                true,
		objects.FieldKeyDeliveryMode:           "jsonl",
		objects.FieldKeyNote:                   42,
		objects.FieldKeyProbeToolAllowlist:     []string{" toolA ", ""},
		objects.FieldKeyProbeCommandSubstrings: []any{" sub1 ", 99},
	}
	cfg, err := materializeAgentChatChannelLiteFromObject(feedObj, now)
	if err != nil || !cfg.Enabled || cfg.Note != "42" || len(cfg.ProbeToolAllowlist) != 1 || len(cfg.ProbeCommandSubstrings) != 2 {
		t.Fatalf("materializeAgentChatChannelLiteFromObject: cfg=%+v err=%v", cfg, err)
	}
	if objectMapStringSlice(map[string]any{"k": 123}, "k") != nil || objectMapBool(map[string]any{}, "k") || objectMapString(map[string]any{}, "k") != "" {
		t.Fatal("unexpected objectMap helpers")
	}

	root := t.TempDir()
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "AGF-1" {
				return feedObj, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
	runMat := func(feedID string, dryRun bool) (string, error) {
		cmd := NewMaterializeAgentChatChannelCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &buf), stub))
		cliCtx := cli.ContextForProjectRoot(root)
		cliCtx.Format = cli.FormatJSON
		cli.SetContext(cmd, cliCtx)
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().String("format", "json", "")
		}
		if err := cmd.Flags().Set("format", "json"); err != nil {
			t.Fatalf("set format: %v", err)
		}
		if err := cmd.Flags().Set("feed-id", feedID); err != nil {
			t.Fatalf("set feed-id: %v", err)
		}
		if dryRun {
			if err := cmd.Flags().Set("dry-run", "true"); err != nil {
				t.Fatalf("set dry-run: %v", err)
			}
		}
		err := runMaterializeAgentChatChannel(cmd, nil)
		return buf.String(), err
	}
	if _, err := runMat("", false); err == nil {
		t.Fatal("expected empty feed-id error")
	}
	if _, err := runMat("AGF-MISS", false); err == nil {
		t.Fatal("expected read error")
	}
	if out, err := runMat("AGF-1", true); err != nil || !strings.Contains(out, "dry_run") {
		t.Fatalf("dry-run materialize: err=%v out=%q", err, out)
	}
	if out, err := runMat("AGF-1", false); err != nil || !strings.Contains(out, "success") {
		t.Fatalf("write materialize: err=%v out=%q", err, out)
	}
}

func TestWave2SystemStateRestoreDryRun_AndCheckImplHelpers(t *testing.T) {
	root := t.TempDir()
	missing := make([]storage.MissingRefDiagnostic, 22)
	for i := range missing {
		missing[i] = storage.MissingRefDiagnostic{RefID: "REF-MISS", ReferencedBy: []string{"G-1"}}
	}
	fullPlan := &storage.SelectiveImportPlan{
		Policy:                storage.ConflictPolicyOverwrite,
		TotalInput:            5,
		Created:               []string{"G-1"},
		Updated:               []string{"G-2"},
		Skipped:               []string{"G-3"},
		Conflicts:             []string{"G-4"},
		InvalidCount:          1,
		ResolvedInTargetRefs:  []string{"EXT-1"},
		MissingRefDiagnostics: missing,
	}
	cmdTxt, outTxt := newSystemWave2CmdOut(t, root, "table", nil)
	if err := renderStateRestoreDryRun(cmdTxt, fullPlan); err != nil || !strings.Contains(outTxt.String(), "+2 more") {
		t.Fatalf("renderStateRestoreDryRun full: err=%v out=%q", err, outTxt.String())
	}
	outTxt.Reset()
	if err := renderStateRestoreDryRun(cmdTxt, &storage.SelectiveImportPlan{Policy: storage.ConflictPolicySkip}); err != nil || !strings.Contains(outTxt.String(), "Created (0)") {
		t.Fatalf("renderStateRestoreDryRun empty: err=%v out=%q", err, outTxt.String())
	}
	cmdJSON, outJSON := newSystemWave2CmdOut(t, root, "json", nil)
	if err := renderStateRestoreDryRun(cmdJSON, fullPlan); err != nil || !strings.Contains(outJSON.String(), "G-1") {
		t.Fatalf("renderStateRestoreDryRun json: err=%v out=%q", err, outJSON.String())
	}

	// check_impl_helpers: filterResultsByTier, prepareOutputData, wrapText
	results := []CheckResult{
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, AutoFixed: []string{"fix1"}, Issues: []Issue{{Tier: 1}, {Tier: 2}, {Tier: 3}, {Tier: 4}}},
		{ObjectID: "AUD-1", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 1}, {Tier: 2}, {Tier: 3}}},
	}
	t1 := filterResultsByTier(results, 1)
	if len(t1) != 2 || len(t1[0].Issues) != 1 {
		t.Fatalf("filterResultsByTier(1): %+v", t1)
	}
	outData := prepareOutputData(results, 3, map[string]int{"create": 3})
	raw, err := json.Marshal(outData)
	if err != nil || !strings.Contains(string(raw), `"blocking_issues":2`) || !strings.Contains(string(raw), "buffered") {
		t.Fatalf("prepareOutputData: err=%v raw=%s", err, string(raw))
	}
	if wrapText("   ", 40, "  ") != "" || !strings.Contains(wrapText("one two three four five six seven eight", 20, "  "), "\n") {
		t.Fatal("unexpected wrapText")
	}
}
