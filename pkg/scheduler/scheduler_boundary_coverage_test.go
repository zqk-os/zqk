package scheduler

import (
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
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryStubTSDB struct {
	storagepkg.TSDBProvider
	res *storagepkg.TSDBQueryResult
	err error
}

func (s *boundaryStubTSDB) Query(_ context.Context, _ storagepkg.TSDBQuery) (*storagepkg.TSDBQueryResult, error) {
	return s.res, s.err
}

func generateBoundaryCertPair(t *testing.T, cn string) (caPEM []byte, leaf *x509.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Boundary Test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)
	parsedLeaf, err := x509.ParseCertificate(leafDER)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), parsedLeaf
}

func TestBoundary_AuthHooksJWTAndAPIKeyAndDeny(t *testing.T) {
	ctx := context.Background()
	req := httptest.NewRequest(http.MethodPost, "/cb", nil)

	// Deny & OAuth2 hooks.
	ok, _, _, err := NewDenyAuthHook("typo").Authenticate(ctx, req)
	assert.False(t, ok)
	require.Error(t, err)
	ok, _, _, err = NewOAuth2AuthHook().Authenticate(ctx, req)
	assert.False(t, ok)
	require.Error(t, err)

	// APIKeyAuthHook: missing, nil map, wrong key, header match, query match.
	apiHook := NewAPIKeyAuthHook(map[string]string{"k-good": "svc-1", "k-empty": ""})
	ok, _, _, err = apiHook.Authenticate(ctx, req)
	require.NoError(t, err)
	assert.False(t, ok)

	ok, _, _, err = NewAPIKeyAuthHook(nil).Authenticate(ctx, httptest.NewRequest(http.MethodPost, "/cb?api_key=x", nil))
	require.NoError(t, err)
	assert.False(t, ok)

	reqHdr := httptest.NewRequest(http.MethodPost, "/cb", nil)
	reqHdr.Header.Set("X-API-Key", "k-good")
	ok, sub, perms, err := apiHook.Authenticate(ctx, reqHdr)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "svc-1", sub)
	assert.Equal(t, []string{"callback:write"}, perms)

	ok, sub, _, err = apiHook.Authenticate(ctx, httptest.NewRequest(http.MethodPost, "/cb?api_key=k-good", nil))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "svc-1", sub)

	ok, _, _, err = apiHook.Authenticate(ctx, httptest.NewRequest(http.MethodPost, "/cb?api_key=k-empty", nil))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestBoundary_AuthHooksJWTMatrix(t *testing.T) {
	ctx := context.Background()
	req := httptest.NewRequest(http.MethodPost, "/cb", nil)

	// JWTAuthHook: empty secret, missing header, bad token, wrong issuer, empty sub, scope, default perms.
	ok, _, _, err := NewJWTAuthHook("", "iss").Authenticate(ctx, req)
	require.NoError(t, err)
	assert.False(t, ok)

	jwtHook := NewJWTAuthHook("test-secret-key", "zqk-iss")
	ok, _, _, err = jwtHook.Authenticate(ctx, req)
	require.NoError(t, err)
	assert.False(t, ok)

	signTok := func(c jwtClaims) string {
		t.Helper()
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
		s, serr := tok.SignedString([]byte("test-secret-key"))
		require.NoError(t, serr)
		return s
	}
	jwtReq := func(tok string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/cb", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}
	ok, _, _, err = jwtHook.Authenticate(ctx, jwtReq("not-a-jwt"))
	require.NoError(t, err)
	assert.False(t, ok)

	ok, _, _, err = jwtHook.Authenticate(ctx, jwtReq(signTok(jwtClaims{RegisteredClaims: jwt.RegisteredClaims{Issuer: "wrong", Subject: "u1"}})))
	require.NoError(t, err)
	assert.False(t, ok)

	ok, _, _, err = jwtHook.Authenticate(ctx, jwtReq(signTok(jwtClaims{RegisteredClaims: jwt.RegisteredClaims{Issuer: "zqk-iss"}})))
	require.NoError(t, err)
	assert.False(t, ok)

	ok, sub, perms, err := jwtHook.Authenticate(ctx, jwtReq(signTok(jwtClaims{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "zqk-iss", Subject: "u1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
		Scope:            "read,write",
	})))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "u1", sub)
	assert.Equal(t, []string{"read", "write"}, perms)

	ok, _, perms, err = jwtHook.Authenticate(ctx, jwtReq(signTok(jwtClaims{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "zqk-iss", Subject: "u2"},
	})))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"callback:write"}, perms)
}

