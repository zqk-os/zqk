package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgcli "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryStubStorage struct {
	listFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *mcpQueryStorageContext, filter any) (any, error)
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) error
	root     string
}

func (s *boundaryStubStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *mcpQueryStorageContext, filter any) (any, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return map[string]any{"objects": []map[string]any{}}, nil
}

func (s *boundaryStubStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *boundaryStubStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, errors.New("not found")
}

func (s *boundaryStubStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, obj)
	}
	return nil
}

func (s *boundaryStubStorage) GetProjectRoot() string { return s.root }

type boundaryStubInstanceBuilder struct {
	instancebuilders.InstanceBuilder
	buildFn     func() (map[string]any, error)
	writeYAMLFn func(instance map[string]any, path string) error
}

func (b *boundaryStubInstanceBuilder) Build() (map[string]any, error) {
	if b.buildFn != nil {
		return b.buildFn()
	}
	return map[string]any{objects.FieldKeyID: "BLI-INTER-1", objects.FieldKeyKind: objects.KindBacklogItem}, nil
}

func (b *boundaryStubInstanceBuilder) WriteToYAML(instance map[string]any, path string) error {
	if b.writeYAMLFn != nil {
		return b.writeYAMLFn(instance, path)
	}
	return fileutil.WriteStandardFile(path, []byte("id: BLI-INTER-1\nkind: backlog_item\n"))
}

type boundarySessionStore struct {
	deleted []string
}

func (s *boundarySessionStore) GenerateSessionID() string { return "sess-1" }
func (s *boundarySessionStore) GetSession(string) (*interactive.InteractiveSessionState, bool) {
	return nil, false
}
func (s *boundarySessionStore) CreateSession(string, *interactive.LoopState) string { return "sess-1" }
func (s *boundarySessionStore) CreateSessionWithBuilder(string, *interactive.LoopState, any, string) string {
	return "sess-1"
}
func (s *boundarySessionStore) UpdateSession(string, *interactive.LoopState) error { return nil }
func (s *boundarySessionStore) DeleteSession(id string)                            { s.deleted = append(s.deleted, id) }

type boundaryFailWriter struct{ err error }

func (w boundaryFailWriter) Write([]byte) (int, error) { return 0, w.err }

type boundaryFailReader struct{ err error }

func (r boundaryFailReader) Read([]byte) (int, error) { return 0, r.err }

type boundaryRateLimiter struct{ allow bool }

func (r boundaryRateLimiter) Allow(string) bool { return r.allow }

type boundaryPartialEventCtx struct {
	opType   string
	duration time.Duration
	err      error
	data     EventData
}

func (e boundaryPartialEventCtx) GetOperationType() string   { return e.opType }
func (e boundaryPartialEventCtx) GetDuration() time.Duration { return e.duration }
func (e boundaryPartialEventCtx) GetError() error            { return e.err }
func (e boundaryPartialEventCtx) GetEventData() EventData    { return e.data }

type boundaryGraphConn struct {
	provider.GraphConnection
	nodes map[string]*provider.Node
	edges []*provider.Edge
	errOn map[string]error
}

func (g *boundaryGraphConn) GetNode(_ context.Context, id string, _ []string) (*provider.Node, error) {
	if err, ok := g.errOn[id]; ok {
		return nil, err
	}
	return g.nodes[id], nil
}

