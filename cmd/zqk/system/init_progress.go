package system

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// initProgress provides in-process interactive stage updates and periodic heartbeats
// during project initialization so users know long-running steps are actively progressing.
// It integrates directly with pkgctx.GetValidationProgress to report into the existing
// async progress coordinator without spawning any external processes.
type initProgress struct {
	ctx          context.Context
	out          io.Writer
	interactive  bool
	noStarter    bool
	mode         InitMode
	currentStage string
	stageStart   time.Time
	mu           sync.Mutex
}

func (p *initProgress) SetNoStarter(noStarter bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noStarter = noStarter
}

func newInitProgress(ctx context.Context, out io.Writer, interactive bool) *initProgress {
	if ctx == nil {
		ctx = context.Background()
	}
	return &initProgress{
		ctx:         ctx,
		out:         out,
		interactive: interactive,
	}
}

func (p *initProgress) withInteractiveLock(fn func()) {
	if p == nil || !p.interactive {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	fn()
}

func (p *initProgress) reportValidationProgress(stage, message string) {
	if p != nil && p.ctx != nil {
		if fn := pkgctx.GetValidationProgress(p.ctx); fn != nil {
			fn(stage, message)
		}
	}
}

func (p *initProgress) printInteractive(format string, a ...any) {
	p.withInteractiveLock(func() {
		fmt.Fprintf(p.out, format, a...)
	})
}

func (p *initProgress) Header(projectName string, mode InitMode) {
	p.withInteractiveLock(func() {
		p.mode = mode
		fmt.Fprintf(p.out, "🚀 Initializing %s Kernel — Project: %s (Mode: %s)\n\n", brand.ProductName(), projectName, mode)
	})
}

func (p *initProgress) Step(step, total int, stageName string) {
	p.reportValidationProgress(stageName, fmt.Sprintf("[%d/%d] %s", step, total, stageName))
	p.withInteractiveLock(func() {
		p.currentStage = stageName
		p.stageStart = time.Now()
		fmt.Fprintf(p.out, "  [%d/%d] %s\n", step, total, stageName)
	})
}

func (p *initProgress) SubStep(message string) {
	stage := ""
	if p != nil {
		stage = p.currentStage
	}
	p.reportValidationProgress(stage, message)
	p.printInteractive("      ↳ %s\n", message)
}

func (p *initProgress) Done() {
}

func (p *initProgress) Summary(projectRoot string) {
	p.SummaryWithIssues(projectRoot, nil)
}

func (p *initProgress) SummaryWithIssues(projectRoot string, configFailures []string) {
	p.withInteractiveLock(func() {
		if len(configFailures) > 0 {
			fmt.Fprintf(p.out, "\n"+strutil.GlyphWarning+"  %s Knowledge Kernel initialized with incomplete host configuration in %s\n\n", brand.ProductName(), projectRoot)
			fmt.Fprintln(p.out, "Kernel state: ready. Host integration: incomplete.")
			fmt.Fprintln(p.out, "NOT configured (action required):")
			for _, failure := range configFailures {
				fmt.Fprintf(p.out, "  • %s\n", failure)
			}
			joined := strings.Join(configFailures, "\n")
			if agentonboard.LooksLikeSandboxOrEPERM(joined) {
				fmt.Fprintln(p.out, "  Host environment blocked writes (sandbox/EPERM), not a simple directory mode problem.")
				fmt.Fprintln(p.out, "  Once those paths are writable in this host, complete integration with:")
			} else {
				fmt.Fprintln(p.out, "  Fix the blocked paths above, then complete integration with:")
			}
			fmt.Fprintf(p.out, "    $ %s\n", paths.CLIUsage("system", "agent-onboard"))
			fmt.Fprintf(p.out, "    $ %s\n\n", paths.CLIUsage("mcp", "doctor"))
		} else {
			fmt.Fprintf(p.out, "\n"+strutil.GlyphSuccessEmoji+" %s Knowledge Kernel initialized successfully in %s\n\n", brand.ProductName(), projectRoot)
		}
		fmt.Fprintln(p.out, "────────────────────────────────────────────────────────────────────────────────")
		fmt.Fprintln(p.out, "Kernel State & Lineage Evidence:")
		fmt.Fprintf(p.out, "  • Project Root     : %s\n", projectRoot)
		fmt.Fprintln(p.out, "  • Configuration    : config/zqk.yaml (.zqk/process/ CAS membrane active)")
		fmt.Fprintln(p.out, "  • Schemas & Specs  : 32 core object specifications registered")
		fmt.Fprintln(p.out, "  • Living Glossary  : VDS (Verifiable Decomposition Spine) & CAP loop active")
		if p.noStarter {
			fmt.Fprintln(p.out, "  • Onboarding Spine : Skipped (--no-starter: clean kernel, 0 starter objects)")
		} else {
			fmt.Fprintln(p.out, "  • Onboarding Spine : 5-layer cascade seeded (PRI-STARTER-COMMUNITY-001)")
		}
		if fileutil.Exists(filepath.Join(projectRoot, ".git")) {
			fmt.Fprintln(p.out, "  • Verification     : Fail-closed Git hooks installed & active")
		} else {
			fmt.Fprintln(p.out, "  • Verification     : Git hooks skipped (no .git repository detected)")
		}
		fmt.Fprintf(p.out, "  • System Daemons   : Overseer registry configured (start with '%s' or install service with '%s')\n",
			paths.CLIUsage("daemon", "run"), paths.CLIUsage("daemon", "service", "install"))
		fmt.Fprintln(p.out, "────────────────────────────────────────────────────────────────────────────────")
		fmt.Fprintln(p.out, "🚀 Next Step: Hand off to your AI Assistant")
		fmt.Fprintln(p.out, "   Copy and paste this prompt into your AI coding assistant (Cursor, Claude, Windsurf, Cline, Gemini):")
		fmt.Fprintln(p.out)
		projectKind := "our greenfield project"
		if p.mode == InitModeLegacy {
			projectKind = "our existing project"
		}
		fmt.Fprintf(p.out, "   \"You are the primary %s coordinating agent for this project (%s).\n", brand.ProductName(), projectRoot)
		fmt.Fprintf(p.out, "    Run '%s agent prepare-context --persona-ref PER-COMMUNITY-TPM' to hydrate\n", brand.ExecutableName())
		fmt.Fprintf(p.out, "    the TPM persona, and help me configure %s for %s.\"\n\n", brand.ProductName(), projectKind)
		fmt.Fprintln(p.out, "────────────────────────────────────────────────────────────────────────────────")
		if p.noStarter {
			fmt.Fprintln(p.out, "Clean Kernel Mode (--no-starter):")
			fmt.Fprintln(p.out, "  No starter onboarding objects were seeded. Mint your strategic spine directly via:")
			fmt.Fprintf(p.out, "  $ %s new vision --title \"...\" && %s new goal --title \"...\" && %s new plan --title \"...\"\n\n", brand.ExecutableName(), brand.ExecutableName(), brand.ExecutableName())
		} else {
			fmt.Fprintln(p.out, "Decommission Guarantee:")
			fmt.Fprintln(p.out, "  Once onboarding is complete, remove starter admin objects cleanly via:")
			fmt.Fprintf(p.out, "  $ %s system starter-remove\n", brand.ExecutableName())
			fmt.Fprintf(p.out, "  (or $ %s object delete PRI-STARTER-COMMUNITY-001 --cascade --reason-code \"Onboarding complete; replacing starter onboarding spine with project plan\")\n\n", brand.ExecutableName())
		}
		fmt.Fprintln(p.out, "Optional Controls:")
		fmt.Fprintf(p.out, "  • Launch Visual Web Studio:  $ %s ui -w  (http://127.0.0.1:8080)\n", brand.ExecutableName())
		fmt.Fprintf(p.out, "  • Execute Autonomously:       $ %s do\n", brand.ExecutableName())

		fmt.Fprintln(p.out, resolveInitDocsLine(projectRoot))
		fmt.Fprintln(p.out, "────────────────────────────────────────────────────────────────────────────────")
	})
}

func resolveInitDocsLine(projectRoot string) string {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, "docs", "INDEX.md")); err == nil {
		return "  • Docs & Architecture:       docs/INDEX.md"
	}
	if _, err := fileutil.Stat(filepath.Join(projectRoot, "ZQK_GETTING_STARTED.md")); err == nil {
		return "  • Getting Started Guide:     ZQK_GETTING_STARTED.md"
	}
	return "  • Online Documentation:      https://docs.zqk.dev"
}