func TestBoundary_AuthHooksX509AndFactory(t *testing.T) {
	ctx := context.Background()
	caPEM, leaf := generateBoundaryCertPair(t, "client-boundary")
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, fileutil.WriteSecureFile(caPath, caPEM))
	badPEMPath := filepath.Join(t.TempDir(), "bad.pem")
	require.NoError(t, fileutil.WriteSecureFile(badPEMPath, []byte("not-pem")))

	reqNoTLS := httptest.NewRequest(http.MethodPost, "/cb", nil)
	ok, _, _, err := NewX509AuthHook("").Authenticate(ctx, reqNoTLS)
	require.NoError(t, err)
	assert.False(t, ok)

	ok, _, _, err = NewX509AuthHook(caPath).Authenticate(ctx, reqNoTLS)
	require.NoError(t, err)
	assert.False(t, ok)

	reqTLS := httptest.NewRequest(http.MethodPost, "/cb", nil)
	reqTLS.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}

	ok, _, _, err = NewX509AuthHook(filepath.Join(t.TempDir(), "missing.pem")).Authenticate(ctx, reqTLS)
	require.NoError(t, err)
	assert.False(t, ok)

	ok, _, _, err = NewX509AuthHook(badPEMPath).Authenticate(ctx, reqTLS)
	require.NoError(t, err)
	assert.False(t, ok)

	ok, sub, perms, err := NewX509AuthHook(caPath).Authenticate(ctx, reqTLS)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Contains(t, sub, "client-boundary")
	assert.Equal(t, []string{"callback:write"}, perms)

	// createAuthHook factory dispatch.
	assert.IsType(t, &JWTAuthHook{}, createAuthHook("jwt", map[string]any{"secret_key": "s", "issuer": "i"}))
	assert.IsType(t, &X509AuthHook{}, createAuthHook("x509", map[string]any{"ca_cert_path": caPath}))
	assert.IsType(t, &APIKeyAuthHook{}, createAuthHook("api_key", map[string]any{"valid_keys": map[string]any{"k": "s"}}))
	assert.IsType(t, &OAuth2AuthHook{}, createAuthHook("oauth2", nil))
	assert.IsType(t, &DenyAuthHook{}, createAuthHook("bogus", nil))
}

func TestBoundary_TestIOHandlerMatrix(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// Nil asyncRouter returns error.
	hNil := NewTestIOHandler(nil, nil, nil).(*TestIOHandler)
	require.Error(t, hNil.Execute(ctx, &ScheduledJob{ID: "SCH-IO-NIL"}))

	// Real AsyncRouter with default, verbose, debug log levels and custom/malformed TEST_MESSAGES.
	router := transceiver.NewRouter(logger)
	asyncRouter := transceiver.NewAsyncRouter(ctx, router, 2, 16, logger)
	require.NoError(t, asyncRouter.Start(ctx))
	defer func() {
		require.NoError(t, asyncRouter.Stop())
	}()
	h := NewTestIOHandler(nil, logger, asyncRouter).(*TestIOHandler)

	jobDefault := &ScheduledJob{ID: "SCH-IO-1", JobType: "test_io", Category: CategoryMaintenance}
	require.NoError(t, h.Execute(ctx, jobDefault))

	msgsJSON, err := json.Marshal([]TestMessageConfig{
		{EventType: "custom_evt", Severity: "high", Payload: map[string]any{"k": "v"}, Metadata: map[string]string{"m": "1"}},
	})
	require.NoError(t, err)
	jobDebug := &ScheduledJob{
		ID:       "SCH-IO-2",
		JobType:  "test_io",
		LogLevel: string(pkgctx.ProfileDebug),
		EnvironmentVariables: map[string]string{
			EnvKeyTestIOMessageDelay:  "0s",
			EnvKeyTestIOFailOnError:   "true",
			EnvKeyTestIOVerifyRouting: "true",
			EnvKeyTestIOTestLogLevels: "true",
			EnvKeyTestIOTestMessages:  string(msgsJSON),
		},
	}
	require.NoError(t, h.Execute(ctx, jobDebug))

	jobMalformed := &ScheduledJob{
		ID:       "SCH-IO-3",
		JobType:  "test_io",
		LogLevel: logLevelVerbose,
		EnvironmentVariables: map[string]string{
			EnvKeyTestIOMessageDelay:  "0s",
			EnvKeyTestIOTestLogLevels: "false",
			EnvKeyTestIOTestMessages:  "{bad-json",
		},
	}
	require.NoError(t, h.Execute(ctx, jobMalformed))
}

