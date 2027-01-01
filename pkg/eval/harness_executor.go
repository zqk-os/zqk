package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	// ExecutorProviderHarness identifies the local headless CLI harness executor (no API keys required).
	ExecutorProviderHarness = "harness"
	// EvalArmWithSkill is an alias arm name normalized alongside EvalArmSkillText for skill-staged runs.
	EvalArmWithSkill EvalArm = "with-skill"
	// EvalArmCandidateReduced identifies the reduced candidate skill arm for `eval reduce --candidate-file`.
	EvalArmCandidateReduced EvalArm = "candidate_reduced"
	// DefaultHarnessTimeout is the default per-arm command timeout when none is configured.
	DefaultHarnessTimeout = 5 * time.Minute
	// DefaultHarnessTranscriptFile is the default transcript filename written per arm run.
	DefaultHarnessTranscriptFile = "transcript.md"
	// DefaultHarnessMetaFile is the metadata filename written per arm run recording staged skill hashes.
	DefaultHarnessMetaFile = ".zqk-harness-meta.json"
)

// HarnessConfig configures a headless CLI harness executor for evaluation arms without API keys.
type HarnessConfig struct {
	Provider           string        `yaml:"provider,omitempty" json:"provider,omitempty"`
	CommandTemplate    string        `yaml:"command_template" json:"command_template"`
	WorkDir            string        `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Timeout            time.Duration `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	SkillTargetDir     string        `yaml:"skill_target_dir,omitempty" json:"skill_target_dir,omitempty"`
	SkillSourceDir     string        `yaml:"skill_source_dir,omitempty" json:"skill_source_dir,omitempty"`
	ExcludeSkillFiles  []string      `yaml:"exclude_skill_files,omitempty" json:"exclude_skill_files,omitempty"`
	TranscriptFilename string        `yaml:"transcript_filename,omitempty" json:"transcript_filename,omitempty"`
}

// HarnessRunMetadata records what skill text and staged files were provided to a harness arm run.
type HarnessRunMetadata struct {
	SchemaVersion int               `json:"schema_version"`
	ScenarioID    string            `json:"scenario_id"`
	Arm           string            `json:"arm"`
	Repeat        int               `json:"repeat"`
	SkillID       string            `json:"skill_id"`
	SkillStaged   bool              `json:"skill_staged"`
	SkillTextHash string            `json:"skill_text_hash,omitempty"`
	StagedFiles   map[string]string `json:"staged_files,omitempty"`
	RecordedAt    string            `json:"recorded_at"`
}

// HarnessArmResult captures execution metadata and transcript location for one scenario arm run.
type HarnessArmResult struct {
	ScenarioID      string  `yaml:"scenario_id" json:"scenario_id"`
	Arm             EvalArm `yaml:"arm" json:"arm"`
	Repeat          int     `yaml:"repeat" json:"repeat"`
	RunDir          string  `yaml:"run_dir" json:"run_dir"`
	TranscriptPath  string  `yaml:"transcript_path" json:"transcript_path"`
	SkillStaged     bool    `yaml:"skill_staged" json:"skill_staged"`
	StagedSkillPath string  `yaml:"staged_skill_path,omitempty" json:"staged_skill_path,omitempty"`
	ExitCode        int     `yaml:"exit_code" json:"exit_code"`
	DurationMs      int64   `yaml:"duration_ms" json:"duration_ms"`
}

// HarnessExecutionReport summarizes a harness-backed multi-arm evaluation run written to --runs-dir.
type HarnessExecutionReport struct {
	Provider string             `yaml:"provider" json:"provider"`
	SkillID  string             `yaml:"skill_id" json:"skill_id"`
	RunsDir  string             `yaml:"runs_dir" json:"runs_dir"`
	Arms     []EvalArm          `yaml:"arms" json:"arms"`
	Results  []HarnessArmResult `yaml:"results" json:"results"`
}

