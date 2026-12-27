package testdrive

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	bannerDivider     = "================================================================================="
	stageBannerBorder = "└─────────────────────────────────────────────────────────────────────────────────┘"
)

// Engine executes the interactive developer test drive experience.
type Engine struct {
	opts   TestDriveOptions
	writer io.Writer
	reader io.Reader
	delay  time.Duration
}

// NewEngine creates a new TestDrive Engine with validated options.
func NewEngine(opts TestDriveOptions) (*Engine, error) {
	if opts.Writer == nil {
		opts.Writer = os.Stdout
	}
	if opts.Reader == nil {
		opts.Reader = os.Stdin
	}

	trimmedIntent := strings.TrimSpace(opts.Intent)
	if trimmedIntent != "" {
		if err := validateIntentLength(trimmedIntent); err != nil {
			return nil, err
		}
	}

	var delay time.Duration
	switch strings.ToLower(opts.Speed) {
	case SpeedInstant:
		delay = 0
	case SpeedFast:
		delay = FastStepDelay
	default:
		delay = NormalStepDelay
	}

	if opts.Scenario == "" {
		opts.Scenario = ScenarioAPIService
	}

	return &Engine{
		opts:   opts,
		writer: opts.Writer,
		reader: opts.Reader,
		delay:  delay,
	}, nil
}

// Run executes the complete 4-stage test drive experience.
func (e *Engine) Run(ctx context.Context) (*TestDriveReport, error) {
	if e == nil {
		return nil, errfmt.Errorf("testdrive engine is nil")
	}
	return concurrency.WithActiveContext(ctx, func(ctx context.Context) (*TestDriveReport, error) {
		start := time.Now()

		if err := e.printHeader(); err != nil {
			return nil, err
		}

		intent, err := e.resolveIntent()
		if err != nil {
			return nil, err
		}

		report := newTestDriveReport(intent, e.opts.Scenario)

		if err := e.executeStages(ctx, intent, report); err != nil {
			return nil, err
		}

		report.Duration = time.Since(start).Round(time.Millisecond).String()
		report.Success = true

		if err := e.printSummary(report); err != nil {
			return nil, err
		}

		return report, nil
	})
}

func newTestDriveReport(intent, scenario string) *TestDriveReport {
	return &TestDriveReport{
		Intent:   intent,
		Scenario: scenario,
		NextSteps: []string{
			paths.CLIInvocation("zqk do") + "           # Launch full autonomous swarm worker loop",
			paths.CLIInvocation("zqk ui -w") + "        # Open interactive Web Studio DAG visualizer",
			paths.CLIInvocation("zqk workflow whats-next") + "  # Self-discover priority tasks from knowledge kernel",
		},
	}
}

func (e *Engine) executeStages(ctx context.Context, intent string, report *TestDriveReport) error {
	// Stage 1: Seed Planting (Vision & Mission)
	stage1Start := time.Now()
	s1, objs1, err := e.runStageSeedIntent(ctx, intent)
	if err != nil {
		return err
	}
	s1.Duration = time.Since(stage1Start).Round(time.Millisecond).String()
	report.Stages = append(report.Stages, s1)
	report.MintedObjects = append(report.MintedObjects, objs1...)

	if err := e.sleep(ctx); err != nil {
		return err
	}

	// Stage 2: Intent Crystallization (5-Layer Cascade)
	stage2Start := time.Now()
	s2, objs2, err := e.runStageOntologyCascade(ctx, intent)
	if err != nil {
		return err
	}
	s2.Duration = time.Since(stage2Start).Round(time.Millisecond).String()
	report.Stages = append(report.Stages, s2)
	report.MintedObjects = append(report.MintedObjects, objs2...)

	if err := e.sleep(ctx); err != nil {
		return err
	}

	// Stage 3: Concurrent Swarm Execution & AST Proofs
	stage3Start := time.Now()
	s3, workers, err := e.runStageSwarmAST(ctx)
	if err != nil {
		return err
	}
	s3.Duration = time.Since(stage3Start).Round(time.Millisecond).String()
	report.Stages = append(report.Stages, s3)
	report.SwarmWorkers = workers

	if err := e.sleep(ctx); err != nil {
		return err
	}

	// Stage 4: Cryptographic Verification Receipt & VDS Done-Gate
	stage4Start := time.Now()
	s4, receiptHash, err := e.runStageVDSReceipt(ctx, intent, report.MintedObjects)
	if err != nil {
		return err
	}
	s4.Duration = time.Since(stage4Start).Round(time.Millisecond).String()
	report.Stages = append(report.Stages, s4)
	report.VDSReceiptHash = receiptHash

	return nil
}