func (g *boundaryGraphConn) ListEdges(_ context.Context, filter provider.EdgeFilter) ([]*provider.Edge, error) {
	var out []*provider.Edge
	for _, e := range g.edges {
		if filter.FromID != "" && e.FromID != filter.FromID {
			continue
		}
		if filter.ToID != "" && e.ToID != filter.ToID {
			continue
		}
		if filter.Type != "" && e.Type != filter.Type {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (g *boundaryGraphConn) ListNodes(_ context.Context, filter provider.NodeFilter) ([]*provider.Node, error) {
	if err, ok := g.errOn["list_nodes"]; ok {
		return nil, err
	}
	if id := objects.GetString(filter.Properties, objects.FieldKeyID); id != "" {
		if n, exists := g.nodes[id]; exists {
			return []*provider.Node{n}, nil
		}
		return nil, nil
	}
	var out []*provider.Node
	for _, n := range g.nodes {
		out = append(out, n)
	}
	return out, nil
}

func (g *boundaryGraphConn) ExecuteTraversal(_ context.Context, q provider.TraversalQuery) (*provider.QueryResult, error) {
	if err, ok := g.errOn[q.StartNodeID]; ok {
		return nil, err
	}
	var nodes []*provider.Node
	for _, n := range g.nodes {
		nodes = append(nodes, n)
	}
	return &provider.QueryResult{Nodes: nodes, Edges: g.edges}, nil
}

type boundaryGraphPool struct {
	provider.ConnectionPool
	conn provider.GraphConnection
	err  error
}

func (p *boundaryGraphPool) Execute(_ context.Context, fn func(provider.GraphConnection) error) error {
	if p.err != nil {
		return p.err
	}
	return fn(p.conn)
}

func newBoundaryDiscardLogger() logging.Logger {
	return logging.NewLogger(io.Discard, logging.DebugLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
}

func boundaryDiscardErr(err error) {
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

func boundaryWriteLine(conn net.Conn, line string) {
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		logging.LogSwallowedError(err)
	}
}

func boundaryReadLine(br *bufio.Reader) {
	if _, err := br.ReadBytes('\n'); err != nil {
		logging.LogSwallowedError(err)
	}
}

func newBoundaryServerRoot(root string, withTrace bool, withSystemSec bool) *Server {
	s := NewServer()
	if root != "" {
		s.SetProjectRoot(root)
	}
	if withTrace {
		s.traceWriter = &bytes.Buffer{}
	}
	if withSystemSec {
		s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	}
	return s
}

func newBoundaryFullActiveQueue(t *testing.T) *MessageQueue {
	t.Helper()
	qCtx, qCancel := context.WithCancel(context.Background())
	t.Cleanup(qCancel)
	closedDone := make(chan struct{})
	close(closedDone)
	q := &MessageQueue{
		queue:      make(chan *QueuedMessage),
		config:     QueueConfig{MaxQueueSize: 1, DropWhenFull: true},
		ctx:        qCtx,
		cancel:     qCancel,
		writerDone: closedDone,
	}
	q.active.Store(true)
	return q
}

func withBoundaryTempCwd(t *testing.T) string {
	t.Helper()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	root := t.TempDir()
	require.NoError(t, os.Chdir(root))
	t.Cleanup(func() { boundaryDiscardErr(os.Chdir(origDir)) })
	return root
}

func serveBoundaryMockListener(ctx context.Context, t *testing.T, ln net.Listener, handler func(context.Context, net.Conn)) string {
	t.Helper()
	t.Cleanup(func() { boundaryDiscardErr(ln.Close()) })
	goroutinelabels.NewGoroutine("test.mcp.boundary_mock_accept", "accept connections on mock listener").StartSimple(func() {
		for {
			if ctx.Err() != nil {
				return
			}
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			conn := c
			goroutinelabels.NewGoroutine("test.mcp.boundary_mock_conn", "handle mock listener connection").StartSimple(func() {
				defer func() { boundaryDiscardErr(conn.Close()) }()
				handler(ctx, conn)
			})
		}
	})
	return ln.Addr().String()
}

func startBoundaryTCPMock(ctx context.Context, t *testing.T, handler func(context.Context, net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	return serveBoundaryMockListener(ctx, t, ln, handler)
}

func replyTwoStageRPC(br *bufio.Reader, conn net.Conn, secondResp string) {
	boundaryReadLine(br)
	boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	boundaryReadLine(br)
	boundaryWriteLine(conn, secondResp)
}

func TestBoundary_LoggingChannelEnqueueFallbackAndPriorities(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "high", logPriorityForLevel(LogLevelError))
	assert.Equal(t, "normal", logPriorityForLevel(LogLevelWarn))
	assert.Equal(t, "low", logPriorityForLevel(LogLevelInfo))
	assert.Equal(t, "low", logPriorityForLevel(LogLevelDebug))
	assert.Equal(t, "normal", logPriorityForLevel(LogLevel("custom")))

	s := NewServer()
	s.mcpMetrics = NewMCPMetrics()
	var traceBuf bytes.Buffer
	s.traceWriter = &traceBuf

	s.recordQueueFallback(LogLevelWarn, "warn msg", map[string]any{"k": "v"}, time.Now(), "prefix", "reason", logErrorTypeQueueFull, true)
	s.recordQueueFallback(LogLevelDebug, "dbg msg", map[string]any{"k": "v"}, time.Now(), "prefix", "reason", logErrorTypeQueueUnavailable, false)

	bw := bufio.NewWriter(io.Discard)
	fmtRaw := &MessageFormat{IsRawJSON: true}
	q := NewMessageQueue(bw, fmtRaw, DefaultQueueConfig())
	defer q.Stop()

	s.enqueueLogNotification(q, []byte(`{"jsonrpc":"2.0","method":"notifications/message"}`), fmtRaw, LogLevelInfo, "ok", nil, time.Now())

	// Stopped queue forces drop path + fallback + metrics increment.
	stoppedQ := NewMessageQueue(bufio.NewWriter(io.Discard), fmtRaw, QueueConfig{MaxQueueSize: 1, DropWhenFull: true})
	stoppedQ.Stop()
	s.enqueueLogNotification(stoppedQ, []byte(`{"jsonrpc":"2.0"}`), fmtRaw, LogLevelError, "dropped", map[string]any{"a": 1}, time.Now())

	// Active transport + handshake + client queue routes SendLogMessage into enqueueLogNotification.
	s.initialized.Store(true)
	s.clientInitialized.Store(true)
	s.transportWriter = bw
	s.transportFormat = fmtRaw
	s.clients["c1"] = &ClientConnection{ID: "c1", Writer: bw, Format: fmtRaw, Queue: q}
	require.NoError(t, s.SendLogMessage(LogLevelInfo, "queued via send", map[string]any{"x": "y"}))
}

func TestBoundary_InteractiveHandlersBuilderStoragePaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := &boundarySessionStore{}

	sBuildErr := NewServer()
	_, err := createInteractiveObjectViaBuilder(ctx, sBuildErr, store, "s-err", objects.KindBacklogItem, &boundaryStubInstanceBuilder{
		buildFn: func() (map[string]any, error) { return nil, errors.New("build boom") },
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to build instance")

	// storageProvider != nil: nil secCtx -> permission denied
	sNoSec := NewServer()
	sNoSec.storageProvider = &boundaryStubStorage{}
	_, err = createInteractiveObjectViaBuilder(ctx, sNoSec, store, "s-nosec", objects.KindBacklogItem, &boundaryStubInstanceBuilder{})
	require.Error(t, err)

	// storageProvider != nil: read-only secCtx -> permission denied
	sRO := NewServer()
	sRO.storageProvider = &boundaryStubStorage{}
	sRO.SetSecurityContext(pkgctx.NewSecurityContext("ACC-RO", []string{"viewer"}, []string{"read:*"}))
	_, err = createInteractiveObjectViaBuilder(ctx, sRO, store, "s-ro", objects.KindBacklogItem, &boundaryStubInstanceBuilder{})
	require.Error(t, err)

	// storageProvider != nil: Create error
	sCreateErr := NewServer()
	sCreateErr.storageProvider = &boundaryStubStorage{
		createFn: func(context.Context, *pkgctx.SecurityContext, map[string]any) error { return errors.New("disk full") },
	}
	sCreateErr.SetSecurityContext(pkgctx.NewSecurityContext("ACC-W", []string{"admin"}, []string{"write:*"}))
	_, err = createInteractiveObjectViaBuilder(ctx, sCreateErr, store, "s-ce", objects.KindBacklogItem, &boundaryStubInstanceBuilder{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create object")

	// storageProvider != nil: Create success
	sOK := NewServer()
	sOK.storageProvider = &boundaryStubStorage{}
	sOK.SetSecurityContext(pkgctx.NewSecurityContext("ACC-W", []string{"admin"}, []string{"write:*"}))
	res, err := createInteractiveObjectViaBuilder(ctx, sOK, store, "s-ok", objects.KindBacklogItem, &boundaryStubInstanceBuilder{})
	require.NoError(t, err)
	m := res.(map[string]any)
	assert.Equal(t, true, m["success"])
	assert.Contains(t, store.deleted, "s-ok")
}

func TestBoundary_InteractiveHandlersCLIFallbackAndTemplate(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot(t.TempDir(), false, true)
	store := &boundarySessionStore{}

	// storageProvider == nil: WriteToYAML error path
	_, err := createInteractiveObjectViaBuilder(t.Context(), s, store, "s-yaml-err", objects.KindBacklogItem, &boundaryStubInstanceBuilder{
		writeYAMLFn: func(map[string]any, string) error { return errors.New("yaml write fail") },
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write instance to temp file")

	// completeInteractiveCLICreation + createInteractiveObjectViaTemplate path
	_, tplErr := createInteractiveObjectViaTemplate(t.Context(), s, store, "s-tpl-err", objects.KindBacklogItem, &interactive.LoopState{
		FilledTemplate: "id: BLI-TPL-1\nkind: backlog_item\n",
	})
	boundaryDiscardErr(tplErr)

	// Also exercise createInteractiveObjectViaBuilder CLI fallback with valid YAML write.
	_, cliErr := createInteractiveObjectViaBuilder(t.Context(), s, store, "s-cli-fb", objects.KindBacklogItem, &boundaryStubInstanceBuilder{})
	boundaryDiscardErr(cliErr)
}

func TestBoundary_RoleEnforcementAccountPermissionsAndRoles(t *testing.T) {
	t.Parallel()

	// No roles, no perms -> error
	_, err := resolveAccountEnforcementPermissions("ACC-1", "", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no roles and no explicit permissions")

	// No roles, explicit perms -> returned
	perms, err := resolveAccountEnforcementPermissions("ACC-1", "", nil, []string{"read:*"})
	require.NoError(t, err)
	assert.Equal(t, []string{"read:*"}, perms)

	// Roles with empty projectRoot -> getPermissionsFromRoles error
	_, err = resolveAccountEnforcementPermissions("ACC-1", "", []string{"admin"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load permissions")

	// Real temp projectRoot with role + account objects on disk
	root := t.TempDir()
	rolesDir := filepath.Join(root, paths.ProcessRolesDir)
	acctsDir := filepath.Join(root, paths.ProcessAccountsDir)
	require.NoError(t, fileutil.EnsureDir(rolesDir))
	require.NoError(t, fileutil.EnsureDir(acctsDir))

	roleYAML := "id: ROLE-BOUNDARY-DEV\nkind: role\nname: developer\nstatus: active\npermissions:\n  - read:*\n  - write:backlog_item\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rolesDir, "ROLE-BOUNDARY-DEV.yaml"), []byte(roleYAML)))
	swarmRoleYAML := "id: swarm_worker\nrole_id: swarm_worker\nkind: role\nname: swarm_worker\nstatus: active\npermissions:\n  - read:*\n  - write:code\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rolesDir, "ROLE-SWARM-WORKER.yaml"), []byte(swarmRoleYAML)))

	rolePerms, err := resolveAccountEnforcementPermissions("ACC-BOUNDARY-1", root, []string{"ROLE-BOUNDARY-DEV"}, nil)
	require.NoError(t, err)
	assert.Contains(t, rolePerms, "read:*")

	// enforceAccountRolesRule: mismatched claimed role falls back to account roles and attaches permissions
	info, err := enforceAccountRolesRule(map[string]any{"account_id": authcred.DefaultSwarmWorkerAccount}, authcred.DefaultSwarmWorkerAccount, root, []string{"other"}, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, info[objects.FieldKeyRoles])
	assert.NotEmpty(t, info[objects.FieldKeyPermissions])
}

func TestBoundary_ServerMessagingBroadcastAndEnqueue(t *testing.T) {
	t.Parallel()

	s := NewServer()
	s.initialized.Store(true)
	s.clientInitialized.Store(true)

	var out bytes.Buffer
	bw := bufio.NewWriter(&out)
	fmtRaw := &MessageFormat{IsRawJSON: true}
	s.transportWriter = bw
	s.transportFormat = fmtRaw

	// Unmarshalable params -> returns 0
	assert.Equal(t, 0, s.BroadcastNotification("notifications/test", make(chan int)))

	// sent==0 with fallback transportWriter whose active queue is unbuffered/full -> direct transport write
	s.writerQueues[bw] = newBoundaryFullActiveQueue(t)
	assert.Equal(t, 1, s.BroadcastNotification("notifications/test", map[string]any{"ok": true}))
	assert.Contains(t, out.String(), "notifications/test")

	// sent==0 with writer queue active -> enqueues via queueForWriter
	qWriter := bufio.NewWriter(io.Discard)
	s.transportWriter = qWriter
	q := s.queueForWriter(qWriter, fmtRaw)
	require.NotNil(t, q)
	defer q.Stop()
	assert.Equal(t, 1, s.BroadcastNotification("notifications/queued", map[string]any{"ok": true}))

	// enqueueNotificationPayload: full/inactive client queue + default queue + shutdown active
	stoppedQ := NewMessageQueue(bufio.NewWriter(io.Discard), fmtRaw, QueueConfig{MaxQueueSize: 1, DropWhenFull: true})
	stoppedQ.Stop()
	s.clients["c-drop"] = &ClientConnection{ID: "c-drop", Writer: bw, Format: fmtRaw, Queue: stoppedQ}
	s.enqueueNotificationPayload("c-drop", []byte(`{}`), fmtRaw, "info", "normal")
	s.enqueueNotificationPayload("unknown-id", []byte(`{}`), fmtRaw, "info", "normal")

	s.shutdownFlag.Store(1)
	s.enqueueNotificationPayload("c-drop", []byte(`{}`), fmtRaw, "info", "normal")
}

func TestBoundary_TransportReadMessageAndContentLengthErrors(t *testing.T) {
	t.Parallel()

	tr := NewDefaultTransport()

	// Leading whitespace before raw JSON
	msg, format, err := tr.ReadMessage(bufio.NewReader(strings.NewReader(" \t\r\n{\"jsonrpc\":\"2.0\"}\n")))
	require.NoError(t, err)
	assert.True(t, format.IsRawJSON)
	assert.Contains(t, string(msg), "2.0")

	// Reader error on raw JSON line
	_, _, err = tr.ReadMessage(bufio.NewReader(io.MultiReader(strings.NewReader("{"), boundaryFailReader{err: errors.New("io boom")})))
	require.Error(t, err)

	// Content-Length edge errors
	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"eof_mid_header", "Content-Length: 5", "EOF"},
		{"non_header_first_line", "garbage\r\n\r\n", "malformed JSON"},
		{"invalid_first_header_key", "X-Other: 1\r\n\r\n", "malformed JSON"},
		{"non_header_second_line_missing_cl", "Content-Type: text/plain\r\nnot-a-header\r\n\r\n", "missing Content-Length"},
		{"invalid_cl_value", "Content-Length: nope\r\n\r\n", "invalid Content-Length"},
		{"truncated_body", "Content-Length: 10\r\n\r\nabc", "failed to read message body"},
		{"blank_line_eof_without_nl", "Content-Length: 2\r\n\n", "failed to read message body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := readContentLengthMessage(bufio.NewReader(strings.NewReader(tc.input)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestBoundary_MTLSExtractAccountFromSANURIAndResolve(t *testing.T) {
	t.Parallel()

	id, ok, err := extractAccountFromSANURI(nil)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, id)

	badURIs := []string{
		"zqk://account/acc1?q=1",
		"zqk://account/acc1#frag",
		"zqk://account/",
		"zqk://account/a/b",
		"spiffe:///account/acc1",
		"spiffe://trust/account/acc1?q=1",
		"spiffe://trust/account/acc1/extra",
		"spiffe://trust/account/ ",
	}
	for _, raw := range badURIs {
		u, parseErr := url.Parse(raw)
		require.NoError(t, parseErr)
		_, _, err := extractAccountFromSANURI(u)
		require.Error(t, err, "expected error for %s", raw)
	}

	ignoredURIs := []string{
		"zqk://other/acc1",
		"spiffe://trust/",
		"spiffe://trust/workload/foo",
		"https://example.com/account/acc1",
	}
	for _, raw := range ignoredURIs {
		u, parseErr := url.Parse(raw)
		require.NoError(t, parseErr)
		_, ok, err := extractAccountFromSANURI(u)
		require.NoError(t, err)
		assert.False(t, ok)
	}

	// resolveVerifiedMTLSAccount error branches
	s := NewServer()
	_, _, _, err = s.resolveVerifiedMTLSAccount("ACC-1", "")
	require.Error(t, err)
	_, _, _, err = s.resolveVerifiedMTLSAccount("   ", t.TempDir())
	require.Error(t, err)
	_, _, _, err = s.resolveVerifiedMTLSAccount("unknown@example.com", t.TempDir())
	require.Error(t, err)
}

func TestBoundary_UnixPermissionsHasFieldAccess(t *testing.T) {
	t.Parallel()

	fpPerm := &FieldPermission{
		Permission: ReadWriteExec,
		Requires:   []string{"permission:read:confidential"},
	}
	assert.True(t, fpPerm.HasFieldAccess(true, "read", &pkgctx.SecurityContext{Permissions: []string{"read:confidential"}}))
	assert.True(t, fpPerm.HasFieldAccess(true, "read", &pkgctx.SecurityContext{Permissions: []string{"*"}}))
	assert.False(t, fpPerm.HasFieldAccess(true, "read", &pkgctx.SecurityContext{Permissions: []string{"read:public"}}))
	assert.False(t, fpPerm.HasFieldAccess(true, "read", "invalid-secctx-type"))

	fpAccess := &FieldPermission{
		Permission: ReadWriteExec,
		Requires:   []string{"access:confidential"},
	}
	assert.True(t, fpAccess.HasFieldAccess(true, "read", map[string]any{
		objects.FieldKeyPermissions: []string{"access:*"},
	}))
	assert.False(t, fpAccess.HasFieldAccess(true, "read", map[string]any{
		objects.FieldKeyPermissions: []string{"access:public"},
	}))

	fpPublic := &FieldPermission{Permission: ReadOnly}
	assert.True(t, fpPublic.HasFieldAccess(false, "read", nil))
	assert.False(t, fpPublic.HasFieldAccess(false, "write", nil))
}

func TestBoundary_ToolsSandboxHighRiskWorkDirStageAndTerminate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()

	// isHighRiskBashCommand reading dynamic tokens from storageProvider
	s := NewServer()
	s.storageProvider = &boundaryStubStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			if id == highRiskBashPolicyID {
				return map[string]any{objects.FieldKeyBody: `["git push", "danger_cmd"]`}, nil
			}
			return nil, errors.New("not found")
		},
	}
	assert.True(t, s.isHighRiskBashCommand(ctx, "git push origin main"))
	assert.True(t, s.isHighRiskBashCommand(ctx, "echo ok && danger_cmd now"))
	assert.False(t, s.isHighRiskBashCommand(ctx, "go test ./..."))

	// resolveSandboxBashWorkDir: existing dir, nonexistent dir fallback, escaping dir
	subDir := filepath.Join(root, "sub")
	require.NoError(t, fileutil.EnsureDir(subDir))
	dir, msg, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": "sub"})
	require.NoError(t, err)
	assert.Equal(t, subDir, dir)
	assert.Empty(t, msg)

	dir, msg, err = resolveSandboxBashWorkDir(root, map[string]any{"dir": "missing-sub"})
	require.NoError(t, err)
	assert.Empty(t, dir)
	assert.Contains(t, msg, "falling back")

	_, _, err = resolveSandboxBashWorkDir(root, map[string]any{"dir": "../../etc"})
	require.Error(t, err)

	// stageHighRiskBashCommand success and failure
	staged, err := stageHighRiskBashCommand(root, "rm -rf /tmp/foo")
	require.NoError(t, err)
	assert.Contains(t, staged, "HIGH-RISK COMMAND BLOCKED")

	// terminateStartedSandboxCmds with started sleeper process
	cmd := testkit.ManagedCommand(t, t.Context(), "sleep", "5")
	require.NoError(t, cmd.Start())
	terminateStartedSandboxCmds([]*exec.Cmd{testkit.ManagedCommand(t, t.Context(), "true"), cmd})
	if waitErr := cmd.Wait(); waitErr == nil {
		t.Log("sleep exited cleanly after terminate")
	}
}

func TestBoundary_QueryIndexSourceAndPopulate(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	s := newBoundaryServerRoot(root, false, false)
	s.storageProvider = &boundaryStubStorage{
		root: root,
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ any) (any, error) {
			return map[string]any{
				"objects": []map[string]any{
					{objects.FieldKeyID: "BLI-QRY-1", objects.FieldKeyKind: objects.KindBacklogItem, "title": "Query item"},
				},
			}, nil
		},
	}

	// SingleIDLookup with explicit kind
	astExplicit, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.id = "BLI-QRY-1" RETURN b`)
	require.NoError(t, err)
	idx := loadMCPQueryIndex(t.Context(), s, astExplicit, []string{objects.KindBacklogItem}, []string{objects.KindBacklogItem})
	require.NotNil(t, idx)

	// SingleIDLookup inferring kind from ID
	astInferred, err := traversal.ParseZPARQL(`MATCH (b) WHERE b.id = "BLI-QRY-1" RETURN b`)
	require.NoError(t, err)
	idx2 := loadMCPQueryIndex(t.Context(), s, astInferred, nil, []string{objects.KindBacklogItem})
	require.NotNil(t, idx2)

	// populateQueryIndexFromServer with wildcard AST (no kind)
	astWild, err := traversal.ParseZPARQL(`MATCH (n) RETURN n`)
	require.NoError(t, err)
	idx3 := populateQueryIndexFromServer(t.Context(), s, astWild)
	require.NotNil(t, idx3)
}

func TestBoundary_ServerTraceAndLifecycleTraceLogging(t *testing.T) {
	// Sequential: uses t.Setenv on ZQK_MCP_TRACE / ZQK_MCP_TRACE_FILE
	t.Setenv(zqkenv.MCPTrace().Name(), "1")
	t.Setenv(zqkenv.MCPTraceFile().Name(), "")

	root := t.TempDir()
	falseVal := false

	// 1. openTraceWriter: non-rolling success
	cfg := &ServerConfig{}
	cfg.MCPServer.Trace.Enabled = true
	cfg.MCPServer.Trace.File = "logs/nonrolling.log"
	cfg.MCPServer.Trace.Rolling.Enabled = &falseVal
	w, closer := openTraceWriter(cfg, root)
	require.NotNil(t, closer)
	require.NoError(t, closer.Close())
	assert.NotEqual(t, os.Stderr, w)

	// 2. openTraceWriter: rolling failure when parent is a file
	blocker := filepath.Join(root, "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	cfgRollErr := &ServerConfig{}
	cfgRollErr.MCPServer.Trace.File = filepath.Join(blocker, "trace.log")
	wErr, cErr := openTraceWriter(cfgRollErr, root)
	assert.Equal(t, os.Stderr, wErr)
	assert.Nil(t, cErr)

	// 3. openTraceWriter: non-rolling dir creation failure + open file failure (dir at target path)
	cfgDirErr := &ServerConfig{}
	cfgDirErr.MCPServer.Trace.File = filepath.Join(blocker, "trace.log")
	cfgDirErr.MCPServer.Trace.Rolling.Enabled = &falseVal
	wDirErr, cDirErr := openTraceWriter(cfgDirErr, root)
	assert.Equal(t, os.Stderr, wDirErr)
	assert.Nil(t, cDirErr)

	dirTarget := filepath.Join(root, "trace-as-dir")
	require.NoError(t, fileutil.EnsureDir(dirTarget))
	cfgOpenErr := &ServerConfig{}
	cfgOpenErr.MCPServer.Trace.File = dirTarget
	cfgOpenErr.MCPServer.Trace.Rolling.Enabled = &falseVal
	wOpenErr, cOpenErr := openTraceWriter(cfgOpenErr, root)
	assert.Equal(t, os.Stderr, wOpenErr)
	assert.Nil(t, cOpenErr)

	// 4. openClientSpecificTraceWriter: empty projectRoot fallback + rolling/non-rolling errors
	s := newBoundaryServerRoot("", false, false)
	wTmp, cTmp := s.openClientSpecificTraceWriter("agent/1:test", nil, "")
	if cTmp != nil {
		boundaryDiscardErr(cTmp.Close())
	}
	assert.NotNil(t, wTmp)

	wCliRollErr, cRollErr := s.openClientSpecificTraceWriter("agent1", cfgRollErr, root)
	assert.Equal(t, os.Stderr, wCliRollErr)
	assert.Nil(t, cRollErr)
	wCliDirErr, cDirErr := s.openClientSpecificTraceWriter("agent1", cfgDirErr, root)
	assert.Equal(t, os.Stderr, wCliDirErr)
	assert.Nil(t, cDirErr)

	// 5. ServerLifecycleBuilder.InitializeTraceLogging with trace enabled
	s.SetProjectRoot(root)
	b := NewServerLifecycleBuilder(s)
	b.config = cfg
	b.InitializeTraceLogging()
	if b.traceCloser != nil {
		boundaryDiscardErr(b.traceCloser.Close())
	}
}

func TestBoundary_UpdateKeystoreEntryAndStrategyStatus(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	s := NewServer()
	require.Error(t, s.updateKeystoreEntry("", root, map[string]any{"x": 1}))

	// Place a CAS-hashed keystore entry inside keystore_entries/
	casHash := strings.Repeat("a", 64)
	entriesDir := authcred.KeystoreEntriesDirPath(root)
	require.NoError(t, fileutil.EnsureDir(entriesDir))
	casFile := filepath.Join(entriesDir, casHash+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(casFile, []byte("id: KEY-CAS-BOUNDARY\nkind: keystore_entry\nkey_type: api_key\n")))
	authcred.InvalidateKeystore(root)

	// No storageProvider updater -> safe no-op
	require.NoError(t, s.updateKeystoreEntry("KEY-CAS-BOUNDARY", root, map[string]any{"last_used_at": "now"}))

	// Read error
	s.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return nil, errors.New("read failed")
		},
	}
	require.Error(t, s.updateKeystoreEntry("KEY-CAS-BOUNDARY", root, map[string]any{"a": 1}))

	// Nil entry returned
	s.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return nil, nil
		},
	}
	require.Error(t, s.updateKeystoreEntry("KEY-CAS-BOUNDARY", root, map[string]any{"a": 1}))

	// Update error
	s.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{"id": "KEY-CAS-BOUNDARY"}, nil
		},
		updateFn: func(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
			return errors.New("update failed")
		},
	}
	require.Error(t, s.updateKeystoreEntry("KEY-CAS-BOUNDARY", root, map[string]any{"a": 1}))

	// Update success
	var updatedObj map[string]any
	s.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{"id": "KEY-CAS-BOUNDARY"}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, obj map[string]any) error {
			updatedObj = obj
			return nil
		},
	}
	require.NoError(t, s.updateKeystoreEntry("KEY-CAS-BOUNDARY", root, map[string]any{"note": "updated"}))
	assert.Equal(t, "updated", updatedObj["note"])
}

func TestBoundary_MessageProcessorSendResponseParseErrorAndGuards(t *testing.T) {
	t.Parallel()

	s := NewServer()
	s.traceWriter = &bytes.Buffer{}
	tr := NewDefaultTransport()
	mp := NewMessageProcessor(s, nil, tr)
	fmtRaw := &MessageFormat{IsRawJSON: true}

	// 1. sendResponse marshal failure
	badResp := &JSONRPCResponse{JSONRPC: JSONRPCVersion, ID: 1, Result: make(chan int)}
	require.Error(t, mp.sendResponse(badResp, fmtRaw, bufio.NewWriter(&bytes.Buffer{}), nil))

	// 2. Direct write with broken pipe EPIPE
	epipeWriter := bufio.NewWriterSize(boundaryFailWriter{err: syscall.EPIPE}, 16)
	okResp := NewResponse(2)
	okResp.Result = map[string]any{"ok": true}
	err := mp.sendResponse(okResp, fmtRaw, epipeWriter, nil)
	require.Error(t, err)

	// 3. Inactive queue fallback -> direct write success + EPIPE + non-pipe error
	var okBuf bytes.Buffer
	okWriter := bufio.NewWriter(&okBuf)
	inactiveQ := NewMessageQueue(okWriter, fmtRaw, QueueConfig{MaxQueueSize: 1, DropWhenFull: true})
	inactiveQ.Stop()
	s.writerQueues[okWriter] = inactiveQ
	called := false
	require.NoError(t, mp.sendResponse(okResp, fmtRaw, okWriter, func() { called = true }))
	assert.True(t, called)

	epipeQ := NewMessageQueue(epipeWriter, fmtRaw, QueueConfig{MaxQueueSize: 1, DropWhenFull: true})
	epipeQ.Stop()
	s.writerQueues[epipeWriter] = epipeQ
	require.Error(t, mp.sendResponse(okResp, fmtRaw, epipeWriter, nil))

	otherErrWriter := bufio.NewWriterSize(boundaryFailWriter{err: errors.New("disk io err")}, 16)
	otherQ := NewMessageQueue(otherErrWriter, fmtRaw, QueueConfig{MaxQueueSize: 1, DropWhenFull: true})
	otherQ.Stop()
	s.writerQueues[otherErrWriter] = otherQ
	require.Error(t, mp.sendResponse(okResp, fmtRaw, otherErrWriter, nil))

	// 4. handleParseError: inactive queue fallback (success & write err) + no-queue write err
	require.NoError(t, mp.handleParseError(errors.New("bad json"), fmtRaw, okWriter))
	require.Error(t, mp.handleParseError(errors.New("bad json"), fmtRaw, otherErrWriter))
	noQErrWriter := bufio.NewWriterSize(boundaryFailWriter{err: errors.New("write err")}, 16)
	require.Error(t, mp.handleParseError(errors.New("bad json"), fmtRaw, noQErrWriter))

	// 5. checkRequestGuards rate limit exceeded with PerAccount + connState
	sRL := NewServer()
	cfg := &ServerConfig{}
	cfg.MCPServer.RateLimit.PerAccount = true
	sRL.SetConfig(cfg)
	sRL.SetRateLimiter(boundaryRateLimiter{allow: false})
	mpRL := NewMessageProcessor(sRL, nil, tr)
	mpRL.connState = newMCPConnectionState()
	mpRL.connState.setSecurityContext(pkgctx.NewSecurityContext("ACC-RL-1", nil, nil))
	var rlOut bytes.Buffer
	blocked, err := mpRL.checkRequestGuards(&JSONRPCRequest{ID: 9, Method: "tools/list"}, fmtRaw, bufio.NewWriter(&rlOut))
	require.NoError(t, err)
	assert.True(t, blocked)
	assert.Contains(t, rlOut.String(), "rate limit exceeded")
}

func TestBoundary_MCPMetricsRouterAndRolePromptRenderers(t *testing.T) {
	t.Parallel()

	// MCPMetricsRouter with fallback interface (eventContextWithFields) + nil data
	router := NewMCPMetricsRouter(NewMCPMetrics())
	require.NoError(t, router.Emit(context.Background(), boundaryPartialEventCtx{
		opType:   "mcp_tool_call",
		duration: time.Millisecond,
		data:     &MCPEventData{MetricsData: map[string]any{"tool_name": "zqk_status"}},
	}))
	require.NoError(t, router.Emit(context.Background(), boundaryPartialEventCtx{
		opType: "mcp_tool_call",
		data:   nil,
	}))

	// RolePromptRenderer.renderTemplate with read-only perms, responsibilities, privileges, restrictions, custom vars, tool ref
	renderer := NewRolePromptRenderer(nil, nil, nil)
	guidance := &RoleGuidance{
		Description:    "Auditor role",
		InfluenceLevel: "advisory",
		Permissions:    []string{"read:goal"},
		Responsibilities: []RoleResponsibility{
			{Description: "Audit artifacts"},
		},
		Privileges:   []string{"Inspect traces"},
		Restrictions: []string{"No writes"},
		PromptTemplates: map[string]RolePromptTemplate{
			"welcome": {
				Content:   "{{role}}|{{write_permissions}}|{{responsibilities}}|{{privileges}}|{{restrictions}}|{{custom_k}}|{{tool:system_status}}",
				Variables: map[string]string{"custom_k": "custom_v"},
			},
		},
	}
	rendered := renderer.renderTemplate(guidance.PromptTemplates["welcome"].Content, guidance, "auditor", "welcome")
	assert.Contains(t, rendered, "none (read-only access)")
	assert.Contains(t, rendered, "Audit artifacts")
	assert.Contains(t, rendered, "Inspect traces")
	assert.Contains(t, rendered, "No writes")
	assert.Contains(t, rendered, "custom_v")

	// RoleAwarePromptGenerator: appendBigPictureWorkflowPolicies + generatePermissionsFromRoleObjects
	gen := NewRoleAwarePromptGenerator(&ProjectContext{
		Workflows: &WorkflowsContext{
			GitBranchPolicy: &PolicySummary{ID: "POL-1", Title: "Branch", PolicyType: "workflow", Body: "branch body"},
			PRPolicy:        &PolicySummary{ID: "POL-2", Title: "PR", PolicyType: "workflow", Body: "pr body"},
			CommitPolicy:    &PolicySummary{ID: "POL-3", Title: "Commit", PolicyType: "workflow", Body: "commit body"},
		},
	}, []string{"developer"})
	parts := gen.appendBigPictureWorkflowPolicies(nil)
	joined := strings.Join(parts, "")
	assert.Contains(t, joined, "POL-1")
	assert.Contains(t, joined, "POL-2")
	assert.Contains(t, joined, "POL-3")

	roleObj := map[string]any{
		"id":          "developer",
		"role_id":     "developer",
		"name":        "developer",
		"permissions": []any{"read:goal", "write:backlog_item", "delete:backlog_item", "execute:test", "custom:op"},
	}
	stubRoleStore := &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return roleObj, nil
		},
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return map[string]any{"objects": []map[string]any{roleObj}}, nil
		},
	}
	genWithStore := gen.WithStorageProvider(stubRoleStore)
	genWithStore.guidanceGenerator = NewRoleGuidanceGenerator(stubRoleStore)
	genWithStore.secCtx = pkgctx.NewSecurityContext("ACC-DEV", []string{"developer"}, []string{"*"})
	permText := genWithStore.generatePermissionsFromRoleObjects()
	assert.Contains(t, permText, "Developer Access")
	assert.Contains(t, permText, "execute:test")
	assert.Contains(t, permText, "custom:op")
}

func TestBoundary_BuildRoleAwarePromptGeneratorAndEventWriter(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot(t.TempDir(), false, false)
	s.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return map[string]any{
				"objects": []map[string]any{{
					objects.FieldKeyID:                 "TASK-1",
					objects.FieldKeyAssigneePersonaRef: "PER-DEV",
				}},
			}, nil
		},
	}
	gen := s.buildRoleAwarePromptGenerator(t.Context(), []string{"developer"}, map[string]any{"agent_task_id": "TASK-1"})
	require.NotNil(t, gen)

	// List error still returns generator cleanly
	s.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return nil, errors.New("list error")
		},
	}
	require.NotNil(t, s.buildRoleAwarePromptGenerator(t.Context(), []string{"developer"}, map[string]any{"agent_task_id": "TASK-1"}))

	// makeEventSubscriberWriteFunc: client queue, bindWriter queue, transportWriter direct write
	fmtRaw := &MessageFormat{IsRawJSON: true}
	var buf bytes.Buffer
	s.transportFormat = fmtRaw
	s.transportWriter = bufio.NewWriter(&buf)
	writeFn := s.makeEventSubscriberWriteFunc("missing", "", nil)
	require.NoError(t, writeFn([]byte(`{"jsonrpc":"2.0","method":"notifications/event"}`)))
	assert.Contains(t, buf.String(), "notifications/event")

	qW := bufio.NewWriter(io.Discard)
	q := s.queueForWriter(qW, fmtRaw)
	defer q.Stop()
	writeViaBind := s.makeEventSubscriberWriteFunc("missing", "", qW)
	require.NoError(t, writeViaBind([]byte(`{"jsonrpc":"2.0","method":"notifications/event"}`)))

	s.clients["ev-cli"] = &ClientConnection{ID: "ev-cli", Writer: qW, Format: fmtRaw, Queue: q}
	writeViaClient := s.makeEventSubscriberWriteFunc("ev-cli", "", nil)
	require.NoError(t, writeViaClient([]byte(`{"jsonrpc":"2.0","method":"notifications/event"}`)))
}

func TestBoundary_GraphConnectionProgressAndRelated(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	conn := &boundaryGraphConn{
		nodes: map[string]*provider.Node{
			"N-ROOT": {ID: "N-ROOT", Properties: map[string]any{"status": "in_progress"}},
			"N-OUT1": {ID: "N-OUT1", Properties: map[string]any{"status": "in_progress"}},
			"N-OUT2": {ID: "N-OUT2", Properties: map[string]any{"status": "blocked"}},
			"N-IN1":  {ID: "N-IN1", Properties: map[string]any{"status": "complete"}},
			"N-IN2":  {ID: "N-IN2", Properties: map[string]any{"status": "in_progress"}},
			"N-IN3":  {ID: "N-IN3", Properties: map[string]any{"status": "blocked"}},
			"N-IN4":  {ID: "N-IN4", Properties: map[string]any{"status": "complete"}},
		},
		edges: []*provider.Edge{
			{FromID: "N-ROOT", ToID: "N-OUT1", Type: "CONTAINS"},
			{FromID: "N-ROOT", ToID: "N-OUT2", Type: "CONTAINS"},
			{FromID: "N-IN1", ToID: "N-ROOT", Type: "BELONGS_TO"},
			{FromID: "N-IN2", ToID: "N-ROOT", Type: "BELONGS_TO"},
			{FromID: "N-IN3", ToID: "N-ROOT", Type: "BELONGS_TO"},
			{FromID: "N-IN4", ToID: "N-IN1", Type: "BELONGS_TO"},
		},
		errOn: map[string]error{"N-ERR": errors.New("db error")},
	}

	_, err := calculateProgressForNode(ctx, conn, "N-ERR")
	require.Error(t, err)

	prog, err := calculateProgressForNode(ctx, conn, "N-ROOT")
	require.NoError(t, err)
	assert.Equal(t, 5, prog[graphMapKeyChildCount])
	assert.Equal(t, 1, prog[graphMapKeyCompleteCount])
	assert.Equal(t, 2, prog[graphMapKeyInProgressCount])
	assert.Equal(t, 2, prog[graphMapKeyBlockedCount])

	// findRelatedNodesWithDepth: error, nil node, multi-hop incoming/outgoing, canceled timeout
	_, err = findRelatedNodesWithDepth(ctx, conn, "N-ERR", 2, 5)
	require.Error(t, err)
	_, err = findRelatedNodesWithDepth(ctx, conn, "N-MISSING", 2, 5)
	require.Error(t, err)

	related, err := findRelatedNodesWithDepth(ctx, conn, "N-ROOT", 2, 5)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(related), 5)

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = findRelatedNodesWithDepth(cancelCtx, conn, "N-ROOT", 2, 5)
	require.Error(t, err)
}

func TestBoundary_CLIOntologyJSONLDWithPersistedMetrics(t *testing.T) {
	// Sequential: changes working directory to temp project root with persisted metrics
	_ = withBoundaryTempCwd(t)

	metricsPath := filepath.Join(paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(metricsPath)))
	store, err := pkgcli.NewFileMetricsStore(metricsPath)
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.RecordCommandExecution(&pkgcli.CommandMetric{
		Command:       "object list",
		NormalizedCmd: "object list",
		Duration:      15 * time.Millisecond,
		StartTime:     now,
		EndTime:       now.Add(15 * time.Millisecond),
		Success:       true,
		Timestamp:     now,
	}))
	require.NoError(t, store.RecordCommandExecution(&pkgcli.CommandMetric{
		Command:       "object list",
		NormalizedCmd: "object list",
		Duration:      25 * time.Millisecond,
		StartTime:     now,
		EndTime:       now.Add(25 * time.Millisecond),
		Success:       false,
		ExitCode:      1,
		Timestamp:     now,
	}))
	store.WaitForFlushes()
	require.NoError(t, store.Save())

	rootCmd := &cobra.Command{Use: "zqk"}
	objCmd := &cobra.Command{Use: "object", Short: "Manage objects"}
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List objects",
		Long:  "List objects in kernel",
		Run:   func(*cobra.Command, []string) {},
	}
	listCmd.Flags().StringP("kind", "k", "goal", "Object kind")
	objCmd.AddCommand(listCmd)
	rootCmd.AddCommand(objCmd)

	ont, err := ConvertCommandTreeToJSONLD(rootCmd, true)
	require.NoError(t, err)
	require.NotNil(t, ont.Metrics)
	assert.Equal(t, 2, ont.Metrics.TotalExecutions)
	assert.Equal(t, 1, ont.Metrics.TotalFailures)
}

func TestBoundary_ServerToolExecutionOutcomeAndClientID(t *testing.T) {
	t.Parallel()

	s := NewServer()
	assert.Empty(t, s.resolveToolErrorClientID())

	s.clientID = "cli-fallback"
	assert.Equal(t, "cli-fallback", s.resolveToolErrorClientID())

	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-1", []string{"developer"}, []string{"read:*"}))
	assert.Contains(t, s.resolveToolErrorClientID(), "cli-fallback")

	s.reportCLIToolOutcome("zqk_test", "system status", nil)
	s.reportCLIToolOutcome("zqk_test", "system status", errors.New("minor failure"))
	s.reportCLIToolOutcome("zqk_test", "system status", errors.New("database connection failed: fatal"))
}

func TestBoundary_ProxyDaemonRPCInitializePublishAndQuery(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Happy path + missing subscriberCount + wrong type + RPC error
	addrOK := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(line, &req) != nil {
				return
			}
			method, _ := req["method"].(string)
			switch method {
			case "initialize":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`)
			case "events/list":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":2,"result":{"subscriberCount":3}}`)
			case "system/diagnostics":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"diag denied"}}`)
			case "notifications/event":
				return
			}
		}
	})

	p := NewProxyDaemon(addrOK, newBoundaryDiscardLogger())
	cnt, err := p.QueryEventsSubscriberCount(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, cnt)

	_, err = p.QueryDiagnostics(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "diag denied")

	require.NoError(t, p.PublishDaemonEvent(ctx, "wake", "agent-1", "ev-1"))

	// 2. Unexpected subscriberCount type & missing subscriberCount
	addrBadType := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		replyTwoStageRPC(bufio.NewReader(conn), conn, `{"jsonrpc":"2.0","id":2,"result":{"subscriberCount":"bad"}}`)
	})
	_, err = NewProxyDaemon(addrBadType, newBoundaryDiscardLogger()).QueryEventsSubscriberCount(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected type")

	addrMissing := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		replyTwoStageRPC(bufio.NewReader(conn), conn, `{"jsonrpc":"2.0","id":2,"result":{}}`)
	})
	_, err = NewProxyDaemon(addrMissing, newBoundaryDiscardLogger()).QueryEventsSubscriberCount(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing subscriberCount")
}

func TestBoundary_ToolsObserverAndChatResponder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Observer guidance with fallback key ("issue") and all guidance branches
	res, err := handleObserverRequestGuidanceForAgent(context.Background(), root, "agent-obs", map[string]any{
		"issue":   "where is deliverable, permission denied, find symbol function",
		"task_id": "TASK-OBS-1",
		"context": "code review",
	})
	require.NoError(t, err)
	out := res.(string)
	assert.Contains(t, out, "Deliverable & File Guidance")
	assert.Contains(t, out, "Permission & Scope Guidance")
	assert.Contains(t, out, "AST Discovery Guidance")

	// pollChatResponderEvent boundaries
	sz, msg, found := pollChatResponderEvent(filepath.Join(root, "does-not-exist.jsonl"), 0)
	assert.False(t, found)
	assert.Equal(t, int64(0), sz)
	assert.Empty(t, msg)

	evFile := filepath.Join(root, "feed.jsonl")
	require.NoError(t, fileutil.WriteStandardFile(evFile, []byte("not-json\n{\"sender\":\"other\",\"message\":\"hi\"}\n")))
	sz2, _, found2 := pollChatResponderEvent(evFile, 0)
	assert.False(t, found2)
	assert.Greater(t, sz2, int64(0))

	// Same size -> no read
	_, _, foundSame := pollChatResponderEvent(evFile, sz2)
	assert.False(t, foundSame)

	// Append chat_responder reply
	replyLine := `{"sender":"chat_responder","message":"swarm reply"}` + "\n"
	f, err := fileutil.OpenFile(evFile, fileutil.O_APPEND|fileutil.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(replyLine)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, replyMsg, foundReply := pollChatResponderEvent(evFile, sz2)
	assert.True(t, foundReply)
	assert.Equal(t, "swarm reply", replyMsg)
}

func TestBoundary_RegisterOnboardingPromptsSpecFileAndPanicFallback(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	specPath := filepath.Join(root, paths.ProjectDataDir, paths.MCPDir, "specs", "onboarding_prompts.yaml")
	require.NoError(t, ExportPromptsToSpec(specPath))

	s := NewServer()
	s.SetProjectRoot(root)
	RegisterOnboardingPrompts(s)
	assert.NotEmpty(t, s.ListPrompts())

	// Also exercise panic recovery in RegisterOnboardingPrompts when storageProvider panics
	sPanic := NewServer()
	sPanic.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			panic("simulated storage panic")
		},
	}
	RegisterOnboardingPrompts(sPanic)
	assert.NotEmpty(t, sPanic.ListPrompts())
}

func TestBoundary_DoctorProbeLineAndPipelinedStdio(t *testing.T) {
	t.Parallel()

	// handleDoctorProbeLine: malformed JSON, notification (no id), null id, RPC error, init, tools bad/good
	var rr doctorProbeReadResult
	assert.True(t, handleDoctorProbeLine([]byte("not-json"), &rr))
	assert.True(t, rr.hasDiagnostic)

	rr = doctorProbeReadResult{}
	assert.False(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","method":"notifications/log"}`), &rr))
	assert.False(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":null,"result":{}}`), &rr))

	assert.True(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"bad"}}`), &rr))
	assert.Contains(t, rr.err.Error(), "JSON-RPC error")

	rr = doctorProbeReadResult{}
	assert.False(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":1,"result":"not-an-object"}`), &rr))
	assert.True(t, rr.gotInit)
	assert.True(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":2,"result":"not-an-object"}`), &rr))
	assert.Contains(t, rr.err.Error(), "decode tools/list")

	rr = doctorProbeReadResult{}
	assert.False(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"zqk","version":"1.0"}}}`), &rr))
	assert.True(t, handleDoctorProbeLine([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"t1"}]}}`), &rr))
	assert.Equal(t, 1, rr.toolCount)

	// runPipelinedStdioProbe: canceled parent, spawn failure, custom Cwd early EOF, timeout
	root := t.TempDir()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	skipped := runPipelinedStdioProbe(cancelCtx, 0, root, "test-client", mcpServerConfig{Command: "true"}, time.Second)
	assert.True(t, skipped.Skipped)

	spawnFail := runPipelinedStdioProbe(context.Background(), 1, root, "test-client", mcpServerConfig{
		Command: filepath.Join(root, "does-not-exist-bin"),
		Cwd:     root,
	}, time.Second)
	assert.Contains(t, spawnFail.Error, "spawn failed")

	earlyEOF := runPipelinedStdioProbe(context.Background(), 2, root, "test-client", mcpServerConfig{
		Command: "true",
		Cwd:     root,
	}, time.Second)
	assert.NotEmpty(t, earlyEOF.Error)

	timedOut := runPipelinedStdioProbe(context.Background(), 3, root, "test-client", mcpServerConfig{
		Command: "sleep",
		Args:    []string{"5"},
	}, 40*time.Millisecond)
	assert.Contains(t, timedOut.Error, "timed out")
}

