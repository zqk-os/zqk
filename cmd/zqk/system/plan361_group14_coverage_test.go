package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchellh/go-ps"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/graph/memgraph"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type g14GraphProvider struct {
	provider.GraphProvider
	createPoolErr error
	getConnErr    error
	closePoolHit  *bool
}

func (p *g14GraphProvider) CreatePool(ctx context.Context, cfg provider.ConnectionConfig) (provider.ConnectionPool, error) {
	if p.createPoolErr != nil {
		return nil, p.createPoolErr
	}
	pool, err := p.GraphProvider.CreatePool(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &g14ConnectionPool{
		ConnectionPool: pool,
		getConnErr:     p.getConnErr,
		closePoolHit:   p.closePoolHit,
	}, nil
}

type g14ConnectionPool struct {
	provider.ConnectionPool
	getConnErr   error
	closePoolHit *bool
}

func (p *g14ConnectionPool) GetConnection(ctx context.Context) (provider.GraphConnection, error) {
	if p.getConnErr != nil {
		return nil, p.getConnErr
	}
	return p.ConnectionPool.GetConnection(ctx)
}

func (p *g14ConnectionPool) Close() error {
	if p.closePoolHit != nil {
		*p.closePoolHit = true
	}
	return p.ConnectionPool.Close()
}

type g14Process struct {
	pid  int
	ppid int
	exe  string
}

func (p g14Process) Pid() int           { return p.pid }
func (p g14Process) PPid() int          { return p.ppid }
func (p g14Process) Executable() string { return p.exe }

type g14NonMockServiceAdapter struct {
	*service.MockAdapter
}

type g14ErrGraphConn struct {
	provider.GraphConnection
	getNodeErr    error
	createEdgeErr error
}

func (c *g14ErrGraphConn) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if c.getNodeErr != nil {
		return nil, c.getNodeErr
	}
	return c.GraphConnection.GetNode(ctx, id, labels)
}

func (c *g14ErrGraphConn) CreateEdge(ctx context.Context, edge provider.Edge) error {
	if c.createEdgeErr != nil {
		return c.createEdgeErr
	}
	return c.GraphConnection.CreateEdge(ctx, edge)
}

type g14ProposedReadStorage struct {
	storage.ObjectStorageProvider
}

func (s *g14ProposedReadStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m := map[string]any{
		objects.FieldKeyID:   id,
		objects.FieldKeyKind: objects.KindAuditEvent,
	}
	m[objects.FieldKeyStatus] = objects.ObjectStatusProposed
	return m, nil
}

type g14ReadErrStorage struct {
	storage.ObjectStorageProvider
	err error
}

func (s *g14ReadErrStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return nil, s.err
}

func TestPlan361G14_SemanticBridgeDaemon(t *testing.T) {
	origFactory := newSemanticBridgeGraphProvider
	t.Cleanup(func() { newSemanticBridgeGraphProvider = origFactory })

	if cmd := NewSemanticBridgeDaemonCmd(); cmd == nil || cmd.Use != "semantic-bridge-daemon" {
		t.Fatalf("unexpected NewSemanticBridgeDaemonCmd: %+v", cmd)
	}

	// Missing project root
	emptyDir := t.TempDir()
	origDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.Chdir(origDir) })
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	if err := fileutil.Chdir(emptyDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	cmdNoRoot := NewSemanticBridgeDaemonCmd()
	if err := runSemanticBridgeDaemon(cmdNoRoot, nil); err == nil || !strings.Contains(err.Error(), ConstErrProjectRootNotFound) {
		t.Fatalf("expected project root error, got: %v", err)
	}

	// Project root present
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.system.semantic_bridge"})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(proj.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	if err := fileutil.Chdir(proj.Root); err != nil {
		t.Fatalf("chdir proj: %v", err)
	}

	newSemanticBridgeGraphProvider = func(_ *memgraph.MemGraphConfig) provider.GraphProvider {
		return &g14GraphProvider{GraphProvider: provider.NewMockGraphProvider(), createPoolErr: errors.New("pool boom")}
	}
	cmdPoolErr := &cobra.Command{}
	var outPool bytes.Buffer
	cmdPoolErr.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &outPool))
	if err := runSemanticBridgeDaemon(cmdPoolErr, nil); err == nil || !strings.Contains(err.Error(), "pool boom") {
		t.Fatalf("expected pool error, got: %v", err)
	}

	closed := false
	newSemanticBridgeGraphProvider = func(_ *memgraph.MemGraphConfig) provider.GraphProvider {
		return &g14GraphProvider{GraphProvider: provider.NewMockGraphProvider(), getConnErr: errors.New("conn boom"), closePoolHit: &closed}
	}
	cmdConnErr := &cobra.Command{}
	var outConn bytes.Buffer
	cmdConnErr.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &outConn))
	if err := runSemanticBridgeDaemon(cmdConnErr, nil); err == nil || !strings.Contains(err.Error(), "conn boom") {
		t.Fatalf("expected conn error, got: %v", err)
	}
	if !closed {
		t.Fatalf("expected pool.Close to be called on GetConnection error")
	}

	// Happy setup until listener.Run sees canceled context
	newSemanticBridgeGraphProvider = func(_ *memgraph.MemGraphConfig) provider.GraphProvider {
		return &g14GraphProvider{GraphProvider: provider.NewMockGraphProvider()}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmdOK := &cobra.Command{}
	var outOK bytes.Buffer
	cmdOK.SetContext(pkgctx.WithCommandOutputWriter(ctx, &outOK))
	if err := runSemanticBridgeDaemon(cmdOK, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from listener.Run, got: %v", err)
	}
	if !strings.Contains(outOK.String(), "Starting Semantic Bridge Daemon") {
		t.Fatalf("expected startup message in output, got: %q", outOK.String())
	}
}

