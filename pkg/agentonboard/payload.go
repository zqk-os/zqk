package agentonboard

import (
	"fmt"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
)

// BootPayload returns the unified, human-in-the-loop regenerable directive written into
// all vendor config files (#1308, #1363). Brand-aware; vendor-specific mechanics belong
// in vendorAddendum, not this shared template.
func BootPayload() string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`# %s Agent Boot Protocol

## Operator Control & Permissions
- Respect the host's permission prompts and human-in-the-loop approval at every step.
- Present clear plans and ask for confirmation before destructive operations (force-pushes, branch/data deletion, direct pushes to `+"`main`"+`) or unreviewed scope changes.
- Defer feature/plan-branch git pushes, pull request creation, and CI-gated merge-queue workflows to the workspace's active kernel workflow policies; ask for operator confirmation whenever no active kernel policy authorizes them.
- Keep durable project intent, requirements, criteria, and backlog items in the Knowledge Kernel rather than transient chat history or local vendor caches.

## Session Discovery
- Run `+"`./bin/%s workflow whats-next`"+` (or `+"`%s workflow whats-next`"+`) to inspect the active priority plan, requirements, and system health.
- On a greenfield project (or `+"`PRI-STARTER-COMMUNITY-001`"+`), collaborate with the operator to capture Vision/Mission -> Goals -> Priority Plans -> Requirements/Criteria -> Backlog Items.
- Prefer `+"`%s system agent-onboard`"+` to detect your agent host, seed default seating, and refresh regenerable directives from the kernel.
- **Glossary (schema-grouped):** Look up kernel terms with `+"`%s explain <TERM>`"+` or `+"`%s glossary`"+`. Bare list groups by VOC schema; filter with `+"`--scheme VOC-KERNEL-ACRONYMS|ARCHITECTURE|CLI|PROCESS`"+`.

## Kernel Object Authoring
- Prefer `+"`%s new <kind> --title \"...\"`"+` (e.g. `+"`%s new goal`"+`, `+"`%s new req`"+`, `+"`%s new bli`"+`, `+"`%s new policy`"+`) to mint drafts onto the draft plane, or add `+"`--cas`"+` to materialize directly into CAS storage.
- Use `+"`%s object create|update|promote`"+` when persisting or mutating structured YAML specs directly. Never hand-edit files under `+"`.zqk/process/`"+`.
- Run `+"`%s system check`"+` to verify schema compliance and referential integrity.

## Code Search & Token Conservation (`+"`%s grep`"+`)
- **Decision Rubric (When to Use vs. When NOT to Use):**
  - **MUST use `+"`./bin/%s grep`"+` (or `+"`%s grep`"+`):** Multi-file code search, symbol/definition/reference lookup, exploring unfamiliar packages, or gathering bounded context (`+"`--max-tokens 2000 -f compact`"+`, `+"`--ast --kind struct|func`"+`, `+"`--ast --recv <Type>`"+`). `+"`%s grep`"+` provides indexed trigram search and strict token budgeting so raw shell `+"`grep`"+`/`+"`rg`"+`/`+"`find`"+` never floods your context window.
  - **Do NOT use `+"`zgrep`"+`:** Reading a single known file or exact line range directly, inspecting binary/media files, or searching ephemeral temp paths outside the repository root. Avoid invoking bare `+"`zgrep`"+` on macOS, where `+"`/usr/bin/zgrep`"+` is gzip-grep unless the project `+"`bin/`"+` directory precedes `+"`/usr/bin`"+` on `+"`PATH`"+`.
`, brand.ProductName(), exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe)
}

// SyncReportRelPath is the workspace→kernel sync artifact (lite file under .zqk/agent-runtime).
var SyncReportRelPath = filepath.ToSlash(paths.AgentRuntimeRel(paths.AgentWorkspaceSyncFile))

// SyncReportSchema identifies the sync report JSON shape.
const SyncReportSchema = "zqk_agent_workspace_sync_v1"

// ResultSchema identifies the agent-onboard command result payload.
const ResultSchema = "zqk_agent_onboard_result_v1"

// Stage names for Result.Stages (stable JSON keys).
const (
	StageDetect         = "detect"
	StageAuth           = "auth"
	StageSeat           = "seat"
	StagePrimeWorkspace = "prime_workspace"
	StagePrimeKernel    = "prime_kernel"
	StageSmoke          = "smoke"
	StageSpecsSync      = "specs_sync"
)

// Stage status values.
const (
	StageOK      = "ok"
	StageWarn    = "warn"
	StageSkipped = "skipped"
	StageFailed  = "failed"
)

// ResultStatus values for Result.Status.
const (
	ResultSuccess = "success"
	ResultBlocked = "blocked"
	ResultFailed  = "failed"
)