func TestBoundary_InstallVendorMapAndAutoInstall(t *testing.T) {
	t.Parallel()

	vendors := mapVendorIDsToAdapterVendors([]string{
		"claude_code", "ide", "cursor", "cline", "roo_code",
		"zed", "continue", "aider", "windsurf", "gemini", "unknown",
	})
	for _, want := range []string{"anthropic", "generic", "cursor", "cline", "roo_code", "zed", "continue", "aider", "codeium", "google"} {
		_, ok := vendors[want]
		assert.True(t, ok, "missing mapped vendor %s", want)
	}

	root := t.TempDir()
	logger := newBoundaryDiscardLogger()

	dryRes, err := AutoInstallWithOptions(root, false, true, logger)
	require.NoError(t, err)
	assert.NotEmpty(t, dryRes.Targets)

	// Block one workspace config path with a directory to exercise failed install reporting
	cursorCfg := filepath.Join(root, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(cursorCfg))
	liveRes, err := AutoInstallWithOptions(root, false, false, logger)
	require.NoError(t, err)
	assert.NotEmpty(t, liveRes.Targets)
}

func TestBoundary_PruneConfigFileAndStaleEntries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	liveRoot := filepath.Join(root, "live-project")
	require.NoError(t, fileutil.EnsureDir(liveRoot))
	missingRoot := filepath.Join(root, "deleted-project")

	// Empty file, invalid JSON, missing mcpServers, non-object mcpServers
	for name, content := range map[string]string{
		"empty.json":       "   ",
		"bad.json":         "{not-json",
		"no-servers.json":  `{"other":1}`,
		"bad-servers.json": `{"mcpServers":123}`,
	} {
		p := filepath.Join(root, name)
		require.NoError(t, fileutil.WriteStandardFile(p, []byte(content)))
		res, pruned, err := pruneConfigFile(name, p, root, true)
		require.NoError(t, err)
		assert.NotNil(t, res)
		assert.Empty(t, pruned)
	}

	// Mixed entries: malformed entry, non-ZQK, ZQK without pin, ZQK live pin, ZQK stale pin
	mixed := map[string]any{
		"mcpServers": map[string]any{
			"malformed": "not-an-object",
			"other_srv": map[string]any{"command": "npx", "args": []string{"other"}},
			"zqk_nopin": map[string]any{"command": "zqk", "env": map[string]string{"ZQK_MANAGED": "1"}},
			"zqk_live":  map[string]any{"command": "zqk", "env": map[string]string{"ZQK_MANAGED": "1", "ZQK_PROJECT_ROOT": liveRoot}},
			"zqk_stale": map[string]any{"command": "zqk", "env": map[string]string{"ZQK_MANAGED": "1", "ZQK_PROJECT_ROOT": missingRoot}},
		},
	}
	mixedBytes, err := json.MarshalIndent(mixed, "", "  ")
	require.NoError(t, err)
	cfgPath := filepath.Join(root, ".cursor", "mcp.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, mixedBytes))

	// Dry-run reports 1 pruned, 4 preserved without modifying file
	resDry, prunedDry, err := pruneConfigFile("Cursor", cfgPath, root, true)
	require.NoError(t, err)
	assert.Equal(t, 1, resDry.Pruned)
	assert.Equal(t, 4, resDry.Preserved)
	assert.False(t, resDry.Modified)
	assert.Len(t, prunedDry, 1)

	// Live PruneStaleEntries writes cleaned file
	report, err := PruneStaleEntries(PruneOptions{ProjectRoot: root, DryRun: false})
	require.NoError(t, err)
	assert.Equal(t, 1, report.PrunedCount)
}

func TestBoundary_ResourcesAndSchemaSpecFilesAndDiscovery(t *testing.T) {
	// Sequential: changes working directory to isolate relative mcp_specs/ discovery
	root := withBoundaryTempCwd(t)

	specDir := filepath.Join(root, "mcp_specs")
	require.NoError(t, fileutil.EnsureDir(specDir))

	// 1. Corrupt critical_resources.yaml & schema_resources.yaml -> load error branches
	critSpecPath := filepath.Join(specDir, "critical_resources.yaml")
	schemaSpecPath := filepath.Join(specDir, "schema_resources.yaml")
	require.NoError(t, fileutil.WriteStandardFile(critSpecPath, []byte(":::invalid-yaml")))
	require.NoError(t, fileutil.WriteStandardFile(schemaSpecPath, []byte(":::invalid-yaml")))

	s := newBoundaryServerRoot(root, true, false)
	_, err := getCriticalResourcesFromSpec(s)
	require.Error(t, err)
	RegisterCriticalResources(s)

	_, err = getSchemaResourcesFromSpec(s)
	require.Error(t, err)
	RegisterSchemaResources(s)

	// 2. Valid critical_resources.yaml + docs/architecture files -> RegisterCriticalResources + DiscoverAdditionalResources
	archDir := filepath.Join(root, paths.ProcessArchitectureDir)
	require.NoError(t, fileutil.EnsureDir(archDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archDir, "guide.md"), []byte("# Guide\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archDir, "._appledouble.md"), []byte("junk")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archDir, "critical.md"), []byte("# Critical\n")))

	validCritSpec := "name: critical_resources\nresources:\n" +
		"  - uri: file://" + filepath.ToSlash(filepath.Join(paths.ProcessArchitectureDir, "critical.md")) + "\n" +
		"    name: Critical Doc\n    description: Crit\n    mime_type: text/markdown\n" +
		"    category: docs\n    priority: high\n    tags: [core]\n    metadata:\n      tier: \"1\"\n" +
		"  - uri: file://docs/does-not-exist.md\n" +
		"    name: Optional Missing\n    description: Opt\n    mime_type: text/markdown\n"
	require.NoError(t, fileutil.WriteStandardFile(critSpecPath, []byte(validCritSpec)))

	validSchemaSpec := "name: schema_resources\nresources:\n" +
		"  - uri: schema://custom/test\n    name: Custom Schema\n    description: Test\n    mime_type: application/ld+json\n" +
		"    category: schema\n    priority: normal\n    tags: [schema]\n    metadata:\n      v: \"1\"\n" +
		"  - uri: file://ignored.txt\n    name: NonSchema\n    description: Ignored\n    mime_type: text/plain\n"
	require.NoError(t, fileutil.WriteStandardFile(schemaSpecPath, []byte(validSchemaSpec)))

	RegisterCriticalResources(s)
	DiscoverAdditionalResources(s)
	RegisterSchemaResources(s)
	assert.NotEmpty(t, s.resources)
}

func TestBoundary_ServerInitHelpersAuthCapsAndBootstrap(t *testing.T) {
	// Sequential: uses t.Setenv on ZQK_MCP_ACCOUNT_ID
	t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-ENV-BOUNDARY")

	root := t.TempDir()
	s := newBoundaryServerRoot(root, true, false)

	// 1. configureClientCapabilitiesWithContext: []any with non-strings, comma string, cfg fallback, connState
	cs := newMCPConnectionState()
	ctxWithCS := withMCPConnectionState(context.Background(), cs)
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.AllowedFormats = []string{"json"}
	s.SetConfig(cfg)

	s.configureClientCapabilitiesWithContext(ctxWithCS, InitializeParams{
		Capabilities: map[string]any{capabilityAllowedFormats: []any{123, "yaml"}},
	})
	assert.Equal(t, []string{"json"}, cs.getAllowedFormats())

	s.configureClientCapabilitiesWithContext(ctxWithCS, InitializeParams{
		Capabilities: map[string]any{capabilityAllowedFormats: "json, compact"},
	})
	assert.Equal(t, []string{"json"}, cs.getAllowedFormats())

	// 2. initializeSecurityContext with connState + pendingAuthSession failure
	pendID := s.createPendingAuthSession("client-1", "test-client")
	sec := s.initializeSecurityContext(ctxWithCS, map[string]any{
		clientInfoAccountID: "ACC-SEC-1",
		clientInfoSessionID: pendID,
	})
	require.NotNil(t, sec)

	// 3. applyStdioSessionAccount when CAS account index exists -> fail-closed Unauthenticated
	acctIdxPath := paths.AccountIndexPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(acctIdxPath)))
	require.NoError(t, fileutil.WriteStandardFile(acctIdxPath, []byte("{}\n")))
	_, _, err := s.applyStdioSessionAccount(root, "ACC-NONEXISTENT", map[string]any{})
	require.Error(t, err)

	// 4. handleAuthenticationFlow reading ZQK_MCP_ACCOUNT_ID from env
	envInitParams := InitializeParams{}
	envInitParams.ClientInfo.Name = "test-client"
	_, _, authErr := s.handleAuthenticationFlow(context.Background(), "cli-env", map[string]any{}, envInitParams)
	boundaryDiscardErr(authErr)

	// 5. runParallelToolAndResourceBootstrap with CLI tools enabled + storageProvider
	s.SetRootCommand(&cobra.Command{Use: "zqk"})
	s.storageProvider = &boundaryStubStorage{}
	s.runParallelToolAndResourceBootstrap(pkgctx.NewSystemSecurityContext())
}

