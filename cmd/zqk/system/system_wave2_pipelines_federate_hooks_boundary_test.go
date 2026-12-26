package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/kernelcas/compose"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemKernelCompose_MaterializeAndStages(t *testing.T) {
	if cmd := newKernelIntegrityComposeCmd(); cmd == nil {
		t.Fatal("expected newKernelIntegrityComposeCmd")
	}
	ctx := context.Background()
	nilRes := materializePipelineDefinitions(ctx, nil, nil, nil)
	if len(nilRes.Errors) != 1 {
		t.Fatalf("expected nil storage error, got %+v", nilRes)
	}

	defTitle := &compose.Definition{
		Key:     compose.CompositionKey{ObjectKind: objects.KindGoal, PipelineKind: compose.KindCreate, Intent: compose.IntentCreate},
		Sources: []compose.Source{{Type: "lifecycle", Ref: "goal"}},
		Stages: []compose.Stage{{
			Name: "DECIDE", Role: "composed",
			Rules: []compose.Rule{{ID: "R1", Op: "check", Config: map[string]any{"k": "v"}}},
		}},
	}
	defByID := &compose.Definition{
		Key:    compose.CompositionKey{ObjectKind: objects.KindRequirement, PipelineKind: compose.KindUpdate, Intent: compose.IntentUpdateFields},
		Stages: []compose.Stage{{Name: "DECIDE", Role: "fixed"}},
	}
	defByRead := &compose.Definition{
		Key:    compose.CompositionKey{ObjectKind: objects.KindCriteria, PipelineKind: compose.KindTransition, Intent: compose.IntentTransition},
		Stages: []compose.Stage{{Name: "DECIDE", Role: "fixed"}},
	}
	defNew := &compose.Definition{
		Key:    compose.CompositionKey{ObjectKind: objects.KindMilestone, PipelineKind: compose.KindCreate, Intent: compose.IntentCreate},
		Stages: []compose.Stage{{Name: "DECIDE", Role: "fixed"}},
	}
	defCreateErr := &compose.Definition{
		Key:    compose.CompositionKey{ObjectKind: objects.KindEpic, PipelineKind: compose.KindCreate, Intent: compose.IntentCreate},
		Stages: []compose.Stage{{Name: "DECIDE", Role: "fixed"}},
	}

	idByID := stablePipelineDefinitionID(defByID.Key)
	idByRead := stablePipelineDefinitionID(defByRead.Key)
	idCreateErr := stablePipelineDefinitionID(defCreateErr.Key)

	stub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "PLD-BY-TITLE", objects.FieldKeyTitle: defTitle.Key.Title()},
				{objects.FieldKeyID: idByID, objects.FieldKeyTitle: "other-title"},
			}}, nil
		},
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == idByRead {
				return map[string]any{objects.FieldKeyID: id}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, _ map[string]any) error {
			if id == idByID {
				return errors.New("update err")
			}
			return nil
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
			if obj[objects.FieldKeyID] == idCreateErr {
				return errors.New("create err")
			}
			return nil
		},
	}

	res := materializePipelineDefinitions(ctx, stub, nil, []*compose.Definition{nil, defTitle, defByID, defByRead, defNew, defCreateErr})
	if res.Updated != 2 || res.Created != 1 || len(res.Errors) != 2 {
		t.Fatalf("unexpected materialize result: %+v", res)
	}
}

