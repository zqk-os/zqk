package broker

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testCapContainerBuild = "container.build"
	testCapPackagePublish = "package.publish"
	testApproverID        = "ACC-APPROVER-01"
	testPrincipalAlice    = "SEAT-ALICE"
	testPrincipalBob      = "SEAT-BOB"
	testPersonaBuilder    = "PER-BUILDER-01"
	testRoleReleaseEng    = "release-engineer"
)

type mockCapabilityAdapter struct {
	capability string
	validateFn func(req BrokerRequest, constraints map[string]any) error
	executeFn  func(ctx context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error)
	execCount  atomic.Int64
}

func (m *mockCapabilityAdapter) Capability() string {
	return m.capability
}

func (m *mockCapabilityAdapter) ValidateConstraints(req BrokerRequest, constraints map[string]any) error {
	if m.validateFn != nil {
		return m.validateFn(req, constraints)
	}
	return nil
}

func (m *mockCapabilityAdapter) Execute(ctx context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error) {
	m.execCount.Add(1)
	if m.executeFn != nil {
		return m.executeFn(ctx, req, grant)
	}
	return AdapterOutput{
		ExitCode: 0,
		Stdout:   fmt.Sprintf("ok:%s:%s", req.Capability, req.Operation),
	}, nil
}

func newTestBrokerHarness(t *testing.T) (string, *PrivilegedBroker, *guard.CapabilityGrantStore, *guard.CapabilityGrantSigner, *AuditLog) {
	t.Helper()
	root := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)

	signer, err := guard.NewCapabilityGrantSigner(keyID, testApproverID, priv)
	require.NoError(t, err)

	store, err := guard.NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		keyID: pub,
	})
	require.NoError(t, err)

	auditLog, err := NewAuditLog(root)
	require.NoError(t, err)

	brk, err := NewPrivilegedBroker(store, auditLog)
	require.NoError(t, err)

	return root, brk, store, signer, auditLog
}

func TestPrivilegedBroker_DenyByDefaultAndInvalidRequests(t *testing.T) {
	t.Parallel()
	_, brk, _, _, auditLog := newTestBrokerHarness(t)

	adapter := &mockCapabilityAdapter{capability: testCapContainerBuild}
	require.NoError(t, brk.RegisterAdapter(adapter))

	// 1. No grant issued -> fail-closed CapabilityDeniedError.
	res, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	var deniedErr *guard.CapabilityDeniedError
	require.ErrorAs(t, err, &deniedErr)
	assert.Equal(t, testCapContainerBuild, deniedErr.Capability)
	assert.Equal(t, testPrincipalAlice, deniedErr.Principal)
	assert.True(t, strings.HasPrefix(res.RequestID, RequestIDPrefix+"-"))
	assert.Equal(t, int64(0), adapter.execCount.Load())

	// 2. Blank capability -> fail-closed InvalidRequestError.
	resBlankCap, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: "   ",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	var invErr *InvalidRequestError
	require.ErrorAs(t, err, &invErr)
	assert.True(t, strings.HasPrefix(resBlankCap.RequestID, RequestIDPrefix+"-"))

	// 3. Blank principal -> fail-closed InvalidRequestError.
	_, err = brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Principal:  "",
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &invErr)

	// 4. Unknown capability -> fail-closed UnknownCapabilityError.
	_, err = brk.Execute(context.Background(), BrokerRequest{
		Capability: "unregistered.cap",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	var unkErr *UnknownCapabilityError
	require.ErrorAs(t, err, &unkErr)
	assert.Equal(t, "unregistered.cap", unkErr.Capability)

	assert.Equal(t, int64(0), adapter.execCount.Load())

	entries, err := auditLog.Query(AuditQueryFilter{})
	require.NoError(t, err)
	require.Len(t, entries, 4)
	assert.Equal(t, DecisionDeniedNoGrant, entries[0].Decision)
	assert.Equal(t, DecisionDeniedUnknownCapability, entries[1].Decision)
	assert.Equal(t, DecisionDeniedNoGrant, entries[2].Decision)
	assert.Equal(t, DecisionDeniedUnknownCapability, entries[3].Decision)
	require.NoError(t, auditLog.VerifyChain())
}

func TestPrivilegedBroker_OneTimeGrantConsumedOnceAndRoleScopedGrant(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	adapter := &mockCapabilityAdapter{
		capability: testCapContainerBuild,
		executeFn: func(_ context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error) {
			return AdapterOutput{
				ExitCode:     0,
				Stdout:       "built image for " + grant.ID,
				ArtifactPath: "/artifacts/image.tar",
			}, nil
		},
	}
	require.NoError(t, brk.RegisterAdapter(adapter))

	onceGrant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeOnce,
		Reason:     "one-off release build",
	}, signer)
	require.NoError(t, err)

	// First execution succeeds.
	res1, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalAlice,
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(res1.RequestID, RequestIDPrefix+"-"))
	assert.Equal(t, onceGrant.ID, res1.GrantID)
	assert.Equal(t, 0, res1.ExitCode)
	assert.Contains(t, res1.Stdout, onceGrant.ID)
	assert.Equal(t, "/artifacts/image.tar", res1.ArtifactPath)
	assert.False(t, res1.Truncated)
	assert.True(t, store.IsConsumed(onceGrant.ID))

	// Second execution with same one-time grant is refused.
	res2, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	var deniedErr *guard.CapabilityDeniedError
	require.ErrorAs(t, err, &deniedErr)
	assert.Contains(t, deniedErr.Reason, "already been consumed")
	assert.NotEqual(t, res1.RequestID, res2.RequestID)
	assert.Equal(t, int64(1), adapter.execCount.Load())

	// Role-scoped standing grant authorizes Bob when presenting the matching role.
	roleGrant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Role:       testRoleReleaseEng,
		Lifetime:   guard.LifetimeStanding,
		Reason:     "release engineers can build containers",
	}, signer)
	require.NoError(t, err)

	resRole, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalBob,
		PersonaRef: testPersonaBuilder,
		Role:       testRoleReleaseEng,
	})
	require.NoError(t, err)
	assert.Equal(t, roleGrant.ID, resRole.GrantID)
	assert.Equal(t, int64(2), adapter.execCount.Load())

	allowedEntries, err := auditLog.Query(AuditQueryFilter{Decision: DecisionAllowed})
	require.NoError(t, err)
	require.Len(t, allowedEntries, 2)
	assert.Equal(t, onceGrant.ID, allowedEntries[0].GrantID)
	assert.Equal(t, roleGrant.ID, allowedEntries[1].GrantID)
	require.NoError(t, auditLog.VerifyChain())
}