func TestBoundary_ConvergencePersistNextActionAndPredicates(t *testing.T) {
	// MergeConvergencePersistObjectUpdateBody preserves higher phase on degraded snapshot & operator next_action.
	existing := map[string]any{
		objects.FieldKeyCurrentPhase: "c5_verify",
		objects.FieldKeyNextAction:   "Run drift matrix triage before closing session",
	}
	body := map[string]any{
		objects.FieldKeyCurrentPhase: "c1_scope",
		objects.FieldKeyNextAction:   "No failing outcomes in this window.\n\nSuggested reruns: none",
		objects.FieldKeyActivityLog:  []any{map[string]any{convSugKeyActivityPhase: "c1_scope"}},
	}
	degraded := &TestBundleConvergenceSnapshot{LinesInWindow: 0, DeltaAssessment: "unknown"}
	MergeConvergencePersistObjectUpdateBody(existing, body, degraded)
	assert.Equal(t, "c5_verify", body[objects.FieldKeyCurrentPhase])
	assert.Equal(t, existing[objects.FieldKeyNextAction], body[objects.FieldKeyNextAction])
	assert.Equal(t, "c5_verify", body[objects.FieldKeyActivityLog].([]any)[0].(map[string]any)[convSugKeyActivityPhase])

	// AgentPromptPreferredNextAction with trigger-queue prefix and long handoff (>420 chars).
	longHandoff := strings.Repeat("handoff guidance ", 30)
	pref := AgentPromptPreferredNextAction(
		map[string]any{objects.FieldKeyNextAction: longHandoff},
		map[string]any{objects.FieldKeyNextAction: "Trigger queue has pending work; wait for bundle jobs to drain before treating empty failing_fingerprints_now as final. No failing outcomes in this window."},
	)
	assert.Equal(t, strings.TrimSpace(longHandoff), pref)
	assert.Empty(t, AgentPromptPreferredNextAction(existing, nil))

	// EvaluateConvergencePredicateReadiness + completionGateRequiresReadyForSessionCompletion.
	startOK, compOK := EvaluateConvergencePredicateReadiness("active", map[string]any{
		"completion_gate": map[string]any{"require_ready_for_session_completion": "false"},
	}, nil)
	assert.True(t, startOK)
	assert.True(t, compOK)

	startOK, compOK = EvaluateConvergencePredicateReadiness("draft", nil, &TestBundleConvergenceSnapshot{LinesInWindow: 3, ReadyForSessionCompletion: true})
	assert.False(t, startOK)
	assert.True(t, compOK)

	for _, minVal := range []any{2, int64(2), float64(2)} {
		th := map[string]any{"start_gate": map[string]any{"min_lines_in_window": minVal}}
		sOK, cOK := EvaluateConvergencePredicateReadiness("draft", th, &TestBundleConvergenceSnapshot{LinesInWindow: 2})
		assert.True(t, sOK)
		assert.False(t, cOK)
	}
	assert.False(t, completionGateRequiresReadyForSessionCompletion(map[string]any{"require_ready_for_session_completion": "off"}))
	assert.True(t, completionGateRequiresReadyForSessionCompletion(map[string]any{"require_ready_for_session_completion": "yes"}))
	assert.False(t, completionGateRequiresReadyForSessionCompletion(map[string]any{"require_ready_for_session_completion": 0}))
	assert.True(t, completionGateRequiresReadyForSessionCompletion(map[string]any{"require_ready_for_session_completion": float64(1)}))
	assert.False(t, completionGateRequiresReadyForSessionCompletion(map[string]any{"require_ready_for_session_completion": int64(0)}))

	assert.Empty(t, CompletionGateObservabilityNote(nil))
	assert.Contains(t, CompletionGateObservabilityNote(map[string]any{"completion_gate": map[string]any{"require_ready_for_session_completion": true}}), "is true")
	assert.Contains(t, CompletionGateObservabilityNote(map[string]any{"completion_gate": map[string]any{"require_ready_for_session_completion": false}}), "is false")
	assert.Nil(t, ThresholdsMapFromObject(map[string]any{}))
	assert.True(t, ThresholdsCompletionGateRequiresReadyForSessionCompletion(nil))
}

