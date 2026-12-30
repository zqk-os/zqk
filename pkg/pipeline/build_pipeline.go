package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/when"
)

// Build stage status constants.
const (
	BuildStageStatusPassed     = "passed"
	BuildStageStatusFailed     = "failed"
	BuildStageStatusGateFailed = "gate_failed"
	BuildStageStatusSkipped    = "skipped"
)

// BuildGateFunc evaluates a post-execution gate for a stage before downstream stages run.
type BuildGateFunc func(ctx context.Context, stage BuildStage, evidence StageEvidence) error

// BuildCommandRunner executes a command for a build stage and returns stdout, stderr, exit code, and error.
type BuildCommandRunner func(ctx context.Context, workDir string, env map[string]string, command string, args []string) (stdout, stderr string, exitCode int, err error)

// BuildStage defines one stage in a build pipeline.
type BuildStage struct {
	ID               string
	Title            string
	DependsOn        []string
	Parallel         bool
	Command          string
	Args             []string
	WorkDir          string
	Env              map[string]string
	Timeout          time.Duration
	Fn               func(ctx context.Context, inputs map[string]StageEvidence) (map[string]any, error)
	Gate             BuildGateFunc
	RequiredEvidence []string
}

// StageEvidence captures deterministic execution and gate verification evidence for a single stage.
type StageEvidence struct {
	StageID    string         `json:"stage_id"`
	Title      string         `json:"title"`
	Status     string         `json:"status"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt time.Time      `json:"finished_at"`
	Duration   time.Duration  `json:"duration"`
	Command    string         `json:"command,omitempty"`
	Args       []string       `json:"args,omitempty"`
	ExitCode   int            `json:"exit_code"`
	Stdout     string         `json:"stdout,omitempty"`
	Stderr     string         `json:"stderr,omitempty"`
	OutputHash string         `json:"output_hash"`
	GatePassed bool           `json:"gate_passed"`
	GateError  string         `json:"gate_error,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// BuildPipelineResult summarizes a build pipeline execution and per-stage evidence.
type BuildPipelineResult struct {
	OK           bool                     `json:"ok"`
	Order        []string                 `json:"order"`
	Stages       map[string]StageEvidence `json:"stages"`
	EvidenceList []StageEvidence          `json:"evidence_list"`
	Duration     time.Duration            `json:"duration"`
}

// BuildPipeline orchestrates chained build stages with topological ordering,
// parallel independent execution, gates, and per-stage evidence capture.
type BuildPipeline struct {
	Name          string
	WorkDir       string
	Stages        []BuildStage
	CommandRunner BuildCommandRunner
}

// NewBuildPipeline constructs a BuildPipeline with the given name and stages.
func NewBuildPipeline(name string, stages ...BuildStage) *BuildPipeline {
	return &BuildPipeline{
		Name:   name,
		Stages: stages,
	}
}

// TopologicalOrder validates stage IDs, dependencies, and cycles, and returns stages
// in deterministic topological order.
func (p *BuildPipeline) TopologicalOrder() ([]BuildStage, error) {
	if p == nil {
		return nil, fmt.Errorf("build pipeline is nil")
	}
	topoInput := make([]TopoStage, 0, len(p.Stages))
	byID := make(map[string]BuildStage, len(p.Stages))
	for _, st := range p.Stages {
		id := strings.TrimSpace(st.ID)
		topoInput = append(topoInput, TopoStage{
			ID:        id,
			DependsOn: st.DependsOn,
		})
		if id != "" {
			byID[id] = st
		}
	}
	ordered, err := OrderStagesByDependsOn(topoInput)
	if err != nil {
		return nil, err
	}
	out := make([]BuildStage, 0, len(ordered))
	for _, t := range ordered {
		out = append(out, byID[t.ID])
	}
	return out, nil
}

// Validate checks that the build pipeline has valid stage IDs, dependencies, and no cycles.
func (p *BuildPipeline) Validate() error {
	_, err := p.TopologicalOrder()
	return err
}

// Run executes the build pipeline stages respecting depends_on, parallelism, and gates,
// returning a BuildPipelineResult with per-stage evidence.
func (p *BuildPipeline) Run(ctx context.Context) (*BuildPipelineResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ordered, err := p.TopologicalOrder()
	if err != nil {
		return nil, err
	}

	started := time.Now().UTC()
	res := newBuildPipelineResult(ordered)
	if len(ordered) == 0 {
		res.Duration = time.Since(started)
		return res, nil
	}

	runner := p.CommandRunner
	if runner == nil {
		runner = defaultBuildCommandRunner
	}

	completed := make(map[string]StageEvidence, len(ordered))
	remaining := make([]BuildStage, len(ordered))
	copy(remaining, ordered)

	var firstErr error
	for len(remaining) > 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			firstErr = ctxErr
			break
		}

		batch, batchSelectErr := selectNextStageBatch(p.Name, remaining, completed)
		if batchSelectErr != nil {
			firstErr = batchSelectErr
			break
		}

		batchResults, batchErrs := p.executeStageBatch(ctx, runner, batch, completed)
		for _, ev := range batchResults {
			res.Stages[ev.StageID] = ev
			if ev.Status == BuildStageStatusPassed {
				completed[ev.StageID] = ev
			}
		}
		remaining = pruneExecutedStages(remaining, batch)

		if len(batchErrs) > 0 {
			sort.Slice(batchErrs, func(i, j int) bool {
				return batchErrs[i].Error() < batchErrs[j].Error()
			})
			firstErr = batchErrs[0]
			break
		}
	}

	finalizeBuildPipelineResult(res, remaining, firstErr, started)
	return res, firstErr
}

