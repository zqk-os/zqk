package container

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type fakeOCIObject struct {
	ID        string
	Labels    map[string]string
	CreatedAt time.Time
}

// statefulMockRuntime simulates a thread-safe OCI daemon tracking labelled containers and images
// so concurrent multi-agent tests can prove isolated labelled-only cleanup with zero prune calls.
type statefulMockRuntime struct {
	mu           sync.Mutex
	containers   map[string]fakeOCIObject
	images       map[string]fakeOCIObject
	seq          atomic.Int64
	pruneCalls   atomic.Int64
	invocations  []recordedCommand
	largeOutMode bool
}

func newStatefulMockRuntime() *statefulMockRuntime {
	return &statefulMockRuntime{
		containers: make(map[string]fakeOCIObject),
		images:     make(map[string]fakeOCIObject),
	}
}

func (s *statefulMockRuntime) Run(_ context.Context, binary string, args []string, workDir string, env []string) (CommandResult, error) {
	argsCopy := append([]string(nil), args...)
	s.mu.Lock()
	s.invocations = append(s.invocations, recordedCommand{
		Binary:  binary,
		Args:    argsCopy,
		WorkDir: workDir,
		Env:     append([]string(nil), env...),
	})
	s.mu.Unlock()

	if len(argsCopy) == 0 {
		return CommandResult{ExitCode: 1, Stderr: "empty args"}, nil
	}
	for _, a := range argsCopy {
		if a == "prune" {
			s.pruneCalls.Add(1)
		}
	}

	switch argsCopy[0] {
	case "build":
		labels := extractCLILabels(argsCopy)
		id := fmt.Sprintf("img-%d", s.seq.Add(1))
		s.mu.Lock()
		s.images[id] = fakeOCIObject{ID: id, Labels: labels, CreatedAt: time.Now().UTC()}
		s.mu.Unlock()
		out := "built:" + id + ":" + labels[LabelRequestID]
		if s.largeOutMode {
			out += "\n" + strings.Repeat("B", 4096)
		}
		return CommandResult{ExitCode: 0, Stdout: out}, nil

	case "run":
		labels := extractCLILabels(argsCopy)
		id := fmt.Sprintf("ctr-%d", s.seq.Add(1))
		s.mu.Lock()
		s.containers[id] = fakeOCIObject{ID: id, Labels: labels, CreatedAt: time.Now().UTC()}
		s.mu.Unlock()
		out := "ran:" + id + ":" + labels[LabelRequestID]
		if s.largeOutMode {
			out += "\n" + strings.Repeat("R", 4096)
		}
		return CommandResult{ExitCode: 0, Stdout: out}, nil

	case "ps":
		filters := extractCLIFilters(argsCopy)
		hasFormat := containsArg(argsCopy, "--format")
		s.mu.Lock()
		var lines []string
		for _, c := range s.containers {
			if matchesLabelFilters(c.Labels, filters) {
				if hasFormat {
					lines = append(lines, c.ID+staleRecordFieldSeparator+c.CreatedAt.UTC().Format(time.RFC3339))
				} else {
					lines = append(lines, c.ID)
				}
			}
		}
		s.mu.Unlock()
		return CommandResult{ExitCode: 0, Stdout: strings.Join(lines, "\n")}, nil

	case "rm":
		s.mu.Lock()
		for _, id := range argsCopy[2:] {
			delete(s.containers, id)
		}
		s.mu.Unlock()
		return CommandResult{ExitCode: 0}, nil

	case "images":
		filters := extractCLIFilters(argsCopy)
		s.mu.Lock()
		var ids []string
		for _, img := range s.images {
			if matchesLabelFilters(img.Labels, filters) {
				ids = append(ids, img.ID)
			}
		}
		s.mu.Unlock()
		return CommandResult{ExitCode: 0, Stdout: strings.Join(ids, "\n")}, nil

	case "rmi":
		s.mu.Lock()
		for _, id := range argsCopy[2:] {
			delete(s.images, id)
		}
		s.mu.Unlock()
		return CommandResult{ExitCode: 0}, nil

	default:
		return CommandResult{ExitCode: 0, Stdout: "ok"}, nil
	}
}