func TestWave2SystemSnapshotScenario_ExtractAndCreate(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	snapTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	laterStr := snapTime.Add(time.Hour).Format("2006-01-02T15:04:05Z")

	var createErr error
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "G-OK":
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyUpdatedAt: laterStr}, nil
			case "G-NOKIND":
				return map[string]any{objects.FieldKeyID: id}, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
			return createErr
		},
	}

	meta := &storage.SnapshotMetadata{
		Timestamp:         snapTime,
		ObjectIDs:         []string{"G-MISSING", "G-NOKIND", "G-OK"},
		ModificationTimes: map[string]time.Time{"G-OK": snapTime},
		Hashes:            map[string]string{"G-OK": "abc123"},
	}
	if got, err := extractObjectsWithHandlers(ctx, stub, meta, "reject", logger); err != nil || len(got) != 0 {
		t.Fatalf("reject policy = (%d, %v)", len(got), err)
	}
	if got, err := extractObjectsWithHandlers(ctx, stub, meta, "include", logger); err != nil || len(got) != 1 {
		t.Fatalf("include policy = (%d, %v)", len(got), err)
	}
	if got, err := extractObjectsWithHandlers(ctx, stub, meta, "reconstruct", logger); err != nil || len(got) != 1 {
		t.Fatalf("reconstruct fallback = (%d, %v)", len(got), err)
	}

	if ids, err := discoverObjects(ctx, stub, []string{"G-OK", "G-OK"}, []string{objects.KindGoal}, "", logger); err != nil || len(ids) == 0 {
		t.Fatalf("discoverObjects = (%v, %v)", ids, err)
	}

	adaptorCfg := &storage.AdaptorConfig{
		IDPrefix:       "TST-",
		Namespace:      "zqk:test",
		FieldOverrides: map[string]any{"status": "draft"},
		IDMapping:      map[string]string{"G-OK": "TST-1"},
		ExcludePII:     true,
		PreserveState:  true,
	}
	targetDir := filepath.Join(t.TempDir(), "target")
	scen, err := createScenarioObject(ctx, stub, targetDir, meta, []map[string]any{{objects.FieldKeyID: "G-OK"}}, "include", []string{"redact"}, adaptorCfg, logger)
	if err != nil || scen["adaptor_config"] == nil || scen["id_mappings"] == nil {
		t.Fatalf("createScenarioObject ok: scen=%v err=%v", scen, err)
	}
	createErr = errors.New("create fail")
	if _, err := createScenarioObject(ctx, stub, targetDir, meta, nil, "include", nil, nil, logger); err == nil {
		t.Fatal("expected createScenarioObject error")
	}
	if getObjectID(map[string]any{objects.FieldKeyID: "G-1"}) != "G-1" || getObjectID(map[string]any{}) != "unknown" {
		t.Fatal("unexpected getObjectID")
	}
}

func TestWave2SystemFederate_StatusAndHandshake(t *testing.T) {
	if cmd := NewFederateCmd(); cmd == nil {
		t.Fatal("expected NewFederateCmd")
	}
	root := t.TempDir()

	// runFederateStatus: list error, empty, populated
	errStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list fail")
		},
	}
	cmdErr := newSystemWave2CmdOnly(t, root, "table", errStub)
	if err := runFederateStatus(cmdErr, nil); err == nil {
		t.Fatal("expected list error from runFederateStatus")
	}
	cmdEmpty, outEmpty := newSystemWave2CmdOut(t, root, "table", &systemWave2FuncStorage{})
	if err := runFederateStatus(cmdEmpty, nil); err != nil || !strings.Contains(outEmpty.String(), "No federated connections") {
		t.Fatalf("empty federate status: err=%v out=%q", err, outEmpty.String())
	}
	popStub := &systemWave2FuncStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindRemoteKernel {
				return &storage.QueryResult{Objects: []map[string]any{{
					objects.FieldKeyID: "RK-1", objects.FieldKeyTitle: "Peer", objects.FieldKeyEndpoint: "http://peer",
					objects.FieldKeyTrustLevel: "trusted", objects.FieldKeyCapabilities: []any{"a"}, objects.FieldKeyLastHeartbeat: "now",
				}}}, nil
			}
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: 123},
				{objects.FieldKeyID: "SK-NOTITLE", objects.FieldKeyTitle: 456},
				{objects.FieldKeyID: "SK-1", objects.FieldKeyTitle: "Skill One"},
			}}, nil
		},
	}
	cmdPop, outPop := newSystemWave2CmdOut(t, root, "table", popStub)
	if err := runFederateStatus(cmdPop, nil); err != nil || !strings.Contains(outPop.String(), "Node: Peer (RK-1)") {
		t.Fatalf("populated federate status: err=%v out=%q", err, outPop.String())
	}

	// runHandshake: bad json, unsupported protocol, valid + create fallback to update + both fail
	cmdHS, outHS := newSystemWave2CmdOut(t, root, "json", popStub)
	if err := runHandshake(cmdHS, []string{"{bad"}); err == nil {
		t.Fatal("expected bad JSON error")
	}
	badVer, err := json.Marshal(federation.HandshakeRequest{ProtocolVersion: "9.9", KernelID: "K-REMOTE"})
	if err != nil {
		t.Fatalf("marshal badVer: %v", err)
	}
	if err := runHandshake(cmdHS, []string{string(badVer)}); err != nil || !strings.Contains(outHS.String(), "unsupported protocol") {
		t.Fatalf("unsupported protocol handshake: err=%v out=%q", err, outHS.String())
	}
	goodReq, err := json.Marshal(federation.HandshakeRequest{ProtocolVersion: "1.0", KernelID: "K-REMOTE", PublicKey: "pub"})
	if err != nil {
		t.Fatalf("marshal goodReq: %v", err)
	}
	outHS.Reset()
	if err := runHandshake(cmdHS, []string{string(goodReq)}); err != nil || !strings.Contains(outHS.String(), "SK-1") {
		t.Fatalf("valid handshake: err=%v out=%q", err, outHS.String())
	}
	popStub.createFn = func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
		return errors.New("exists")
	}
	if err := runHandshake(cmdHS, []string{string(goodReq)}); err != nil {
		t.Fatalf("handshake upsert fallback: %v", err)
	}
	popStub.updateFn = func(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error {
		return errors.New("upd fail")
	}
	if err := runHandshake(cmdHS, []string{string(goodReq)}); err == nil {
		t.Fatal("expected persist failure when both create and update fail")
	}
}

