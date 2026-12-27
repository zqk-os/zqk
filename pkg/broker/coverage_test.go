package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingReader struct {
	err error
}

func (r failingReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

func TestBroker_ConstructorsHelpersAndNilReceivers(t *testing.T) {
	t.Parallel()

	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	// NewPrivilegedBroker fail-closed validation.
	_, err := NewPrivilegedBroker(nil, auditLog)
	require.Error(t, err)
	_, err = NewPrivilegedBroker(store, nil)
	require.Error(t, err)

	// Nil receiver guards.
	var nilBroker *PrivilegedBroker
	assert.Error(t, nilBroker.RegisterAdapter(&mockCapabilityAdapter{capability: "cap.a"}))
	assert.Nil(t, nilBroker.RegisteredCapabilities())
	assert.Nil(t, nilBroker.AuditLog())
	assert.Equal(t, DefaultMaxOutputBytes, nilBroker.effectiveMaxOutputBytes())
	nilBroker.recordAuditBestEffort(AuditEntry{RequestID: "BREQ-NIL"})
	_, err = nilBroker.Execute(context.Background(), BrokerRequest{Capability: "cap.a", Principal: testPrincipalAlice})
	require.Error(t, err)

	// RegisterAdapter validation & RegisteredCapabilities sorting.
	assert.Error(t, brk.RegisterAdapter(nil))
	assert.Error(t, brk.RegisterAdapter(&mockCapabilityAdapter{capability: "   "}))
	assert.Error(t, brk.RegisterAdapter(&mockCapabilityAdapter{capability: "cap with space"}))

	require.NoError(t, brk.RegisterAdapter(&mockCapabilityAdapter{capability: "z.cap"}))
	require.NoError(t, brk.RegisterAdapter(&mockCapabilityAdapter{capability: "a.cap"}))
	assert.Equal(t, []string{"a.cap", "z.cap"}, brk.RegisteredCapabilities())

	// Non-positive MaxOutputBytes falls back to DefaultMaxOutputBytes.
	brk.MaxOutputBytes = 0
	assert.Equal(t, DefaultMaxOutputBytes, brk.effectiveMaxOutputBytes())

	// resolveRequestTimeout boundaries.
	assert.Equal(t, DefaultRequestTimeout, resolveRequestTimeout(0))
	assert.Equal(t, DefaultRequestTimeout, resolveRequestTimeout(-time.Second))
	assert.Equal(t, MaxRequestTimeout, resolveRequestTimeout(MaxRequestTimeout+time.Hour))
	assert.Equal(t, 5*time.Second, resolveRequestTimeout(5*time.Second))

	// Nil error receivers in types.go.
	var nilUnk *UnknownCapabilityError
	assert.Equal(t, "broker denied: unknown capability", nilUnk.Error())
	var nilInv *InvalidRequestError
	assert.Equal(t, "broker denied: invalid request", nilInv.Error())

	// Execute with nil context and adapter error containing an extra secret.
	const dummyExtraSecret = "zqk-dummy-test-marker-987654321"
	brk.SecretProvider = func() []string { return []string{dummyExtraSecret} }

	errAdapter := &mockCapabilityAdapter{
		capability: "err.cap",
		executeFn: func(_ context.Context, _ BrokerRequest, _ guard.CapabilityGrant) (AdapterOutput, error) {
			return AdapterOutput{ExitCode: 2, Stderr: "leaked " + dummyExtraSecret}, errors.New("boom " + dummyExtraSecret)
		},
	}
	require.NoError(t, brk.RegisterAdapter(errAdapter))
	_, err = store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "err.cap",
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeStanding,
		Reason:     "error redaction test",
	}, signer)
	require.NoError(t, err)

	var nilCtx context.Context
	res, execErr := brk.Execute(nilCtx, BrokerRequest{
		Capability: "err.cap",
		Operation:  "run",
		Principal:  testPrincipalAlice,
		Timeout:    2 * time.Second,
	})
	require.Error(t, execErr)
	assert.NotContains(t, execErr.Error(), dummyExtraSecret)
	assert.Contains(t, execErr.Error(), RedactedPlaceholder)
	assert.NotContains(t, res.Stderr, dummyExtraSecret)
	assert.Equal(t, 2, res.ExitCode)
}