// HarnessExecutor runs evaluation arms via a wrappable headless CLI command template.
type HarnessExecutor struct {
	cfg    HarnessConfig
	tokens []string
}

// LoadHarnessConfig reads a HarnessConfig from a YAML or JSON file.
func LoadHarnessConfig(path string) (HarnessConfig, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return HarnessConfig{}, errfmt.Errorf("harness config path is required")
	}
	data, err := fileutil.ReadFile(trimmed)
	if err != nil {
		return HarnessConfig{}, errfmt.Errorf("failed to read harness config %s: %w", trimmed, err)
	}
	var cfg HarnessConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return HarnessConfig{}, errfmt.Errorf("failed to parse harness config %s: %w", trimmed, err)
	}
	return cfg, nil
}

func validateHarnessProvider(raw string) (string, error) {
	provider := strings.TrimSpace(raw)
	if provider == "" || strings.EqualFold(provider, ExecutorProviderHarness) {
		return ExecutorProviderHarness, nil
	}
	return "", errfmt.Errorf("unsupported harness provider %q (expected %q)", provider, ExecutorProviderHarness)
}

// Validate normalizes and validates HarnessConfig, failing closed on missing or unsafe fields.
func (c *HarnessConfig) Validate() error {
	provider, pErr := validateHarnessProvider(c.Provider)
	if pErr != nil {
		return pErr
	}
	c.Provider = provider

	if strings.TrimSpace(c.CommandTemplate) == "" {
		return errfmt.Errorf("harness command_template is required")
	}
	if c.Timeout < 0 {
		return errfmt.Errorf("harness timeout must be non-negative")
	}
	if c.Timeout == 0 {
		c.Timeout = DefaultHarnessTimeout
	}

	targetDir := strings.TrimSpace(c.SkillTargetDir)
	if targetDir != "" {
		cleanedTarget := filepath.ToSlash(filepath.Clean(targetDir))
		if filepath.IsAbs(targetDir) || cleanedTarget == "." || cleanedTarget == ".." || strings.HasPrefix(cleanedTarget, "../") {
			return errfmt.Errorf("harness skill_target_dir %q must be a safe relative path", c.SkillTargetDir)
		}
		c.SkillTargetDir = cleanedTarget
	} else {
		c.SkillTargetDir = ""
	}

	transcriptName := strings.TrimSpace(c.TranscriptFilename)
	if transcriptName == "" {
		transcriptName = DefaultHarnessTranscriptFile
	}
	if filepath.IsAbs(transcriptName) || strings.Contains(transcriptName, "/") || strings.Contains(transcriptName, "\\") || transcriptName == ".." {
		return errfmt.Errorf("harness transcript_filename %q must be a plain filename", c.TranscriptFilename)
	}
	c.TranscriptFilename = transcriptName
	return nil
}

// NewHarnessExecutor validates cfg and constructs a ready-to-run HarnessExecutor.
func NewHarnessExecutor(cfg HarnessConfig) (*HarnessExecutor, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	tokens, err := splitCommandTemplate(cfg.CommandTemplate)
	if err != nil {
		return nil, errfmt.Errorf("invalid harness command_template: %w", err)
	}
	if len(tokens) == 0 {
		return nil, errfmt.Errorf("harness command_template produced no executable tokens")
	}
	return &HarnessExecutor{
		cfg:    cfg,
		tokens: tokens,
	}, nil
}

// Config returns a copy of the normalized HarnessConfig.
func (e *HarnessExecutor) Config() HarnessConfig {
	return e.cfg
}

// ShouldStageSkill reports whether the skill should be staged into the arm's working directory.
// The baseline arm is always kept clean without skill staging.
func ShouldStageSkill(arm EvalArm) bool {
	trimmed := strings.TrimSpace(string(arm))
	if trimmed == "" || strings.EqualFold(trimmed, string(EvalArmBaseline)) {
		return false
	}
	return true
}