func TestPlan361G14_ShutdownCommand(t *testing.T) {
	origExec := shutdownExecCommand
	origStop := shutdownStopAmbient
	origProcs := shutdownListProcesses
	t.Cleanup(func() {
		shutdownExecCommand = origExec
		shutdownStopAmbient = origStop
		shutdownListProcesses = origProcs
	})

	tmp := t.TempDir()
	origDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.Chdir(origDir) })
	if err := fileutil.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	// Success path
	shutdownExecCommand = func(_ string, _ ...string) *exec.Cmd {
		return execwrap.Command("true")
	}
	shutdownStopAmbient = func(_ string) error { return nil }
	shutdownListProcesses = func() ([]ps.Process, error) {
		return []ps.Process{
			g14Process{pid: 1, exe: brand.ExecutableName()},
			g14Process{pid: os.Getpid(), exe: brand.ExecutableName()},
			g14Process{pid: 999991, exe: "unrelated-bin"},
			g14Process{pid: 999992, exe: brand.ExecutableName()},
		}, nil
	}
	cmd := NewShutdownCmd()
	cmd.Run(cmd, nil)

	// Error/warn path
	shutdownExecCommand = func(_ string, _ ...string) *exec.Cmd {
		return execwrap.Command("false")
	}
	shutdownStopAmbient = func(_ string) error { return errors.New("ambient stop failed") }
	shutdownListProcesses = func() ([]ps.Process, error) { return nil, errors.New("ps failed") }
	cmd.Run(cmd, nil)
}

