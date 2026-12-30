package pipeline

import (
	"context"
	"errors"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestOrderStagesByDependsOn(t *testing.T) {
	t.Parallel()

	ordered, err := OrderStagesByDependsOn([]TopoStage{
		{ID: "deploy", DependsOn: []string{"test"}},
		{ID: "test", DependsOn: []string{"build"}},
		{ID: "lint"},
		{ID: "build", DependsOn: []string{"lint"}},
	})
	require.NoError(t, err)
	got := make([]string, 0, len(ordered))
	for _, st := range ordered {
		got = append(got, st.ID)
	}
	assert.Equal(t, []string{"lint", "build", "test", "deploy"}, got)
}

func TestOrderStagesByDependsOn_RejectsErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		stages []TopoStage
		substr string
	}{
		{
			name:   "empty id",
			stages: []TopoStage{{ID: ""}},
			substr: "empty id",
		},
		{
			name:   "duplicate id",
			stages: []TopoStage{{ID: "a"}, {ID: "a"}},
			substr: "duplicate",
		},
		{
			name:   "self dependency",
			stages: []TopoStage{{ID: "a", DependsOn: []string{"a"}}},
			substr: "cycle",
		},
		{
			name: "two-node cycle",
			stages: []TopoStage{
				{ID: "a", DependsOn: []string{"b"}},
				{ID: "b", DependsOn: []string{"a"}},
			},
			substr: "cycle",
		},
		{
			name: "three-node cycle",
			stages: []TopoStage{
				{ID: "a", DependsOn: []string{"c"}},
				{ID: "b", DependsOn: []string{"a"}},
				{ID: "c", DependsOn: []string{"b"}},
			},
			substr: "cycle",
		},
		{
			name: "unknown depends_on",
			stages: []TopoStage{
				{ID: "a", DependsOn: []string{"missing"}},
			},
			substr: "unknown depends_on",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := OrderStagesByDependsOn(tc.stages)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.substr)
		})
	}
}

func TestDAG_ValidateAndTopologicalOrder(t *testing.T) {
	t.Parallel()

	dag := NewDAG()
	dag.AddNode(&Node{ID: "C", Dependencies: []string{"B"}})
	dag.AddNode(&Node{ID: "B", Dependencies: []string{"A"}})
	dag.AddNode(&Node{ID: "A"})

	require.NoError(t, dag.Validate())
	order, err := dag.TopologicalOrder()
	require.NoError(t, err)
	require.Len(t, order, 3)
	assert.Equal(t, "A", order[0].ID)
	assert.Equal(t, "B", order[1].ID)
	assert.Equal(t, "C", order[2].ID)

	bad := NewDAG()
	bad.AddNode(&Node{ID: "A", Dependencies: []string{"B"}})
	bad.AddNode(&Node{ID: "B", Dependencies: []string{"A"}})
	err = bad.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")
}

func TestLoadPipeline_OrdersByDependsOnAndRejectsCycles(t *testing.T) {
	t.Parallel()

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	store := &cycle144PipelineStorage{
		objects: map[string]map[string]any{
			"pip-ordered": {
				objects.FieldKeyKind:   objects.KindPipeline,
				objects.FieldKeyStages: []any{"stg-deploy", "stg-build"},
			},
			"stg-deploy": {
				objects.FieldKeyTitle:         "Deploy",
				objects.FieldKeyExecutionMode: "sequential",
				"depends_on":                  []any{"stg-build"},
			},
			"stg-build": {
				objects.FieldKeyTitle:         "Build",
				objects.FieldKeyExecutionMode: "sequential",
			},
			"pip-cycle": {
				objects.FieldKeyKind:   objects.KindPipeline,
				objects.FieldKeyStages: []any{"cyc-a", "cyc-b"},
			},
			"cyc-a": {
				objects.FieldKeyTitle: "Cycle A",
				"depends_on":          []any{"cyc-b"},
			},
			"cyc-b": {
				objects.FieldKeyTitle: "Cycle B",
				"depends_on":          []any{"cyc-a"},
			},
			"pip-unknown": {
				objects.FieldKeyKind:   objects.KindPipeline,
				objects.FieldKeyStages: []any{"unk-a"},
			},
			"unk-a": {
				objects.FieldKeyTitle: "Unknown Dep",
				"depends_on":          []any{"does-not-exist"},
			},
		},
	}

	b, err := LoadPipeline(context.Background(), store, nil, logger, "pip-ordered")
	require.NoError(t, err)
	p := b.Build()
	var stageNames []string
	for _, st := range p.stages {
		if st.name == StageMetricsResolve {
			continue
		}
		stageNames = append(stageNames, st.name)
	}
	assert.Equal(t, []string{"Build", "Deploy"}, stageNames)

	_, err = LoadPipeline(context.Background(), store, nil, logger, "pip-cycle")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")

	_, err = LoadPipeline(context.Background(), store, nil, logger, "pip-unknown")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown depends_on")
}