// ScenarioRunner adapts the HarnessExecutor into a ScenarioRunner for RunBaselineProbe and parity flows.
func (e *HarnessExecutor) ScenarioRunner(skillText string) ScenarioRunner {
	return func(ctx context.Context, req ScenarioRunRequest) error {
		_, err := e.ExecuteArm(ctx, req, skillText)
		return err
	}
}

// ExecuteArm stages the skill (for non-baseline arms), runs the headless command template in req.RunDir,
// writes the transcript output, and cleans up staged skill files so blind grading remains uncontaminated.
func (e *HarnessExecutor) ExecuteArm(ctx context.Context, req ScenarioRunRequest, skillText string) (HarnessArmResult, error) {
	workDir := strings.TrimSpace(req.RunDir)
	if workDir == "" {
		workDir = strings.TrimSpace(e.cfg.WorkDir)
	}
	if workDir == "" {
		return HarnessArmResult{}, errfmt.Errorf("arm workdir is required")
	}
	if err := fileutil.MkdirAll(workDir, paths.DirPerm755); err != nil {
		return HarnessArmResult{}, errfmt.Errorf("failed to ensure arm workdir %s: %w", workDir, err)
	}

	var stagedPath string
	var cleanupSkill func()
	var skillTextHash string
	var stagedFiles map[string]string
	if ShouldStageSkill(req.Arm) && strings.TrimSpace(skillText) != "" {
		var stageErr error
		stagedPath, cleanupSkill, stageErr = e.stageSkill(workDir, req.ObjectID, skillText)
		if stageErr != nil {
			return HarnessArmResult{}, stageErr
		}
		defer cleanupSkill()
		skillTextHash = HashSkillText(skillText)
		if hashes, hashErr := ComputeDirectoryHashes(filepath.Dir(stagedPath), nil); hashErr == nil {
			stagedFiles = hashes
		}
	}

	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(req.Scenario.Task)
	}

	argv, usesPromptPlaceholder := expandCommandTokens(e.tokens, map[string]string{
		"{prompt}":      prompt,
		"{task}":        strings.TrimSpace(req.Scenario.Task),
		"{scenario_id}": req.Scenario.ID,
		"{arm}":         string(req.Arm),
		"{skill_id}":    req.ObjectID,
		"{workdir}":     workDir,
		"{skill_path}":  stagedPath,
	})

	start := time.Now()
	stdout, exitCode, runErr := e.runHeadless(ctx, workDir, argv, prompt, !usesPromptPlaceholder, req, stagedPath != "")
	durMs := time.Since(start).Milliseconds()
	if runErr != nil {
		return HarnessArmResult{
			ScenarioID:      req.Scenario.ID,
			Arm:             req.Arm,
			Repeat:          req.RepeatIdx,
			RunDir:          workDir,
			SkillStaged:     stagedPath != "",
			StagedSkillPath: stagedPath,
			ExitCode:        exitCode,
			DurationMs:      durMs,
		}, runErr
	}

	transcriptPath := filepath.Join(workDir, e.cfg.TranscriptFilename)
	if writeErr := fileutil.WriteFile(transcriptPath, stdout, paths.FilePerm644); writeErr != nil {
		return HarnessArmResult{}, errfmt.Errorf("failed to write transcript %s: %w", transcriptPath, writeErr)
	}

	meta := HarnessRunMetadata{
		SchemaVersion: 1,
		ScenarioID:    req.Scenario.ID,
		Arm:           string(req.Arm),
		Repeat:        req.RepeatIdx,
		SkillID:       req.ObjectID,
		SkillStaged:   stagedPath != "",
		SkillTextHash: skillTextHash,
		StagedFiles:   stagedFiles,
		RecordedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if metaBytes, mErr := json.MarshalIndent(meta, "", "  "); mErr == nil {
		metaPath := filepath.Join(workDir, DefaultHarnessMetaFile)
		if writeErr := fileutil.WriteFile(metaPath, metaBytes, paths.FilePerm644); writeErr != nil {
			return HarnessArmResult{}, errfmt.Errorf("failed to write harness metadata %s: %w", metaPath, writeErr)
		}
	}

	return HarnessArmResult{
		ScenarioID:      req.Scenario.ID,
		Arm:             req.Arm,
		Repeat:          req.RepeatIdx,
		RunDir:          workDir,
		TranscriptPath:  transcriptPath,
		SkillStaged:     stagedPath != "",
		StagedSkillPath: stagedPath,
		ExitCode:        exitCode,
		DurationMs:      durMs,
	}, nil
}