func TestBoundary_MCPInterfaceAdapterErrorsAndConversions(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := NewServer()
	s.SetProjectRoot(t.TempDir())
	s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	adapter := NewMCPServerAdapter(s)

	// Initialize: unmarshalable Capabilities -> marshal error
	_, err := adapter.Initialize(ctx, &InitializeParams{
		Capabilities: map[string]any{"bad": make(chan int)},
	})
	require.Error(t, err)

	// Initialize: valid call with system account_id
	validInit := &InitializeParams{
		ProtocolVersion: "2024-11-05",
		Capabilities:    map[string]any{clientInfoAccountID: "ACC-TEST-ADAPTER"},
	}
	validInit.ClientInfo.Name = "adapter-test"
	validInit.ClientInfo.Version = "1.0"
	initRes, err := adapter.Initialize(ctx, validInit)
	require.NoError(t, err)
	require.NotNil(t, initRes)

	// ListTools, ListResources (with params), ListPrompts, ListRoots
	toolsRes, err := adapter.ListTools(ctx)
	require.NoError(t, err)
	require.NotNil(t, toolsRes)

	resList, err := adapter.ListResources(ctx, &ResourcesListParams{})
	require.NoError(t, err)
	require.NotNil(t, resList)

	promptsRes, err := adapter.ListPrompts(ctx)
	require.NoError(t, err)
	require.NotNil(t, promptsRes)

	rootsRes, err := adapter.ListRoots(ctx)
	require.NoError(t, err)
	require.NotNil(t, rootsRes)

	// CallTool: unmarshalable Arguments + missing tool error
	_, err = adapter.CallTool(ctx, &ToolCallParams{Name: "zqk_echo", Arguments: map[string]any{"bad": make(chan int)}})
	require.Error(t, err)
	_, err = adapter.CallTool(ctx, &ToolCallParams{Name: "nonexistent_tool_xyz"})
	require.Error(t, err)

	// GetResource & GetPrompt errors
	_, err = adapter.GetResource(ctx, &ResourceGetParams{URI: "file://does-not-exist"})
	require.Error(t, err)
	_, err = adapter.GetPrompt(ctx, &PromptGetParams{Name: "nonexistent_prompt_xyz"})
	require.Error(t, err)

	// SendLogMessage: canceled context + live context
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, adapter.SendLogMessage(cancelCtx, LogLevelInfo, "canceled", nil))
	require.NoError(t, adapter.SendLogMessage(ctx, LogLevelInfo, "live", nil))
}

func TestBoundary_ToolsCoreSurfaceFeedWakeAndExternal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	s := newBoundaryServerRoot(root, false, true)

	var capturedPath string
	var capturedArgs []string
	s.SetInProcessCLIRunner(func(_ context.Context, commandPath string, cmdArgs []string) (any, error) {
		capturedPath = commandPath
		capturedArgs = cmdArgs
		return map[string]any{"ok": true}, nil
	})

	// HandleFeedWake missing message -> elicitation error
	_, err := HandleFeedWake(t.Context(), s, map[string]any{"agent_id": "agent-1"})
	require.Error(t, err)

	// HandleFeedWake full flags: to_agent_id, await_peer_ack, no_wake
	res, err := HandleFeedWake(t.Context(), s, map[string]any{
		"agent_id":       "agent-1",
		"message":        "wake up",
		"to_agent_id":    "agent-2",
		"await_peer_ack": true,
		"no_wake":        true,
	})
	require.NoError(t, err)
	assert.NotNil(t, res)
	assert.Contains(t, capturedPath, "feed wake")
	assert.NotEmpty(t, capturedArgs)

	// resolveExternalToolPath boundaries (sandbox-relative existing file + outside-sandbox error + blank)
	p1, err := resolveExternalToolPath("README.md")
	require.NoError(t, err)
	assert.NotEmpty(t, p1)

	_, err = resolveExternalToolPath(filepath.Join(root, "outside.txt"))
	require.Error(t, err)
	_, err = resolveExternalToolPath("")
	require.Error(t, err)
}

func TestBoundary_ToolsSandboxReadWriteGuardBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// readGuardedWorkspaceFileWithRoot: missing, directory, credential denylist, symlink escape, valid file
	_, err := readGuardedWorkspaceFileWithRoot(root, "missing.txt")
	require.Error(t, err)

	subDir := filepath.Join(root, "adir")
	require.NoError(t, fileutil.EnsureDir(subDir))
	_, err = readGuardedWorkspaceFileWithRoot(root, "adir")
	require.Error(t, err)

	_, err = readGuardedWorkspaceFileWithRoot(root, ".env")
	require.Error(t, err)

	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, fileutil.WriteStandardFile(outside, []byte("secret")))
	linkPath := filepath.Join(root, "escape_link.txt")
	require.NoError(t, os.Symlink(outside, linkPath))
	_, err = readGuardedWorkspaceFileWithRoot(root, "escape_link.txt")
	require.Error(t, err)

	// writeGuardedWorkspaceFileWithRoot: traversal, protected CAS path, symlink escape, valid write
	require.Error(t, writeGuardedWorkspaceFileWithRoot(root, "../../outside.txt", "data"))
	require.Error(t, writeGuardedWorkspaceFileWithRoot(root, ".zqk/process/goals/GOAL-1.yaml", "id: GOAL-1"))
	require.Error(t, writeGuardedWorkspaceFileWithRoot(root, "escape_link.txt", "data"))
	require.NoError(t, writeGuardedWorkspaceFileWithRoot(root, "ok/new.txt", "hello"))
	got, err := readGuardedWorkspaceFileWithRoot(root, "ok/new.txt")
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))
}

func TestBoundary_ClientMetricsLoadAndUpdateClientID(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	metricsFile := filepath.Join(root, paths.ProjectDataDir, paths.MCPDir, "client_metrics.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(metricsFile)))
	require.NoError(t, fileutil.WriteStandardFile(metricsFile, []byte("{corrupt")))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, loadErr := NewClientMetricsStore(metricsFile, ctx)
	boundaryDiscardErr(loadErr)

	validFile := filepath.Join(root, paths.ProjectDataDir, paths.MCPDir, "client_metrics_valid.json")
	store, err := NewClientMetricsStore(validFile, ctx)
	require.NoError(t, err)
	require.NoError(t, store.RecordEvent("seq-1", "cli-old", "tool_call", map[string]any{"tool": "echo"}))
	boundaryDiscardErr(store.UpdateClientID("seq-1", "cli-new"))
	boundaryDiscardErr(store.UpdateClientID("seq-1", "cli-new"))
	boundaryDiscardErr(store.UpdateClientID("seq-missing", "cli-other"))
}

func TestBoundary_MCPSpecGeneratorAndHandlersGraphBoundaries(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot("", false, false)
	root := t.TempDir()
	gen := NewMCPSpecGenerator(s)

	require.Error(t, gen.GenerateFromSpec(&MCPSpec{}))
	require.NoError(t, gen.GenerateFromSpec(&MCPSpec{
		Name: "boundary-spec",
		Tools: []ToolSpec{{
			Name:        "boundary_tool",
			Description: "test",
			Properties:  map[string]PropertySpec{"arg": {Type: "string"}},
		}},
		Resources: []ResourceSpec{{
			URI:         "file://boundary.md",
			Name:        "boundary",
			Description: "test",
			MimeType:    "text/markdown",
		}},
		Prompts: []PromptSpec{{
			Name:        "boundary_prompt",
			Description: "test",
			Template:    "hello",
		}},
	}))

	loader := NewMCPSpecLoader()
	_, err := loader.LoadSpecs(filepath.Join(root, "does-not-exist.yaml"))
	require.Error(t, err)
	badSpec := filepath.Join(root, "bad.yaml")
	require.NoError(t, fileutil.WriteStandardFile(badSpec, []byte(":::bad")))
	_, err = loader.LoadSpecs(badSpec)
	require.Error(t, err)

	// HandleResolveReferences & HandleStateAwareQuery validation errors
	ctx := context.Background()
	_, err = HandleResolveReferences(ctx, map[string]any{})
	require.Error(t, err)
	_, err = HandleResolveReferences(ctx, map[string]any{"references": []any{}})
	require.Error(t, err)
	_, err = HandleStateAwareQuery(ctx, map[string]any{})
	require.Error(t, err)
	_, stateErr := HandleStateAwareQuery(ctx, map[string]any{"query_type": "active_items", "filters": map[string]any{"kind": "goal"}, "include_metrics": true})
	boundaryDiscardErr(stateErr)
}

type boundaryCloserErr struct{ err error }

func (c boundaryCloserErr) Close() error { return c.err }

type boundaryHandlerFunc func(ctx context.Context, method string, params json.RawMessage) (any, error)

func (f boundaryHandlerFunc) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return f(ctx, method, params)
}

type boundaryFlakyListener struct {
	net.Listener
	calls  int
	server *Server
}

func (l *boundaryFlakyListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 1 {
		return nil, errors.New("temporary accept err")
	}
	l.server.shutdownFlag.Store(1)
	return nil, errors.New("closed")
}

func (l *boundaryFlakyListener) Close() error { return nil }

func TestBoundary_ServeCoordinatorLoopReadErrorsAndContext(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot("", true, false)
	lb := NewServerLifecycleBuilder(s)
	lb.reader = bufio.NewReader(strings.NewReader(""))
	lb.writer = bufio.NewWriter(io.Discard)
	lb.trace = true
	lb.traceWriter = &bytes.Buffer{}
	lb.baseCtx = context.Background()

	sc := NewServeCoordinator(s, nil, lb)

	// 1. handleReadError: ErrMalformedJSON with nil processor -> returns nil
	require.NoError(t, sc.handleReadError(ErrMalformedJSON, nil, lb.writer, true, lb.traceWriter))

	// 2. handleReadError: real error in multiClient mode -> endConnectionOnly returns io.EOF
	s.multiClient.Store(true)
	err := sc.handleReadError(errors.New("wire corrupt"), nil, lb.writer, true, lb.traceWriter)
	assert.ErrorIs(t, err, io.EOF)

	// 3. handleReadError: real error in single-client mode -> shutdownSequence + returns wrapped error
	sSingle := NewServer()
	sSingle.traceWriter = &bytes.Buffer{}
	scSingle := NewServeCoordinator(sSingle, nil, lb)
	err = scSingle.handleReadError(errors.New("fatal read"), nil, lb.writer, true, lb.traceWriter)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read MCP request")

	// 4. ServeLoop when shutdownFlag already set -> exits immediately
	sShut := NewServer()
	sShut.shutdownFlag.Store(1)
	lbShut := NewServerLifecycleBuilder(sShut)
	lbShut.reader = bufio.NewReader(strings.NewReader(""))
	lbShut.writer = bufio.NewWriter(io.Discard)
	scShut := NewServeCoordinator(sShut, NewMessageProcessor(sShut, nil, NewDefaultTransport()), lbShut)
	require.NoError(t, scShut.ServeLoop())

	// 5. getValidServerContext: canceled context on iter 1 and iter 100 trace branch
	sCtx := NewServer()
	sCtx.traceWriter = &bytes.Buffer{}
	scCtx := NewServeCoordinator(sCtx, nil, lb)
	scCtx.loopIterationsTotal.Store(1)
	assert.Nil(t, scCtx.getValidServerContext(true, &bytes.Buffer{}))
	scCtx.loopIterationsTotal.Store(100)
	assert.Nil(t, scCtx.getValidServerContext(true, &bytes.Buffer{}))
}