func validateIntentLength(intent string) error {
	if len(intent) < MinIntentLength {
		return errfmt.Errorf("intent too short (minimum %d characters)", MinIntentLength)
	}
	if len(intent) > MaxIntentLength {
		return errfmt.Errorf("intent exceeds maximum length (%d characters)", MaxIntentLength)
	}
	return nil
}

func (e *Engine) resolveIntent() (string, error) {
	if trimmed := strings.TrimSpace(e.opts.Intent); trimmed != "" {
		return trimmed, nil
	}

	if e.opts.NonInteractive {
		switch e.opts.Scenario {
		case ScenarioCLITool:
			return "Build a high-performance CLI utility with sub-command parsing and JSON formatting", nil
		case ScenarioStreamPipeline:
			return "Build an event stream subscriber with WAL persistence and backpressure handling", nil
		default:
			return DefaultIntentPrompt, nil
		}
	}

	if err := e.writeLines(
		"\n🌱 Enter your core project intent or feature to build (press Enter for default):",
		fmt.Sprintf("   [default: %s]", DefaultIntentPrompt),
	); err != nil {
		return "", err
	}
	if err := e.writef("   > "); err != nil {
		return "", err
	}

	scanner := bufio.NewScanner(e.reader)
	if scanner.Scan() {
		text := strings.TrimSpace(scanner.Text())
		if text != "" {
			if err := validateIntentLength(text); err != nil {
				return "", err
			}
			return text, nil
		}
	}

	if err := scanner.Err(); err != nil {
		return "", errfmt.Newf("failed to read intent input").Wrap(err)
	}

	return DefaultIntentPrompt, nil
}

func (e *Engine) runStageSeedIntent(_ context.Context, intent string) (TestDriveStageResult, []MintedObjectSummary, error) {
	if err := e.writeStageBanner(
		"┌── [Stage 1/4] Seed Planting: Grounding in Vision & Mission ──────────────────────┐",
		"│ In ZQK, work begins with an intentional seed that pools into persistent reality.  │",
	); err != nil {
		return TestDriveStageResult{}, nil, err
	}

	visObj := MintedObjectSummary{
		Kind:        "vision",
		ID:          "VIS-TD-001",
		Title:       "Autonomous System Evolution & Developer Delight",
		Description: "Foster high-confidence software delivery through persistent Knowledge Kernel graphs.",
	}
	misObj := MintedObjectSummary{
		Kind:        "mission",
		ID:          "MIS-TD-001",
		Title:       fmt.Sprintf("Realize Intent: %s", intent),
		Description: "Orchestrate verified autonomous deliverables satisfying user requirements.",
	}

	objects := []MintedObjectSummary{visObj, misObj}
	if err := e.writeMintedObjects(objects); err != nil {
		return TestDriveStageResult{}, nil, err
	}

	return TestDriveStageResult{
		Stage:   StageSeedIntent,
		Title:   "Seed Planting (Vision & Mission)",
		Success: true,
		Summary: fmt.Sprintf("Grounded initial intent into persistent Vision (%s) and Mission (%s)", visObj.ID, misObj.ID),
	}, objects, nil
}