func (s *statefulMockRuntime) SnapshotCountsForPrincipal(principal string) (containers int, images int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.containers {
		if c.Labels[LabelPrincipal] == principal {
			containers++
		}
	}
	for _, img := range s.images {
		if img.Labels[LabelPrincipal] == principal {
			images++
		}
	}
	return containers, images
}

func extractCLILabels(args []string) map[string]string {
	out := make(map[string]string)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--label" {
			parts := strings.SplitN(args[i+1], "=", 2)
			if len(parts) == 2 {
				out[parts[0]] = parts[1]
			}
		}
	}
	return out
}

func extractCLIFilters(args []string) []string {
	var out []string
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--filter" {
			out = append(out, args[i+1])
		}
	}
	return out
}

func matchesLabelFilters(labels map[string]string, filters []string) bool {
	for _, f := range filters {
		if !strings.HasPrefix(f, "label=") {
			continue
		}
		expr := strings.TrimPrefix(f, "label=")
		if idx := strings.Index(expr, "="); idx >= 0 {
			k := expr[:idx]
			v := expr[idx+1:]
			if labels[k] != v {
				return false
			}
		} else {
			if _, exists := labels[expr]; !exists {
				return false
			}
		}
	}
	return true
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestContainerIsolation_ConcurrentMultiAgentAndLabelledCleanup(t *testing.T) {
	t.Parallel()

	workRoot := t.TempDir()
	ctxA := filepath.Join(workRoot, "agent-a")
	ctxB := filepath.Join(workRoot, "agent-b")
	require.NoError(t, fileutil.MkdirAll(ctxA, 0o750))
	require.NoError(t, fileutil.MkdirAll(ctxB, 0o750))

	daemon := newStatefulMockRuntime()
	daemon.largeOutMode = true

	cfg := Config{
		Runtime:           RuntimePodman,
		Runner:            daemon,
		AllowedRegistries: []string{"docker.io", "ghcr.io"},
		AllowedBindRoots:  []string{workRoot},
		ResourceLimits: ResourceLimits{
			CPUs:           1.5,
			Memory:         "512m",
			PidsLimit:      128,
			ReadOnlyRootfs: true,
		},
	}

	_, brk, store, signer := newTestContainerBroker(t, cfg)
	brk.MaxOutputBytes = 512 // verify bounded output across concurrent agents

	const (
		principalA = "SEAT-AGENT-A"
		principalB = "SEAT-AGENT-B"
		workers    = 4
	)
	for _, princ := range []string{principalA, principalB} {
		for _, capName := range []string{CapabilityContainerBuild, CapabilityContainerRun} {
			issueTestGrant(t, store, signer, princ, capName, map[string]any{
				"require_digest":     true,
				"allowed_registries": []string{"docker.io", "ghcr.io"},
				"allowed_bind_roots": []string{workRoot},
			})
		}
	}

	var wg sync.WaitGroup
	var errCount atomic.Int64
	var truncatedCount atomic.Int64

	agentAReqIDs := make([]string, workers)
	agentBReqIDs := make([]string, workers)

	for i := 0; i < workers; i++ {
		idx := i
		reqA := fmt.Sprintf("BREQ-AGENT-A-%d", idx)
		reqB := fmt.Sprintf("BREQ-AGENT-B-%d", idx)
		agentAReqIDs[idx] = reqA
		agentBReqIDs[idx] = reqB

		goroutinelabels.NewGoroutine(
			fmt.Sprintf("container_agent_a_%d", idx),
			"concurrent agent A container build and run",
		).WithWaitGroup(&wg).StartSimple(func() {
			buildRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  reqA,
				Capability: CapabilityContainerBuild,
				Principal:  principalA,
				Arguments: map[string]any{
					ArgContextDir: ctxA,
					ArgBaseImage:  testValidAlpineRef,
				},
			})
			if err != nil || buildRes.ExitCode != 0 {
				errCount.Add(1)
				return
			}
			if buildRes.Truncated {
				truncatedCount.Add(1)
			}

			runRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  reqA,
				Capability: CapabilityContainerRun,
				Principal:  principalA,
				Arguments: map[string]any{
					ArgImage:          testValidAlpineRef,
					ArgNetworkProfile: ProfileNetworkIsolatedBuild,
					ArgBindMount:      ctxA + ":/work:ro",
				},
			})
			if err != nil || runRes.ExitCode != 0 {
				errCount.Add(1)
				return
			}
			if runRes.Truncated {
				truncatedCount.Add(1)
			}
		})

		goroutinelabels.NewGoroutine(
			fmt.Sprintf("container_agent_b_%d", idx),
			"concurrent agent B container build and run",
		).WithWaitGroup(&wg).StartSimple(func() {
			buildRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  reqB,
				Capability: CapabilityContainerBuild,
				Principal:  principalB,
				Arguments: map[string]any{
					ArgContextDir: ctxB,
					ArgBaseImage:  testValidGHCRRef,
				},
			})
			if err != nil || buildRes.ExitCode != 0 {
				errCount.Add(1)
				return
			}
			if buildRes.Truncated {
				truncatedCount.Add(1)
			}

			runRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  reqB,
				Capability: CapabilityContainerRun,
				Principal:  principalB,
				Arguments: map[string]any{
					ArgImage:          testValidGHCRRef,
					ArgNetworkProfile: ProfileNetworkEgressRestricted,
					ArgBindMount:      ctxB + ":/work:ro",
				},
			})
			if err != nil || runRes.ExitCode != 0 {
				errCount.Add(1)
				return
			}
			if runRes.Truncated {
				truncatedCount.Add(1)
			}
		})
	}
	wg.Wait()

	assert.Equal(t, int64(0), errCount.Load())
	assert.Equal(t, int64(workers*4), truncatedCount.Load(), "all oversized outputs must be bounded by broker")

	ctrA, imgA := daemon.SnapshotCountsForPrincipal(principalA)
	ctrB, imgB := daemon.SnapshotCountsForPrincipal(principalB)
	assert.Equal(t, workers, ctrA)
	assert.Equal(t, workers, imgA)
	assert.Equal(t, workers, ctrB)
	assert.Equal(t, workers, imgB)

	// Clean up ONLY Agent A's requests using labelled-only CleanupRequest.
	cleanupAdapter, err := NewAdapter(CapabilityContainerRun, cfg)
	require.NoError(t, err)

	for _, reqA := range agentAReqIDs {
		cleanRes, cleanErr := cleanupAdapter.CleanupRequest(context.Background(), reqA, principalA)
		require.NoError(t, cleanErr)
		assert.Equal(t, 1, cleanRes.ContainersRemoved)
		assert.Equal(t, 1, cleanRes.ImagesRemoved)
	}

	// Verify Agent A's objects are completely gone while Agent B's objects are 100% untouched.
	ctrA, imgA = daemon.SnapshotCountsForPrincipal(principalA)
	ctrB, imgB = daemon.SnapshotCountsForPrincipal(principalB)
	assert.Equal(t, 0, ctrA, "Agent A containers must be removed")
	assert.Equal(t, 0, imgA, "Agent A images must be removed")
	assert.Equal(t, workers, ctrB, "Agent B containers must remain untouched")
	assert.Equal(t, workers, imgB, "Agent B images must remain untouched")
	assert.Equal(t, int64(0), daemon.pruneCalls.Load(), "prune must NEVER be invoked")
}