func TestBoundary_ServerLifecycleErrorsNotificationsAndTCP(t *testing.T) {
	t.Parallel()

	// 1. cleanupShutdownSubsystems: operationTracker cancel, traceCloser err, transportWriter flush err
	s := newBoundaryServerRoot("", true, false)
	s.operationTracker = NewOperationTracker()
	opCtx, opCancel := s.operationTracker.StartOperation("op-1", "test", t.Context())
	defer opCancel()
	s.traceCloser = boundaryCloserErr{err: errors.New("close err")}
	s.transportWriter = bufio.NewWriterSize(boundaryFailWriter{err: errors.New("flush err")}, 16)
	_, wErr := s.transportWriter.WriteString("pending")
	boundaryDiscardErr(wErr)
	s.cleanupShutdownSubsystems()
	assert.Error(t, opCtx.Err())

	// 2. persistCriticalErrorTracker: empty root, blocked dir, corrupt existing JSON -> overwrite
	sEmpty := NewServer()
	sEmpty.persistCriticalErrorTracker(errors.New("ignored"))

	root := t.TempDir()
	sTrack := newBoundaryServerRoot(root, false, false)
	trackerPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "cap_failure_tracker.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(trackerPath)))
	require.NoError(t, fileutil.WriteStandardFile(trackerPath, []byte("{corrupt")))
	sTrack.persistCriticalErrorTracker(errors.New("boom"))
	data, err := fileutil.ReadFile(trackerPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"consecutive_failures": 1`)

	// Blocked state dir -> early return
	rootBlock := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(rootBlock, paths.ProjectDataDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rootBlock, paths.ProjectDataDir, paths.StateDir), []byte("file")))
	sBlock := newBoundaryServerRoot(rootBlock, false, false)
	sBlock.persistCriticalErrorTracker(errors.New("blocked"))

	// 3. handleNotificationInitialized: multiClient=true + metricsStore attached
	sMC := NewServer()
	sMC.multiClient.Store(true)
	_, err = sMC.handleNotificationInitialized(t.Context(), "notifications/initialized", nil)
	require.Error(t, err)
	assert.True(t, sMC.clientInitialized.Load())

	sSC := newBoundaryServerRoot(root, false, false)
	ms, err := NewClientMetricsStore(filepath.Join(root, "cm.json"), sSC.shutdownCtx)
	require.NoError(t, err)
	sSC.clientMetricsStore = ms
	_, initNotifErr := sSC.handleNotificationInitialized(t.Context(), "notifications/initialized", nil)
	boundaryDiscardErr(initNotifErr)

	// 4. serveListener accept error then shutdown
	sTCP := newBoundaryServerRoot("", true, false)
	flakyLn := &boundaryFlakyListener{server: sTCP}
	require.NoError(t, sTCP.serveListener(flakyLn, "TCP", "127.0.0.1:0"))
	sTCP.shutdownCancel()

	// 5. handleToolsList when initialized=true and 0 tools with traceWriter + nil cache
	sTools := newBoundaryServerRoot("", true, false)
	sTools.initialized.Store(true)
	resTools, err := sTools.handleToolsList(t.Context(), "tools/list", nil)
	require.NoError(t, err)
	assert.NotNil(t, resTools)
}

func TestBoundary_AgentConnectionAccountRoleSymlinkAndIdleTimeout(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// handleAgentConnectionCreateAccount: nil secCtx, Create generic error, already exists, success
	sErr := NewServer()
	sErr.storageProvider = &boundaryStubStorage{
		createFn: func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
			return errors.New("storage down")
		},
	}
	handleAgentConnectionCreateAccount(ctx, sErr, observer.AgentConnectionInfo{ClientID: "agent-err", ClientName: ""})

	sDup := NewServer()
	sDup.storageProvider = &boundaryStubStorage{
		createFn: func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
			return errors.New("already exists")
		},
	}
	handleAgentConnectionCreateAccount(ctx, sDup, observer.AgentConnectionInfo{ClientID: "___", ClientName: "dup"})

	sOK := NewServer()
	sOK.storageProvider = &boundaryStubStorage{}
	handleAgentConnectionCreateAccount(ctx, sOK, observer.AgentConnectionInfo{ClientID: "agent-ok", ClientName: "OK"})

	// EnsureMCPRoleSymlink boundaries
	root := t.TempDir()
	_, err := EnsureMCPRoleSymlink("", MCPRoleProxy, "/bin/sh")
	require.Error(t, err)
	_, err = EnsureMCPRoleSymlink(root, "invalid-role", "/bin/sh")
	require.Error(t, err)
	_, err = EnsureMCPRoleSymlink(root, MCPRoleProxy, root)
	require.Error(t, err)

	fakeBin := filepath.Join(root, "fake-zqk")
	require.NoError(t, fileutil.WriteStandardFile(fakeBin, []byte("#!/bin/sh\n")))
	linkPath := MCPRoleBinPath(root, MCPRoleProxy)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(linkPath)))
	require.NoError(t, fileutil.WriteStandardFile(linkPath, []byte("not-a-symlink")))
	_, err = EnsureMCPRoleSymlink(root, MCPRoleProxy, fakeBin)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a symlink")

	gotLink, err := EnsureMCPRoleSymlink(root, MCPRoleDaemon, fakeBin)
	require.NoError(t, err)
	assert.NotEmpty(t, gotLink)

	// ParseIdleTimeout & ValidateIdleTimeout
	d, disabled, err := ParseIdleTimeout("")
	require.NoError(t, err)
	assert.True(t, disabled)
	assert.Zero(t, d)

	_, disabled, err = ParseIdleTimeout("0s")
	require.NoError(t, err)
	assert.True(t, disabled)

	_, _, err = ParseIdleTimeout("bad-dur")
	require.Error(t, err)
	_, _, err = ParseIdleTimeout("-5s")
	require.Error(t, err)

	d, disabled, err = ParseIdleTimeout("10s")
	require.NoError(t, err)
	assert.False(t, disabled)
	assert.Equal(t, 10*time.Second, d)
	require.NoError(t, ValidateIdleTimeout(nil))
}

func TestBoundary_ClientCallRPCAndCallToolErrors(t *testing.T) {
	t.Parallel()

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	client := NewClient(cConn, cConn, NewDefaultTransport())
	defer client.Close()

	ctx := context.Background()
	// 1. callRPC with unmarshalable params -> marshal params error
	_, err := client.callRPC(ctx, "tools/call", "lbl", "desc", map[string]any{"bad": make(chan int)}, time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal params")

	// Server goroutine responds to 2 CallTool requests: first IsError=true, second malformed ToolCallResult
	goroutinelabels.NewGoroutine("test.mcp.boundary_client_mock_server", "respond to mock CallTool requests").StartSimple(func() {
		tr := NewDefaultTransport()
		br := bufio.NewReader(sConn)
		for i := 0; i < 2; i++ {
			if ctx.Err() != nil {
				return
			}
			raw, _, rErr := tr.ReadMessage(br)
			if rErr != nil {
				return
			}
			var req struct {
				ID any `json:"id"`
			}
			if uErr := json.Unmarshal(raw, &req); uErr != nil {
				return
			}
			var resp []byte
			var mErr error
			if i == 0 {
				resp, mErr = json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "tool failed msg"}},
					},
				})
			} else {
				resp, mErr = json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  "not-a-tool-call-result-object",
				})
			}
			if mErr != nil {
				return
			}
			if _, wErr := sConn.Write(append(resp, '\n')); wErr != nil {
				return
			}
		}
	})

	_, err = client.CallTool(ctx, "zqk_echo", map[string]any{"msg": "hi"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tool failed msg")

	_, err = client.CallTool(ctx, "zqk_echo", map[string]any{"msg": "bad-shape"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unmarshal tool result")
}

func TestBoundary_AsyncHandlerTimeoutPartialStderrAndCancel(t *testing.T) {
	t.Parallel()

	// 1. Timeout where handler emits partial stderr right after ctx.Done()
	ah := NewAsyncHandler(boundaryHandlerFunc(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		<-ctx.Done()
		return map[string]any{"stderr": "[MCP_INIT_TRACE] hung here"}, nil
	}), AsyncHandlerConfig{MaxConcurrent: 2, Timeout: 25 * time.Millisecond})

	_, err := ah.Handle(context.Background(), "tools/call", nil)
	require.Error(t, err)
	var rpcErr *JSONRPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Contains(t, rpcErr.Message, "timed out")

	// 2. Parent context cancellation -> "Operation was cancelled"
	cancelCtx, cancel := context.WithCancel(context.Background())
	ahCancel := NewAsyncHandler(boundaryHandlerFunc(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		cancel()
		<-ctx.Done()
		timer := time.NewTimer(10 * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		return nil, ctx.Err()
	}), AsyncHandlerConfig{MaxConcurrent: 2, Timeout: 5 * time.Second})
	_, err = ahCancel.Handle(cancelCtx, "tools/call", nil)
	require.Error(t, err)

	// 3. Capacity limit reached
	ahFull := NewAsyncHandler(boundaryHandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return "ok", nil
	}), AsyncHandlerConfig{MaxConcurrent: 1, Timeout: time.Second})
	ahFull.activeOps.Store(1)
	_, err = ahFull.Handle(context.Background(), "tools/call", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at capacity")
}

func TestBoundary_ProxyForwarderStartAndReadFromBackend(t *testing.T) {
	t.Parallel()

	evLogger := logging.NewEventLogger(t.Context())

	// 1. Canceled ctx during dial retry
	ctx1, cancel1 := context.WithCancel(t.Context())
	dialAttempts := 0
	pf1 := NewProxyForwarder(strings.NewReader(""), io.Discard, func(context.Context) (net.Conn, error) {
		dialAttempts++
		time.AfterFunc(10*time.Millisecond, cancel1)
		return nil, errors.New("dial refused")
	}, evLogger)
	pf1.reconnectDelay = time.Second
	err := pf1.Start(ctx1)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, dialAttempts)

	// 2. Client EOF closes backend cleanly + non-EOF client read error
	c1, s1 := net.Pipe()
	defer func() { boundaryDiscardErr(s1.Close()) }()
	pf2 := NewProxyForwarder(boundaryFailReader{err: errors.New("client io fail")}, io.Discard, func(context.Context) (net.Conn, error) {
		return c1, nil
	}, evLogger)
	require.NoError(t, pf2.Start(t.Context()))

	// 3. Write to already-closed backend triggers forwardErrorsTotal increment
	ctx3, cancel3 := context.WithCancel(t.Context())
	c3, s3 := net.Pipe()
	boundaryDiscardErr(c3.Close())
	boundaryDiscardErr(s3.Close())
	dial3 := 0
	pf3 := NewProxyForwarder(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), io.Discard, func(context.Context) (net.Conn, error) {
		dial3++
		if dial3 == 1 {
			return c3, nil
		}
		cancel3()
		return nil, errors.New("stop")
	}, evLogger)
	boundaryDiscardErr(pf3.Start(ctx3))

	// 4. readFromBackend write-to-client error + non-EOF backend read error
	addr4 := startBoundaryTCPMock(t.Context(), t, func(_ context.Context, conn net.Conn) {
		boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	c4, dialErr := net.Dial("tcp", addr4)
	require.NoError(t, dialErr)
	pf4 := NewProxyForwarder(strings.NewReader(""), boundaryFailWriter{err: errors.New("client write err")}, nil, evLogger)
	done4 := make(chan struct{})
	pf4.readFromBackend(c4, done4)
	<-done4
	boundaryDiscardErr(c4.Close())
	assert.GreaterOrEqual(t, pf4.forwardErrorsTotal.Load(), int64(1))
}

func TestBoundary_CLIBridgeExecAccessControlAndQueueConfig(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// 1. executeCommand: start error, valid with ProcessGroupManager & empty subprocessName, canceled ctx
	pgm := NewProcessGroupManager(t.Context(), time.Second)
	defer func() { boundaryDiscardErr(pgm.Shutdown("test_done")) }()

	_, _, err := executeCommand(t.Context(), filepath.Join(root, "no-such-bin"), nil, nil, root, pgm, "")
	require.Error(t, err)

	_, _, err = executeCommand(t.Context(), "true", nil, nil, root, pgm, "")
	require.NoError(t, err)

	cancelCtx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, _, err = executeCommand(cancelCtx, "sleep", []string{"5"}, nil, root, pgm, "sleeper")
	require.Error(t, err)

	// 2. applyAccessControlToSingleObject: denied path deletes "object" and sets access_denied
	pc := NewPermissionCache(&mockSpecLoaderDeep2{})
	oac := NewObjectAccessControl(&mockSpecLoaderDeep2{})
	secNone := pkgctx.NewSecurityContext("ACC-NONE", []string{"nobody"}, []string{})
	deniedRes := applyAccessControlToSingleObject(map[string]any{
		"object": map[string]any{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem},
	}, secNone, pc, oac)
	assert.Equal(t, "access_denied", deniedRes["error_type"])
	assert.Nil(t, deniedRes["object"])

	// 3. isWriteOperationAllowedWithConfig edge branches
	ok, allowMsg := isWriteOperationAllowedWithConfig("object create", nil, nil)
	assert.True(t, ok)
	assert.Empty(t, allowMsg)

	cfg := &ServerConfig{}
	cfg.MCPServer.WriteOperations = []string{"object create"}
	cfg.MCPServer.Security.RequireWritePermission = true
	ok, msg := isWriteOperationAllowedWithConfig("object create", cfg, nil)
	assert.False(t, ok)
	assert.Contains(t, msg, "security context")

	var typedNilSec *pkgctx.SecurityContext
	ok, nilSecMsg := isWriteOperationAllowedWithConfig("object create", cfg, typedNilSec)
	assert.False(t, ok)
	assert.NotEmpty(t, nilSecMsg)

	ok, msg = isWriteOperationAllowedWithConfig("object delete", cfg, pkgctx.NewSecurityContext("A", []string{"admin"}, []string{"*"}))
	assert.False(t, ok)
	assert.Contains(t, msg, "explicitly enabled")

	// 4. getQueueConfig with custom FlushInterval & WriteTimeout
	s := NewServer()
	cfg.MCPServer.MessageQueue.MaxQueueSize = 64
	cfg.MCPServer.MessageQueue.FlushInterval = "25ms"
	cfg.MCPServer.MessageQueue.WriteTimeout = "2s"
	s.SetConfig(cfg)
	qc := s.getQueueConfig()
	assert.Equal(t, 64, qc.MaxQueueSize)
	assert.Equal(t, 25*time.Millisecond, qc.FlushInterval)
	assert.Equal(t, 2*time.Second, qc.WriteTimeout)

	// 5. emitCLIToolCompletionEvent: nil emitter + non-nil emitter with error
	s.eventEmitter = nil
	s.emitCLIToolCompletionEvent("zqk_test", nil)
	s.eventEmitter = NewEventEmitter(8)
	defer s.eventEmitter.Cleanup()
	s.emitCLIToolCompletionEvent("zqk_test", errors.New("tool err"))
}

func TestBoundary_ToolsExternalFetchChunkCommonAndIdeBridge(t *testing.T) {
	t.Parallel()

	// 1. HandleFetchChunk: invalid args, missing file, chunk not found (past EOF), valid last chunk
	_, err := HandleFetchChunk(t.Context(), map[string]any{})
	require.Error(t, err)
	_, err = HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(0)})
	require.Error(t, err)
	_, err = HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(maxExternalChunkSize + 1)})
	require.Error(t, err)
	_, err = HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(64), "chunk_index": float64(-1)})
	require.Error(t, err)
	_, err = HandleFetchChunk(t.Context(), map[string]any{"path": "does-not-exist-boundary.txt", "chunk_size": float64(64), "chunk_index": float64(0)})
	require.Error(t, err)
	_, cErr1 := HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(64), "chunk_index": float64(0)})
	boundaryDiscardErr(cErr1)
	_, cErr2 := HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(1024 * 1024), "chunk_index": float64(50)})
	boundaryDiscardErr(cErr2)

	chunkRes, err := HandleFetchChunk(t.Context(), map[string]any{"path": "README.md", "chunk_size": float64(1024 * 1024), "chunk_index": float64(0)})
	require.NoError(t, err)
	assert.Equal(t, true, chunkRes.(map[string]any)["is_last"])

	// 2. HandleObjectList with sort_asc, float64/int limit & offset
	s := newBoundaryServerRoot(t.TempDir(), false, true)
	s.SetInProcessCLIRunner(func(_ context.Context, _ string, _ []string) (any, error) {
		return map[string]any{"objects": []any{}}, nil
	})
	_, err = HandleObjectList(t.Context(), s, map[string]any{
		mcpToolArgKeySortBy:    "created_at",
		mcpToolArgKeySortAsc:   true,
		mcpToolArgKeyLimit:     float64(10),
		mcpToolArgKeyOffset:    float64(2),
		objects.FieldKeyFormat: "json",
	})
	require.NoError(t, err)
	_, err = HandleObjectList(t.Context(), s, map[string]any{
		mcpToolArgKeyLimit:  5,
		mcpToolArgKeyOffset: 1,
	})
	require.NoError(t, err)

	// 3. HandleIdeBridgeRequest: missing command, bad args type, valid with projectRoot
	_, err = HandleIdeBridgeRequest(t.Context(), nil, map[string]any{}, t.TempDir())
	require.Error(t, err)
	_, err = HandleIdeBridgeRequest(t.Context(), nil, map[string]any{"command": "zqk.chat.new", "args": "not-array"}, t.TempDir())
	require.Error(t, err)
	resBridge, err := HandleIdeBridgeRequest(t.Context(), s, map[string]any{
		"command":    "zqk.chat.new",
		"request_id": "req-1",
		"args":       []any{"arg1"},
	}, "")
	require.NoError(t, err)
	assert.Equal(t, "queued", resBridge.(map[string]any)[objects.FieldKeyStatus])
}

func TestBoundary_CheckCandidatePathArgAndWakerStream(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	absRoot, evalRoot, err := resolveSandboxRoots(root)
	require.NoError(t, err)

	// checkCandidatePathArg: grep/rg targeting .zqk directly and via joined path and symlink
	err = checkCandidatePathArg("rg", paths.ProjectDataDir, paths.ProjectDataDir, absRoot, evalRoot, absRoot, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sensitive project data root")

	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	require.NoError(t, fileutil.EnsureDir(zqkDir))
	linkToZqk := filepath.Join(root, "alias_data")
	require.NoError(t, os.Symlink(zqkDir, linkToZqk))
	err = checkCandidatePathArg("grep", "alias_data", "alias_data", absRoot, evalRoot, absRoot, true)
	require.Error(t, err)

	// checkExistingSymlink=false returns nil for benign candidate
	require.NoError(t, checkCandidatePathArg("ls", "README.md", "README.md", absRoot, evalRoot, absRoot, false))

	// WakerEventStreamer: isDuplicate pruning + DedupWindow=0 + large DedupWindow + handleLifecycleEvent
	s := NewServer()
	s.eventEmitter = NewEventEmitter(16)
	defer s.eventEmitter.Cleanup()
	ws := NewWakerEventStreamer(s, WithDedupWindow(0))
	ws.cfg.DedupWindow = 0
	// Pre-fill >500 stale recentEvents to trigger pruning loop
	stale := time.Now().Add(-10 * time.Minute)
	for i := 0; i < 505; i++ {
		ws.recentEvents[filepath.Join("k", string(rune('a'+i%26)), time.Duration(i).String())] = stale
	}
	ev := &lifecycle.LifecycleEvent{
		Seq:         1,
		Ts:          time.Now().UTC(),
		EventType:   lifecycle.EventTypeCriterionSatisfied,
		Kind:        objects.KindCriteria,
		ID:          "CRIT-W-1",
		FromStatus:  "pending",
		ToStatus:    "verified",
		CriterionID: "CRIT-W-1",
		TargetKind:  objects.KindRequirement,
		TargetID:    "REQ-W-1",
		FieldName:   "status",
		Scope:       map[string]string{"pkg": "mcp"},
	}
	ws.handleLifecycleEvent(nil)
	ws.handleLifecycleEvent(ev)
	ws.handleLifecycleEvent(ev) // duplicate dropped
	ws.cfg.DedupWindow = 2 * recentEventRetention
	assert.False(t, ws.isDuplicate(&lifecycle.LifecycleEvent{Kind: "goal", ID: "G-2", EventType: lifecycle.EventTypeStatusTransition}))
}

func TestBoundary_FeedSteerWakeLoopback(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	// 1. ProbeFeedSteerMCPWakeWithTLS: invalid TLS config error + live loopback mock server
	resBad := ProbeFeedSteerMCPWakeWithTLS(ctx, "127.0.0.1:0", ClientTLSOptions{CertFile: "/only-cert-no-key"}, "", "m", "a", "e", newBoundaryDiscardLogger())
	require.Error(t, resBad.PublishErr)

	addr := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			line, rErr := br.ReadBytes('\n')
			if rErr != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(line, &req) != nil {
				return
			}
			switch req["method"] {
			case "initialize":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			case "events/list":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":2,"result":{"subscriberCount":2}}`)
			case "notifications/event":
				return
			}
		}
	})
	resOK := ProbeFeedSteerMCPWakeWithTLS(ctx, addr, ClientTLSOptions{}, t.TempDir(), "wake", "agent-1", "ev-1", newBoundaryDiscardLogger())
	assert.True(t, resOK.IPCDelivered)
	assert.True(t, resOK.SubscribersProbed)
	assert.Equal(t, 2, resOK.SubscriberCount)
}

func TestBoundary_RoleGuidanceAndSchemaHandlers(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	// 1. RoleGuidanceGenerator: GenerateRoleGuidance (missing + full) & FormatRoleGuidance (nil + full)
	genErr := NewRoleGuidanceGenerator(&boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return nil, errors.New("not found")
		},
	})
	_, err := genErr.GenerateRoleGuidance(ctx, pkgctx.NewSystemSecurityContext(), "missing")
	require.Error(t, err)
	assert.Empty(t, genErr.FormatRoleGuidance(ctx, nil, nil))

	fullRole := map[string]any{
		"id":                  "ROLE-FULL",
		"role_id":             "architect",
		"description":         "System Architect",
		"influence_level":     "decider",
		"welcome_message":     "Welcome Architect",
		"welcome_quick_start": "Start here",
		"permissions":         []any{"read:*", "write:decision"},
		"prompt_templates": []any{
			map[string]any{
				"name":        "welcome",
				"content":     "Hello {{name}}",
				"description": "Greeting",
				"variables":   map[string]any{"name": "Arch"},
			},
		},
	}
	genFull := NewRoleGuidanceGenerator(&boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return map[string]any{"objects": []map[string]any{fullRole}}, nil
		},
	})
	g, err := genFull.GenerateRoleGuidance(ctx, pkgctx.NewSystemSecurityContext(), "architect")
	require.NoError(t, err)
	g.Responsibilities = []RoleResponsibility{{
		Category:        "design",
		Description:     "Review ADRs",
		CriteriaRefs:    []string{"CRIT-1"},
		RequiresAck:     true,
		ReviewFrequency: "weekly",
	}}
	md := genFull.FormatRoleGuidance(ctx, pkgctx.NewSystemSecurityContext(), g)
	assert.Contains(t, md, "Influence Level")
	assert.Contains(t, md, "Requires acknowledgment")
	assert.Contains(t, md, "weekly")

	// 2. RegisterDefaultSchemaHandlers & handleSchemaRegistry
	s := newBoundaryServerRoot(t.TempDir(), false, false)
	RegisterDefaultSchemaHandlers(s)
	_, regErr := s.handleSchemaRegistry()
	boundaryDiscardErr(regErr)
	for _, uri := range []string{"schema://registry", "schema://cli", "schema://object/goal"} {
		paramsBytes, mErr := json.Marshal(ResourceGetParams{URI: uri})
		require.NoError(t, mErr)
		_, getErr := s.handleResourcesGet(ctx, "resources/get", paramsBytes)
		boundaryDiscardErr(getErr)
	}
}

func TestBoundary_AuthHelpersStrategyAndPermissions(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot("", true, false)
	assert.True(t, s.isStrategyStatusActive("active"))
	assert.False(t, s.isStrategyStatusActive("nonexistent_status_xyz"))

	// enabledAuthStrategiesOrDefault: storage error -> defaults; storage returns enabled strategy -> map
	s.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return nil, errors.New("list failed")
		},
	}
	strats := s.enabledAuthStrategiesOrDefault(t.Context(), "cli-1")
	assert.True(t, strats[authStrategyKeystore])

	// enforceRoleAndSecurity: enforced allowed roles mismatch -> CriticalError + wrapped error
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.AllowedRoles = []string{"admin"}
	cfg.MCPServer.Security.ValidateRoles = true
	s.SetConfig(cfg)
	_, err := s.enforceRoleAndSecurity(map[string]any{objects.FieldKeyRoles: []string{"viewer"}}, "ACC-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "role enforcement failed")

	// RoleAwarePromptGenerator.GenerateExecutionContextPrompt with current state & policies
	gen := NewRoleAwarePromptGenerator(&ProjectContext{
		CurrentState: &CurrentStateContext{
			ActivePriorityPlans: []PriorityPlanSummary{{ID: "PRI-1", Title: "P1", Priority: "p0", Status: "in_progress"}},
			ActiveBacklogItems:  3,
		},
		Policies: &PoliciesContext{
			Code: []PolicySummary{{ID: "POL-C1", Title: "Code Policy", PolicyType: "code"}},
		},
	}, []string{"developer"})
	execPrompt := gen.GenerateExecutionContextPrompt()
	assert.NotEmpty(t, execPrompt)
	assert.NotEmpty(t, s.generatePermissionFormatExamples())
}