func TestPrivilegedBroker_ConstraintViolationRefusedWithoutConsumingOnceGrant(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	adapter := &mockCapabilityAdapter{
		capability: testCapContainerBuild,
		validateFn: func(req BrokerRequest, constraints map[string]any) error {
			allowedRepo, _ := constraints["repo"].(string)
			reqRepo, _ := req.Arguments["repo"].(string)
			if allowedRepo != "" && reqRepo != allowedRepo {
				return errfmt.Errorf("repo %q not permitted (allowed=%q)", reqRepo, allowedRepo)
			}
			return nil
		},
	}
	require.NoError(t, brk.RegisterAdapter(adapter))

	onceGrant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability:  testCapContainerBuild,
		Principal:   testPrincipalAlice,
		Lifetime:    guard.LifetimeOnce,
		Constraints: map[string]any{"repo": "zqk-os/zqk"},
	}, signer)
	require.NoError(t, err)

	// Constraint-violating request is refused and audited as denied_constraint.
	badRes, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalAlice,
		Arguments:  map[string]any{"repo": "evil/repo"},
	})
	require.Error(t, err)
	var constraintErr *guard.CapabilityConstraintError
	require.ErrorAs(t, err, &constraintErr)
	assert.Equal(t, onceGrant.ID, constraintErr.GrantID)
	assert.Equal(t, onceGrant.ID, badRes.GrantID)
	assert.Equal(t, int64(0), adapter.execCount.Load())
	// Crucially, the one-time grant was NOT consumed by the rejected request.
	assert.False(t, store.IsConsumed(onceGrant.ID))

	// A subsequent compliant request succeeds and consumes the one-time grant.
	okRes, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "build",
		Principal:  testPrincipalAlice,
		Arguments:  map[string]any{"repo": "zqk-os/zqk"},
	})
	require.NoError(t, err)
	assert.Equal(t, onceGrant.ID, okRes.GrantID)
	assert.Equal(t, int64(1), adapter.execCount.Load())
	assert.True(t, store.IsConsumed(onceGrant.ID))

	deniedEntries, err := auditLog.Query(AuditQueryFilter{Decision: DecisionDeniedConstraint})
	require.NoError(t, err)
	require.Len(t, deniedEntries, 1)
	assert.Equal(t, onceGrant.ID, deniedEntries[0].GrantID)
	assert.Contains(t, deniedEntries[0].Reason, "evil/repo")
	require.NoError(t, auditLog.VerifyChain())
}