func TestRedact_NestedArgumentsAndUTF8Bounds(t *testing.T) {
	t.Parallel()

	// Empty input & longest-first extra secret scrubbing.
	assert.Equal(t, "", RedactCredentials("", []string{"ignored"}))
	scrubbed := RedactCredentials("prefix-long-secret-suffix", []string{"", "secret", "prefix-long-secret-suffix"})
	assert.Equal(t, RedactedPlaceholder, scrubbed)

	// Nil / empty arguments map.
	assert.Nil(t, RedactArguments(nil, nil))
	assert.Nil(t, RedactArguments(map[string]any{}, nil))

	const customVal = "custom-ephemeral-val-42"
	origSlice := []string{"safe", "contains " + customVal}
	args := map[string]any{
		"password":    "plain-pass",
		"api_key":     "plain-key",
		"flags":       origSlice,
		"mixed_items": []any{"ok", "has " + customVal, []string{customVal}, map[string]any{"auth_token": "abc", "note": customVal}, 99, true},
		"nested_map":  map[string]any{"client_secret": "hidden", "label": "tag-" + customVal},
		"count":       7,
	}

	redacted := RedactArguments(args, []string{customVal})
	assert.Equal(t, RedactedPlaceholder, redacted["password"])
	assert.Equal(t, RedactedPlaceholder, redacted["api_key"])
	assert.Equal(t, 7, redacted["count"])

	// Verify []string was deep-copied and redacted without mutating original.
	redactedFlags, ok := redacted["flags"].([]string)
	require.True(t, ok)
	assert.Equal(t, []string{"safe", "contains " + RedactedPlaceholder}, redactedFlags)
	assert.Equal(t, "contains "+customVal, origSlice[1])

	// Verify []any nested recursion.
	mixed, ok := redacted["mixed_items"].([]any)
	require.True(t, ok)
	assert.Equal(t, "has "+RedactedPlaceholder, mixed[1])
	assert.Equal(t, []string{RedactedPlaceholder}, mixed[2])
	nestedInSlice, ok := mixed[3].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, RedactedPlaceholder, nestedInSlice["auth_token"])
	assert.Equal(t, RedactedPlaceholder, nestedInSlice["note"])
	assert.Equal(t, 99, mixed[4])
	assert.Equal(t, true, mixed[5])

	// Verify map[string]any recursion.
	nestedMap, ok := redacted["nested_map"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, RedactedPlaceholder, nestedMap["client_secret"])
	assert.Equal(t, "tag-"+RedactedPlaceholder, nestedMap["label"])

	// BoundOutput & truncateUTF8 edge cases.
	out, trunc := BoundOutput("hello", 0)
	assert.False(t, trunc)
	assert.Equal(t, "hello", out)

	// Limit smaller than len(truncatedSuffix) truncates cleanly without appending suffix.
	tiny, trunc := BoundOutput("héllo 世界", 4)
	assert.True(t, trunc)
	assert.True(t, utf8.ValidString(tiny))
	assert.LessOrEqual(t, len(tiny), 4)

	// Multi-byte UTF-8 boundary truncation with suffix.
	multi := strings.Repeat("界", 20)
	bounded, trunc := BoundOutput(multi, len(truncatedSuffix)+5)
	assert.True(t, trunc)
	assert.True(t, utf8.ValidString(bounded))
	assert.True(t, strings.HasSuffix(bounded, truncatedSuffix))

	assert.Equal(t, "", strutil.CutUTF8Bytes("abc", 0))
	assert.Equal(t, "abc", strutil.CutUTF8Bytes("abc", 10))
}