func TestContainerIsolation_ResourceLimitClampingAndNetworkProfiles(t *testing.T) {
	t.Parallel()

	runner := &mockCommandRunner{}
	cfg := Config{
		Runtime: RuntimeDocker,
		Runner:  runner,
		ResourceLimits: ResourceLimits{
			CPUs:           2.0,
			Memory:         "1g",
			PidsLimit:      256,
			ReadOnlyRootfs: false,
		},
		NetworkProfiles: map[string]string{
			ProfileNetworkNone:             ProfileNetworkNone,
			ProfileNetworkIsolatedBuild:    "zqk_isolated_build",
			ProfileNetworkEgressRestricted: "zqk_egress_restricted",
			"broken-host":                  "host", // must still be refused fail-closed!
		},
	}

	_, brk, store, signer := newTestContainerBroker(t, cfg)
	// Grant tightens ceiling further than adapter ceiling.
	issueTestGrant(t, store, signer, testPrincipalAlice, CapabilityContainerRun, map[string]any{
		"max_cpus":         1.0,
		"max_memory":       "512m",
		"max_pids_limit":   128,
		"read_only_rootfs": true,
	})

	// 1. Agent asks for oversized resources and read_only_rootfs=false -> clamped to grant ceiling + read-only forced!
	res, err := brk.Execute(context.Background(), broker.BrokerRequest{
		RequestID:  "BREQ-CLAMP-01",
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:          testValidAlpineRef,
			ArgNetworkProfile: ProfileNetworkIsolatedBuild,
			ArgCPUs:           16.0,
			ArgMemory:         "32g",
			ArgPidsLimit:      99999,
			ArgReadOnlyRootfs: false,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)

	calls := runner.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, []string{
		"run", "--rm",
		"--label", LabelRequestID + "=BREQ-CLAMP-01",
		"--label", LabelPrincipal + "=" + testPrincipalAlice,
		"--label", LabelCapability + "=" + CapabilityContainerRun,
		"--cpus", "1",
		"--memory", "512m",
		"--pids-limit", "128",
		"--read-only",
		"--network", "zqk_isolated_build",
		testValidAlpineRef,
	}, calls[0].Args)

	// 2. Unknown network profile refused fail-closed.
	_, err = brk.Execute(context.Background(), broker.BrokerRequest{
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:          testValidAlpineRef,
			ArgNetworkProfile: "untrusted-public-net",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown network profile")

	// 3. Profile resolving to "host" refused fail-closed.
	_, err = brk.Execute(context.Background(), broker.BrokerRequest{
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:          testValidAlpineRef,
			ArgNetworkProfile: "broken-host",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "forbidden target")

	// 4. Direct "host" network refused fail-closed.
	_, err = brk.Execute(context.Background(), broker.BrokerRequest{
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:   testValidAlpineRef,
			ArgNetwork: "host",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "namespace")

	// 5. Malformed memory limit refused fail-closed.
	_, err = brk.Execute(context.Background(), broker.BrokerRequest{
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:  testValidAlpineRef,
			ArgMemory: "not-a-size",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid memory limit")

	// Still only 1 runner invocation (the valid clamped call).
	assert.Equal(t, int64(1), runner.count.Load())
}

func TestContainerIsolation_CleanupRefusalsStaleAndCancelAutoCleanup(t *testing.T) {
	t.Parallel()

	// 1. Blank identity cleanup refusals -> zero runner calls.
	emptyRunner := &mockCommandRunner{}
	adapter, err := NewAdapter(CapabilityContainerRun, Config{
		Runtime: RuntimeNerdctl,
		Runner:  emptyRunner,
	})
	require.NoError(t, err)

	_, err = adapter.CleanupRequest(context.Background(), "", testPrincipalAlice)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup_identity")

	_, err = adapter.CleanupRequest(context.Background(), "BREQ-1", "   ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup_identity")

	_, err = adapter.CleanupStale(context.Background(), 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "olderThan")

	assert.Equal(t, int64(0), emptyRunner.count.Load())

	// 2. CleanupStale removes ONLY expired ZQK-labelled containers, leaving fresh & unlabelled untouched.
	daemon := newStatefulMockRuntime()
	daemon.containers["ctr-stale"] = fakeOCIObject{
		ID:        "ctr-stale",
		Labels:    map[string]string{LabelRequestID: "BREQ-OLD", LabelPrincipal: testPrincipalAlice},
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
	}
	daemon.containers["ctr-fresh"] = fakeOCIObject{
		ID:        "ctr-fresh",
		Labels:    map[string]string{LabelRequestID: "BREQ-NEW", LabelPrincipal: testPrincipalAlice},
		CreatedAt: time.Now().UTC().Add(-2 * time.Minute),
	}
	daemon.containers["ctr-unlabelled"] = fakeOCIObject{
		ID:        "ctr-unlabelled",
		Labels:    map[string]string{"owner": "external"},
		CreatedAt: time.Now().UTC().Add(-24 * time.Hour),
	}

	staleAdapter, err := NewAdapter(CapabilityContainerRun, Config{
		Runtime: RuntimeDocker,
		Runner:  daemon,
	})
	require.NoError(t, err)

	staleRes, err := staleAdapter.CleanupStale(context.Background(), 30*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, staleRes.ContainersRemoved)
	assert.Equal(t, []string{"ctr-stale"}, staleRes.RemovedContainerIDs)
	assert.Contains(t, daemon.containers, "ctr-fresh")
	assert.Contains(t, daemon.containers, "ctr-unlabelled")
	assert.NotContains(t, daemon.containers, "ctr-stale")
	assert.Equal(t, int64(0), daemon.pruneCalls.Load())

	// 3. Context cancellation during container.run automatically triggers labelled CleanupRequest.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cancelRunner := &mockCommandRunner{}
	cancelRunner.runFn = func(_ context.Context, _ string, args []string, _ string, _ []string) (CommandResult, error) {
		if len(args) > 0 && args[0] == "run" {
			cancel()
			return CommandResult{ExitCode: -1}, context.Canceled
		}
		if len(args) > 0 && args[0] == "ps" {
			return CommandResult{ExitCode: 0, Stdout: "ctr-orphan-1\n"}, nil
		}
		return CommandResult{ExitCode: 0}, nil
	}

	_, brk, store, signer := newTestContainerBroker(t, Config{
		Runtime: RuntimeDocker,
		Runner:  cancelRunner,
	})
	issueTestGrant(t, store, signer, testPrincipalAlice, CapabilityContainerRun, nil)

	_, execErr := brk.Execute(ctx, broker.BrokerRequest{
		RequestID:  "BREQ-CANCEL-01",
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage: testValidAlpineRef,
		},
	})
	require.Error(t, execErr)

	calls := cancelRunner.Calls()
	// Expect: run -> ps (with request_id+principal filter) -> rm -f ctr-orphan-1 -> images (with filter)
	require.Len(t, calls, 4)
	assert.Equal(t, "run", calls[0].Args[0])
	assert.Equal(t, "ps", calls[1].Args[0])
	assert.Contains(t, calls[1].Args, "label="+LabelRequestID+"=BREQ-CANCEL-01")
	assert.Contains(t, calls[1].Args, "label="+LabelPrincipal+"="+testPrincipalAlice)
	assert.Equal(t, []string{"rm", "-f", "ctr-orphan-1"}, calls[2].Args)
	assert.Equal(t, "images", calls[3].Args[0])
}

func TestIsolation_ParseMemoryClampLimitsAndNetworkProfiles(t *testing.T) {
	t.Parallel()

	memCases := []struct {
		raw     string
		want    int64
		wantErr string
	}{
		{raw: "1024", want: 1024},
		{raw: "512b", want: 512},
		{raw: "2k", want: 2 * bytesPerKiB},
		{raw: "2ki", want: 2 * bytesPerKiB},
		{raw: "2kb", want: 2 * bytesPerKiB},
		{raw: "4m", want: 4 * bytesPerMiB},
		{raw: "4mi", want: 4 * bytesPerMiB},
		{raw: "4mb", want: 4 * bytesPerMiB},
		{raw: "2g", want: 2 * bytesPerGiB},
		{raw: "2gi", want: 2 * bytesPerGiB},
		{raw: "2gb", want: 2 * bytesPerGiB},
		{raw: "   ", wantErr: "must not be empty"},
		{raw: "0m", wantErr: "invalid memory limit"},
		{raw: "-16m", wantErr: "invalid memory limit"},
		{raw: "9999999999999999g", wantErr: "overflows int64"},
	}
	for _, tc := range memCases {
		got, err := ParseMemoryBytes(tc.raw)
		if tc.wantErr != "" {
			require.Error(t, err, tc.raw)
			assert.Contains(t, err.Error(), tc.wantErr, tc.raw)
		} else {
			require.NoError(t, err, tc.raw)
			assert.Equal(t, tc.want, got, tc.raw)
		}
	}

	// ClampResourceLimits: valid downsizing, invalid ceiling memory, negative CPUs, negative PIDs.
	clamped, err := ClampResourceLimits(
		ResourceLimits{CPUs: 0.5, Memory: "256m", PidsLimit: 64},
		ResourceLimits{CPUs: 2.0, Memory: "1g", PidsLimit: 256},
	)
	require.NoError(t, err)
	assert.Equal(t, 0.5, clamped.CPUs)
	assert.Equal(t, "256m", clamped.Memory)
	assert.Equal(t, 64, clamped.PidsLimit)

	_, err = ClampResourceLimits(ResourceLimits{}, ResourceLimits{Memory: "bad-mem"})
	require.Error(t, err)
	_, err = ClampResourceLimits(ResourceLimits{CPUs: -1}, DefaultResourceLimits())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cpus must be positive")
	_, err = ClampResourceLimits(ResourceLimits{PidsLimit: -5}, DefaultResourceLimits())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pids_limit must be positive")

	// ResolveNetworkProfile edge cases.
	gotNet, err := ResolveNetworkProfile("   ", nil)
	require.NoError(t, err)
	assert.Empty(t, gotNet)

	gotNet, err = ResolveNetworkProfile(ProfileNetworkIsolatedBuild, nil)
	require.NoError(t, err)
	assert.Equal(t, ProfileNetworkIsolatedBuild, gotNet)

	for _, bad := range []string{"host", "ns:host", "host:eth0"} {
		_, err = ResolveNetworkProfile(bad, nil)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "forbidden", bad)
	}
	_, err = ResolveNetworkProfile("empty-target", map[string]string{"empty-target": "  "})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "forbidden target")

	// ResolveEffectiveLimits error paths (invalid grant constraints & invalid request args).
	_, err = ResolveEffectiveLimits(DefaultResourceLimits(), map[string]any{"max_cpus": "not-float"}, nil)
	require.Error(t, err)
	_, err = ResolveEffectiveLimits(DefaultResourceLimits(), map[string]any{"max_memory": "bad"}, nil)
	require.Error(t, err)
	_, err = ResolveEffectiveLimits(DefaultResourceLimits(), map[string]any{"max_pids_limit": "not-int"}, nil)
	require.Error(t, err)
	_, err = ResolveEffectiveLimits(DefaultResourceLimits(), nil, map[string]any{ArgCPUs: struct{}{}})
	require.Error(t, err)
	_, err = ResolveEffectiveLimits(DefaultResourceLimits(), nil, map[string]any{ArgPidsLimit: struct{}{}})
	require.Error(t, err)

	// Numeric conversion & timestamp parsing helpers.
	floatInputs := []any{float64(1.5), float32(2.5), int(3), int64(4), "5.5"}
	for _, in := range floatInputs {
		v, convErr := asFloat64(in)
		require.NoError(t, convErr)
		assert.Greater(t, v, 0.0)
	}
	_, err = asFloat64(struct{}{})
	require.Error(t, err)

	intInputs := []any{int(10), int64(20), float64(30), float32(40), "50"}
	for _, in := range intInputs {
		v, convErr := asInt(in)
		require.NoError(t, convErr)
		assert.Greater(t, v, 0)
	}
	_, err = asInt(struct{}{})
	require.Error(t, err)

	tsCases := []string{
		"2026-01-02T03:04:05.123456789Z",
		"2026-01-02T03:04:05Z",
		"2026-01-02 03:04:05 +0000 UTC",
		"2026-01-02 03:04:05 +0000",
		"2026-01-02 03:04:05",
	}
	for _, rawTS := range tsCases {
		ts, tsErr := parseRuntimeTimestamp(rawTS)
		require.NoError(t, tsErr, rawTS)
		assert.False(t, ts.IsZero(), rawTS)
	}
	_, err = parseRuntimeTimestamp("not-a-timestamp")
	require.Error(t, err)
}

func TestIsolation_CleanupRequestAndStaleErrorAndEdgePaths(t *testing.T) {
	t.Parallel()

	// Nil adapter checks.
	var nilAdapter *ContainerRuntimeAdapter
	_, err := nilAdapter.CleanupRequest(context.Background(), "BREQ-1", testPrincipalAlice)
	require.Error(t, err)
	_, err = nilAdapter.CleanupStale(context.Background(), time.Minute)
	require.Error(t, err)

	// Control characters in requestID or principal refused fail-closed.
	noopRunner := &mockCommandRunner{
		runFn: func(_ context.Context, _ string, _ []string, _ string, _ []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: ""}, nil
		},
	}
	adapter, err := NewAdapter(CapabilityContainerRun, Config{
		Runtime: RuntimeDocker,
		Runner:  noopRunner,
	})
	require.NoError(t, err)

	_, err = adapter.CleanupRequest(context.Background(), "BREQ;rm", testPrincipalAlice)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup_identity")

	_, err = adapter.CleanupRequest(context.Background(), "BREQ-1", "SEAT=ALICE")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup_identity")
	assert.Equal(t, int64(0), noopRunner.count.Load())

	// Empty ps/images output + nil context -> succeeds with zero removals and no rm/rmi calls.
	emptyRes, err := adapter.CleanupRequest(nil, "BREQ-EMPTY", testPrincipalAlice) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.Equal(t, 0, emptyRes.ContainersRemoved)
	assert.Equal(t, 0, emptyRes.ImagesRemoved)
	require.Len(t, noopRunner.Calls(), 2) // ps + images only

	// CleanupRequest runner error at each stage: ps, rm, images, rmi.
	for _, failCmd := range []string{"ps", "rm", "images", "rmi"} {
		failCmd := failCmd
		t.Run("cleanup_request_fail_"+failCmd, func(t *testing.T) {
			t.Parallel()
			r := &mockCommandRunner{
				runFn: func(_ context.Context, _ string, args []string, _ string, _ []string) (CommandResult, error) {
					if len(args) > 0 && args[0] == failCmd {
						return CommandResult{ExitCode: 1}, errors.New("boom-" + failCmd)
					}
					switch args[0] {
					case "ps":
						return CommandResult{ExitCode: 0, Stdout: "ctr-1\n"}, nil
					case "images":
						return CommandResult{ExitCode: 0, Stdout: "img-1\n"}, nil
					default:
						return CommandResult{ExitCode: 0}, nil
					}
				},
			}
			a, newErr := NewAdapter(CapabilityContainerRun, Config{Runtime: RuntimeDocker, Runner: r})
			require.NoError(t, newErr)
			_, cleanErr := a.CleanupRequest(context.Background(), "BREQ-FAIL", testPrincipalAlice)
			require.Error(t, cleanErr)
			assert.Contains(t, cleanErr.Error(), "boom-"+failCmd)
		})
	}

	// CleanupStale: nil ctx, malformed lines skipped, empty stale set -> no rm call.
	malformedRunner := &mockCommandRunner{
		runFn: func(_ context.Context, _ string, args []string, _ string, _ []string) (CommandResult, error) {
			if len(args) > 0 && args[0] == "ps" {
				return CommandResult{
					ExitCode: 0,
					Stdout: strings.Join([]string{
						"malformed-no-separator",
						"|" + time.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339),
						"ctr-bad-ts|not-a-timestamp",
						"ctr-fresh|" + time.Now().UTC().Format(time.RFC3339),
					}, "\n"),
				}, nil
			}
			return CommandResult{ExitCode: 0}, nil
		},
	}
	malformedAdapter, err := NewAdapter(CapabilityContainerRun, Config{Runtime: RuntimeDocker, Runner: malformedRunner})
	require.NoError(t, err)

	staleNone, err := malformedAdapter.CleanupStale(nil, time.Hour) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.Equal(t, 0, staleNone.ContainersRemoved)
	require.Len(t, malformedRunner.Calls(), 1) // ps only, no rm

	// CleanupStale runner errors on ps and on rm.
	for _, failCmd := range []string{"ps", "rm"} {
		failCmd := failCmd
		t.Run("cleanup_stale_fail_"+failCmd, func(t *testing.T) {
			t.Parallel()
			r := &mockCommandRunner{
				runFn: func(_ context.Context, _ string, args []string, _ string, _ []string) (CommandResult, error) {
					if len(args) > 0 && args[0] == failCmd {
						return CommandResult{ExitCode: 1}, errors.New("stale-boom-" + failCmd)
					}
					return CommandResult{
						ExitCode: 0,
						Stdout:   "ctr-old|" + time.Now().UTC().Add(-3*time.Hour).Format(time.RFC3339),
					}, nil
				},
			}
			a, newErr := NewAdapter(CapabilityContainerRun, Config{Runtime: RuntimeDocker, Runner: r})
			require.NoError(t, newErr)
			_, staleErr := a.CleanupStale(context.Background(), time.Hour)
			require.Error(t, staleErr)
			assert.Contains(t, staleErr.Error(), "stale-boom-"+failCmd)
		})
	}
}