func TestPrivilegedBroker_RevokedGrantImmediatelyRefused(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	adapter := &mockCapabilityAdapter{capability: testCapPackagePublish}
	require.NoError(t, brk.RegisterAdapter(adapter))

	grant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapPackagePublish,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeStanding,
	}, signer)
	require.NoError(t, err)

	_, err = brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapPackagePublish,
		Operation:  "publish",
		Principal:  testPrincipalAlice,
	})
	require.NoError(t, err)

	_, err = store.RevokeCapabilityGrant(grant.ID, testApproverID, "incident response")
	require.NoError(t, err)

	_, err = brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapPackagePublish,
		Operation:  "publish",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	var deniedErr *guard.CapabilityDeniedError
	require.ErrorAs(t, err, &deniedErr)
	assert.Contains(t, deniedErr.Reason, "revoked")
	assert.Equal(t, int64(1), adapter.execCount.Load())

	revokedDenied, err := auditLog.Query(AuditQueryFilter{Decision: DecisionDeniedNoGrant})
	require.NoError(t, err)
	require.Len(t, revokedDenied, 1)
	require.NoError(t, auditLog.VerifyChain())
}

func TestPrivilegedBroker_CredentialRedactionAndOutputBounding(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	fakeBearer := "eyJhbGciOi" + "JIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig"
	fakeGitHubTok := strings.Join([]string{"ghp", "1234567890abcdefghijklmnopQRSTUV"}, "_")
	fakeAWSKeyID := strings.Join([]string{"AK", "IAIOSFODNN7EXAMPLE"}, "")
	fakeAWSSecret := "wJalrXUtnFEMI" + "/K7MDENG/bPxRfiCYEXAMPLEKEY"
	fakeDockerAuth := "dXNlcjpzdXBl" + "cnNlY3JldHBhc3M="
	fakeCustomSec := "zqk-custom-vault-" + "secret-99887766"
	fakeURLPass := "s3cr3t" + "P@ssword"
	pemHdrLeft := "-----" + "BEGIN " + "RSA "
	pemHdrRight := "PRIVATE " + "KEY-----"
	pemFtrLeft := "-----" + "END " + "RSA "
	pemFtrRight := "PRIVATE " + "KEY-----"
	fakePEM := strings.Join([]string{
		pemHdrLeft + pemHdrRight,
		"MIIEowIBAAKCAQEAtestkeydata",
		pemFtrLeft + pemFtrRight,
	}, "\n")

	brk.SecretProvider = func() []string {
		return []string{fakeCustomSec}
	}

	adapter := &mockCapabilityAdapter{
		capability: testCapContainerBuild,
		executeFn: func(_ context.Context, _ BrokerRequest, _ guard.CapabilityGrant) (AdapterOutput, error) {
			return AdapterOutput{
				ExitCode: 0,
				Stdout: strings.Join([]string{
					"Authorization: Bearer " + fakeBearer,
					"GITHUB_TOKEN=" + fakeGitHubTok,
					"AWS_ACCESS_KEY_ID=" + fakeAWSKeyID,
					"AWS_SECRET_ACCESS_KEY=" + fakeAWSSecret,
					`DOCKER_AUTH_CONFIG={"auths":{"ghcr.io":{"auth":"` + fakeDockerAuth + `"}}}`,
					"url=https://builder:" + fakeURLPass + "@registry.internal/v2",
					"custom=" + fakeCustomSec,
					fakePEM,
				}, "\n"),
				Stderr: "warning: leaked token " + fakeGitHubTok + " and " + fakeCustomSec,
			}, nil
		},
	}
	require.NoError(t, brk.RegisterAdapter(adapter))

	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeStanding,
	}, signer)
	require.NoError(t, err)

	res, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "push",
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			"image":      "ghcr.io/zqk-os/zqk:v0.14.0",
			"password":   fakeURLPass,
			"extra_note": "Bearer " + fakeBearer + " " + fakeCustomSec,
		},
	})
	require.NoError(t, err)

	secrets := []string{
		fakeBearer,
		fakeGitHubTok,
		fakeAWSKeyID,
		fakeAWSSecret,
		fakeDockerAuth,
		fakeCustomSec,
		fakeURLPass,
		"MIIEowIBAAKCAQEAtestkeydata",
	}
	for _, s := range secrets {
		assert.NotContains(t, res.Stdout, s, "stdout must not contain secret")
		assert.NotContains(t, res.Stderr, s, "stderr must not contain secret")
	}
	assert.Contains(t, res.Stdout, RedactedPlaceholder)
	assert.Contains(t, res.Stderr, RedactedPlaceholder)

	// Verify audit log JSONL on disk also contains zero raw secrets.
	rawAuditBytes, err := fileutil.ReadFile(auditLog.Path())
	require.NoError(t, err)
	rawAudit := string(rawAuditBytes)
	for _, s := range secrets {
		assert.NotContains(t, rawAudit, s, "audit log must not contain secret")
	}

	entries, err := auditLog.Query(AuditQueryFilter{RequestID: res.RequestID})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, RedactedPlaceholder, entries[0].ArgumentsRedacted["password"])
	assert.Equal(t, "ghcr.io/zqk-os/zqk:v0.14.0", entries[0].ArgumentsRedacted["image"])

	// Verify output bounding & UTF-8 safety.
	brk.MaxOutputBytes = 128
	adapter.executeFn = func(_ context.Context, _ BrokerRequest, _ guard.CapabilityGrant) (AdapterOutput, error) {
		return AdapterOutput{
			ExitCode: 0,
			Stdout:   strings.Repeat("🚀hello-", 40),
			Stderr:   "short stderr",
		}, nil
	}
	boundedRes, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "logs",
		Principal:  testPrincipalAlice,
	})
	require.NoError(t, err)
	assert.True(t, boundedRes.Truncated)
	assert.LessOrEqual(t, len(boundedRes.Stdout), 128)
	assert.True(t, utf8.ValidString(boundedRes.Stdout))
	assert.Contains(t, boundedRes.Stdout, truncatedSuffix)
	assert.Equal(t, "short stderr", boundedRes.Stderr)
}