func TestBoundary_MessageQueueErrorsAndSandboxPipeline(t *testing.T) {
	t.Parallel()

	// 1. MessageQueue writerLoop error paths (non-fatal + fatal EPIPE + metrics callback)
	fmtRaw := &MessageFormat{IsRawJSON: true}
	errSeen := make(chan struct{}, 1)
	errWriter := bufio.NewWriterSize(boundaryFailWriter{err: errors.New("temp write fail")}, 8)
	q1 := NewMessageQueue(errWriter, fmtRaw, QueueConfig{MaxQueueSize: 4, DropWhenFull: true, FlushInterval: 5 * time.Millisecond})
	q1.SetMetricsCallback(func(_, _, _, errs int64) {
		if errs > 0 {
			select {
			case errSeen <- struct{}{}:
			default:
			}
		}
	})
	q1.Enqueue([]byte(`{"jsonrpc":"2.0","id":1,"result":{"msg":"0123456789abcdef"}}`), fmtRaw, "high", nil)
	t1 := time.NewTimer(250 * time.Millisecond)
	select {
	case <-errSeen:
	case <-t1.C:
	}
	t1.Stop()
	q1.MarkInactive()
	q1.Stop()

	epipeWriter := bufio.NewWriterSize(boundaryFailWriter{err: syscall.EPIPE}, 8)
	q2 := NewMessageQueue(epipeWriter, fmtRaw, QueueConfig{MaxQueueSize: 4, DropWhenFull: true, FlushInterval: 5 * time.Millisecond})
	q2.Enqueue([]byte(`{"jsonrpc":"2.0","id":2,"result":{"msg":"0123456789abcdef"}}`), fmtRaw, "high", nil)
	t2 := time.NewTimer(250 * time.Millisecond)
	select {
	case <-q2.writerDone:
	case <-t2.C:
	}
	t2.Stop()
	q2.Abandon()

	// 2. MessageProcessor sendResponse & handleParseError with active FULL queue
	s := newBoundaryServerRoot("", true, false)
	mp := NewMessageProcessor(s, nil, NewDefaultTransport())
	bw := bufio.NewWriter(io.Discard)
	s.writerQueues[bw] = newBoundaryFullActiveQueue(t)

	resp := NewResponse(7)
	resp.Result = map[string]any{"ok": true}
	err := mp.sendResponse(resp, fmtRaw, bw, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client queue full")

	s2 := newBoundaryServerRoot("", true, false)
	mp2 := NewMessageProcessor(s2, nil, NewDefaultTransport())
	s2.writerQueues[bw] = newBoundaryFullActiveQueue(t)
	err = mp2.handleParseError(errors.New("bad"), fmtRaw, bw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client queue full")

	// 3. checkGitSandboxArgs & isPermittedKernelDirInspectionTokens & runSandboxPipeline
	assert.Error(t, checkGitSandboxArgs([]string{"git", "-c", "core.sshCommand=sh", "status"}))
	assert.Error(t, checkGitSandboxArgs([]string{"git", "--upload-pack=/bin/sh"}))
	assert.Error(t, checkGitSandboxArgs([]string{"git", "--receive-pack=/bin/sh"}))
	assert.Error(t, checkGitSandboxArgs([]string{"git", "--ext-diff"}))
	assert.Error(t, checkGitSandboxArgs([]string{"git", "config"}))
	assert.NoError(t, checkGitSandboxArgs([]string{"git", "--"}))
	assert.NoError(t, checkGitSandboxArgs([]string{"git", "-C", "."}))
	assert.True(t, isPermittedKernelDirInspectionTokens(nil, nil))
	assert.False(t, isPermittedKernelDirInspectionTokens([]string{"LD_PRELOAD=/tmp/bad.so"}, []string{"ls"}))
	assert.False(t, isPermittedKernelDirInspectionTokens(nil, []string{"rg", "--pre=sh", "foo"}))
	assert.False(t, isPermittedKernelDirInspectionTokens(nil, []string{"sort", "--compress-program=sh"}))
	assert.False(t, isPermittedKernelDirInspectionTokens(nil, []string{"rm", "-rf", ".zqk"}))
	assert.True(t, isPermittedKernelDirInspectionTokens(nil, []string{"ls", ".zqk"}))

	root := t.TempDir()
	var pipeOut, pipeErr bytes.Buffer
	require.NoError(t, runSandboxPipeline(t.Context(), nil, os.Environ(), root, &pipeOut, &pipeErr))
	require.Error(t, runSandboxPipeline(t.Context(), []sandboxCommandSegment{
		{tokens: []string{"echo", "hi"}},
		{tokens: []string{filepath.Join(root, "no-such-bin")}},
	}, os.Environ(), root, &pipeOut, &pipeErr))
	require.Error(t, runSandboxPipeline(t.Context(), []sandboxCommandSegment{
		{tokens: []string{"echo", "hi"}},
		{tokens: []string{"false"}},
	}, os.Environ(), root, &pipeOut, &pipeErr))
}

func TestBoundary_ProxyTLSConnErrorsAndChatInject(t *testing.T) {
	t.Parallel()

	// 1. initializeRPCConn with tlsOpts.Enabled(): bad JSON, RPC error, EOF
	tlsOn := ClientTLSOptions{CAFile: "/ca.pem"}
	p := NewProxyDaemon("127.0.0.1:0", newBoundaryDiscardLogger())
	p.ensureTransports()

	err := p.initializeRPCConn(bufio.NewReader(strings.NewReader("not-json\n")), bufio.NewWriter(io.Discard), tlsOn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode initialize")

	err = p.initializeRPCConn(bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":1,"error":{"message":"tls denied"}}`+"\n")), bufio.NewWriter(io.Discard), tlsOn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tls denied")

	err = p.initializeRPCConn(bufio.NewReader(strings.NewReader("")), bufio.NewWriter(io.Discard), tlsOn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read initialize")

	err = p.initializeRPCConn(bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{}}`+"\n")), bufio.NewWriter(boundaryFailWriter{err: errors.New("w fail")}), tlsOn)
	require.Error(t, err)

	// 2. DialTCPWithTimeout invalid TLS / unreachable port
	_, err = DialTCPWithTimeout(t.Context(), "127.0.0.1:1", 50*time.Millisecond, ClientTLSOptions{CertFile: "/missing-key"})
	require.Error(t, err)

	// 3. HandleChatInject: missing message + canceled ctx timeout with server sessionID & emitter
	root := t.TempDir()
	s := newBoundaryServerRoot(root, false, false)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-CHAT", []string{"developer"}, []string{"*"}))
	s.SetCurrentSessionID("MCP-SESS-1")
	s.eventEmitter = NewEventEmitter(8)
	defer s.eventEmitter.Cleanup()

	_, err = HandleChatInject(t.Context(), s, map[string]any{}, root)
	require.Error(t, err)

	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err := HandleChatInject(cancelCtx, s, map[string]any{"message": "hello swarm", "agent_id": "ACC-CHAT"}, root)
	if err == nil {
		assert.Equal(t, objects.ObjectStatusTimeout, res.(map[string]any)[objects.FieldKeyStatus])
	}
}

func writeBoundaryCASAccountFixture(t *testing.T, root string, accounts map[string]string) {
	t.Helper()
	acctDir := paths.AccountsDirPath(root)
	require.NoError(t, fileutil.EnsureDir(acctDir))
	mappings := make(map[string]string, len(accounts))
	for id, body := range accounts {
		hash := "h_" + strings.ToLower(strings.ReplaceAll(id, "-", "_"))
		mappings[id] = hash
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(acctDir, hash+paths.YAMLExtension), []byte(body)))
	}
	idxData, err := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(paths.AccountIndexPath(root), idxData))
}

func startBoundaryTLSMock(ctx context.Context, t *testing.T, handler func(context.Context, net.Conn)) (string, ClientTLSOptions) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	require.NoError(t, fileutil.WriteStandardFile(caFile, certPEM))
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	return serveBoundaryMockListener(ctx, t, ln, handler), ClientTLSOptions{CAFile: caFile}
}

func TestBoundary_GraphManagerAndHandlersFullExecution(t *testing.T) {
	// Sequential: temporarily sets graph env vars & swaps globalGraphManager
	t.Setenv(brand.EnvVar(graphEnvSuffixEnabled), "true")
	t.Setenv(brand.EnvVar("MOCK_GRAPH"), "true")

	origMgr := globalGraphManager
	t.Cleanup(func() { globalGraphManager = origMgr })

	// 1. Exercise getPool mock-graph creation path
	mockMgr := &GraphConnectionManager{}
	pool, err := mockMgr.GetPool(t.Context())
	require.NoError(t, err)
	require.NotNil(t, pool)

	// 2. Swap globalGraphManager with deterministic stub pool
	stubConn := &boundaryGraphConn{
		nodes: map[string]*provider.Node{
			"GOAL-1": {ID: "GOAL-1", Labels: []string{"goal"}, Properties: map[string]any{"id": "GOAL-1", "status": "in_progress"}},
			"BLI-1":  {ID: "BLI-1", Labels: []string{"backlog_item"}, Properties: map[string]any{"id": "BLI-1", "status": "blocked"}},
			"BLI-2":  {ID: "BLI-2", Labels: []string{"backlog_item"}, Properties: map[string]any{"id": "BLI-2", "status": "complete"}},
		},
		edges: []*provider.Edge{
			{FromID: "BLI-1", ToID: "GOAL-1", Type: "DEPENDS_ON"},
			{FromID: "GOAL-1", ToID: "BLI-2", Type: "BLOCKS"},
			{FromID: "BLI-1", ToID: "GOAL-1", Type: "BELONGS_TO"},
		},
		errOn: map[string]error{"ERR-NODE": errors.New("traversal failed")},
	}
	globalGraphManager = &GraphConnectionManager{enabled: true, pool: &boundaryGraphPool{conn: stubConn}}

	// ExecuteTraversal: incoming, both, outgoing with limit=1, and error
	nodes, rels, err := globalGraphManager.ExecuteTraversal(t.Context(), "GOAL-1", "DEPENDS_ON", "incoming", 2, nil, nil, 1)
	require.NoError(t, err)
	assert.Len(t, nodes, 1)
	assert.NotEmpty(t, rels)
	_, _, err = globalGraphManager.ExecuteTraversal(t.Context(), "GOAL-1", "", "both", 1, nil, nil, 10)
	require.NoError(t, err)
	_, _, err = globalGraphManager.ExecuteTraversal(t.Context(), "ERR-NODE", "", "outgoing", 1, nil, nil, 10)
	require.Error(t, err)

	// HandleResolveReferences: resolved with include_related + unresolved
	refRes, err := HandleResolveReferences(t.Context(), map[string]any{
		"references":      []any{"goal:GOAL-1", "BLI-MISSING"},
		"include_related": true,
		"max_depth":       float64(0),
		"timeout_seconds": float64(0),
	})
	require.NoError(t, err)
	assert.Equal(t, "graph", refRes.(map[string]any)[objects.FieldKeySource])

	// HandleStateAwareQuery: active_items, blocked_items, dependencies (with & without id), progress (with & without id + metrics), unknown
	for _, q := range []map[string]any{
		{"query_type": "active_items", "filters": map[string]any{"kind": "goal"}},
		{"query_type": "blocked_items"},
		{"query_type": "dependencies"},
		{"query_type": "dependencies", "filters": map[string]any{"id": "GOAL-1"}},
		{"query_type": "progress", "include_metrics": true},
		{"query_type": "progress", "filters": map[string]any{"id": "GOAL-1"}, "include_metrics": true},
	} {
		qRes, qErr := HandleStateAwareQuery(t.Context(), q)
		require.NoError(t, qErr)
		assert.Equal(t, "graph", qRes.(map[string]any)[objects.FieldKeySource])
	}
	_, err = HandleStateAwareQuery(t.Context(), map[string]any{"query_type": "unknown_query"})
	require.Error(t, err)
}

func TestBoundary_ProxyTryConnectOnceForwardAndTLS(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	// 1. tryConnectOnce: live connect with replayInit=true + already-connected fast return
	addr := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		br := bufio.NewReader(conn)
		boundaryReadLine(br)
		boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`)
	})
	p := NewProxyDaemon(addr, newBoundaryDiscardLogger())
	p.ensureTransports()
	p.initMsg = []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	p.initFormat = &MessageFormat{IsRawJSON: true}
	require.NoError(t, p.tryConnectOnce(true))
	require.NoError(t, p.tryConnectOnce(false)) // conn != nil fast path

	// forwardToDaemon with closed p.conn hits write_error -> dropDaemonConn
	p.mu.Lock()
	if p.conn != nil {
		boundaryDiscardErr(p.conn.Close())
	}
	p.mu.Unlock()
	pClosed := NewProxyDaemon("127.0.0.1:1", newBoundaryDiscardLogger())
	pClosed.ensureTransports()
	pClosed.stdout = io.Discard
	cClosed, sClosed := net.Pipe()
	boundaryDiscardErr(cClosed.Close())
	boundaryDiscardErr(sClosed.Close())
	pClosed.conn = cClosed
	pClosed.forwardToDaemon(ctx, []byte(`{"jsonrpc":"2.0","id":9,"method":"ping"}`), &MessageFormat{IsRawJSON: true})

	// 2. PublishDaemonEvent over local TLS (covers lines 705-743: initializeRPCConn + notification + sync ping)
	tlsAddr, tlsOpts := startBoundaryTLSMock(ctx, t, func(_ context.Context, conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			line, rErr := br.ReadBytes('\n')
			if rErr != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(line, &req) != nil {
				return
			}
			switch req["method"] {
			case "initialize":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			case "ping":
				boundaryWriteLine(conn, `{"jsonrpc":"2.0","id":2,"result":{}}`)
				return
			}
		}
	})
	pTLS := NewProxyDaemon(tlsAddr, newBoundaryDiscardLogger())
	pTLS.tlsOpts = tlsOpts
	require.NoError(t, pTLS.PublishDaemonEvent(ctx, "tls-wake", "agent-tls", "ev-tls"))

	// 3. queryRPC malformed JSON & EOF errors
	addrBadJSON := startBoundaryTCPMock(ctx, t, func(_ context.Context, conn net.Conn) {
		replyTwoStageRPC(bufio.NewReader(conn), conn, "not-valid-json")
	})
	_, err := NewProxyDaemon(addrBadJSON, newBoundaryDiscardLogger()).QueryEventsSubscriberCount(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode events/list")
}

func TestBoundary_AuthKeystoreFinalizePATAndMTLS(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	s := newBoundaryServerRoot(root, true, false)

	// 1. finalizeKeystoreEntryAuth: revoked, inactive, expired, missing account, update failure + missing account load
	_, _, _, err := s.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyRevoked: true}, "KEY-1", root)
	require.ErrorContains(t, err, "revoked")
	_, _, _, err = s.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyStatus: "disabled"}, "KEY-1", root)
	require.ErrorContains(t, err, "not active")
	_, _, _, err = s.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyStatus: "active", "expires_at": "2000-01-01T00:00:00Z"}, "KEY-1", root)
	require.ErrorContains(t, err, "expired")
	_, _, _, err = s.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyStatus: "active"}, "KEY-1", root)
	require.ErrorContains(t, err, "no associated account")
	_, _, _, err = s.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyStatus: "active", clientInfoAccountID: "ACC-NOPE"}, "KEY-MISSING", root)
	require.Error(t, err)

	// 2. updateKeystoreEntry legacy file path: missing, invalid YAML, valid YAML
	ksDir := filepath.Join(root, paths.ProcessDir, "keystore")
	require.NoError(t, fileutil.EnsureDir(ksDir))
	require.Error(t, s.updateKeystoreEntry("KEY-ABSENT", root, map[string]any{"k": "v"}))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(ksDir, "KEY-BAD.yaml"), []byte(":::bad")))
	require.Error(t, s.updateKeystoreEntry("KEY-BAD", root, map[string]any{"k": "v"}))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(ksDir, "KEY-OK.yaml"), []byte("id: KEY-OK\nstatus: active\n")))
	require.NoError(t, s.updateKeystoreEntry("KEY-OK", root, map[string]any{objects.FieldKeyLastUsedAt: "2026-01-01T00:00:00Z"}))

	// 3. validatePersonalAccessToken: empty, revoked, inactive, expired, missing account, unmatched
	_, _, _, err = s.validatePersonalAccessToken(t.Context(), "   ", root)
	require.ErrorContains(t, err, "empty")
	patSecret := "zqk_pat_boundary_secret_1"
	patHash := authcred.NormalizeCredentialHash(authcred.HashAPIKey(patSecret))
	for _, tc := range []struct {
		id     string
		yaml   string
		expect string
	}{
		{"KEY-PAT-REV", "id: KEY-PAT-REV\nkey_type: personal_access_token\ncredential_hash: " + patHash + "\nrevoked: true\n", "revoked"},
		{"KEY-PAT-INA", "id: KEY-PAT-INA\nkey_type: personal_access_token\ncredential_hash: " + patHash + "\nstatus: disabled\n", "not active"},
		{"KEY-PAT-EXP", "id: KEY-PAT-EXP\nkey_type: personal_access_token\ncredential_hash: " + patHash + "\nstatus: active\nexpires_at: 2000-01-01T00:00:00Z\n", "expired"},
		{"KEY-PAT-NOACC", "id: KEY-PAT-NOACC\nkey_type: personal_access_token\ncredential_hash: " + patHash + "\nstatus: active\n", "no associated account"},
	} {
		subRoot := t.TempDir()
		subKS := filepath.Join(subRoot, paths.ProcessDir, "keystore")
		require.NoError(t, fileutil.EnsureDir(subKS))
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(subKS, tc.id+".yaml"), []byte(tc.yaml)))
		_, _, _, pErr := s.validatePersonalAccessToken(t.Context(), patSecret, subRoot)
		require.ErrorContains(t, pErr, tc.expect)
	}
	_, _, _, err = s.validatePersonalAccessToken(t.Context(), "unmatched-secret", root)
	require.Error(t, err)
}

func TestBoundary_MTLSCertExtractionAndStdioCASAccounts(t *testing.T) {
	t.Parallel()

	// 1. extractIdentityFromCertificate & SAN URI boundaries
	_, err := extractIdentityFromCertificate(nil)
	require.Error(t, err)
	uZQK, err := url.Parse("zqk://account/ACC-URI-1")
	require.NoError(t, err)
	uBad, err := url.Parse("spiffe://trust.local/account/bad/extra")
	require.NoError(t, err)
	_, err = extractIdentityFromCertificate(&x509.Certificate{URIs: []*url.URL{uBad}})
	require.Error(t, err)
	_, err = extractIdentityFromCertificate(&x509.Certificate{URIs: []*url.URL{uZQK}, Subject: pkix.Name{CommonName: "ACC-CONFLICT"}})
	require.ErrorContains(t, err, "ambiguous")
	_, err = extractIdentityFromCertificate(&x509.Certificate{Subject: pkix.Name{CommonName: "a@b.io"}, EmailAddresses: []string{"c@b.io"}})
	require.ErrorContains(t, err, "conflicting email")
	_, err = extractIdentityFromCertificate(&x509.Certificate{EmailAddresses: []string{"x@b.io", "y@b.io"}})
	require.ErrorContains(t, err, "multiple email")
	_, err = extractIdentityFromCertificate(&x509.Certificate{})
	require.ErrorContains(t, err, "no usable account")
	gotEmail, err := extractIdentityFromCertificate(&x509.Certificate{EmailAddresses: []string{"solo@b.io"}})
	require.NoError(t, err)
	assert.Equal(t, "solo@b.io", gotEmail)

	// 2. verifyClaimedAccountMatchesMTLS boundaries
	root := t.TempDir()
	require.Error(t, verifyClaimedAccountMatchesMTLS(root, "ACC-1", map[string]any{clientInfoAccountID: 42}, InitializeParams{}))
	require.Error(t, verifyClaimedAccountMatchesMTLS(root, "ACC-1", map[string]any{"accountId": "ACC-OTHER"}, InitializeParams{}))
	require.Error(t, verifyClaimedAccountMatchesMTLS(root, "ACC-1", nil, InitializeParams{Capabilities: map[string]any{clientInfoAccountID: "ACC-BAD"}}))
	require.Error(t, verifyClaimedAccountMatchesMTLS(root, "ACC-1", nil, InitializeParams{Capabilities: map[string]any{"accountId": "ACC-BAD"}}))
	require.NoError(t, verifyClaimedAccountMatchesMTLS(root, "ACC-1", map[string]any{clientInfoAccountID: "ACC-1"}, InitializeParams{}))

	// 3. Real CAS accounts for resolveVerifiedMTLSAccount & resolveAndVerifyStdioAccount
	writeBoundaryCASAccountFixture(t, root, map[string]string{
		"ACC-ACTIVE":   "id: ACC-ACTIVE\nkind: account\nstatus: active\nemail: active@example.com\nroles: [developer]\npermissions: [read:*, write:goal]\npersona_refs: [PER-DEV]\n",
		"ACC-INACTIVE": "id: ACC-INACTIVE\nkind: account\nstatus: inactive\nroles: [developer]\n",
		"ACC-REVOKED":  "id: ACC-REVOKED\nkind: account\nstatus: active\nrevoked: true\nroles: [developer]\n",
		"ACC-WRONG":    "id: ACC-WRONG\nkind: goal\nstatus: active\n",
		"ACC-NORBAC":   "id: ACC-NORBAC\nkind: account\nstatus: active\n",
	})
	s := newBoundaryServerRoot(root, false, false)

	_, _, _, err = s.resolveVerifiedMTLSAccount("ACC-ACTIVE", "")
	require.Error(t, err)
	_, _, _, err = s.resolveVerifiedMTLSAccount("   ", root)
	require.Error(t, err)
	_, _, _, err = s.resolveVerifiedMTLSAccount("ACC-WRONG", root)
	require.ErrorContains(t, err, "account object")
	_, _, _, err = s.resolveVerifiedMTLSAccount("ACC-INACTIVE", root)
	require.ErrorContains(t, err, "not active")
	_, _, _, err = s.resolveVerifiedMTLSAccount("ACC-REVOKED", root)
	require.ErrorContains(t, err, "revoked")
	idByEmail, roles, perms, err := s.resolveVerifiedMTLSAccount("active@example.com", root)
	require.NoError(t, err)
	assert.Equal(t, "ACC-ACTIVE", idByEmail)
	assert.Contains(t, roles, "developer")
	assert.Contains(t, perms, "write:goal")

	// resolveAndVerifyStdioAccount: untrusted ACC-SYSTEM fails, env-trusted ACC-SYSTEM succeeds, active CAS succeeds, bad CAS fails
	_, _, err = s.resolveAndVerifyStdioAccount(root, "random-client", SystemAccountID, false, map[string]any{}, InitializeParams{})
	require.Error(t, err)
	_, sysID, err := s.resolveAndVerifyStdioAccount(root, "random-client", SystemAccountID, true, map[string]any{}, InitializeParams{})
	require.NoError(t, err)
	assert.Equal(t, SystemAccountID, sysID)
	_, casID, err := s.resolveAndVerifyStdioAccount(root, "cli", "ACC-ACTIVE", false, map[string]any{}, InitializeParams{})
	require.NoError(t, err)
	assert.Equal(t, "ACC-ACTIVE", casID)
	for _, badID := range []string{"ACC-WRONG", "ACC-INACTIVE", "ACC-REVOKED", "ACC-NORBAC"} {
		_, _, badErr := s.resolveAndVerifyStdioAccount(root, "cli", badID, false, map[string]any{}, InitializeParams{})
		require.Error(t, badErr)
	}

	assert.Equal(t, "PER-STR", extractBoundPersonaFromAccount(map[string]any{"persona_refs": []string{"PER-STR"}}))
	assert.False(t, hasAnyWritePermission(nil))
	assert.True(t, hasAnyWritePermission(pkgctx.NewSecurityContext("A", []string{"admin"}, nil)))
	assert.True(t, hasAnyWritePermission(pkgctx.NewSecurityContext("A", []string{"dev"}, []string{"write:goal"})))
}

func TestBoundary_CLIBridgeSubprocessAndPermissionCacheInit(t *testing.T) {
	// Sequential: sets ZQK_STABLE_BINARY_PATH to a temp executable script
	root := t.TempDir()
	okScript := filepath.Join(root, "zqk")
	require.NoError(t, fileutil.WriteFile(okScript, []byte("#!/bin/sh\nprintf '%s\\n' '{\"ok\":true}'\n"), 0o700))
	t.Setenv(zqkenv.StableBinaryPath().Name(), okScript)

	// 1. SpecLoaderWrapper + InitializePermissionCache with loggerAdapter & eventEmitter & secCtx
	wrapper := &SpecLoaderWrapper{}
	_, err := wrapper.LoadSpecWithInheritance("goal.yaml")
	require.Error(t, err)
	assert.Nil(t, wrapper.GetResolvedFields())

	s := newBoundaryServerRoot(root, true, true)
	s.eventEmitter = NewEventEmitter(8)
	defer s.eventEmitter.Cleanup()
	pc, sac, err := InitializePermissionCache(s, &pkgctx.CliInitializationContext{ProjectRoot: root}, &mockSpecLoaderDeep2{}, &boundaryNoopLogger{})
	require.NoError(t, err)
	require.NotNil(t, pc)
	require.NotNil(t, sac)

	// 2. executeCLICommandWithContextForServer: missing _command_path + subprocess success + subprocess error
	secCtx := pkgctx.NewSystemSecurityContext()
	_, err = executeCLICommandWithContextForServer(t.Context(), map[string]any{}, secCtx, root, pc, s)
	require.Error(t, err)

	res, err := executeCLICommandWithContextForServer(t.Context(), map[string]any{"_command_path": "system status"}, secCtx, root, pc, s)
	require.NoError(t, err)
	assert.NotNil(t, res)

	failScript := filepath.Join(root, "zqk-fail")
	require.NoError(t, fileutil.WriteFile(failScript, []byte("#!/bin/sh\nprintf '%s\\n' 'boom' >&2\nexit 1\n"), 0o700))
	t.Setenv(zqkenv.StableBinaryPath().Name(), failScript)
	_, err = executeCLICommandWithContextForServer(t.Context(), map[string]any{"_command_path": "system status"}, secCtx, root, pc, s)
	require.Error(t, err)

	// 3. bootstrapCLIToolsForServerWithConfig nil guards
	require.Error(t, bootstrapCLIToolsForServerWithConfig(s, nil, secCtx, root, nil))
	require.Error(t, bootstrapCLIToolsForServerWithConfig(s, &cobra.Command{Use: "zqk"}, nil, root, nil))
}