func TestBuildPipeline_ParallelCommandsGatesAndEvidence(t *testing.T) {
	t.Parallel()

	var concurrent int32
	var maxConcurrent int32
	bothStarted := make(chan struct{})
	var startedCount atomic.Int32

	bp := NewBuildPipeline("ci-build",
		BuildStage{
			ID:               "package",
			Title:            "Package Artifact",
			DependsOn:        []string{"lint", "unit"},
			Command:          "pkg-cmd",
			Args:             []string{"--release"},
			RequiredEvidence: []string{"stdout", "output_hash"},
			Gate: func(_ context.Context, _ BuildStage, ev StageEvidence) error {
				if ev.ExitCode != 0 {
					return errors.New("non-zero exit")
				}
				return nil
			},
		},
		BuildStage{
			ID:       "lint",
			Parallel: true,
			Command:  "lint-cmd",
		},
		BuildStage{
			ID:       "unit",
			Parallel: true,
			Command:  "unit-cmd",
		},
	)

	bp.CommandRunner = func(ctx context.Context, _ string, _ map[string]string, command string, _ []string) (string, string, int, error) {
		if command == "lint-cmd" || command == "unit-cmd" {
			cur := atomic.AddInt32(&concurrent, 1)
			for {
				prev := atomic.LoadInt32(&maxConcurrent)
				if cur <= prev || atomic.CompareAndSwapInt32(&maxConcurrent, prev, cur) {
					break
				}
			}
			if startedCount.Add(1) == 2 {
				close(bothStarted)
			}
			select {
			case <-bothStarted:
			case <-ctx.Done():
				atomic.AddInt32(&concurrent, -1)
				return "", "", -1, ctx.Err()
			}
			atomic.AddInt32(&concurrent, -1)
		}
		return "ok:" + command, "", 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := bp.Run(ctx)
	require.NoError(t, err)
	require.True(t, res.OK)
	assert.Equal(t, int32(2), atomic.LoadInt32(&maxConcurrent), "parallel independent stages should overlap")
	assert.Equal(t, []string{"lint", "unit", "package"}, res.Order)
	require.Len(t, res.EvidenceList, 3)

	pkgEv := res.Stages["package"]
	assert.Equal(t, BuildStageStatusPassed, pkgEv.Status)
	assert.True(t, pkgEv.GatePassed)
	assert.Equal(t, "ok:pkg-cmd", pkgEv.Stdout)
	assert.NotEmpty(t, pkgEv.OutputHash)
}

func TestBuildPipeline_GateFailureBlocksDownstream(t *testing.T) {
	t.Parallel()

	downstreamRan := false
	bp := NewBuildPipeline("gated",
		BuildStage{
			ID:               "build",
			RequiredEvidence: []string{"artifact_path"},
			Fn: func(_ context.Context, _ map[string]StageEvidence) (map[string]any, error) {
				return map[string]any{}, nil
			},
		},
		BuildStage{
			ID:        "publish",
			DependsOn: []string{"build"},
			Fn: func(_ context.Context, _ map[string]StageEvidence) (map[string]any, error) {
				downstreamRan = true
				return nil, nil
			},
		},
	)

	res, err := bp.Run(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required evidence")
	assert.False(t, downstreamRan)
	assert.False(t, res.OK)
	assert.Equal(t, BuildStageStatusGateFailed, res.Stages["build"].Status)
	assert.False(t, res.Stages["build"].GatePassed)
	assert.Equal(t, BuildStageStatusSkipped, res.Stages["publish"].Status)
}

func TestBuildPipeline_RealCommandExecution(t *testing.T) {
	t.Parallel()

	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}

	bp := NewBuildPipeline("real-cmd",
		BuildStage{
			ID:      "echo",
			Command: shPath,
			Args:    []string{"-c", "printf 'hello-pipeline'"},
		},
	)

	res, err := bp.Run(context.Background())
	require.NoError(t, err)
	assert.True(t, res.OK)
	assert.Equal(t, "hello-pipeline", res.Stages["echo"].Stdout)
	assert.Equal(t, 0, res.Stages["echo"].ExitCode)
	assert.NotEmpty(t, res.Stages["echo"].OutputHash)
}