func TestPrivilegedBroker_ExecutionErrorAndTimeout(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	leakedErrSecret := strings.Join([]string{"ghp", "secretTokenInsideAdapterError99999"}, "_")

	adapter := &mockCapabilityAdapter{
		capability: testCapContainerBuild,
		executeFn: func(ctx context.Context, req BrokerRequest, _ guard.CapabilityGrant) (AdapterOutput, error) {
			if req.Operation == "hang" {
				<-ctx.Done()
				return AdapterOutput{ExitCode: 124}, ctx.Err()
			}
			return AdapterOutput{ExitCode: 1, Stderr: "failed"}, errfmt.Errorf("push failed with token %s", leakedErrSecret)
		},
	}
	require.NoError(t, brk.RegisterAdapter(adapter))

	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeStanding,
	}, signer)
	require.NoError(t, err)

	// Adapter error is recorded as execution_error and scrubbed of secrets.
	res, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "fail",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, err)
	assert.Equal(t, 1, res.ExitCode)
	assert.NotContains(t, err.Error(), leakedErrSecret)
	assert.NotContains(t, res.Error, leakedErrSecret)
	assert.Contains(t, res.Error, RedactedPlaceholder)

	// Bounded request timeout cancels execution context.
	timeoutRes, err := brk.Execute(context.Background(), BrokerRequest{
		Capability: testCapContainerBuild,
		Operation:  "hang",
		Principal:  testPrincipalAlice,
		Timeout:    25 * time.Millisecond,
	})
	require.Error(t, err)
	assert.Equal(t, 124, timeoutRes.ExitCode)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	errEntries, err := auditLog.Query(AuditQueryFilter{Decision: DecisionExecutionError})
	require.NoError(t, err)
	require.Len(t, errEntries, 2)
	assert.NotContains(t, errEntries[0].Reason, leakedErrSecret)
	require.NoError(t, auditLog.VerifyChain())
}