func TestBoundary_PruneStaleEntriesAndDoctorProbes(t *testing.T) {
	t.Parallel()

	// 1. PruneStaleEntries global mode (dryRun=true then dryRun=false) + local mode
	fakeHome := t.TempDir()
	geminiCfg := filepath.Join(fakeHome, ".gemini", "config", "mcp_config.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(geminiCfg)))
	staleJSON := `{"mcpServers":{"zqk-stale":{"command":"zqk","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"/nonexistent-boundary-root-9999"}},"other-server":{"command":"echo"}}}`
	require.NoError(t, fileutil.WriteStandardFile(geminiCfg, []byte(staleJSON)))

	dryRep, err := PruneStaleEntries(PruneOptions{Global: true, DryRun: true, HomeDir: fakeHome})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, dryRep.ScannedFiles, 1)
	assert.Equal(t, 1, dryRep.PrunedCount)

	liveRep, err := PruneStaleEntries(PruneOptions{Global: true, DryRun: false, HomeDir: fakeHome})
	require.NoError(t, err)
	assert.Equal(t, 1, liveRep.PrunedCount)

	localRep, err := PruneStaleEntries(PruneOptions{Global: false, ProjectRoot: t.TempDir()})
	require.NoError(t, err)
	assert.Zero(t, localRep.PrunedCount)

	// 2. runDoctorProbes: invalid config, probeCount=0, live fake MCP script (valid + polluted stdout)
	rep := &DoctorReport{OK: true}
	runDoctorProbes(t.Context(), DoctorOptions{Probes: 1, ProbesSet: true}, "cursor", t.TempDir(), nil, false, rep)
	assert.False(t, rep.OK)

	repSkip := &DoctorReport{OK: true}
	runDoctorProbes(t.Context(), DoctorOptions{Probes: 0, ProbesSet: true}, "cursor", t.TempDir(), nil, true, repSkip)
	assert.Empty(t, repSkip.Probes)

	scriptDir := t.TempDir()
	goodMCP := filepath.Join(scriptDir, "good_mcp.sh")
	goodBody := "#!/bin/sh\n" +
		"IFS= read -r _line1\n" +
		"IFS= read -r _line2\n" +
		"IFS= read -r _line3\n" +
		"printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"serverInfo\":{\"name\":\"zqk\",\"version\":\"1.0\"}}}'\n" +
		"printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"zqk_echo\"}]}}'\n"
	require.NoError(t, fileutil.WriteFile(goodMCP, []byte(goodBody), 0o700))

	repGood := &DoctorReport{OK: true}
	runDoctorProbes(t.Context(), DoctorOptions{Probes: 1, ProbesSet: true, ProbeTimeout: 5 * time.Second}, "cursor", scriptDir, &mcpServerConfig{Command: goodMCP}, true, repGood)
	assert.True(t, repGood.OK, "expected good probe to succeed: %+v", repGood)
	assert.Equal(t, 1, repGood.ToolCount)

	// classifyMalformedStdioLine & formatDoctorProbeError & resolveDoctorProbeError
	require.ErrorContains(t, classifyMalformedStdioLine([]byte(`{"a":1}{"b":2}`)), "interleaved")
	require.ErrorContains(t, classifyMalformedStdioLine([]byte("plain banner")), "non-JSON")
	require.ErrorContains(t, resolveDoctorProbeError(errors.New("pipe closed"), doctorProbeReadResult{}), "write pipelined")
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	var stderrBuf lockedDoctorBuffer
	_, writeStderrErr := stderrBuf.Write([]byte("stderr detail"))
	require.NoError(t, writeStderrErr)
	assert.NotEmpty(t, formatDoctorProbeError(cancelCtx, t.Context(), time.Second, errors.New("x"), &stderrBuf))
	dlCtx, dlCancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer dlCancel()
	assert.Contains(t, formatDoctorProbeError(t.Context(), dlCtx, time.Second, errors.New("x"), &stderrBuf), "timed out")
	assert.Contains(t, formatDoctorProbeError(t.Context(), t.Context(), time.Second, errors.New("probe err"), &stderrBuf), "stderr detail")
}

func TestBoundary_ClientMetricsCompressionAndTriggerVerification(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// 1. ClientMetricsStore.Load (empty file + valid JSON with metrics), buffered UpdateClientID, Getters, Anomalies, CompressMetrics
	emptyFile := filepath.Join(root, "empty.json")
	require.NoError(t, fileutil.WriteStandardFile(emptyFile, nil))
	store, err := NewClientMetricsStore(emptyFile, t.Context())
	require.NoError(t, err)

	// Buffer events for seq-buf, then flush via UpdateClientID
	store.buffer["seq-buf"] = []bufferedEvent{{EventType: "tools_list", Timestamp: time.Now().Add(-10 * time.Minute)}}
	require.NoError(t, store.UpdateClientID("seq-buf", "cli-buf"))

	// Trigger anomalies: tools_list_before_initialize + long_gap_before_*
	m := &ClientSequenceMetrics{
		SequenceID: "seq-old",
		ClientID:   "cli-old",
		FirstEvent: time.Now().Add(-48 * time.Hour),
		LastEvent:  time.Now().Add(-48 * time.Hour),
		Events:     []ClientSequenceEvent{{EventType: "connect"}, {EventType: "tools_list", Duration: 10 * time.Minute}},
	}
	store.detectAnomalies(m, ClientSequenceEvent{EventType: "tools_list", Duration: 10 * time.Minute})
	assert.NotEmpty(t, m.Anomalies)

	store.metrics["seq-old"] = m
	gotSeq, err := store.GetSequenceMetrics("seq-old")
	require.NoError(t, err)
	assert.Equal(t, "cli-old", gotSeq.ClientID)
	_, err = store.GetSequenceMetrics("seq-missing")
	require.Error(t, err)
	allM, err := store.GetAllMetrics()
	require.NoError(t, err)
	assert.Contains(t, allM, "seq-old")
	byCli, err := store.GetMetricsByClientID("cli-old")
	require.NoError(t, err)
	assert.Len(t, byCli, 1)

	// CompressMetrics archives old sequence, then second run merges into existing archive
	require.NoError(t, store.CompressMetrics(time.Hour))
	store.metrics["seq-old-2"] = cloneClientSequenceMetrics(m)
	store.metrics["seq-old-2"].SequenceID = "seq-old-2"
	require.NoError(t, store.CompressMetrics(time.Hour))
	require.NoError(t, store.Load())

	compCtx, compCancel := context.WithCancel(t.Context())
	compCancel()
	tk := store.StartPeriodicCompression(compCtx, time.Hour, time.Hour)
	tk.Stop()

	// 2. handleAgentTriggerVerificationTool with ProcessGroupManager & fast-failing target
	s := newBoundaryServerRoot(root, false, false)
	pgm := NewProcessGroupManager(t.Context(), time.Second)
	s.processGroupManager = pgm
	RegisterVerificationTools(s)
	vRes, err := s.handleAgentTriggerVerificationTool(t.Context(), map[string]any{objects.FieldKeyTarget: "./nonexistent-boundary-pkg"})
	require.NoError(t, err)
	assert.Contains(t, vRes.(string), "Verification triggered")
	boundaryDiscardErr(pgm.Shutdown("boundary_test_done"))
}

type boundaryNoopLogger struct{}

func (l *boundaryNoopLogger) Debug(string, ...LogField) {}

func TestBoundary_TraceLoggingLifecycleAndDoctorSideEffects(t *testing.T) {
	// Sequential: uses t.Setenv on ZQK_MCP_TRACE & ZQK_MCP_TRACE_FILE
	root := t.TempDir()

	// 1. openTraceWriter: empty -> stderr, rolling valid, rolling blocked dir, non-rolling valid, non-rolling blocked dir
	t.Setenv(zqkenv.MCPTraceFile().Name(), "")
	w0, c0 := openTraceWriter(nil, root)
	assert.Equal(t, os.Stderr, w0)
	assert.Nil(t, c0)

	rollTrue := true
	cfgRoll := &ServerConfig{}
	cfgRoll.MCPServer.Trace.Enabled = true
	cfgRoll.MCPServer.Trace.File = "logs/rolling.log"
	cfgRoll.MCPServer.Trace.Rolling.Enabled = &rollTrue
	w1, c1 := openTraceWriter(cfgRoll, root)
	require.NotNil(t, w1)
	if c1 != nil {
		boundaryDiscardErr(c1.Close())
	}

	blocker := filepath.Join(root, "not_a_dir")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	cfgRollBad := &ServerConfig{}
	cfgRollBad.MCPServer.Trace.File = filepath.Join(blocker, "nested", "rolling.log")
	cfgRollBad.MCPServer.Trace.Rolling.Enabled = &rollTrue
	w2, c2 := openTraceWriter(cfgRollBad, root)
	assert.Equal(t, os.Stderr, w2)
	assert.Nil(t, c2)

	cfgPlain := &ServerConfig{}
	cfgPlain.MCPServer.Trace.Enabled = true
	cfgPlain.MCPServer.Trace.File = "logs/plain.log"
	w3, c3 := openTraceWriter(cfgPlain, root)
	require.NotNil(t, w3)
	if c3 != nil {
		boundaryDiscardErr(c3.Close())
	}

	cfgPlainBad := &ServerConfig{}
	cfgPlainBad.MCPServer.Trace.File = filepath.Join(blocker, "nested", "plain.log")
	w4, c4 := openTraceWriter(cfgPlainBad, root)
	assert.Equal(t, os.Stderr, w4)
	assert.Nil(t, c4)

	// 2. ServerLifecycleBuilder.InitializeTraceLogging (enabled & disabled) + Cleanup
	t.Setenv(zqkenv.MCPTrace().Name(), "1")
	s := newBoundaryServerRoot(root, false, false)
	lb := NewServerLifecycleBuilder(s)
	lb.config = cfgPlain
	lb.InitializeTraceLogging()
	lb.Cleanup()

	t.Setenv(zqkenv.MCPTrace().Name(), "0")
	lbOff := NewServerLifecycleBuilder(newBoundaryServerRoot(root, false, false))
	lbOff.InitializeTraceLogging()

	// 3. runDoctorSideEffects: created, modified, deleted, and non-zero exit
	fakeHome := t.TempDir()
	targets := collectGlobalConfigSnapshotTargets(fakeHome)
	var firstTarget string
	for _, p := range targets {
		firstTarget = p
		break
	}
	require.NotEmpty(t, firstTarget)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(firstTarget)))
	seCreate := runDoctorSideEffects(t.Context(), root, fakeHome, []string{"sh", "-c", "printf '%s\\n' '{}' > \"$1\"", "sh", firstTarget}, 5*time.Second)
	assert.False(t, seCreate.OK)
	assert.NotEmpty(t, seCreate.Changes)
	seMod := runDoctorSideEffects(t.Context(), root, fakeHome, []string{"sh", "-c", "printf '%s\\n' '{\"a\":1}' > \"$1\"", "sh", firstTarget}, 5*time.Second)
	assert.NotEmpty(t, seMod.Changes)
	seDel := runDoctorSideEffects(t.Context(), root, fakeHome, []string{"sh", "-c", "rm -f \"$1\" && exit 2", "sh", firstTarget}, 5*time.Second)
	assert.Equal(t, 2, seDel.ExitCode)
	assert.NotEmpty(t, seDel.Changes)

	// 4. runPipelinedStdioProbe: canceled ctx, spawn fail, banner pollution, timeout
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.True(t, runPipelinedStdioProbe(cancelCtx, 1, root, "cursor", mcpServerConfig{Command: "true"}, 5*time.Second).Skipped)
	assert.Contains(t, runPipelinedStdioProbe(t.Context(), 1, root, "cursor", mcpServerConfig{Command: filepath.Join(root, "no-bin")}, 5*time.Second).Error, "spawn failed")
	bannerRes := runPipelinedStdioProbe(t.Context(), 1, root, "cursor", mcpServerConfig{Command: "sh", Args: []string{"-c", "printf '%s\\n' 'plain-banner'"}}, 5*time.Second)
	assert.False(t, bannerRes.OK)
	toRes := runPipelinedStdioProbe(t.Context(), 1, root, "cursor", mcpServerConfig{Command: "sleep", Args: []string{"5"}}, 30*time.Millisecond)
	assert.Contains(t, toRes.Error, "timed out")
}

func TestBoundary_CoreSurfaceRefactorToolsAndToolExecution(t *testing.T) {
	t.Parallel()

	s := newBoundaryServerRoot(t.TempDir(), true, true)
	s.SetInProcessCLIRunner(func(_ context.Context, _ string, _ []string) (any, error) {
		return map[string]any{"ok": true}, nil
	})
	RegisterCoreSurfaceTools(s)
	RegisterRefactorTools(s)

	// Invoke registered core surface & refactor handlers directly through server.tools
	toolCalls := []struct {
		name string
		args map[string]any
	}{
		{GetToolName(coreToolWhatsNext), map[string]any{"skip_measure": true}},
		{GetToolName(coreToolPrepareContext), map[string]any{"description": "test"}},
		{GetToolName(coreToolFeedRead), map[string]any{"agent_id": "a1"}},
		{GetToolName(coreToolFeedWake), map[string]any{"message": "hi"}},
		{GetToolName(coreToolTestRun), map[string]any{"dry_run": true}},
		{GetToolName(coreToolGrep), map[string]any{"query": "nonexistent_boundary_xyz"}},
		{GetToolName(coreToolQuery), map[string]any{"query": "MATCH (n) RETURN n"}},
		{GetToolName(refactorToolRename), map[string]any{}},
		{GetToolName(refactorToolMove), map[string]any{}},
		{GetToolName(refactorToolImpact), map[string]any{}},
	}
	for _, tc := range toolCalls {
		tool, exists := s.tools[tc.name]
		require.True(t, exists, "missing tool %s", tc.name)
		_, callErr := tool.Handler(t.Context(), tc.args)
		boundaryDiscardErr(callErr)
	}

	// prepareCLIToolCommandPathArg, buildCLIToolExecContext, reportCLIToolOutcome
	a1 := map[string]any{}
	prepareCLIToolCommandPathArg("object list", a1)
	assert.NotEmpty(t, a1["_command_path"])
	a2 := map[string]any{"_command_path": "unrelated cmd"}
	prepareCLIToolCommandPathArg("object list", a2)
	assert.Contains(t, a2["_command_path"], "object list")

	cCtx, cCancel := context.WithCancel(t.Context())
	cCancel()
	execC, cancelC := s.buildCLIToolExecContext(cCtx)
	cancelC()
	assert.Error(t, execC.Err())
	liveExec, cancelLive := s.buildCLIToolExecContext(withMCPConnectionState(t.Context(), newMCPConnectionState()))
	cancelLive()
	assert.NotNil(t, liveExec)

	s.reportCLIToolOutcome("zqk_test", "system status", nil)
	s.reportCLIToolOutcome("zqk_test", "system status", errors.New("permission denied"))

	// SendLogMessage: transport not ready -> trace fallback; ready transport -> queue write; shutdown ordered -> trace
	require.NoError(t, s.SendLogMessage(LogLevelInfo, "not-ready", map[string]any{"k": "v"}))
	s.clientInitialized.Store(true)
	s.initialized.Store(true)
	s.transportWriter = bufio.NewWriter(io.Discard)
	s.transportFormat = &MessageFormat{IsRawJSON: true}
	require.NoError(t, s.SendLogMessage(LogLevelWarn, "ready-log", map[string]any{"k": "v"}))
	s.shutdownFlag.Store(1)
	require.NoError(t, s.SendLogMessage(LogLevelError, "shutdown-log", nil))
}

func TestBoundary_SpecApplierPromptPanicMetricsAndAdapter(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	em := NewEventEmitter(8)
	t.Cleanup(em.Cleanup)
	s := newBoundaryServerRoot(root, true, true)
	s.eventEmitter = em

	// 1. LoadAndApplyMCPSpecs + RegisterOnboardingPromptsFromSpec + ConvertPromptsToSpec
	require.Error(t, LoadAndApplyMCPSpecs(s, filepath.Join(root, "missing.yaml")))
	emptyDir := filepath.Join(root, "empty_specs")
	require.NoError(t, fileutil.EnsureDir(emptyDir))
	require.NoError(t, LoadAndApplyMCPSpecs(s, emptyDir))

	specFile := filepath.Join(root, "valid_spec.yaml")
	specYAML := "name: valid_spec\nprompts:\n  - name: p_boundary\n    description: boundary prompt\n    template: 'hello world'\n"
	require.NoError(t, fileutil.WriteStandardFile(specFile, []byte(specYAML)))
	require.NoError(t, LoadAndApplyMCPSpecs(s, specFile))
	require.NoError(t, RegisterOnboardingPromptsFromSpec(s, specFile))
	require.Error(t, RegisterOnboardingPromptsFromSpec(s, filepath.Join(root, "missing.yaml")))
	assert.NotNil(t, ConvertPromptsToSpec())

	// 2. runWithPromptPanicRecovery + formatQueueConcurrencyMetricsSection
	runWithPromptPanicRecovery("test panic", "boundary_op", func() { panic("boom") })
	secText := formatQueueConcurrencyMetricsSection(MetricsSnapshot{
		Queue: QueueMetrics{Depth: 2, Sent: 8, Dropped: 2, Errors: 1},
	})
	assert.Contains(t, secText, "Drop Rate: 20.00%")

	// 3. MCPServerAdapter success paths for Tool, Resource, Prompt, Roots + auth helpers
	s.initialized.Store(true)
	s.RegisterTool("boundary_ok", "ok tool", map[string]any{"type": "object"}, func(context.Context, map[string]any) (any, error) {
		return map[string]any{"ok": true}, nil
	})
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, "boundary-res.txt"), []byte("hello resource")))
	s.RegisterResource("file://boundary-res.txt", "B", "D", "text/plain")
	s.RegisterPrompt("boundary_prompt_ok", "D", nil)
	adapter := NewMCPServerAdapter(s)
	resCall, err := adapter.CallTool(t.Context(), &ToolCallParams{Name: "boundary_ok", Arguments: map[string]any{}})
	require.NoError(t, err)
	assert.False(t, resCall.IsError)
	resGet, err := adapter.GetResource(t.Context(), &ResourceGetParams{URI: "file://boundary-res.txt"})
	require.NoError(t, err)
	assert.NotEmpty(t, resGet.Contents)
	promptGet, err := adapter.GetPrompt(t.Context(), &PromptGetParams{Name: "p_boundary"})
	require.NoError(t, err)
	assert.NotEmpty(t, promptGet.Messages)
	resList, err := adapter.ListResources(t.Context(), nil)
	require.NoError(t, err)
	assert.NotEmpty(t, resList.Resources)

	// 4. authProjectRoot + enabledAuthStrategiesOrDefault with active strategy + invokeSubprocessKill
	var nilSrv *Server
	assert.Empty(t, nilSrv.authProjectRoot())
	sInit := NewServer()
	sInit.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: root}
	assert.Equal(t, root, sInit.authProjectRoot())
	s.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
			return map[string]any{"objects": []map[string]any{
				{"id": "AUTH-1", "type": "keystore", "enabled": true, "status": "active"},
			}}, nil
		},
	}
	assert.NotEmpty(t, s.enabledAuthStrategiesOrDefault(t.Context(), "cli-strat"))
	pgm := NewProcessGroupManager(t.Context(), time.Second)
	pgm.RegisterSubprocess("sub-kill-1", "test", "kill test", 0, false, func() error { return errors.New("kill err") })
	boundaryDiscardErr(pgm.Shutdown("done"))
}