// ExecuteToRunsDir runs baseline and skill_text (with-skill) arms across all scenarios in set
// and atomically writes transcripts and run artifacts into runsDir using the 1-based run-N layout
// consumed by `zqk eval reduce --runs-dir`. Fails closed without leaving partial or corrupt arm state.
func (e *HarnessExecutor) ExecuteToRunsDir(
	ctx context.Context,
	skillID, skillText string,
	set *EvalScenarioSet,
	runsDir string,
	repeats int,
) (*HarnessExecutionReport, error) {
	return e.ExecuteToRunsDirWithCandidate(ctx, skillID, skillText, "", set, runsDir, repeats)
}

// ExecuteToRunsDirWithCandidate runs baseline, skill_text, and (when candidateText is non-empty)
// candidate_reduced arms across all scenarios in set, writing 1-based run-1..run-N folders under runsDir.
func (e *HarnessExecutor) ExecuteToRunsDirWithCandidate(
	ctx context.Context,
	skillID, skillText, candidateText string,
	set *EvalScenarioSet,
	runsDir string,
	repeats int,
) (*HarnessExecutionReport, error) {
	if set == nil || len(set.Scenarios) == 0 {
		return nil, errfmt.Errorf("scenario set with at least one scenario is required")
	}
	trimmedRunsDir := strings.TrimSpace(runsDir)
	if trimmedRunsDir == "" {
		return nil, errfmt.Errorf("runsDir is required")
	}
	if strings.TrimSpace(skillID) == "" {
		skillID = "skill"
	}
	if repeats <= 0 {
		repeats = 1
	}

	arms := []EvalArm{EvalArmBaseline, EvalArmSkillText}
	if strings.TrimSpace(candidateText) != "" {
		arms = append(arms, EvalArmCandidateReduced)
	}
	report := &HarnessExecutionReport{
		Provider: e.cfg.Provider,
		SkillID:  skillID,
		RunsDir:  trimmedRunsDir,
		Arms:     arms,
	}

	for _, sc := range set.Scenarios {
		fixturesDir := resolveScenarioFixturesDir(set, sc)
		if strings.TrimSpace(fixturesDir) == "" {
			fixturesDir = strings.TrimSpace(e.cfg.WorkDir)
		}
		for _, arm := range arms {
			armSkillText := skillText
			bundleArm := arm
			if arm == EvalArmCandidateReduced {
				armSkillText = candidateText
				bundleArm = EvalArmSkillText
			}
			bundle, bErr := BuildArmBundle(bundleArm, sc, armSkillText, "")
			if bErr != nil {
				return nil, bErr
			}
			prompt := bundle.Prompt
			if arm == EvalArmSkillText || arm == EvalArmCandidateReduced {
				// For harness-backed runs, the skill is staged on disk in the arm workdir;
				// pass the scenario task prompt so the CLI reads the staged skill naturally.
				prompt = fmt.Sprintf("## Task\n%s\n", strings.TrimSpace(sc.Task))
			}

			for rep := 1; rep <= repeats; rep++ {
				destDir := filepath.Join(trimmedRunsDir, skillID, string(arm), sc.ID, fmt.Sprintf("run-%d", rep))

				res, err := e.executeIsolatedArmToDest(ctx, sc, arm, rep, skillID, armSkillText, prompt, fixturesDir, destDir)
				if err != nil {
					return nil, err
				}
				report.Results = append(report.Results, res)
			}
		}
	}

	return report, nil
}