func TestPrivilegedBroker_ConcurrentMultiAgentIsolation(t *testing.T) {
	t.Parallel()
	_, brk, store, signer, auditLog := newTestBrokerHarness(t)

	adapter := &mockCapabilityAdapter{
		capability: testCapContainerBuild,
		executeFn: func(_ context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error) {
			return AdapterOutput{
				ExitCode: 0,
				Stdout:   fmt.Sprintf("principal=%s grant=%s req=%s", req.Principal, grant.ID, req.RequestID),
			}, nil
		},
	}
	require.NoError(t, brk.RegisterAdapter(adapter))

	// Issue one-time grant for Alice; 8 concurrent goroutines will race for it.
	onceGrant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeOnce,
	}, signer)
	require.NoError(t, err)

	// Issue standing grant for Bob; 8 concurrent goroutines will all succeed.
	standingGrant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: testCapContainerBuild,
		Principal:  testPrincipalBob,
		Lifetime:   guard.LifetimeStanding,
	}, signer)
	require.NoError(t, err)

	const workersPerAgent = 8
	var (
		wg           sync.WaitGroup
		aliceSuccess atomic.Int64
		aliceDenied  atomic.Int64
		bobSuccess   atomic.Int64
		unexpected   atomic.Int64
	)

	for i := 0; i < workersPerAgent; i++ {
		idx := i
		goroutinelabels.NewGoroutine(
			fmt.Sprintf("broker_race_alice_%d", idx),
			"concurrent one-time grant broker execution",
		).WithWaitGroup(&wg).StartSimple(func() {
			res, execErr := brk.Execute(context.Background(), BrokerRequest{
				Capability: testCapContainerBuild,
				Operation:  "build",
				Principal:  testPrincipalAlice,
			})
			if execErr == nil && res.GrantID == onceGrant.ID {
				aliceSuccess.Add(1)
				return
			}
			var denied *guard.CapabilityDeniedError
			if errors.As(execErr, &denied) {
				aliceDenied.Add(1)
				return
			}
			unexpected.Add(1)
		})

		goroutinelabels.NewGoroutine(
			fmt.Sprintf("broker_race_bob_%d", idx),
			"concurrent standing grant broker execution",
		).WithWaitGroup(&wg).StartSimple(func() {
			res, execErr := brk.Execute(context.Background(), BrokerRequest{
				Capability: testCapContainerBuild,
				Operation:  "build",
				Principal:  testPrincipalBob,
			})
			if execErr == nil && res.GrantID == standingGrant.ID {
				bobSuccess.Add(1)
				return
			}
			unexpected.Add(1)
		})
	}
	wg.Wait()

	assert.Equal(t, int64(0), unexpected.Load())
	assert.Equal(t, int64(1), aliceSuccess.Load(), "strictly one goroutine may consume a LifetimeOnce grant")
	assert.Equal(t, int64(workersPerAgent-1), aliceDenied.Load())
	assert.Equal(t, int64(workersPerAgent), bobSuccess.Load())

	allEntries, err := auditLog.Query(AuditQueryFilter{})
	require.NoError(t, err)
	assert.Len(t, allEntries, workersPerAgent*2)
	require.NoError(t, auditLog.VerifyChain())

	// Query filtered by principal & limit.
	bobEntries, err := auditLog.Query(AuditQueryFilter{
		Principal: testPrincipalBob,
		Decision:  DecisionAllowed,
		Limit:     3,
	})
	require.NoError(t, err)
	assert.Len(t, bobEntries, 3)
}

func TestAuditLog_TamperDetection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	auditLog, err := NewAuditLog(root)
	require.NoError(t, err)

	_, err = auditLog.Record(AuditEntry{
		RequestID:  "BREQ-1",
		Principal:  testPrincipalAlice,
		Capability: testCapContainerBuild,
		Decision:   DecisionAllowed,
	})
	require.NoError(t, err)
	_, err = auditLog.Record(AuditEntry{
		RequestID:  "BREQ-2",
		Principal:  testPrincipalBob,
		Capability: testCapPackagePublish,
		Decision:   DecisionDeniedNoGrant,
		Reason:     "no grant",
	})
	require.NoError(t, err)
	require.NoError(t, auditLog.VerifyChain())

	// Tamper with the persisted JSONL on disk and verify VerifyChain fails closed.
	raw, err := fileutil.ReadFile(auditLog.Path())
	require.NoError(t, err)
	tampered := strings.Replace(string(raw), "no grant", "forged reason", 1)
	require.NoError(t, fileutil.WriteFile(auditLog.Path(), []byte(tampered), paths.FilePerm600))

	err = auditLog.VerifyChain()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tampered")
}