func TestBoundary_EnvelopeTickAndCVSMeasurementEvents(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	h := NewDataCellEnvelopeTickHandler(root, logger, nil).(*DataCellEnvelopeTickHandler)

	require.NoError(t, h.Execute(context.Background(), nil))
	require.NoError(t, h.Execute(context.Background(), &ScheduledJob{
		ID:       "SCH-ENV-1",
		Category: CategoryMaintenance,
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchDenyTokensJSON: "{bad-json",
		},
	}))
	require.NoError(t, h.Execute(context.Background(), &ScheduledJob{
		ID:       "SCH-ENV-2",
		Category: CategoryMaintenance,
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchDenyTokensJSON:  `["tok-deny"]`,
			EnvKeyEnvelopeTickDispatchAllowTokensJSON: `["tok-allow"]`,
		},
	}))

	// AppendCVSMeasurementEvent + helpers.
	AppendCVSMeasurementEvent("", map[string]any{"a": 1})
	AppendCVSMeasurementEvent(root, nil)
	AppendCVSMeasurementEvent(root, map[string]any{"session_id": "CVS-BND-1", "note": cvsHintTruncation.Apply("hello world", 5)})
	assert.True(t, fileutil.Exists(CVSMeasurementEventsFilePath(root)))
	assert.Equal(t, "hello…", cvsHintTruncation.Apply("hello world", 5))
	assert.Equal(t, "hi", cvsHintTruncation.Apply("hi", 10))
	assert.True(t, cvsMeasurementEventsEnabled(nil))
	assert.False(t, cvsMeasurementEventsEnabled(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyCVSMeasurementEvents: "false"}}))
	assert.True(t, cvsMeasurementEventsEnabled(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyCVSMeasurementEvents: "true"}}))
}

func TestBoundary_PolicyEnginePersistenceAndStaleState(t *testing.T) {
	root := t.TempDir()
	peNoRoot := NewPolicyEngine(nil, "", nil).(*PolicyEngine)
	require.Error(t, peNoRoot.SavePolicy(nil))
	require.Error(t, peNoRoot.SavePolicy(&ExecutionPolicy{}))
	require.Error(t, peNoRoot.SavePolicy(&ExecutionPolicy{JobID: "SCH-P-1"}))
	loadedNil, err := peNoRoot.LoadPolicy("SCH-P-1")
	require.NoError(t, err)
	assert.Nil(t, loadedNil)
	_, err = peNoRoot.LoadPolicy("  ")
	require.Error(t, err)

	pe := NewPolicyEngine(nil, root, nil).(*PolicyEngine)
	longID := "SCH-LONG-" + strings.Repeat("x", 210)
	for _, jid := range []string{"SCH-P-1", longID} {
		pol := &ExecutionPolicy{JobID: jid}
		require.NoError(t, pe.SavePolicy(pol))
		got, lerr := pe.LoadPolicy(jid)
		require.NoError(t, lerr)
		require.NotNil(t, got)
		assert.Equal(t, jid, got.JobID)
	}
	// Reload from disk in fresh PolicyEngine.
	peReload := NewPolicyEngine(nil, root, nil).(*PolicyEngine)
	gotDisk, err := peReload.LoadPolicy("SCH-P-1")
	require.NoError(t, err)
	require.NotNil(t, gotDisk)
	assert.Equal(t, "SCH-P-1", gotDisk.JobID)

	// inProgressStateIsStale branches.
	now := time.Now().UTC()
	assert.False(t, pe.inProgressStateIsStale(nil, nil))
	assert.False(t, pe.inProgressStateIsStale(&JobExecutionState{State: jobExecutionStateCompleted}, nil))
	assert.True(t, pe.inProgressStateIsStale(&JobExecutionState{
		State: jobExecutionStateInProgress, ProcessID: 9999999, StartedAt: now.Add(-10 * time.Minute),
	}, nil))
	assert.True(t, pe.inProgressStateIsStale(&JobExecutionState{
		State: jobExecutionStateInProgress, ProcessID: os.Getpid(), StartedAt: now.Add(-3 * time.Hour),
	}, &ScheduledJob{MaxRuntimeSeconds: 60}))
	assert.False(t, pe.inProgressStateIsStale(&JobExecutionState{
		State: jobExecutionStateInProgress, ProcessID: os.Getpid(), StartedAt: now.Add(-time.Minute),
	}, &ScheduledJob{MaxRuntimeSeconds: 300}))
}