func newBuildPipelineResult(ordered []BuildStage) *BuildPipelineResult {
	res := &BuildPipelineResult{
		OK:     true,
		Order:  make([]string, 0, len(ordered)),
		Stages: make(map[string]StageEvidence, len(ordered)),
	}
	for _, st := range ordered {
		res.Order = append(res.Order, strings.TrimSpace(st.ID))
	}
	return res
}

func selectNextStageBatch(pipelineName string, remaining []BuildStage, completed map[string]StageEvidence) ([]BuildStage, error) {
	var readyParallel []BuildStage
	var readySeq *BuildStage
	for i := range remaining {
		st := remaining[i]
		if !buildStageReady(st, completed) {
			continue
		}
		if st.Parallel {
			readyParallel = append(readyParallel, st)
			continue
		}
		if readySeq == nil && len(readyParallel) == 0 {
			copySt := st
			readySeq = &copySt
			break
		}
	}

	batch := when.Result[[]BuildStage]().
		When(func() bool { return len(readyParallel) > 0 }).Then(func() []BuildStage { return readyParallel }).
		OrElseWhen(func() bool { return readySeq != nil }).Then(func() []BuildStage { return []BuildStage{*readySeq} }).
		Run()
	if len(batch) == 0 {
		return nil, fmt.Errorf("build pipeline %q stalled with %d unsatisfied stage(s)", pipelineName, len(remaining))
	}
	return batch, nil
}

func (p *BuildPipeline) executeStageBatch(ctx context.Context, runner BuildCommandRunner, batch []BuildStage, completed map[string]StageEvidence) ([]StageEvidence, []error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	batchResults := make([]StageEvidence, 0, len(batch))
	batchErrs := make([]error, 0)

	for _, st := range batch {
		stage := st
		inputs := collectStageInputs(stage, completed)
		if len(batch) == 1 {
			ev, stErr := p.executeStage(ctx, runner, stage, inputs)
			batchResults = append(batchResults, ev)
			if stErr != nil {
				batchErrs = append(batchErrs, stErr)
			}
			continue
		}
		wg.Add(1)
		goroutinelabels.NewGoroutine("pipeline.build_stage", "execute build stage "+stage.ID).
			StartSimple(func() {
				defer wg.Done()
				ev, stErr := p.executeStage(ctx, runner, stage, inputs)
				mu.Lock()
				batchResults = append(batchResults, ev)
				if stErr != nil {
					batchErrs = append(batchErrs, stErr)
				}
				mu.Unlock()
			})
	}
	wg.Wait()
	return batchResults, batchErrs
}

func pruneExecutedStages(remaining []BuildStage, batch []BuildStage) []BuildStage {
	executedIDs := make(map[string]struct{}, len(batch))
	for _, st := range batch {
		executedIDs[strings.TrimSpace(st.ID)] = struct{}{}
	}
	nextRemaining := remaining[:0]
	for _, st := range remaining {
		if _, done := executedIDs[strings.TrimSpace(st.ID)]; !done {
			nextRemaining = append(nextRemaining, st)
		}
	}
	return nextRemaining
}

func finalizeBuildPipelineResult(res *BuildPipelineResult, remaining []BuildStage, firstErr error, started time.Time) {
	if firstErr != nil {
		res.OK = false
		now := time.Now().UTC()
		for _, st := range remaining {
			id := strings.TrimSpace(st.ID)
			if _, exists := res.Stages[id]; !exists {
				res.Stages[id] = StageEvidence{
					StageID:    id,
					Title:      stageTitle(st),
					Status:     BuildStageStatusSkipped,
					StartedAt:  now,
					FinishedAt: now,
					Error:      "skipped due to upstream failure",
				}
			}
		}
	}

	res.EvidenceList = make([]StageEvidence, 0, len(res.Order))
	for _, id := range res.Order {
		if ev, ok := res.Stages[id]; ok {
			res.EvidenceList = append(res.EvidenceList, ev)
		}
	}
	res.Duration = time.Since(started)
}