func TestBoundary_ContextNilGuardsAndProxyHelpers(t *testing.T) {
	t.Parallel()

	// 1. context.go nil-ctx and nil-receiver guards
	var nilCtx context.Context
	assert.NotNil(t, withMCPConnectionState(nilCtx, nil))
	assert.Nil(t, getMCPConnectionState(nilCtx))

	var nilCS *mcpConnectionState
	assert.Nil(t, nilCS.getSecurityContext())
	nilCS.setSecurityContext(pkgctx.NewSystemSecurityContext())
	assert.Empty(t, nilCS.getClientID())
	nilCS.setClientID("x")
	nilCS.setSessionID("s")
	assert.Nil(t, nilCS.getAllowedFormats())
	nilCS.setAllowedFormats([]string{"json"})
	assert.Nil(t, nilCS.getTLSConnectionState())
	nilCS.setTLSConnectionState(&tls.ConnectionState{})

	cs := newMCPConnectionState()
	assert.Nil(t, cs.getAllowedFormats())
	cs.setAllowedFormats(nil)
	cs.setSessionID("sess-ctx-1")
	cs.setTLSConnectionState(&tls.ConnectionState{Version: tls.VersionTLS13})
	assert.Equal(t, uint16(tls.VersionTLS13), cs.getTLSConnectionState().Version)
	assert.Equal(t, t.Context(), ExtractActorContextFromArgs(t.Context(), map[string]any{"_meta": map[string]any{}}))

	// 2. proxy.go helpers: nil GetProxyDaemonStats, isConnRefused variants, closeConnQuietly
	var nilProxy *ProxyDaemon
	hb, hbf, rec := nilProxy.GetProxyDaemonStats()
	assert.Zero(t, hb+hbf+rec)
	assert.False(t, isConnRefused(nil))
	assert.True(t, isConnRefused(&net.OpError{Err: syscall.ECONNREFUSED}))
	assert.True(t, isConnRefused(&net.OpError{Err: &os.SyscallError{Err: syscall.ECONNREFUSED}}))
	assert.True(t, isConnRefused(errors.New("dial tcp: connection refused")))

	p := NewProxyDaemon("127.0.0.1:0", newBoundaryDiscardLogger())
	p.closeConnQuietly(nil, "nil_conn")
	c1, c2 := net.Pipe()
	boundaryDiscardErr(c1.Close())
	boundaryDiscardErr(c2.Close())
	p.closeConnQuietly(c1, "already_closed")
	hb, hbf, rec = p.GetProxyDaemonStats()
	assert.Zero(t, hb+hbf+rec)

	// 3. doctor.go normalizeDoctorInputs & RunDoctor nil ctx / empty root
	_, _, err := normalizeDoctorInputs(DoctorOptions{})
	require.Error(t, err)
	_, err = RunDoctor(nilCtx, DoctorOptions{})
	require.Error(t, err)
}

func TestBoundary_InitHelpersElicitStdioSessionAndVerification(t *testing.T) {
	// Sequential: uses t.Setenv on ZQK_MCP_KEYSTORE_KEY_ID
	t.Setenv(zqkenv.MCPKeystoreKeyID().Name(), "KEY-ENV-1")

	root := t.TempDir()
	writeBoundaryCASAccountFixture(t, root, map[string]string{
		"ACC-ACTIVE": "id: ACC-ACTIVE\nkind: account\nstatus: active\nroles: [developer]\npermissions: [read:*, write:goal]\npersona_refs: [PER-DEV]\n",
	})

	s := newBoundaryServerRoot(root, true, false)
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.AgentRegistry = map[string]AgentConfig{
		"agent-empty": {Roles: []string{"developer"}},
		"agent-alias": {AccountID: "ACC-ACTIVE", Roles: []string{"developer"}},
	}
	s.SetConfig(cfg)

	// extractClientInfoWithEnvFallback reads ZQK_MCP_KEYSTORE_KEY_ID
	ci := extractClientInfoWithEnvFallback(InitializeParams{}, true)
	assert.Equal(t, "KEY-ENV-1", ci[clientInfoKeystoreKeyID])

	// recordConnectionEvent with empty clientID
	s.recordConnectionEvent("seq-empty-cli", "", InitializeParams{})

	// eliciteAccountID with populated AgentRegistry (both empty & explicit AccountID)
	_, _, elicitErr := s.eliciteAccountID(t.Context(), "cli-elicit", map[string]any{}, InitializeParams{})
	require.Error(t, elicitErr)

	// resolveStdioSessionAccount: non-session object -> unmatched; valid mcp_session -> applyStdioSessionAccount active CAS
	s.storageProvider = &boundaryStubStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			if id == "non-session" {
				return map[string]any{objects.FieldKeyKind: "goal", objects.FieldKeyAccountID: "ACC-ACTIVE"}, nil
			}
			return map[string]any{objects.FieldKeyKind: objects.KindMcpSession, objects.FieldKeyAccountID: "ACC-ACTIVE"}, nil
		},
	}
	_, _, matched, err := s.resolveStdioSessionAccount(t.Context(), root, "non-session", map[string]any{})
	require.NoError(t, err)
	assert.False(t, matched)
	_, accID, matched, err := s.resolveStdioSessionAccount(t.Context(), root, "valid-sess", map[string]any{})
	require.NoError(t, err)
	assert.True(t, matched)
	assert.Equal(t, "ACC-ACTIVE", accID)

	// handleAuthenticationFlow enforcing AgentRegistry AccountID override
	_, enforcedID, err := s.handleAuthenticationFlow(t.Context(), "agent-alias", map[string]any{clientInfoAccountID: "agent-alias"}, InitializeParams{})
	require.NoError(t, err)
	assert.Equal(t, "ACC-ACTIVE", enforcedID)

	// handleAgentTriggerVerificationTool with nil PGM (hits no-PGM goroutine & target="all" branches)
	sNoPGM := newBoundaryServerRoot(root, false, false)
	vMsg, err := sNoPGM.handleAgentTriggerVerificationTool(t.Context(), map[string]any{objects.FieldKeyTarget: "all"})
	require.NoError(t, err)
	assert.Contains(t, vMsg.(string), "Verification triggered")
}

func TestBoundary_AccessControlTraceRotationAndRolePrompts(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// 1. cli_bridge_access_control: HasObjectAccessFast deny path + applyAccessControlToDirectObject
	pc := NewPermissionCache(&mockSpecLoaderDeep2{})
	oac := NewObjectAccessControl(&mockSpecLoaderDeep2{})
	secDeny := pkgctx.NewSecurityContext("ACC-DENY", []string{"guest"}, []string{})
	require.NoError(t, pc.BuildPermissionCache(secDeny))
	pc.mu.Lock()
	pc.accessCache[secDeny.AccountID+":BLI-DENY"] = false
	pc.mu.Unlock()
	singleDenied := applyAccessControlToSingleObject(map[string]any{
		"object": map[string]any{objects.FieldKeyID: "BLI-DENY", objects.FieldKeyKind: objects.KindBacklogItem},
	}, secDeny, pc, oac)
	assert.Equal(t, "access_denied", singleDenied["error_type"])

	noID := applyAccessControlToDirectObject(map[string]any{"title": "no-id"}, secDeny, pc, oac)
	assert.Equal(t, "no-id", noID["title"])
	directDenied := applyAccessControlToDirectObject(map[string]any{
		objects.FieldKeyID: "BLI-DENY", objects.FieldKeyKind: objects.KindBacklogItem,
	}, secDeny, pc, oac)
	assert.Equal(t, "access_denied", directDenied["error_type"])

	// 2. openTraceWriter open-file failure on directory path + RollingTraceWriter rotation
	dirAsFile := filepath.Join(root, "trace_is_dir")
	require.NoError(t, fileutil.EnsureDir(dirAsFile))
	cfgDirErr := &ServerConfig{}
	cfgDirErr.MCPServer.Trace.File = dirAsFile
	wDir, cDir := openTraceWriter(cfgDirErr, root)
	assert.Equal(t, os.Stderr, wDir)
	assert.Nil(t, cDir)

	rollPath := filepath.Join(root, "roll", "mcp.log")
	rw, err := NewRollingTraceWriter(rollPath, RollingTraceConfig{MaxSize: 32, MaxFiles: 2})
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		_, wErr := rw.Write([]byte("0123456789abcdef0123456789abcdef\n"))
		require.NoError(t, wErr)
	}
	require.NoError(t, rw.Close())

	// 3. RoleAwarePromptGenerator full ExecutionContextPrompt + renderWelcomePrompt
	pcFull := &ProjectContext{
		Mission: &MissionContext{ID: "MIS-1", Title: "Mission 1", Statement: "Deliver reliability"},
		Vision:  &VisionContext{ID: "VIS-1", Title: "Vision 1", Statement: "Zero regressions"},
		Strategy: &StrategyContext{
			Goals:       []GoalSummary{{ID: "GOAL-1", Title: "Goal 1", Status: "active"}},
			Roadmaps:    []RoadmapSummary{{ID: "RDM-1", Title: "Roadmap 1"}},
			Workstreams: []WorkstreamSummary{{ID: "WKS-1", Title: "WS 1"}},
		},
		CurrentState: &CurrentStateContext{
			ActivePriorityPlans: []PriorityPlanSummary{{ID: "PRI-1", Title: "Plan 1", Priority: "p0", Status: "in_progress"}},
			ActiveBacklogItems:  4,
		},
		Policies: &PoliciesContext{
			Architecture: []PolicySummary{{ID: "POL-A", Title: "Arch"}},
			Code:         []PolicySummary{{ID: "POL-C", Title: "Code"}},
			Workflow:     []PolicySummary{{ID: "POL-W", Title: "Workflow"}},
			Onboarding:   []PolicySummary{{ID: "POL-O", Title: "Onboard"}},
			Planning:     []PolicySummary{{ID: "POL-P", Title: "Plan"}},
		},
	}
	gen := NewRoleAwarePromptGenerator(pcFull, []string{"architect", "developer"})
	assert.Contains(t, gen.GenerateExecutionContextPrompt(), "PRI-1")
	assert.NotEmpty(t, renderWelcomePrompt(gen))
}

func TestBoundary_ProxyNilGuardsAllowlistAndPendingSessions(t *testing.T) {
	t.Parallel()

	// 1. ProxyDaemon nil-receiver guards + Start error/EOF/canceled paths
	var nilProxy *ProxyDaemon
	assert.Nil(t, nilProxy.WithTLS(ClientTLSOptions{CAFile: "ca.pem"}))
	assert.Empty(t, nilProxy.getTLSOpts().CAFile)
	_, err := nilProxy.dialDaemon(t.Context(), time.Second)
	require.Error(t, err)
	assert.Empty(t, nilProxy.resolveDaemonToken())

	pErr := NewProxyDaemon("127.0.0.1:0", newBoundaryDiscardLogger())
	pErr.stdin = boundaryFailReader{err: errors.New("stdin broken")}
	pErr.stdout = io.Discard
	err = pErr.Start(t.Context())
	require.ErrorContains(t, err, "failed to read from stdio")

	cCtx, cCancel := context.WithCancel(t.Context())
	cCancel()
	assert.ErrorIs(t, pErr.Start(cCtx), context.Canceled)

	// 2. Sandbox allowlist boundaries: null byte, sort, go --, rg --, env without '='
	require.ErrorContains(t, checkSandboxAllowlist("echo \x00bad"), "null byte")
	require.ErrorContains(t, checkSandboxAllowlist("sort --compress-program=sh"), "sort")
	require.NoError(t, checkSandboxAllowlist("go test -- -v"))
	require.NoError(t, checkSortSandboxArgs([]string{"sort", "--", "--compress-program=sh"}))
	require.NoError(t, checkRgSandboxArgs([]string{"rg", "--", "--pre=sh"}))
	envOut := sandboxedBashEnv([]string{"NO_EQUALS_ENTRY", "PATH=/usr/bin"})
	assert.Contains(t, envOut, "NO_EQUALS_ENTRY")

	// 3. Pending auth session expiry/eviction & legacy MCP session migration duplicate removal
	s := newBoundaryServerRoot(t.TempDir(), false, false)
	s.pendingAuthSessions = map[string]pendingAuthSession{
		"expired-1": {SessionID: "expired-1", CreatedAt: time.Now().Add(-2 * pendingAuthSessionTTL)},
		"expired-2": {SessionID: "expired-2", CreatedAt: time.Now().Add(-2 * pendingAuthSessionTTL)},
	}
	_, ok := s.consumePendingAuthSession("")
	assert.False(t, ok)
	_, ok = s.consumePendingAuthSession("expired-1")
	assert.False(t, ok)
	freshID := s.createPendingAuthSession("cli-1", "client")
	assert.NotEmpty(t, freshID)
	_, ok = s.consumePendingAuthSession(freshID)
	assert.True(t, ok)

	root := t.TempDir()
	legacyDir := filepath.Join(root, paths.ProcessDir, "mcp_sessions")
	stateDir := mcpSessionsDir(root)
	require.NoError(t, fileutil.EnsureDir(legacyDir))
	require.NoError(t, fileutil.EnsureDir(stateDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(legacyDir, ".next_MCP_seq"), []byte("5")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(legacyDir, "MCP-001.yaml"), []byte("id: MCP-001\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(stateDir, "MCP-001.yaml"), []byte("id: MCP-001\n")))
	migrateLegacyMCPSessionsIfPresent(root, stateDir)
	assert.False(t, fileutil.Exists(filepath.Join(legacyDir, "MCP-001.yaml")))

	// createAuthenticationSession MkdirAll error when .zqk/state is a regular file
	rootBlock := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(rootBlock, paths.ProcessDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rootBlock, paths.ProjectDataDir, paths.StateDir), []byte("file")))
	sBlock := newBoundaryServerRoot(rootBlock, false, false)
	_, err = sBlock.createAuthenticationSession(t.Context(), "cli", "name", "ACC-1")
	require.Error(t, err)
}

func TestBoundary_CoreGrepFeedReadAndReportEnrichmentHelpers(t *testing.T) {
	t.Parallel()

	// 1. HandleGrep: path, bounds clamping, AST compact mode, compliance rollup, invalid regex error
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, "sample.go"), []byte("package sample\n\nfunc SampleBoundaryFunc() {}\n")))
	s := newBoundaryServerRoot(root, false, true)

	compactRes, err := HandleGrep(t.Context(), s, map[string]any{
		"query":      "SampleBoundaryFunc",
		"path":       ".",
		"ast":        true,
		"kind":       "func",
		"max_count":  float64(-1),
		"max_tokens": float64(-1),
		"format":     "compact",
	})
	require.NoError(t, err)
	assert.Contains(t, compactRes.(map[string]any), "output")

	_, err = HandleGrep(t.Context(), s, map[string]any{"query": "[unclosed-regex", "regex": true})
	require.Error(t, err)

	// 2. HandleFeedRead: limit clamping > 200 + empty agent_id elicitation
	_, err = HandleFeedRead(t.Context(), s, map[string]any{"agent_id": "seat-1", mcpToolArgKeyLimit: float64(500)})
	require.NoError(t, err)
	sEmptyAcct := newBoundaryServerRoot(root, false, false)
	sEmptyAcct.SetSecurityContext(pkgctx.NewSecurityContext("", []string{"developer"}, []string{"*"}))
	_, err = HandleFeedRead(t.Context(), sEmptyAcct, map[string]any{})
	require.Error(t, err)

	// 3. Report enrichment short-circuit & empty-root / corrupt-YAML branches
	matPre := map[string]any{reportKeyObjectsMatured: 1, reportKeyObjectsDraft: 2, reportKeyObjectsPending: 3}
	assert.Equal(t, 1, enrichMaturationReportArgs("", matPre)[reportKeyObjectsMatured])
	assert.Zero(t, collectWorkspaceMaturationCounts("").matured)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProcessDir, "corrupt.yaml"), []byte(":::bad")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProcessDir, "draft.yaml"), []byte("status: draft\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProcessDir, "done.yaml"), []byte("status: complete\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProcessDir, "pend.yaml"), []byte("status: planned\n")))
	mc := collectWorkspaceMaturationCounts(root)
	assert.GreaterOrEqual(t, mc.matured, 1)
	assert.GreaterOrEqual(t, mc.draft, 1)
	assert.GreaterOrEqual(t, mc.pending, 1)

	vitPre := map[string]any{reportKeyHealthScore: 99, reportKeyMemoryUsageMB: 1.0, reportKeyGoroutineCount: 1, reportKeyCircuitHealth: "ok"}
	assert.Equal(t, 99, enrichVitalityReportArgs("", vitPre)[reportKeyHealthScore])
	qaPre := map[string]any{reportKeyTestsPassed: 10, reportKeyTestsFailed: 0, reportKeyTestsSkipped: 0, reportKeyCoveragePct: 95.0}
	assert.Equal(t, 10, enrichQASuccessReportArgs("", qaPre)[reportKeyTestsPassed])
	assert.Zero(t, collectWorkspaceQACounts("").passed)
}

func TestBoundary_MimeAdaptersLoopbackTokensAndObserverEdges(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// 1. resource_mime_adapters.go empty/missing/heading/structured boundaries
	emptyFile := filepath.Join(root, "empty.md")
	require.NoError(t, fileutil.WriteStandardFile(emptyFile, nil))
	subMD := filepath.Join(root, "sub.md")
	require.NoError(t, fileutil.WriteStandardFile(subMD, []byte("intro\n## Sub Heading\n")))
	longTXT := filepath.Join(root, "long.txt")
	require.NoError(t, fileutil.WriteStandardFile(longTXT, []byte(strings.Repeat("x", 220)+"\n")))

	md := &MarkdownAdapter{}
	assert.Empty(t, md.ExtractDescription(filepath.Join(root, "absent.md")))
	assert.Empty(t, md.ExtractDescription(emptyFile))
	assert.Equal(t, "Documentation: Sub Heading", md.ExtractDescription(subMD))
	assert.Empty(t, md.ExtractTitle(emptyFile))
	assert.Empty(t, md.ExtractMetadata(emptyFile))

	pt := &PlainTextAdapter{}
	assert.Empty(t, pt.ExtractDescription(emptyFile))
	assert.Empty(t, pt.ExtractDescription(longTXT))

	assert.Empty(t, extractStructuredDescription(nil))
	assert.Equal(t, "Documentation: Lower", extractStructuredDescription(map[string]any{objects.FieldKeyTitle: "Lower"}))
	assert.Equal(t, "Documentation: Upper", extractStructuredDescription(map[string]any{"Title": "Upper"}))
	assert.Empty(t, extractStructuredDescription(map[string]any{"other": "v"}))

	// 2. agent_registry.go loopback token & trusted stdio edge cases
	cfgTrust := &ServerConfig{}
	cfgTrust.MCPServer.Security.TrustedStdioClients = []string{"  ", "my-ide"}
	assert.True(t, isTrustedStdioClient("my-ide", "", cfgTrust))
	assert.False(t, verifyLocalStdioToken("", InitializeParams{}))
	mcpDir := filepath.Dir(paths.MCPConfigPath(root))
	require.NoError(t, fileutil.EnsureDir(mcpDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(mcpDir, stdioTokenFilename), []byte("   \n")))
	assert.False(t, verifyLocalStdioToken(root, InitializeParams{}))
	assert.Empty(t, ReadLoopbackDaemonToken(""))

	var nilSrv *Server
	assert.Empty(t, nilSrv.ensureLoopbackToken())
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(mcpDir, daemonTokenFilename), []byte("tok-d\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(mcpDir, stdioTokenFilename), []byte("tok-s\n")))
	sTok := newBoundaryServerRoot(root, false, false)
	assert.False(t, sTok.verifyLoopbackAdapterToken(InitializeParams{
		Capabilities: map[string]any{clientInfoStdioTok: "wrong-token"},
	}))
	assert.True(t, sTok.verifyLoopbackAdapterToken(InitializeParams{
		Capabilities: map[string]any{clientInfoStdioTok: "tok-s"},
	}))

	// 3. tools_observer.go search no-hits, limit float64/int, register error paths, nil args guidance
	noHit, err := HandleObserverSearch(t.Context(), root, map[string]any{"name": "NoSuchBoundarySym999", mcpToolArgKeyLimit: float64(5)})
	require.NoError(t, err)
	assert.Contains(t, noHit.(string), "No AST hits")
	assert.Equal(t, 7, observerSearchLimit(map[string]any{mcpToolArgKeyLimit: 7}))

	sObs := newBoundaryServerRoot(root, false, true)
	_, err = sObs.handleObserverRegisterTool(t.Context(), map[string]any{})
	require.ErrorContains(t, err, "account_id is required")
	sObs.config = nil
	_, err = sObs.handleObserverRegisterTool(t.Context(), map[string]any{"account_id": "ACC-OBS", "roles": []any{"dev"}})
	require.ErrorContains(t, err, "not loaded")
	_, err = sObs.handleObserverRequestGuidanceTool(t.Context(), nil)
	require.Error(t, err)
}