func TestPlan361G14_SignGovernorPaths(t *testing.T) {
	origSignUpdate := signUpdateEventStatus
	t.Cleanup(func() { signUpdateEventStatus = origSignUpdate })

	root := t.TempDir()
	mockProvider := provider.NewMockGraphProvider()
	conn, err := mockProvider.Connect(context.Background(), provider.ConnectionConfig{})
	if err != nil {
		t.Fatalf("connect mock graph: %v", err)
	}
	graphStore, err := storage.NewGraphObjectStorage(conn, root)
	if err != nil {
		t.Fatalf("new graph storage: %v", err)
	}

	opCtx := context.Background()
	seedNode := func(id, kind, status string) {
		t.Helper()
		if err := conn.CreateNode(opCtx, provider.Node{
			ID:     id,
			Labels: []string{"Entity"},
			Properties: map[string]any{
				objects.FieldKeyID:            id,
				objects.FieldKeyKind:          kind,
				objects.FieldKeyTitle:         "Test node " + id,
				objects.FieldKeyStatus:        status,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			},
		}); err != nil {
			t.Fatalf("seed node %s: %v", id, err)
		}
	}

	// Error cases: missing, wrong kind, wrong status, and real Update validation failure
	seedNode("GOAL-G14-SIGN", objects.KindGoal, "originated")
	seedNode("AUD-G14-CONC", objects.KindAuditEvent, "conceptual")
	seedNode("AUD-G14-UPDERR", objects.KindAuditEvent, "proposed")
	errCmd := NewSignCmd()
	var errOut bytes.Buffer
	errCtx := cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(opCtx, &errOut), graphStore)
	errCmd.SetContext(errCtx)
	cli.SetContext(errCmd, cli.ContextForProjectRoot(root))
	for _, tc := range []struct {
		id, want string
	}{
		{"AUD-MISSING", "not found"},
		{"GOAL-G14-SIGN", "expected audit_event"},
		{"AUD-G14-CONC", "expected 'proposed'"},
		{"AUD-G14-UPDERR", "failed to update event status"},
	} {
		if err := runSign(errCmd, tc.id, "sig-err"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("runSign(%s) = %v, want %q", tc.id, err, tc.want)
		}
	}

	// Happy paths with signUpdateEventStatus stubbed to bypass audit_event schema restriction on 'approved'
	signUpdateEventStatus = func(_ *cli.Processor, _ string, _ map[string]any) error { return nil }

	// 1. Direct GraphObjectStorage via Cobra Execute
	seedNode("AUD-G14-1", objects.KindAuditEvent, "proposed")
	cmd := NewSignCmd()
	var out bytes.Buffer
	ctx1 := cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(opCtx, &out), graphStore)
	cmd.SetContext(ctx1)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{"AUD-G14-1", "--signature", "sig-direct"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("sign Execute direct graph failed: %v", err)
	}
	if !strings.Contains(out.String(), "Successfully signed event AUD-G14-1") {
		t.Fatalf("unexpected sign output: %q", out.String())
	}

	// 2. HybridObjectStorage wrapping GraphObjectStorage
	seedNode("AUD-G14-2", objects.KindAuditEvent, "proposed")
	nonGraph, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("new file storage: %v", err)
	}
	hybrid := storage.NewHybridObjectStorage(graphStore, nonGraph)
	cmd2 := NewSignCmd()
	var out2 bytes.Buffer
	ctx2 := cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(opCtx, &out2), hybrid)
	cmd2.SetContext(ctx2)
	cli.SetContext(cmd2, cli.ContextForProjectRoot(root))
	if err := runSign(cmd2, "AUD-G14-2", "sig-hybrid"); err != nil {
		t.Fatalf("runSign hybrid graph failed: %v", err)
	}
	if !strings.Contains(out2.String(), "Successfully signed event AUD-G14-2") {
		t.Fatalf("unexpected hybrid sign output: %q", out2.String())
	}

	// 3. Non-graph backend rejected and error boundaries
	blocker := filepath.Join(root, "file-blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	cmdBadRoot := NewSignCmd()
	cli.SetContext(cmdBadRoot, cli.ContextForProjectRoot(blocker))
	if err := runSign(cmdBadRoot, "AUD-ANY", "sig"); err == nil {
		t.Fatalf("expected NewProcessor error when projectRoot is a regular file")
	}
	cmdNonGraph := NewSignCmd()
	cmdNonGraph.SetContext(cli.WithStorageProvider(opCtx, &g14ProposedReadStorage{ObjectStorageProvider: nonGraph}))
	cli.SetContext(cmdNonGraph, cli.ContextForProjectRoot(root))
	if err := runSign(cmdNonGraph, "AUD-FILE", "sig"); err == nil || !strings.Contains(err.Error(), "graph backend required") {
		t.Fatalf("expected graph backend required, got: %v", err)
	}
	cmdReadErr := NewSignCmd()
	cmdReadErr.SetContext(cli.WithStorageProvider(opCtx, &g14ReadErrStorage{ObjectStorageProvider: graphStore, err: errors.New("read boom")}))
	cli.SetContext(cmdReadErr, cli.ContextForProjectRoot(root))
	if err := runSign(cmdReadErr, "AUD-G14-1", "sig"); err == nil || !strings.Contains(err.Error(), "failed to read event") {
		t.Fatalf("expected failed to read event, got: %v", err)
	}
	factory, err := storage.NewStorageFactory(opCtx, root)
	if err != nil {
		t.Fatalf("new storage factory: %v", err)
	}
	routing := storage.NewRoutingObjectStorage(factory)
	cmdRouting := NewSignCmd()
	cmdRouting.SetContext(cli.WithStorageProvider(opCtx, &g14ProposedReadStorage{ObjectStorageProvider: routing}))
	cli.SetContext(cmdRouting, cli.ContextForProjectRoot(root))
	_ = runSign(cmdRouting, "AUD-G14-1", "sig")
	cmdRoutingDirect := NewSignCmd()
	cmdRoutingDirect.SetContext(cli.WithStorageProvider(opCtx, routing))
	cli.SetContext(cmdRoutingDirect, cli.ContextForProjectRoot(root))
	_ = runSign(cmdRoutingDirect, "AUD-MISSING", "sig")
	edgeErrStore, err := storage.NewGraphObjectStorage(&g14ErrGraphConn{GraphConnection: conn, createEdgeErr: errors.New("edge boom")}, root)
	if err != nil {
		t.Fatalf("new edgeErrStore: %v", err)
	}
	seedNode("AUD-G14-EDGE", objects.KindAuditEvent, "proposed")
	cmdEdgeErr := NewSignCmd()
	cmdEdgeErr.SetContext(cli.WithStorageProvider(opCtx, edgeErrStore))
	cli.SetContext(cmdEdgeErr, cli.ContextForProjectRoot(root))
	if err := runSign(cmdEdgeErr, "AUD-G14-EDGE", "sig"); err == nil || !strings.Contains(err.Error(), "failed to create APPROVED edge") {
		t.Fatalf("expected create APPROVED edge error, got: %v", err)
	}
}