func TestAuditLog_FiltersNilGuardsAndCorruptionDetection(t *testing.T) {
	t.Parallel()

	// Constructor and nil receiver guards.
	_, err := NewAuditLog("   ")
	require.Error(t, err)

	var nilLog *AuditLog
	assert.Equal(t, "", nilLog.Path())
	_, err = nilLog.Record(AuditEntry{})
	assert.Error(t, err)
	_, err = nilLog.Query(AuditQueryFilter{})
	assert.Error(t, err)
	assert.Error(t, nilLog.VerifyChain())

	// Fresh log (file does not exist yet): Query returns empty, VerifyChain passes.
	root := t.TempDir()
	al, err := NewAuditLog(root)
	require.NoError(t, err)

	emptyEntries, err := al.Query(AuditQueryFilter{})
	require.NoError(t, err)
	assert.Empty(t, emptyEntries)
	require.NoError(t, al.VerifyChain())

	// Record two entries with explicit non-UTC timestamps to exercise all query filters.
	loc := time.FixedZone("UTC+2", 2*3600)
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, loc)
	t2 := t1.Add(10 * time.Minute)

	_, err = al.Record(AuditEntry{
		Timestamp:  t1,
		RequestID:  "BREQ-1",
		Principal:  testPrincipalAlice,
		PersonaRef: testPersonaBuilder,
		Role:       "Release-Engineer",
		Capability: testCapContainerBuild,
		Operation:  "build",
		GrantID:    "GRT-1",
		Decision:   DecisionAllowed,
	})
	require.NoError(t, err)

	_, err = al.Record(AuditEntry{
		Timestamp:  t2,
		RequestID:  "BREQ-2",
		Principal:  testPrincipalBob,
		PersonaRef: "PER-OTHER",
		Role:       "viewer",
		Capability: testCapPackagePublish,
		Operation:  "publish",
		GrantID:    "GRT-2",
		Decision:   DecisionDeniedNoGrant,
	})
	require.NoError(t, err)
	require.NoError(t, al.VerifyChain())

	// Exercise each filter predicate.
	sinceMid := t1.Add(5 * time.Minute)
	untilMid := t1.Add(5 * time.Minute)

	filterCases := []struct {
		name      string
		filter    AuditQueryFilter
		wantCount int
		wantReqID string
	}{
		{name: "by RequestID", filter: AuditQueryFilter{RequestID: "BREQ-1"}, wantCount: 1, wantReqID: "BREQ-1"},
		{name: "by Principal", filter: AuditQueryFilter{Principal: testPrincipalBob}, wantCount: 1, wantReqID: "BREQ-2"},
		{name: "by PersonaRef", filter: AuditQueryFilter{PersonaRef: testPersonaBuilder}, wantCount: 1, wantReqID: "BREQ-1"},
		{name: "by Role fold", filter: AuditQueryFilter{Role: "release-engineer"}, wantCount: 1, wantReqID: "BREQ-1"},
		{name: "by Capability", filter: AuditQueryFilter{Capability: testCapPackagePublish}, wantCount: 1, wantReqID: "BREQ-2"},
		{name: "by Operation", filter: AuditQueryFilter{Operation: "build"}, wantCount: 1, wantReqID: "BREQ-1"},
		{name: "by GrantID", filter: AuditQueryFilter{GrantID: "GRT-2"}, wantCount: 1, wantReqID: "BREQ-2"},
		{name: "by Decision", filter: AuditQueryFilter{Decision: DecisionDeniedNoGrant}, wantCount: 1, wantReqID: "BREQ-2"},
		{name: "by Since", filter: AuditQueryFilter{Since: &sinceMid}, wantCount: 1, wantReqID: "BREQ-2"},
		{name: "by Until", filter: AuditQueryFilter{Until: &untilMid}, wantCount: 1, wantReqID: "BREQ-1"},
		{name: "by Limit", filter: AuditQueryFilter{Limit: 1}, wantCount: 1, wantReqID: "BREQ-1"},
	}

	for _, tc := range filterCases {
		t.Run(tc.name, func(t *testing.T) {
			got, qErr := al.Query(tc.filter)
			require.NoError(t, qErr)
			require.Len(t, got, tc.wantCount)
			assert.Equal(t, tc.wantReqID, got[0].RequestID)
		})
	}

	// Blank lines in JSONL are skipped cleanly.
	rawData, err := fileutil.ReadFile(al.Path())
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(al.Path(), append([]byte("\n   \n"), rawData...), paths.FilePerm600))
	require.NoError(t, al.VerifyChain())

	// Corrupt JSON fails closed on Query, VerifyChain, and Record.
	corruptRoot := t.TempDir()
	corruptLog, err := NewAuditLog(corruptRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(corruptLog.Path()), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(corruptLog.Path(), []byte("{not-json\n"), paths.FilePerm600))
	_, err = corruptLog.Query(AuditQueryFilter{})
	assert.Error(t, err)
	assert.Error(t, corruptLog.VerifyChain())
	_, err = corruptLog.Record(AuditEntry{RequestID: "BREQ-CORRUPT"})
	assert.Error(t, err)

	// Missing entry_hash on last line fails readHeadHashLocked on Record.
	missingHashRoot := t.TempDir()
	missingHashLog, err := NewAuditLog(missingHashRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(missingHashLog.Path()), paths.DirPerm755))
	noHashLine, err := json.Marshal(AuditEntry{RequestID: "BREQ-NOHASH", PrevHash: "genesis"})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(missingHashLog.Path(), append(noHashLine, '\n'), paths.FilePerm600))
	_, err = missingHashLog.Record(AuditEntry{RequestID: "BREQ-NEXT"})
	assert.Error(t, err)

	// Broken prev_hash triggers VerifyChain failure.
	assert.Error(t, missingHashLog.VerifyChain())
}