func TestBoundary_EventsAggregationTSDBAndDiagnostics(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()

	// Invalid TSDB provider error.
	_, _, err := AggregateEventsFromTSDB("not-a-tsdb")
	require.Error(t, err)

	// Stub TSDB provider with success, failed, and missing job_id points.
	stubOK := &boundaryStubTSDB{
		res: &storagepkg.TSDBQueryResult{
			Points: []storagepkg.TSDBPoint{
				{Timestamp: now, Tags: map[string]string{"job_id": "SCH-TS-1", objects.FieldKeyStatus: "success"}, Fields: map[string]any{objects.FieldKeyDurationSeconds: 2.5}},
				{Timestamp: now, Tags: map[string]string{"job_id": "SCH-TS-1", objects.FieldKeyStatus: "failed"}},
				{Timestamp: now, Tags: map[string]string{objects.FieldKeyStatus: "success"}},
			},
		},
	}
	sum, n, err := AggregateEventsFromTSDB(stubOK)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, 1, sum.JobStats["SCH-TS-1"].Completed)
	assert.Equal(t, 1, sum.JobStats["SCH-TS-1"].Failed)

	// RunAggregation with global TSDB success, then TSDB error fallback to JSONL.
	prevTSDB := GetGlobalTSDBProvider()
	t.Cleanup(func() { SetGlobalTSDBProvider(prevTSDB) })
	SetGlobalTSDBProvider(stubOK)
	evPath := EventsPath(root)
	sumPath := SummaryPath(root)
	_, linesRead, err := RunAggregation(root, evPath, sumPath)
	require.NoError(t, err)
	assert.Equal(t, 3, linesRead)

	SetGlobalTSDBProvider(&boundaryStubTSDB{err: errors.New("tsdb offline")})
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(evPath)))
	diagLine1 := `{"event_type":"scheduler_job_started","job_id":"SCH-DIAG-1","timestamp":"2026-12-20T10:00:00Z"}` + "\n"
	diagLine2 := `{"event_type":"scheduler_job_started","target_id":"SCH-DIAG-1","timestamp":"2026-12-20T11:30:00.123Z"}` + "\n"
	require.NoError(t, fileutil.WriteSecureFile(evPath, []byte(diagLine1+diagLine2)))
	_, _, err = RunAggregation(root, evPath, sumPath)
	require.NoError(t, err)

	// LastJobStartedAtFromDiagnostics picks newest timestamp across job_id and target_id.
	_, ok := LastJobStartedAtFromDiagnostics("", "SCH-DIAG-1")
	assert.False(t, ok)
	ts, ok := LastJobStartedAtFromDiagnostics(root, "SCH-DIAG-1")
	assert.True(t, ok)
	assert.Equal(t, 11, ts.Hour())
	_, ok = LastJobStartedAtFromDiagnostics(root, "SCH-NO-MATCH")
	assert.False(t, ok)
	_, ok = parseDiagnosticsTimestamp("bad-ts")
	assert.False(t, ok)
}