func TestWave2SystemCliHooks_SubcommandsAndGuards(t *testing.T) {
	if cmd := NewCliHooksCmd(); cmd == nil {
		t.Fatal("expected NewCliHooksCmd")
	}
	root := t.TempDir()
	cmd, out := newSystemWave2CmdOut(t, root, "json", nil)
	ctx := cli.ContextForProjectRoot(root)

	if err := runCliHooks(cmd, ctx, nil); err != nil || !strings.Contains(out.String(), "hooks") {
		t.Fatalf("default list cli-hooks: err=%v out=%q", err, out.String())
	}
	if err := runCliHooks(cmd, ctx, []string{"list"}); err != nil {
		t.Fatalf("explicit list: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"get", "post_commit_scan_tests"}); err != nil {
		t.Fatalf("get hook: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"enable", "post_commit_scan_tests"}); err != nil {
		t.Fatalf("enable hook: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"is-enabled", "post_commit_scan_tests"}); err != nil {
		t.Fatalf("is-enabled enabled hook: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"set-tray", "post_commit_scan_tests", "--clear"}); err != nil {
		t.Fatalf("set-tray --clear: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"print-tray-entry", "post_commit_scan_tests"}); err != nil {
		t.Fatalf("print-tray-entry: %v", err)
	}
	if err := runCliHooks(cmd, ctx, []string{"disable", "post_commit_scan_tests"}); err != nil {
		t.Fatalf("disable hook: %v", err)
	}

	// Usage and unknown error branches
	badCases := [][]string{
		{"get"}, {"get", "no_such_hook"}, {"enable"}, {"disable"},
		{"set-tray", "post_commit_scan_tests"}, {"set-tray", "post_commit_scan_tests", "missing_tray_entry"},
		{"is-enabled"}, {"is-enabled", "no_such_hook"},
		{"print-tray-entry"}, {"print-tray-entry", "no_such_hook"},
		{"unknown-sub"},
	}
	for _, args := range badCases {
		if err := runCliHooks(cmd, ctx, args); err == nil {
			t.Fatalf("expected error for cli-hooks %v", args)
		}
	}
}

func TestWave2SystemCacheAuditAndPathCachePipelines(t *testing.T) {
	if err := RunCacheAuditViaPipeline(nil, nil); err == nil {
		t.Fatal("expected nil cmd error for RunCacheAuditViaPipeline")
	}
	if err := RunPathCacheViaPipeline(nil, nil); err == nil {
		t.Fatal("expected nil cmd error for RunPathCacheViaPipeline")
	}

	// detectStaleEntriesFromByKind across empty ID, rel-with-kindDir, rel-no-kindDir, abs, gitInfo
	root := t.TempDir()
	procDir := filepath.Join(root, paths.ProcessDir)
	byKind := map[string][]KindBucketEntry{
		objects.KindGoal: {{ID: ""}, {ID: "G-MISS", Path: "g.yaml", MTime: time.Now()}, {ID: "G-OK", Path: filepath.Join(root, "exists.yaml")}},
		"custom_unknown": {{ID: "U-MISS", Path: "u.yaml"}},
	}
	stale := detectStaleEntriesFromByKind(byKind, root, procDir,
		func(p string) (fileutil.FileInfo, error) {
			if strings.HasSuffix(p, "exists.yaml") {
				return nil, nil
			}
			return nil, os.ErrNotExist
		},
		func(_, _ string) *GitDeletionInfo {
			return &GitDeletionInfo{Author: "dev", Date: "2026-01-01", CommitHash: "deadbeef", CommitMsg: "rm"}
		},
	)
	if len(stale) != 2 || stale[0].CommitHash != "deadbeef" {
		t.Fatalf("unexpected stale entries: %+v", stale)
	}

	// Cache audit stage payload checks & commit
	pctx := &pipeline.Context{}
	if _, err := normalizeCacheAuditStage(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in normalizeCacheAuditStage")
	}
	if _, err := decideCacheAuditStage(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in decideCacheAuditStage")
	}
	if _, err := commitCacheAuditStage(pctx, "bad"); err == nil {
		t.Fatal("expected bad payload error in commitCacheAuditStage")
	}
	cmd, out, proc := newSystemWave2CmdWithProc(t, root, "json", nil)
	payload := &cacheAuditPipelinePayload{cmd: cmd, projectRoot: root, format: "json", clean: true, logger: proc.Logger(), cache: GetGlobalObjectIDCache(), staleEntries: stale}
	if _, err := decideCacheAuditStage(pctx, payload); err != nil || !payload.shouldClean {
		t.Fatalf("decideCacheAuditStage: err=%v shouldClean=%v", err, payload.shouldClean)
	}
	if _, err := commitCacheAuditStage(pctx, payload); err != nil || out.Len() == 0 {
		t.Fatalf("commitCacheAuditStage: err=%v len=%d", err, out.Len())
	}

	// Path cache pipeline actions, bad payloads, and writePathCacheResolvedPaths
	if decidePathCacheAction(false, false, false, false) != pathCacheActionBuild ||
		decidePathCacheAction(true, false, false, false) != pathCacheActionNone ||
		decidePathCacheAction(true, true, true, false) != pathCacheActionRefreshWait ||
		decidePathCacheAction(true, true, false, true) != pathCacheActionRefreshWait ||
		decidePathCacheAction(true, true, false, false) != pathCacheActionRefreshAsync {
		t.Fatal("unexpected decidePathCacheAction")
	}
	if _, err := normalizePathCacheStage(pctx, "bad"); err == nil {
		t.Fatal("expected normalizePathCacheStage bad payload error")
	}
	if _, err := decidePathCacheStage(pctx, "bad"); err == nil {
		t.Fatal("expected decidePathCacheStage bad payload error")
	}
	if _, err := commitPathCacheStage(pctx, cmd, "bad"); err == nil {
		t.Fatal("expected commitPathCacheStage bad payload error")
	}
	if err := executePathCacheCommitAction(cmd, &pathCachePipelinePayload{projectRoot: root, action: pathCacheActionNone, logger: logging.GetLoggerFromProfile(systemProfileSystem)}); err != nil {
		t.Fatalf("pathCacheActionNone: %v", err)
	}
	if err := executePathCacheCommitAction(cmd, &pathCachePipelinePayload{projectRoot: root, action: "bogus", logger: logging.GetLoggerFromProfile(systemProfileSystem)}); err == nil {
		t.Fatal("expected unknown path cache action error")
	}
	out.Reset()
	if err := writePathCacheResolvedPaths(cmd, root); err != nil || !strings.Contains(out.String(), "datacell.protocol_version:") {
		t.Fatalf("writePathCacheResolvedPaths: err=%v out=%q", err, out.String())
	}
}

func TestWave2SystemPolicyInterrupts_EmitListAndAck(t *testing.T) {
	if cmd := NewPolicyInterruptsCmd(); cmd == nil {
		t.Fatal("expected NewPolicyInterruptsCmd")
	}
	root := t.TempDir()
	newPI := func(c *cobra.Command) *bytes.Buffer {
		var buf bytes.Buffer
		c.SetOut(&buf)
		c.SetErr(&buf)
		c.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(c, cli.ContextForProjectRoot(root))
		return &buf
	}

	// Empty list
	listCmd := NewPolicyInterruptsPendingCmd()
	listOut := newPI(listCmd)
	if err := runPolicyInterruptsList(listCmd, nil); err != nil || !strings.Contains(listOut.String(), "No critical unacknowledged") {
		t.Fatalf("empty policy interrupts list: err=%v out=%q", err, listOut.String())
	}

	// Append two critical interrupts (one with empty message & action, one with full metadata)
	for _, rec := range []policyinterrupt.InterruptRecord{
		{Profile: policyProfileName, Severity: policyinterrupt.SeverityCritical, AckRequired: true, DedupeKey: "qa-disparity-1"},
		{Profile: policyProfileName, Severity: policyinterrupt.SeverityCritical, AckRequired: true, DedupeKey: "other-2", PolicyID: "POL-1", Message: "Fix drift", SuggestedAction: "run fix"},
	} {
		if err := policyinterrupt.AppendInterrupt(root, rec); err != nil {
			t.Fatalf("AppendInterrupt: %v", err)
		}
	}

	listOut.Reset()
	if err := runPolicyInterruptsList(listCmd, nil); err != nil || !strings.Contains(listOut.String(), "Critical unacknowledged policy interrupts: 2") {
		t.Fatalf("populated list text: err=%v out=%q", err, listOut.String())
	}
	if err := listCmd.Flags().Set("format", "json"); err != nil {
		t.Fatalf("set format json: %v", err)
	}
	listOut.Reset()
	if err := runPolicyInterruptsList(listCmd, nil); err != nil || !strings.Contains(listOut.String(), "qa-disparity-1") {
		t.Fatalf("populated list json: err=%v out=%q", err, listOut.String())
	}
}

func TestWave2SystemPolicyInterrupts_AckValidationAndBulk(t *testing.T) {
	root := t.TempDir()
	for _, rec := range []policyinterrupt.InterruptRecord{
		{Profile: policyProfileName, Severity: policyinterrupt.SeverityCritical, AckRequired: true, DedupeKey: "qa-disparity-1"},
		{Profile: policyProfileName, Severity: policyinterrupt.SeverityCritical, AckRequired: true, DedupeKey: "other-2"},
	} {
		if err := policyinterrupt.AppendInterrupt(root, rec); err != nil {
			t.Fatalf("AppendInterrupt: %v", err)
		}
	}
	ackCmd := NewPolicyInterruptsAckCmd()
	var ackOut bytes.Buffer
	ackCmd.SetOut(&ackOut)
	ackCmd.SetErr(&ackOut)
	ackCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &ackOut))
	cli.SetContext(ackCmd, cli.ContextForProjectRoot(root))
	if err := runPolicyInterruptsAck(ackCmd, nil); err == nil {
		t.Fatal("expected error when neither --all nor --dedupe-key")
	}
	if err := ackCmd.Flags().Set("prefix", "qa-"); err != nil {
		t.Fatalf("set prefix: %v", err)
	}
	if err := ackCmd.Flags().Set("dedupe-key", "other-2"); err != nil {
		t.Fatalf("set dedupe-key: %v", err)
	}
	if err := runPolicyInterruptsAck(ackCmd, nil); err == nil {
		t.Fatal("expected error when --prefix without --all")
	}
	if err := ackCmd.Flags().Set("prefix", ""); err != nil {
		t.Fatalf("clear prefix: %v", err)
	}
	if err := runPolicyInterruptsAck(ackCmd, nil); err != nil || !strings.Contains(ackOut.String(), "Acknowledged.") {
		t.Fatalf("single ack: err=%v out=%q", err, ackOut.String())
	}
	if err := ackCmd.Flags().Set("all", "true"); err != nil {
		t.Fatalf("set all: %v", err)
	}
	if err := runPolicyInterruptsAck(ackCmd, nil); err == nil {
		t.Fatal("expected mutually exclusive --all and --dedupe-key error")
	}
	if err := ackCmd.Flags().Set("dedupe-key", ""); err != nil {
		t.Fatalf("clear dedupe-key: %v", err)
	}
	if err := ackCmd.Flags().Set("prefix", "qa-disparity-"); err != nil {
		t.Fatalf("set prefix: %v", err)
	}
	ackOut.Reset()
	if err := runPolicyInterruptsAck(ackCmd, nil); err != nil || !strings.Contains(ackOut.String(), "with prefix") {
		t.Fatalf("ack --all --prefix: err=%v out=%q", err, ackOut.String())
	}
	ackOut.Reset()
	if err := runPolicyInterruptsAck(ackCmd, nil); err != nil || !strings.Contains(ackOut.String(), "No matching pending") {
		t.Fatalf("ack --all none left: err=%v out=%q", err, ackOut.String())
	}
}