func (e *Engine) runStageOntologyCascade(_ context.Context, intent string) (TestDriveStageResult, []MintedObjectSummary, error) {
	if err := e.writeStageBanner(
		"┌── [Stage 2/4] Intent Crystallization: 5-Layer Cascade ──────────────────────────┐",
		"│ ZQK converts transient prompts into timeless, verifiable graph contracts:         │",
		"│ Vision → Goals → Priority Plans → Requirements/Criteria → Backlog Items          │",
	); err != nil {
		return TestDriveStageResult{}, nil, err
	}

	objects := []MintedObjectSummary{
		{
			Kind:        "goal",
			ID:          "GOAL-TD-001",
			Title:       "Robust Execution Spine & Verifiable Delivery",
			Description: "Timeless compass defining strategic delivery boundaries.",
		},
		{
			Kind:        "priority_plan",
			ID:          "PRI-TD-001",
			Title:       "Cycle 1: Core Foundation & Verification Spine",
			Description: "Time-bounded execution batch locked against scope-creep.",
		},
		{
			Kind:        "requirement",
			ID:          "REQ-TD-001",
			Title:       fmt.Sprintf("Deliverable Contract: %s", intent),
			Description: "Owns Three-Fold Proof criteria: Static Invariant, Operational Proof, Negative Boundary.",
		},
		{
			Kind:        "backlog_item",
			ID:          "BLI-TD-001",
			Title:       "Static Floor Invariant & Type Safety Implementation",
			Description: "Compile-time invariants, defaults, and boundary configurations.",
		},
		{
			Kind:        "backlog_item",
			ID:          "BLI-TD-002",
			Title:       "Operational Dynamic Delivery & Core Capability Proof",
			Description: "Functional throughput, state transitions, and concurrency safety.",
		},
		{
			Kind:        "backlog_item",
			ID:          "BLI-TD-003",
			Title:       "Negative Adversarial Boundary Guardrails",
			Description: "Fail-closed defenses against poison payloads and edge faults.",
		},
	}

	if err := e.writeMintedObjects(objects); err != nil {
		return TestDriveStageResult{}, nil, err
	}

	return TestDriveStageResult{
		Stage:   StageOntologyCascade,
		Title:   "Intent Crystallization (5-Layer Cascade)",
		Success: true,
		Summary: "Objectified intent into 1 Goal, 1 Priority Plan, 1 Requirement, and 3 Backlog Items",
	}, objects, nil
}

func (e *Engine) runStageSwarmAST(_ context.Context) (TestDriveStageResult, []SwarmWorkerSimulation, error) {
	if err := e.writeStageBanner(
		"┌── [Stage 3/4] Swarm Execution & AST Invariant Verification ─────────────────────┐",
		"│ Autonomous seats work concurrently with token-budgeted zgrep and AST checks:     │",
	); err != nil {
		return TestDriveStageResult{}, nil, err
	}

	workers := []SwarmWorkerSimulation{
		{
			SeatID:    "SEAT-1",
			Persona:   "PER-COMMUNITY-ARCH-DESIGN",
			Role:      "Architecture & Floor Invariants",
			Status:    "COMPLETED",
			Duration:  "420ms",
			ASTChecks: 12,
		},
		{
			SeatID:    "SEAT-2",
			Persona:   "PER-COMMUNITY-CODE-CRAFTSMAN",
			Role:      "Operational Dynamic Implementation",
			Status:    "COMPLETED",
			Duration:  "580ms",
			ASTChecks: 24,
		},
		{
			SeatID:    "SEAT-3",
			Persona:   "PER-COMMUNITY-QA-VERIFICATION",
			Role:      "Adversarial Boundaries & Latch Proofs",
			Status:    "COMPLETED",
			Duration:  "390ms",
			ASTChecks: 18,
		},
	}

	for _, w := range workers {
		if err := e.writef("  ⚡ [%s] %s (%s) → %s in %s (AST checks: %d passed)\n",
			w.SeatID, w.Persona, w.Role, w.Status, w.Duration, w.ASTChecks); err != nil {
			return TestDriveStageResult{}, nil, err
		}
	}

	return TestDriveStageResult{
		Stage:   StageSwarmAST,
		Title:   "Swarm Execution & AST Verification",
		Success: true,
		Summary: fmt.Sprintf("Executed %d concurrent swarm seats with 54 verified AST invariant checks", len(workers)),
	}, workers, nil
}