func TestBoundary_ConflictManagerAndPackageConcurrencyLimits(t *testing.T) {
	cm := NewConflictManager(t.TempDir())
	jobA := &ScheduledJob{ID: "SCH-A", JobType: JobTypeAuditEventAggregation, ConcurrentAllowed: false}
	jobB := &ScheduledJob{ID: "SCH-B", JobType: JobTypeAuditEventAggregation, ConcurrentAllowed: false}
	jobC := &ScheduledJob{ID: "SCH-C", JobType: JobTypeAuditEventAggregation, ConcurrentAllowed: true}
	jobRW1 := &ScheduledJob{ID: "SCH-RW-1", JobType: JobTypeRunWrapper, ConcurrentAllowed: false}
	jobRW2 := &ScheduledJob{ID: "SCH-RW-2", JobType: JobTypeRunWrapper, ConcurrentAllowed: false}

	assert.True(t, cm.CanRun(jobA))
	assert.True(t, cm.TryRegisterRunning(jobA))
	assert.True(t, cm.HasRunningJob("SCH-A"))
	assert.False(t, cm.CanRun(jobA))
	assert.False(t, cm.CanRun(jobB))
	assert.True(t, cm.CanRun(jobC))
	assert.True(t, cm.CanRun(jobRW1))
	assert.True(t, cm.TryRegisterRunning(jobRW1))
	assert.True(t, cm.CanRun(jobRW2))
	cm.UnregisterRunning(jobA)
	cm.UnregisterRunning(jobRW1)
	assert.False(t, cm.HasRunningJob("SCH-A"))
	assert.False(t, (*ConflictManager)(nil).HasRunningJob("SCH-A"))
	assert.False(t, (*ConflictManager)(nil).TryRegisterRunning(jobA))

	// packageConcurrencyLimitsFromSchedulerJobRaw across all filters and numeric types.
	rawJobs := []map[string]any{
		{objects.FieldKeyID: "SCH-other", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper},
		{objects.FieldKeyID: "SCH-run-1", objects.FieldKeyCategory: CategoryMaintenance, objects.FieldKeyJobType: JobTypeRunWrapper},
		{objects.FieldKeyID: "SCH-run-2", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeAuditEventAggregation},
		{objects.FieldKeyID: "SCH-run-3", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper, objects.FieldKeyMetadata: map[string]any{KeyTestBundleMetaPackagePath: "./pkg/a", KeyTestBundleMetaMaxConcurrentSamePackage: float64(50)}},
		{objects.FieldKeyID: "SCH-run-4", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper, objects.FieldKeyMetadata: map[string]any{KeyTestBundleMetaPackagePath: "./pkg/a", KeyTestBundleMetaMaxConcurrentSamePackage: json.Number("2")}},
		{objects.FieldKeyID: "SCH-run-5", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper, objects.FieldKeyMetadata: map[string]any{KeyTestBundleMetaPackagePath: "pkg/b", KeyTestBundleMetaMaxConcurrentSamePackage: int32(3)}},
		{objects.FieldKeyID: "SCH-run-6", objects.FieldKeyCategory: CategoryTesting, objects.FieldKeyJobType: JobTypeRunWrapper, objects.FieldKeyMetadata: map[string]any{KeyTestBundleMetaPackagePath: "pkg/c", KeyTestBundleMetaMaxConcurrentSamePackage: int64(4)}},
	}
	limits := packageConcurrencyLimitsFromSchedulerJobRaw(rawJobs)
	assert.Equal(t, 2, limits["pkg/a"])
	assert.Equal(t, 3, limits["pkg/b"])
	assert.Equal(t, 4, limits["pkg/c"])
}