func (e *HarnessExecutor) executeIsolatedArmToDest(
	ctx context.Context,
	sc EvalScenario,
	arm EvalArm,
	rep int,
	skillID, skillText, prompt, fixturesDir, destDir string,
) (HarnessArmResult, error) {
	tmpDir, err := fileutil.MkdirTemp("", "zqk-harness-run-*")
	if err != nil {
		return HarnessArmResult{}, errfmt.Errorf("failed to create temp arm dir: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			if rmErr := fileutil.RemoveAll(tmpDir); rmErr != nil {
				logging.LogSwallowedError(rmErr)
			}
		}
	}()

	if _, prepErr := PrepareRunFolder(fixturesDir, tmpDir, sc.ProtectedFiles); prepErr != nil {
		return HarnessArmResult{}, prepErr
	}

	res, runErr := e.ExecuteArm(ctx, ScenarioRunRequest{
		Scenario:   sc,
		Arm:        arm,
		Prompt:     prompt,
		RunDir:     tmpDir,
		ObjectID:   skillID,
		ObjectKind: "agent_skill",
		RepeatIdx:  rep,
	}, skillText)
	if runErr != nil {
		return HarnessArmResult{}, runErr
	}

	if err := commitDirAtomic(tmpDir, destDir); err != nil {
		return HarnessArmResult{}, err
	}
	committed = true
	res.RunDir = destDir
	res.TranscriptPath = filepath.Join(destDir, e.cfg.TranscriptFilename)
	return res, nil
}

func (e *HarnessExecutor) stageSkill(workDir, skillID, skillText string) (string, func(), error) {
	if strings.TrimSpace(e.cfg.SkillTargetDir) == "" {
		return "", nil, errfmt.Errorf("harness skill_target_dir is required when staging a skill (configure skill_target_dir in --config or pass --skill-target-dir)")
	}
	safeID := sanitizeArtifactID(skillID)
	if safeID == "" {
		safeID = "skill"
	}
	skillDir := filepath.Join(workDir, filepath.FromSlash(e.cfg.SkillTargetDir), safeID)
	if err := fileutil.MkdirAll(skillDir, paths.DirPerm755); err != nil {
		return "", nil, errfmt.Errorf("failed to create skill staging dir %s: %w", skillDir, err)
	}
	if srcDir := strings.TrimSpace(e.cfg.SkillSourceDir); srcDir != "" {
		excludeRel := buildExcludedSkillRelSet(srcDir, e.cfg.ExcludeSkillFiles)
		if copyErr := copySkillSourceDir(srcDir, skillDir, excludeRel); copyErr != nil {
			if rmErr := fileutil.RemoveAll(skillDir); rmErr != nil && !os.IsNotExist(rmErr) {
				logging.LogSwallowedError(rmErr)
			}
			return "", nil, fmt.Errorf("failed to stage skill directory %s: %w", srcDir, copyErr)
		}
	}
	stagedFile := filepath.Join(skillDir, "SKILL.md")
	if err := fileutil.WriteFile(stagedFile, []byte(skillText), paths.FilePerm644); err != nil {
		if rmErr := fileutil.RemoveAll(skillDir); rmErr != nil && !os.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
		return "", nil, errfmt.Errorf("failed to stage skill file %s: %w", stagedFile, err)
	}
	cleanup := func() {
		if rmErr := fileutil.RemoveAll(skillDir); rmErr != nil && !os.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
		pruneEmptyParentDirs(filepath.Dir(skillDir), workDir)
	}
	return stagedFile, cleanup, nil
}