func (p *BuildPipeline) executeStage(ctx context.Context, runner BuildCommandRunner, st BuildStage, inputs map[string]StageEvidence) (StageEvidence, error) {
	id := strings.TrimSpace(st.ID)
	started := time.Now().UTC()
	ev := StageEvidence{
		StageID:   id,
		Title:     stageTitle(st),
		StartedAt: started,
		Command:   st.Command,
		Args:      append([]string(nil), st.Args...),
	}

	stageCtx := ctx
	var cancel context.CancelFunc
	if st.Timeout > 0 {
		stageCtx, cancel = context.WithTimeout(ctx, st.Timeout)
		defer cancel()
	}

	workDir := st.WorkDir
	if workDir == "" {
		workDir = p.WorkDir
	}

	var execErr error
	switch {
	case strings.TrimSpace(st.Command) != "":
		stdout, stderr, exitCode, err := runner(stageCtx, workDir, st.Env, st.Command, st.Args)
		ev.Stdout = stdout
		ev.Stderr = stderr
		ev.ExitCode = exitCode
		execErr = err
	case st.Fn != nil:
		data, err := st.Fn(stageCtx, inputs)
		ev.Data = data
		execErr = err
	default:
		// No-op stage passes cleanly.
	}

	ev.FinishedAt = time.Now().UTC()
	ev.Duration = ev.FinishedAt.Sub(started)
	ev.OutputHash = computeEvidenceHash(ev)

	if execErr != nil {
		ev.Status = BuildStageStatusFailed
		ev.Error = execErr.Error()
		return ev, fmt.Errorf("stage %s failed: %w", id, execErr)
	}

	if err := evaluateStageGates(stageCtx, st, ev); err != nil {
		ev.Status = BuildStageStatusGateFailed
		ev.GatePassed = false
		ev.GateError = err.Error()
		ev.Error = err.Error()
		return ev, fmt.Errorf("stage %s gate failed: %w", id, err)
	}

	ev.Status = BuildStageStatusPassed
	ev.GatePassed = true
	return ev, nil
}

func evaluateStageGates(ctx context.Context, st BuildStage, ev StageEvidence) error {
	for _, key := range st.RequiredEvidence {
		k := strings.TrimSpace(key)
		if k == "" {
			continue
		}
		if !hasEvidenceKey(ev, k) {
			return fmt.Errorf("missing required evidence %q", k)
		}
	}
	if st.Gate != nil {
		return st.Gate(ctx, st, ev)
	}
	return nil
}

func hasEvidenceKey(ev StageEvidence, key string) bool {
	switch key {
	case "stdout":
		return strings.TrimSpace(ev.Stdout) != ""
	case "stderr":
		return strings.TrimSpace(ev.Stderr) != ""
	case "output_hash":
		return strings.TrimSpace(ev.OutputHash) != ""
	default:
		if ev.Data == nil {
			return false
		}
		val, ok := ev.Data[key]
		if !ok || val == nil {
			return false
		}
		if s, ok := val.(string); ok {
			return strings.TrimSpace(s) != ""
		}
		return true
	}
}

func buildStageReady(st BuildStage, completed map[string]StageEvidence) bool {
	for _, rawDep := range st.DependsOn {
		dep := strings.TrimSpace(rawDep)
		if dep == "" {
			continue
		}
		if _, ok := completed[dep]; !ok {
			return false
		}
	}
	return true
}

func collectStageInputs(st BuildStage, completed map[string]StageEvidence) map[string]StageEvidence {
	inputs := make(map[string]StageEvidence, len(st.DependsOn))
	for _, rawDep := range st.DependsOn {
		dep := strings.TrimSpace(rawDep)
		if dep == "" {
			continue
		}
		if ev, ok := completed[dep]; ok {
			inputs[dep] = ev
		}
	}
	return inputs
}

func stageTitle(st BuildStage) string {
	if t := strings.TrimSpace(st.Title); t != "" {
		return t
	}
	return strings.TrimSpace(st.ID)
}

func computeEvidenceHash(ev StageEvidence) string {
	h := sha256.New()
	if _, err := fmt.Fprintf(h, "%s|%s|%d|%s|%s", ev.StageID, ev.Command, ev.ExitCode, ev.Stdout, ev.Stderr); err != nil {
		return ""
	}
	if len(ev.Data) > 0 {
		keys := make([]string, 0, len(ev.Data))
		for k := range ev.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, err := fmt.Fprintf(h, "|%s=%v", k, ev.Data[k]); err != nil {
				return ""
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func defaultBuildCommandRunner(ctx context.Context, workDir string, env map[string]string, command string, args []string) (string, string, int, error) {
	cmd := execwrap.CommandContext(ctx, command, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(env) > 0 {
		merged := os.Environ()
		for k, v := range env {
			merged = append(merged, k+"="+v)
		}
		cmd.Env = merged
	}
	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return stdout, stderr, exitCode, err
}