func TestBoundary_CapOrchestratorHelpersAndShovelReady(t *testing.T) {
	root, store := newSchedulerTestStorage(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	h := &CapOrchestratorHandler{storage: store, projectRoot: root, logger: logger}

	// handleIdleCAPInstruction: grooming on PriorityPlan, grooming on ActivePlans, and idle.
	h.handleIdleCAPInstruction("", "", "", &whatsnext.WhatsNextOut{
		PriorityPlan: &whatsnext.WhatsNextPriorityPlan{ID: "PLAN-GRM-1", Status: objects.ObjectStatusGrooming},
	})
	h.handleIdleCAPInstruction("shutdown", "shutdown", "", &whatsnext.WhatsNextOut{
		ActivePlans: []whatsnext.WhatsNextPriorityPlan{{ID: "PLAN-GRM-2", Status: objects.ObjectStatusGrooming}},
	})
	h.handleIdleCAPInstruction("noop", "noop", "", &whatsnext.WhatsNextOut{})

	// verifyLeadPlanShovelReady: empty-column -> dor-gap -> ready.
	err := h.verifyLeadPlanShovelReady("PLAN-SR-1", map[string]map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ATTN empty-column")

	err = h.verifyLeadPlanShovelReady("PLAN-SR-1", map[string]map[string]any{
		"ITEM-1": {objects.FieldKeyStatus: objects.ObjectStatusPlanned},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ATTN dor-gap")

	err = h.verifyLeadPlanShovelReady("PLAN-SR-1", map[string]map[string]any{
		"ITEM-2": {
			objects.FieldKeyTitle:           "Shovel ready item",
			objects.FieldKeyDescription:     "Scoped boundary implementation",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			objects.FieldKeyRequirementRefs: []any{"R-1"},
			objects.FieldKeyCriteriaRefs:    []any{"C-1"},
			objects.FieldKeyPersonaRef:      "PER-DEFAULT-OPERATOR",
			objects.FieldKeyEstimatedEffort: "1h",
		},
	})
	require.NoError(t, err)

	// resolveDispatchPlanPersonas across []any and []string persona_refs.
	p1 := h.resolveDispatchPlanPersonas(context.Background(), "zqk", map[string]any{objects.FieldKeyPersonaRefs: []any{"PER-1", ""}})
	assert.Equal(t, []string{"PER-1"}, p1)
	p2 := h.resolveDispatchPlanPersonas(context.Background(), "zqk", map[string]any{objects.FieldKeyPersonaRefs: []string{"PER-2"}})
	assert.Equal(t, []string{"PER-2"}, p2)

	// handleCAPStageError TPM hold + empty activePlans dispatch.
	require.NoError(t, h.handleCAPStageError(context.Background(), "cap_stage_grooming", "PLAN-SR-1", errors.New("ATTN empty-column")))
	require.NoError(t, h.executeActivePlanDispatches(context.Background(), "zqk", "cap_stage_orchestrating", nil))
}

func TestBoundary_JobAdmissionDispatchPressureAndEscalation(t *testing.T) {
	// oneTimeImmediateShouldStartOnReload & jobWarrantsAdmissionHourglass.
	base := &ScheduledJob{
		ID:            "SCH-ADM-1",
		Enabled:       true,
		Status:        "active",
		ExecutionMode: ExecutionModeOneTime,
		TriggerType:   TriggerTypeImmediate,
		Category:      CategoryManual,
	}
	assert.True(t, oneTimeImmediateShouldStartOnReload(base, false))
	assert.False(t, oneTimeImmediateShouldStartOnReload(base, true))
	assert.False(t, oneTimeImmediateShouldStartOnReload(&ScheduledJob{ID: "SCH-run-1", Enabled: true, ExecutionMode: ExecutionModeOneTime, TriggerType: TriggerTypeImmediate, Category: CategoryTesting}, false))

	cbJob := &ScheduledJob{
		ID:                   "SCH-CB-1",
		Enabled:              true,
		Status:               "active",
		ExecutionMode:        ExecutionModeOneTime,
		TriggerType:          TriggerTypeImmediate,
		CallbackOnCompletion: "http://127.0.0.1/cb",
	}
	assert.True(t, jobWarrantsAdmissionHourglass(cbJob))
	assert.False(t, jobWarrantsAdmissionHourglass(nil))

	// dispatchDropBackoffDuration & reenqueueTriggerAfterDispatchDrop (zero-delay hook).
	assert.Equal(t, baseDispatchDropBackoff, dispatchDropBackoffDuration(1))
	assert.Equal(t, maxDispatchDropBackoff, dispatchDropBackoffDuration(10))
	assert.True(t, isConcurrencyDropReason(jobExecReasonPackageConcurrencyLimit))

	root := t.TempDir()
	s := &Scheduler{
		projectRoot:                         root,
		logger:                              logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		testHookDispatchDropBackoffDuration: func(int) time.Duration { return 0 },
	}
	dropJob := &ScheduledJob{ID: "SCH-run-drop-1", JobType: JobTypeRunWrapper}
	for i := 0; i <= maxDispatchDropReenqueueRetries; i++ {
		s.reenqueueTriggerAfterDispatchDrop(dropJob, jobExecReasonPackageConcurrencyLimit)
	}

	// EscalationChain + InboxEscalationProvider (with history pruning) + WebhookEscalationProvider.
	inboxDir := filepath.Join(root, "inbox")
	seq := 0
	inbox := &InboxEscalationProvider{
		InboxDir:   inboxDir,
		MaxHistory: 2,
		nowFn: func() time.Time {
			seq++
			return time.Date(2026, 12, 20, 10, 0, seq, 0, time.UTC)
		},
	}
	for i := 0; i < 4; i++ {
		require.NoError(t, inbox.Escalate(context.Background(), EscalationNotice{Title: "Alert", Severity: EscalationSeverityCritical, Issues: []string{"issue"}}))
	}

	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srvOK.Close()
	wh := &WebhookEscalationProvider{WebhookURL: srvOK.URL, HTTPClient: srvOK.Client()}
	chain := &EscalationChain{Tiers: []EscalationTier{{Threshold: 3, Provider: wh, Name: "slack"}}}
	require.NoError(t, chain.Evaluate(context.Background(), 1, EscalationNotice{Title: "Ignored"}))
	require.NoError(t, chain.Evaluate(context.Background(), 3, EscalationNotice{
		Title: "Critical", Issues: []string{"i1"}, Context: map[string]any{"k": "v"}, SuggestedActions: []string{"fix"},
	}))
	require.Error(t, (&WebhookEscalationProvider{WebhookURL: ""}).Escalate(context.Background(), EscalationNotice{}))
	require.Error(t, (&WebhookEscalationProvider{WebhookURL: "ftp://bad"}).Escalate(context.Background(), EscalationNotice{}))

	t.Setenv(zqkenv.AgentWebhookSlackAllAgentFarm().Name(), srvOK.URL)
	assert.Equal(t, srvOK.URL, ResolveSlackWebhookURL(root))
}

func TestBoundary_NotificationContextAndRetentionIDChunks(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	nc := NewNotificationContext(logger, &NotificationContextOptions{
		Enabled:        true,
		MinPriority:    PriorityMedium,
		ShowDesktop:    false,
		ShowTerminal:   false,
		Categories:     []string{CategoryMaintenance},
		MaxHistorySize: 5,
	}).(*NotificationContext)
	defer nc.Stop()

	lowNotif := &JobNotification{JobID: "SCH-N-1", Category: CategoryMaintenance, Priority: PriorityLow}
	assert.False(t, nc.ShouldNotify(lowNotif))
	medNotif := &JobNotification{JobID: "SCH-N-2", Category: CategoryMaintenance, Priority: PriorityMedium, Message: "ok"}
	assert.True(t, nc.ShouldNotify(medNotif))
	nc.Notify(medNotif)
	assert.Len(t, nc.GetHistory(5), 1)
	nc.Acknowledge("SCH-N-2")
	assert.Empty(t, nc.GetUnacknowledged())
	nc.Suppress("SCH-N-2", time.Hour)
	assert.False(t, nc.ShouldNotify(medNotif))
	nc.SetMinPriority(PriorityHigh)
	nc.SetCategories([]string{CategoryTesting})
	nc.SetEnabled(false)
	assert.False(t, nc.ShouldNotify(&JobNotification{JobID: "SCH-N-3", Category: CategoryTesting, Priority: PriorityCritical}))
	assert.Equal(t, nc, NotificationContextFromContext(WithNotificationContext(context.Background(), nc)))
	assert.Nil(t, NotificationContextFromContext(context.Background()))

	// RetentionToleranceHandler.archiveObjectsByIDChunks with maxBatches cap and canceled context.
	root, store := newSchedulerTestStorage(t)
	rh := NewRetentionToleranceHandler(store, root).(*RetentionToleranceHandler)
	sec := pkgctx.NewSystemSecurityContext()
	n1 := rh.archiveObjectsByIDChunks(context.Background(), sec, nil, "SCH-RET-1", objects.KindPriorityPlan, time.Now().UTC().Format(time.RFC3339), objects.ObjectStatusArchived, []string{"ID-1", "ID-2", "ID-3"}, 1, 1)
	assert.Equal(t, 0, n1)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	n2 := rh.archiveObjectsByIDChunks(canceledCtx, sec, nil, "SCH-RET-1", objects.KindAuditEvent, time.Now().UTC().Format(time.RFC3339), objects.ObjectStatusArchived, []string{"ID-1"}, 1, 1)
	assert.Equal(t, 0, n2)
}