func pruneEmptyParentDirs(dir, stopAt string) {
	cleanStop := filepath.Clean(stopAt)
	cur := filepath.Clean(dir)
	for cur != "" && cur != "." && cur != string(filepath.Separator) && cur != cleanStop {
		entries, err := fileutil.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			break
		}
		if rmErr := fileutil.Remove(cur); rmErr != nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
}

func (e *HarnessExecutor) runHeadless(
	ctx context.Context,
	workDir string,
	argv []string,
	prompt string,
	pipePromptStdin bool,
	req ScenarioRunRequest,
	skillStaged bool,
) ([]byte, int, error) {
	execCtx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()

	cmd := exec.CommandContext(execCtx, argv[0], argv[1:]...) //nolint:gosec // G204: intentionally executes configured headless harness CLI command template validated in NewHarnessExecutor without a shell
	configureHarnessProcessGroup(cmd)
	cmd.Dir = workDir
	cmd.Env = buildHarnessEnv(workDir, req, skillStaged)
	if pipePromptStdin {
		cmd.Stdin = strings.NewReader(prompt)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), 0, nil
	}

	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return nil, -1, errfmt.Errorf("harness command timed out after %s for %s/%s", e.cfg.Timeout, req.Scenario.ID, req.Arm)
	}

	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	errMsg := strings.TrimSpace(stderr.String())
	if errMsg != "" {
		return nil, exitCode, errfmt.Errorf("harness command failed (exit=%d) for %s/%s: %s", exitCode, req.Scenario.ID, req.Arm, errMsg)
	}
	return nil, exitCode, errfmt.Errorf("harness command failed (exit=%d) for %s/%s: %w", exitCode, req.Scenario.ID, req.Arm, err)
}

func buildHarnessEnv(workDir string, req ScenarioRunRequest, skillStaged bool) []string {
	stagedVal := "false"
	if skillStaged {
		stagedVal = "true"
	}
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"ZQK_EVAL_ARM="+string(req.Arm),
		"ZQK_EVAL_SCENARIO_ID="+req.Scenario.ID,
		"ZQK_EVAL_SKILL_ID="+req.ObjectID,
		"ZQK_EVAL_WORKDIR="+workDir,
		"ZQK_EVAL_SKILL_STAGED="+stagedVal,
	)
	return env
}

func commitDirAtomic(srcDir, destDir string) error {
	if err := fileutil.MkdirAll(filepath.Dir(destDir), paths.DirPerm755); err != nil {
		return errfmt.Errorf("failed to create parent dir for %s: %w", destDir, err)
	}
	if err := fileutil.RemoveAll(destDir); err != nil {
		return errfmt.Errorf("failed to clear existing destination %s: %w", destDir, err)
	}
	if err := fileutil.Rename(srcDir, destDir); err == nil {
		return nil
	}
	// Cross-device fallback: copy contents into destDir, then remove srcDir.
	if _, err := PrepareRunFolder(srcDir, destDir, nil); err != nil {
		if rmErr := fileutil.RemoveAll(destDir); rmErr != nil {
			logging.LogSwallowedError(rmErr)
		}
		return errfmt.Errorf("failed to commit arm dir %s: %w", destDir, err)
	}
	if rmErr := fileutil.RemoveAll(srcDir); rmErr != nil {
		logging.LogSwallowedError(rmErr)
	}
	return nil
}

func expandCommandTokens(tokens []string, vars map[string]string) ([]string, bool) {
	out := make([]string, len(tokens))
	usesPrompt := false
	for i, tok := range tokens {
		if strings.Contains(tok, "{prompt}") {
			usesPrompt = true
		}
		replaced := tok
		for k, v := range vars {
			replaced = strings.ReplaceAll(replaced, k, v)
		}
		out[i] = replaced
	}
	return out, usesPrompt
}