func TestSocket_ErrorClassificationEdgeCasesAndClientGuards(t *testing.T) {
	defer goleak.VerifyNone(t)

	// PeerIdentityError formatting.
	var nilPeerErr *PeerIdentityError
	assert.Equal(t, "broker socket denied: peer identity verification failed", nilPeerErr.Error())
	assert.Contains(t, (&PeerIdentityError{Reason: "ucred unavailable"}).Error(), "ucred unavailable")
	assert.Contains(t, (&PeerIdentityError{ExpectedUID: 501, ActualUID: 0}).Error(), "peer uid 0 does not match server uid 501")

	// classifyBrokerSocketError across all branches.
	assert.Equal(t, "", classifyBrokerSocketError(nil))
	assert.Equal(t, socketErrorCodeUnknownCapability, classifyBrokerSocketError(&UnknownCapabilityError{Capability: "x"}))
	assert.Equal(t, socketErrorCodeInvalidRequest, classifyBrokerSocketError(&InvalidRequestError{Reason: "bad"}))
	assert.Equal(t, socketErrorCodeDeniedConstraint, classifyBrokerSocketError(&guard.CapabilityConstraintError{Capability: "x"}))
	assert.Equal(t, socketErrorCodeDeniedNoGrant, classifyBrokerSocketError(&guard.CapabilityDeniedError{Capability: "x"}))
	assert.Equal(t, socketErrorCodeExecutionError, classifyBrokerSocketError(errors.New("other")))

	// ResolveBrokerSocketPath with empty root falls back cleanly.
	assert.NotEmpty(t, ResolveBrokerSocketPath("   "))

	// DefaultPeerUIDVerifier fails closed on non-Unix net.Conn.
	c1, c2 := net.Pipe()
	defer func() {
		_ = c1.Close()
		_ = c2.Close()
	}()
	peerErr := DefaultPeerUIDVerifier(c1)
	require.Error(t, peerErr)
	var pie *PeerIdentityError
	require.ErrorAs(t, peerErr, &pie)

	// readBoundedLine error paths.
	_, tooLarge, err := readBoundedLine(strings.NewReader("   \n"), 64)
	assert.False(t, tooLarge)
	assert.Error(t, err)

	_, tooLarge, err = readBoundedLine(failingReader{err: io.ErrUnexpectedEOF}, 64)
	assert.False(t, tooLarge)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)

	_, tooLarge, err = readBoundedLine(strings.NewReader(strings.Repeat("x", 32)+"\n"), 8)
	assert.True(t, tooLarge)
	assert.NoError(t, err)

	// NewSocketServer validation & nil server guards.
	_, brk, _, _, _ := setupSocketTestBroker(t)
	_, err = NewSocketServer(nil, SocketServerConfig{SocketPath: filepath.Join(t.TempDir(), "s.sock")})
	require.Error(t, err)
	_, err = NewSocketServer(brk, SocketServerConfig{})
	require.Error(t, err)

	var nilSrv *SocketServer
	assert.Equal(t, "", nilSrv.SocketPath())
	assert.NoError(t, nilSrv.Close(context.Background()))

	// SocketClient nil / empty path / unreachable socket guards.
	var nilClient *SocketClient
	assert.Error(t, nilClient.Ping(context.Background()))
	_, err = NewSocketClient("  ").Execute(context.Background(), BrokerRequest{})
	assert.Error(t, err)
	assert.Error(t, NewSocketClient(filepath.Join(t.TempDir(), "missing.sock")).Ping(context.Background()))

	// Live socket server testing invalid execute payload, nil ctx Ping/Close, and oversized response.
	projectRoot := t.TempDir()
	srv, err := NewSocketServer(brk, SocketServerConfig{ProjectRoot: projectRoot})
	require.NoError(t, err)

	// Ping with nil context uses context.Background() fallback.
	client := NewSocketClient(srv.SocketPath())
	var nilCtx context.Context
	require.NoError(t, client.Ping(nilCtx))

	// Execute action with nil Request payload returns invalid_request.
	rawConn, err := net.Dial("unix", srv.SocketPath())
	require.NoError(t, err)
	_, err = rawConn.Write([]byte(`{"action":"execute"}` + "\n"))
	require.NoError(t, err)
	rawResp, tooLarge, err := readBoundedLine(rawConn, DefaultMaxSocketResponseBytes)
	_ = rawConn.Close()
	require.NoError(t, err)
	require.False(t, tooLarge)
	var resp SocketResponse
	require.NoError(t, json.Unmarshal(rawResp, &resp))
	assert.False(t, resp.OK)
	assert.Equal(t, socketErrorCodeInvalidRequest, resp.ErrorCode)

	// Empty connection close exercises server readErr branch cleanly.
	emptyConn, err := net.Dial("unix", srv.SocketPath())
	require.NoError(t, err)
	_ = emptyConn.Close()

	// Oversized response on client side fails closed.
	tinyClient := NewSocketClient(srv.SocketPath())
	tinyClient.MaxResponseBytes = 4
	assert.Error(t, tinyClient.Ping(context.Background()))

	// Close with nil context drains cleanly.
	require.NoError(t, srv.Close(nilCtx))
}