func TestPlan361G14_SnapshotExpandDirectNilContext(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.system.snapshot_expand_g14"})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(proj.Root) })

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	objs := []map[string]any{
		{
			objects.FieldKeyID:     "BLI-G14-SNAP",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyTitle:  "Snapshot item",
			objects.FieldKeyStatus: "originated",
		},
	}
	cs, err := storage.CreateCompressedSnapshot(objs, time.Now().UTC(), logger)
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
	snapPath := filepath.Join(proj.Root, "g14.csnap")
	if err := storage.WriteCompressedSnapshot(cs, snapPath); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}

	cmd := NewSnapshotExpandCmd()
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(proj.Root, "human"))
	if err := cmd.Flags().Set("verify-only", "true"); err != nil {
		t.Fatalf("set verify-only: %v", err)
	}
	if err := runSnapshotExpand(cmd, []string{snapPath}); err != nil {
		t.Fatalf("runSnapshotExpand with nil context failed: %v", err)
	}
}

func TestPlan361G14_ValidationProgressProcessing(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	ch := make(chan validation.ValidationProgress, 10)
	vpc := &ValidationProgressContext{
		Metrics:            validation.NewValidationMetrics(),
		CompletedObjectIDs: make(map[string]bool),
		FailedObjectIDs:    make(map[string]string),
		ProgressChan:       ch,
		Logger:             logger,
		DrainDone:          make(chan struct{}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startProgressDrainGoroutine(vpc, ctx)

	ch <- validation.ValidationProgress{Status: validationProgressStatusCompleted, CurrentObject: "BLI-1"}
	ch <- validation.ValidationProgress{Status: validationProgressStatusError, CurrentObject: "BLI-2", Errors: []string{"bad field", "missing ref"}}
	ch <- validation.ValidationProgress{Status: validationProgressStatusError, CurrentObject: "BLI-3"}
	close(ch)
	<-vpc.DrainDone

	if vpc.Completed != 1 || vpc.Failed != 2 {
		t.Fatalf("unexpected counts: completed=%d failed=%d", vpc.Completed, vpc.Failed)
	}
	if got := vpc.FailedObjectIDs["BLI-2"]; got != "bad field; missing ref" {
		t.Fatalf("unexpected BLI-2 error: %q", got)
	}
	if got := vpc.FailedObjectIDs["BLI-3"]; got != "Validation failed - see logs for details" {
		t.Fatalf("unexpected BLI-3 fallback error: %q", got)
	}

	// Also cover drainCount%100 == 0 and timeout exit branch
	processProgressUpdate(vpc, validation.ValidationProgress{Status: validationProgressStatusCompleted, CurrentObject: "BLI-100"}, 100, 1)

	ch2 := make(chan validation.ValidationProgress)
	vpc2 := &ValidationProgressContext{
		Metrics:            validation.NewValidationMetrics(),
		CompletedObjectIDs: make(map[string]bool),
		FailedObjectIDs:    make(map[string]string),
		ProgressChan:       ch2,
		Logger:             logger,
		DrainDone:          make(chan struct{}),
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	startProgressDrainGoroutine(vpc2, ctx2)
	cancel2()
	<-vpc2.DrainDone
}

func TestPlan361G14_ValidationProgressTypesInit(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.system.val_progress_init"})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(proj.Root) })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cli.AddCommonFlags(cmd)
	if err := cmd.Flags().Set("format", "json"); err != nil {
		t.Fatalf("set format: %v", err)
	}
	if err := cmd.Flags().Set("output", filepath.Join(proj.Root, "out.json")); err != nil {
		t.Fatalf("set output: %v", err)
	}

	av := validation.NewAsyncValidator(context.Background(), proj.Root, 1, time.Minute)
	t.Cleanup(func() { _ = av.Stop() })

	cliCtx := cli.ContextForProjectAndProfile(proj.Root, "human")
	vpc, err := initializeValidationProgressContext(cmd, cliCtx, av, 5, validation.NewValidationMetrics(), map[string]bool{"BLI-1": true}, nil, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("initializeValidationProgressContext: %v", err)
	}
	if !vpc.SuppressProgress || vpc.OperationID == "" {
		t.Fatalf("expected SuppressProgress=true and generated OperationID, got suppress=%v op=%q", vpc.SuppressProgress, vpc.OperationID)
	}

	vpc.Mu.Lock()
	vpc.CompletedObjectIDs["BLI-1"] = true
	vpc.FailedObjectIDs["BLI-2"] = "err"
	vpc.Mu.Unlock()
	if got := vpc.copyCompletedObjectIDs(); !got["BLI-1"] {
		t.Fatalf("copyCompletedObjectIDs missing BLI-1: %v", got)
	}
	if got := vpc.copyFailedObjectIDs(); got["BLI-2"] != "err" {
		t.Fatalf("copyFailedObjectIDs missing BLI-2: %v", got)
	}

	fields := map[string]any{"n": 42, "s": "ok", "bad": true}
	if validationFieldInt(fields, "n", 0) != 42 || validationFieldInt(fields, "bad", 7) != 7 || validationFieldInt(fields, "missing", 9) != 9 {
		t.Fatalf("validationFieldInt mismatch")
	}
	if validationFieldString(fields, "s", "") != "ok" || validationFieldString(fields, "bad", "fb") != "fb" || validationFieldString(fields, "missing", "fb2") != "fb2" {
		t.Fatalf("validationFieldString mismatch")
	}

	if d, err := calculateValidationTimeout(cmd, 10); err != nil || d != 30500*time.Millisecond {
		t.Fatalf("calculateValidationTimeout(10) = %v, %v", d, err)
	}
	if d, err := calculateValidationTimeout(cmd, 100000); err != nil || d != 30*time.Minute {
		t.Fatalf("calculateValidationTimeout(100000) = %v, %v", d, err)
	}
	if err := cmd.Flags().Set("timeout", "12s"); err != nil {
		t.Fatalf("set timeout flag: %v", err)
	}
	if d, err := calculateValidationTimeout(cmd, 10); err != nil || d != 12*time.Second {
		t.Fatalf("calculateValidationTimeout(explicit) = %v, %v", d, err)
	}

	dispatchValidationEvent("semaphore_full", "BLI-1", map[string]any{"queue_size": 5, "semaphore_capacity": 2}, "human", proj.Root, proj.FileStorage, "op-ev")
	dispatchValidationEvent("validation_timeout", "BLI-1", map[string]any{"timeout_duration": "15s"}, "human", proj.Root, proj.FileStorage, "op-ev")
	dispatchValidationEvent("file_read_error", "BLI-1", map[string]any{"file_path": "x.yaml", "error": "read boom"}, "human", proj.Root, proj.FileStorage, "op-ev")
	handleValidationQueueEmpty(vpc)
	select {
	case <-vpc.QueueEmpty:
	default:
		t.Fatalf("expected QueueEmpty signal")
	}
}

func TestPlan361G14_SetupAsyncValidationHelpers(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.system.async_helpers", SeedSchemaPlane: true})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(proj.Root) })

	if got := buildMinimalAsyncValidationContextForEnqueue(""); got != nil {
		t.Fatalf("expected nil for empty projectRoot")
	}
	ctx1 := buildMinimalAsyncValidationContextForEnqueue(proj.Root)
	if ctx1 == nil {
		t.Fatalf("expected non-nil AsyncValidationContext")
	}
	ctx2 := buildMinimalAsyncValidationContextForEnqueue(proj.Root)
	if ctx1 != ctx2 {
		t.Fatalf("expected cached AsyncValidationContext")
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cliCtx := cli.ContextForProjectAndProfile(proj.Root, "human")
	fast, refs := getAsyncValidationFlags(cmd, cliCtx)
	if fast || !refs {
		t.Fatalf("expected default fast=false checkRefs=true, got fast=%v refs=%v", fast, refs)
	}
	cmd.Flags().Bool("fast", true, "")
	cmd.Flags().Bool("check-refs", false, "")
	cmd.Flags().Bool("refresh-cache", false, "")
	fast, refs = getAsyncValidationFlags(cmd, cliCtx)
	if !fast || refs {
		t.Fatalf("expected fast=true checkRefs=false, got fast=%v refs=%v", fast, refs)
	}

	if got := buildObjectIDCacheIfNeeded(cmd, cliCtx, proj.Root, false, true, "", nil, context.Background()); got != nil {
		t.Fatalf("expected nil cache when checkRefs=false and fastMode=true")
	}
	// Seed a file-backed object so --refresh-cache writes a non-empty disk cache for TryLoadObjectIDCacheOnly.
	if err := proj.FileStorage.Create(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            "BLI-G14-CACHE",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Cache seed item",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}); err != nil {
		t.Fatalf("seed cache object: %v", err)
	}
	if err := cmd.Flags().Set("refresh-cache", "true"); err != nil {
		t.Fatalf("set refresh-cache: %v", err)
	}
	if got := buildObjectIDCacheIfNeeded(cmd, cliCtx, proj.Root, false, true, "op-1", proj.FileStorage, context.Background()); got == nil {
		t.Fatalf("expected non-nil cache on --refresh-cache")
	}
	if err := cmd.Flags().Set("refresh-cache", "false"); err != nil {
		t.Fatalf("unset refresh-cache: %v", err)
	}
	cacheFile := filepath.Join(proj.Root, ".zqk", "process", "backlog", "BLI-G14-CACHE.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(cacheFile), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(cacheFile, []byte("id: BLI-G14-CACHE\nkind: backlog_item\ntitle: Cache\nstatus: originated\nschema_version: \"2.0.0\"\n")); err != nil {
		t.Fatalf("write cache file: %v", err)
	}
	cacheNow := time.Now()
	ctx1.ObjectIDCache.SetMetadata(&objectidcache.ObjectIDCacheMetadata{
		ProjectRoot:  proj.Root,
		BuildTime:    cacheNow,
		ProcessMTime: cacheNow,
	})
	ctx1.ObjectIDCache.AddEntriesFromBuild(proj.Root, map[string]*objectidcache.ObjectIDCacheEntry{
		"BLI-G14-CACHE": {
			ID:       "BLI-G14-CACHE",
			Kind:     objects.KindBacklogItem,
			FilePath: cacheFile,
			MTime:    cacheNow,
			Exists:   true,
		},
	})
	t.Run("try_load_disk_cache", func(t *testing.T) {
		origTryLoad := tryLoadObjectIDCacheOnly
		tryLoadObjectIDCacheOnly = func(string) bool { return true }
		t.Cleanup(func() { tryLoadObjectIDCacheOnly = origTryLoad })
		if got := buildObjectIDCacheIfNeeded(cmd, cliCtx, proj.Root, true, false, "op-2", proj.FileStorage, context.Background()); got == nil {
			t.Fatalf("expected disk-loaded cache on second call")
		}
	})
	if got := buildMinimalAsyncValidationContextForEnqueue(cacheFile); got != nil {
		t.Fatalf("expected nil async context for non-dir projectRoot")
	}
	rebuildObjectIDCacheSync(cmd, cliCtx, cacheFile, "op-err", nil, context.Background(), ctx1.ObjectIDCache)
	_ = resolveObjectIDCacheLoadCtx(cmd, nil)
	_ = resolveObjectIDCacheLoadCtx(nil, nil)
	logger := logging.GetLoggerFromProfile("system")
	logVerifiedObjectIDCacheState(logger, ctx1.ObjectIDCache, 0, true)
	logVerifiedObjectIDCacheState(logger, ctx1.ObjectIDCache, 0, false)
	t.Setenv(config.MaintenanceCacheDiagnosticObjects().Name, "all")
	logVerifiedObjectIDCacheState(logger, ctx1.ObjectIDCache, 1, false)
	t.Run("error_paths_without_test_root", func(t *testing.T) {
		t.Setenv(zqkenv.TestRoot().Name(), "")
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		if got := buildMinimalAsyncValidationContextForEnqueue(cacheFile); got != nil {
			t.Fatalf("expected nil async context for non-dir projectRoot")
		}
		badCacheProj := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(badCacheProj, paths.ProjectDataDir), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir badCacheProj: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(badCacheProj, paths.ProjectDataDir, "cache"), []byte("x")); err != nil {
			t.Fatalf("write cache blocker: %v", err)
		}
		rebuildObjectIDCacheSync(cmd, cliCtx, badCacheProj, "op-err", nil, context.Background(), ctx1.ObjectIDCache)
		emitRefreshedCacheAvailability(cacheFile, 1, "human")
	})

	cmdAutoFix := &cobra.Command{}
	cmdAutoFix.SetContext(context.Background())
	cmdAutoFix.Flags().Bool("auto-fix", true, "")
	cmdAutoFix.Flags().Bool("force", true, "")
	asyncWithCmd := initializeAsyncValidationContext(cmdAutoFix, cliCtx, proj.Root, validation.NewValidationMetrics())
	asyncWithCmd.StorageProvider = proj.FileStorage
	asyncWithCmd.ObjectIDCache = ctx1.ObjectIDCache
	valFnWithCmd := createAsyncValidationFunc(asyncWithCmd)

	valFn := createAsyncValidationFunc(ctx1)
	badState, err := valFn(context.Background(), "BLI-BAD", "backlog_item", filepath.Join(proj.Root, "bad.yaml"), []byte(":::[invalid"))
	if err != nil || badState == nil || len(badState.Issues) == 0 {
		t.Fatalf("expected parse issue ValidationState, got state=%+v err=%v", badState, err)
	}
	validYAML := []byte("id: NOPREFIX-G14-1\nkind: mcp_spec\ntitle: Valid MCP\nstatus: originated\nschema_version: \"2.0.0\"\n")
	if okState, err := valFnWithCmd(context.Background(), "NOPREFIX-G14-1", "", filepath.Join(proj.Root, "mcp.yaml"), validYAML); err != nil || okState == nil {
		t.Fatalf("expected valid ValidationState, got state=%+v err=%v", okState, err)
	}
	autoFixYAML := []byte("id: BLI-G14-AUTOFIX\nkind: backlog_item\ntitle: Autofix item\nstatus: originated\n")
	if afState, err := valFnWithCmd(context.Background(), "BLI-G14-AUTOFIX", objects.KindBacklogItem, filepath.Join(proj.Root, "af.yaml"), autoFixYAML); err != nil || afState == nil {
		t.Fatalf("expected autofix ValidationState, got state=%+v err=%v", afState, err)
	}
	cacheContent, err := fileutil.ReadFile(cacheFile)
	if err != nil {
		t.Fatalf("read cacheFile: %v", err)
	}
	if afState2, err := valFnWithCmd(context.Background(), "BLI-G14-CACHE", objects.KindBacklogItem, cacheFile, cacheContent); err != nil || afState2 == nil {
		t.Fatalf("expected cacheFile ValidationState, got state=%+v err=%v", afState2, err)
	}

	if got := getHashRegistryForValidation(context.Background(), ctx1, "nonexistent_kind_xyz", filepath.Join(proj.Root, "x.yaml")); got != nil {
		t.Fatalf("expected nil registry for unknown kind")
	}
	kindDir := getKindDirectory(proj.Root, objects.KindBacklogItem)
	if kindDir != "" {
		if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir kindDir: %v", err)
		}
		afPath := filepath.Join(kindDir, "BLI-G14-AUTOFIX.yaml")
		autoFixYAML := []byte("id: BLI-G14-AUTOFIX\nkind: backlog_item\ntitle: Autofix item\nstatus: originated\nschema_version: \"2.0.0\"\n")
		if err := fileutil.WriteStandardFile(afPath, autoFixYAML); err != nil {
			t.Fatalf("write afPath: %v", err)
		}
		if afState, err := valFnWithCmd(context.Background(), "BLI-G14-AUTOFIX", objects.KindBacklogItem, afPath, autoFixYAML); err != nil || afState == nil {
			t.Fatalf("expected autofix ValidationState, got state=%+v err=%v", afState, err)
		}
		reg1 := getHashRegistryForValidation(context.Background(), ctx1, objects.KindBacklogItem, filepath.Join(kindDir, "BLI-1.yaml"))
		reg2 := getHashRegistryForValidation(context.Background(), ctx1, objects.KindBacklogItem, filepath.Join(kindDir, "BLI-1.yaml"))
		if reg1 == nil || reg1 != reg2 {
			t.Fatalf("expected cached non-bucketed hash registry")
		}
		bucketReg := getHashRegistryForValidation(context.Background(), ctx1, objects.KindBacklogItem, filepath.Join(kindDir, "sub", "BLI-2.yaml"))
		if bucketReg == nil {
			t.Fatalf("expected bucketed hash registry")
		}
		// Trigger registry.Load() error paths using a directory at the .hashes path
		errSubDir := filepath.Join(kindDir, "sub_err")
		if err := fileutil.MkdirAll(filepath.Join(errSubDir, ".backlog_item.hashes"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir errSubDir: %v", err)
		}
		_ = getHashRegistryForValidation(context.Background(), ctx1, objects.KindBacklogItem, filepath.Join(errSubDir, "BLI-3.yaml"))
	}
	goalDir := getKindDirectory(proj.Root, objects.KindGoal)
	if goalDir != "" {
		if err := fileutil.MkdirAll(filepath.Join(goalDir, ".goal.hashes"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir goal hashes dir: %v", err)
		}
		_ = getHashRegistryForValidation(context.Background(), ctx1, objects.KindGoal, filepath.Join(goalDir, "GOAL-1.yaml"))
	}
}

func TestPlan361G14_ServiceManagerAndCommands(t *testing.T) {
	origDockerAvail := serviceIsDockerAvailable
	origDockerRun := serviceIsDockerContainerRunning
	origSvcExec := serviceExecCommand
	t.Cleanup(func() {
		SetDefaultServiceManagerFactory(nil)
		serviceIsDockerAvailable = origDockerAvail
		serviceIsDockerContainerRunning = origDockerRun
		serviceExecCommand = origSvcExec
	})

	mock := service.NewMockAdapter("custom-non-mock", true)
	if err := mock.Install(context.Background(), service.ServiceSpec{ID: "memgraph", Executable: "/bin/true"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	adapter := &g14NonMockServiceAdapter{MockAdapter: mock}
	SetDefaultServiceManagerFactory(func() *ServiceManager {
		return NewServiceManager(service.WithAdapter(adapter))
	})

	sm := getActiveServiceManager()
	if sm.HostManager() == nil {
		t.Fatalf("expected non-nil HostManager")
	}
	smNoHost := &ServiceManager{}
	if smNoHost.HostManager() == nil {
		t.Fatalf("expected lazy HostManager")
	}

	// getServiceAuth precedence
	cfg := &ServiceConfig{Name: "memgraph", DefaultAuth: &ServiceAuth{Username: "def", Password: "p"}}
	if auth := sm.getServiceAuth("memgraph", cfg); auth == nil || auth.Username != "def" {
		t.Fatalf("expected default auth, got %+v", auth)
	}
	t.Setenv(zqkenv.GraphUsername().Name(), "graphuser")
	if auth := sm.getServiceAuth("memgraph", cfg); auth == nil || auth.Username != "graphuser" {
		t.Fatalf("expected graph env auth, got %+v", auth)
	}
	t.Setenv(brand.EnvPrefix()+"_MEMGRAPH_USERNAME", "envuser")
	if auth := sm.getServiceAuth("memgraph", cfg); auth == nil || auth.Username != "envuser" {
		t.Fatalf("expected brand env auth, got %+v", auth)
	}

	// Docker-available & container-running paths with mocked exec
	serviceIsDockerAvailable = func() bool { return true }
	serviceIsDockerContainerRunning = func(string) bool { return false }
	serviceExecCommand = func(_ string, _ ...string) *exec.Cmd { return execwrap.Command("true") }
	if err := sm.Start(context.Background(), "memgraph", &ServiceAuth{Username: "u", Password: "p"}); err != nil {
		t.Fatalf("docker start failed: %v", err)
	}
	serviceIsDockerContainerRunning = func(string) bool { return true }
	if err := sm.Start(context.Background(), "memgraph", nil); err != nil {
		t.Fatalf("docker already running failed: %v", err)
	}
	if running, err := sm.Status(context.Background(), "memgraph"); err != nil || !running {
		t.Fatalf("docker running status = %v, %v", running, err)
	}
	if err := sm.Stop(context.Background(), "memgraph"); err != nil {
		t.Fatalf("docker stop failed: %v", err)
	}

	// Non-Docker non-mock adapter paths
	serviceIsDockerAvailable = func() bool { return false }
	serviceIsDockerContainerRunning = func(string) bool { return false }
	if err := sm.Start(context.Background(), "memgraph", nil); err != nil {
		t.Fatalf("non-docker start failed: %v", err)
	}
	if running, err := sm.Status(context.Background(), "memgraph"); err != nil || !running {
		t.Fatalf("non-docker running status = %v, %v", running, err)
	}
	if err := sm.Stop(context.Background(), "memgraph"); err != nil {
		t.Fatalf("non-docker stop failed: %v", err)
	}

	// CLI command formatting (json + table) with MockAdapter
	SetDefaultServiceManagerFactory(func() *ServiceManager {
		return NewServiceManager(service.WithAdapter(mock))
	})
	root := t.TempDir()
	runSvc := func(args ...string) (string, error) {
		cmd := NewServiceCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}

	for _, args := range [][]string{
		{"list"},
		{"list", "--format", "json"},
		{"start", "memgraph"},
		{"status", "memgraph"},
		{"status", "memgraph", "--format", "json"},
		{"stop", "memgraph", "--format", "json"},
		{"status", "memgraph"},
	} {
		if _, err := runSvc(args...); err != nil {
			t.Fatalf("runSvc(%v) failed: %v", args, err)
		}
	}
	if _, err := runSvc("start", "unknown-svc"); err == nil {
		t.Fatalf("expected error starting unknown service")
	}

	mock.StatusErr = errors.New("status boom")
	if _, err := runSvc("status", "memgraph"); err == nil {
		t.Fatalf("expected status error when MockAdapter fails")
	}
	mock.StatusErr = nil

	SetDefaultServiceManagerFactory(nil)
	if m := getActiveServiceManager(); m == nil {
		t.Fatalf("expected default ServiceManager after reset")
	}
}