func splitCommandTemplate(tmpl string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote byte

	for i := 0; i < len(tmpl); i++ {
		ch := tmpl[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(tmpl) {
				i++
				cur.WriteByte(tmpl[i])
				continue
			}
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}

		switch ch {
		case '\'', '"':
			quote = ch
			inToken = true
		case '\\':
			if i+1 < len(tmpl) {
				i++
				cur.WriteByte(tmpl[i])
				inToken = true
			} else {
				return nil, errfmt.Errorf("dangling escape in command template")
			}
		case ' ', '\t', '\n', '\r':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}

	if quote != 0 {
		return nil, errfmt.Errorf("unterminated quote in command template")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// ResolveRelPathInsideDir reports whether targetPath resolves to a path strictly inside baseDir
// (not equal to baseDir itself) and returns the slash-normalized relative path within baseDir.
func ResolveRelPathInsideDir(baseDir, targetPath string) (string, bool) {
	trimmedBase := strings.TrimSpace(baseDir)
	trimmedTarget := strings.TrimSpace(targetPath)
	if trimmedBase == "" || trimmedTarget == "" {
		return "", false
	}
	absBase, err := filepath.Abs(trimmedBase)
	if err != nil {
		return "", false
	}
	absTarget, err := filepath.Abs(trimmedTarget)
	if err != nil {
		return "", false
	}
	if realBase, rErr := filepath.EvalSymlinks(absBase); rErr == nil {
		absBase = realBase
	}
	if realTarget, rErr := filepath.EvalSymlinks(absTarget); rErr == nil {
		absTarget = realTarget
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return "", false
	}
	slashRel := filepath.ToSlash(filepath.Clean(rel))
	if slashRel == "." || slashRel == ".." || strings.HasPrefix(slashRel, "../") {
		return "", false
	}
	return slashRel, true
}

// HasYAMLFrontMatter reports whether content begins with a YAML front matter block delimited by "---".
func HasYAMLFrontMatter(content string) bool {
	trimmed := strings.TrimPrefix(content, "\xef\xbb\xbf")
	trimmed = strings.ReplaceAll(trimmed, "\r\n", "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return false
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			return true
		}
	}
	return false
}

func buildExcludedSkillRelSet(srcDir string, excludePaths []string) map[string]bool {
	if len(excludePaths) == 0 {
		return nil
	}
	out := make(map[string]bool, len(excludePaths))
	for _, p := range excludePaths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if rel, ok := ResolveRelPathInsideDir(srcDir, trimmed); ok {
			out[rel] = true
			continue
		}
		if !filepath.IsAbs(trimmed) {
			norm := filepath.ToSlash(filepath.Clean(trimmed))
			if norm != "." && norm != ".." && !strings.HasPrefix(norm, "../") {
				out[norm] = true
			}
		}
	}
	return out
}

func copySkillSourceDir(srcDir, destDir string, excludeRel map[string]bool) error {
	files, err := listRelativeFiles(srcDir)
	if err != nil {
		return errfmt.Errorf("failed to read skill dir %s: %w", srcDir, err)
	}
	for _, rel := range files {
		norm := filepath.ToSlash(filepath.Clean(rel))
		if excludeRel[norm] {
			continue
		}
		srcPath := filepath.Join(srcDir, filepath.FromSlash(rel))
		dstPath := filepath.Join(destDir, filepath.FromSlash(rel))
		if mkErr := fileutil.MkdirAll(filepath.Dir(dstPath), paths.DirPerm755); mkErr != nil {
			return errfmt.Errorf("failed to create parent dir for %s: %w", rel, mkErr)
		}
		data, readErr := fileutil.ReadFile(srcPath)
		if readErr != nil {
			return errfmt.Errorf("failed to read skill file %s: %w", rel, readErr)
		}
		if writeErr := fileutil.WriteFile(dstPath, data, paths.FilePerm644); writeErr != nil {
			return errfmt.Errorf("failed to write skill file %s: %w", rel, writeErr)
		}
	}
	return nil
}