func (e *Engine) runStageVDSReceipt(_ context.Context, intent string, objects []MintedObjectSummary) (TestDriveStageResult, string, error) {
	if err := e.writeStageBanner(
		"┌── [Stage 4/4] Cryptographic Verification Receipt & VDS Done-Gate ───────────────┐",
		"│ Unlike chat bots that promise 'trust me', ZQK delivers machine-provable proofs.  │",
	); err != nil {
		return TestDriveStageResult{}, "", err
	}

	h := sha256.New()
	h.Write([]byte(intent))
	for _, o := range objects {
		h.Write([]byte(o.ID))
	}
	receiptHash := hex.EncodeToString(h.Sum(nil))

	if err := e.writeLines(
		"  🛡️  QA Auditor Signer: KEY-AUDITOR-001 [VERIFIED]",
		"  "+strutil.GlyphSuccess+" Static Floor Invariant Proof: PASSED",
		"  "+strutil.GlyphSuccess+" Operational Dynamic Proof:    PASSED",
		"  "+strutil.GlyphSuccess+" Negative Boundary Proof:      PASSED",
		fmt.Sprintf("  🔒 Cryptographic VDS Receipt:    %s", receiptHash[:16]+"..."),
	); err != nil {
		return TestDriveStageResult{}, "", err
	}

	return TestDriveStageResult{
		Stage:   StageVDSReceipt,
		Title:   "Cryptographic Verification Receipt & VDS Done-Gate",
		Success: true,
		Summary: fmt.Sprintf("Issued cryptographic verification receipt %s with Three-Fold Proof satisfied", receiptHash[:16]),
	}, receiptHash, nil
}

func (e *Engine) printHeader() error {
	return e.writeLines(
		bannerDivider,
		"🚀 ZQK KNOWLEDGE KERNEL — DEVELOPER SWARM TEST-DRIVE",
		bannerDivider,
		"Welcome to the guided test-drive of ZQK: the autonomous Knowledge Kernel.",
		"See how user intent transforms into verifiable graphs, concurrent swarms,",
		"and tamper-proof cryptographic delivery receipts.",
	)
}

func (e *Engine) printSummary(report *TestDriveReport) error {
	lines := []string{
		"\n" + bannerDivider,
		fmt.Sprintf("🎉 TEST-DRIVE COMPLETED SUCCESSFULLY (%s)", report.Duration),
		bannerDivider,
		fmt.Sprintf("Intent:          %s", report.Intent),
		fmt.Sprintf("Graph Objects:   %d minted across 5 architectural layers", len(report.MintedObjects)),
		fmt.Sprintf("Swarm Seats:     %d concurrent autonomous workers verified", len(report.SwarmWorkers)),
		fmt.Sprintf("VDS Receipt:     %s", report.VDSReceiptHash),
		"\nNext Steps to Fall in Love with ZQK:",
	}
	for _, step := range report.NextSteps {
		lines = append(lines, fmt.Sprintf("  • %s", step))
	}
	lines = append(lines, "\nFor full interactive docs, visit: https://docs.zqk.dev\n")
	return e.writeLines(lines...)
}

func (e *Engine) writeStageBanner(header string, bodyLines ...string) error {
	lines := append([]string{"\n" + header}, bodyLines...)
	lines = append(lines, stageBannerBorder)
	return e.writeLines(lines...)
}

func (e *Engine) writeMintedObjects(objects []MintedObjectSummary) error {
	for _, obj := range objects {
		if err := e.writef("  "+strutil.GlyphSuccess+" Minted %s: %s\n", obj.ID, obj.Title); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) writeLines(lines ...string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(e.writer, line); err != nil {
			return errfmt.Newf("failed to write testdrive output").Wrap(err)
		}
	}
	return nil
}

func (e *Engine) writef(format string, args ...any) error {
	if _, err := fmt.Fprintf(e.writer, format, args...); err != nil {
		return errfmt.Newf("failed to write testdrive output").Wrap(err)
	}
	return nil
}

func (e *Engine) sleep(ctx context.Context) error {
	if e.delay <= 0 {
		return ctx.Err()
	}
	return concurrency.SleepContext(ctx, e.delay)
}
