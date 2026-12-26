package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const (
	sessionStartTimeout      = 1500 * time.Millisecond
	sessionStartMaxPlans     = 3
	sessionCheckCacheLogFile = "system-check.json"
)

type sessionPlanSummary struct {
	ID     string
	Title  string
	Status string
}

type sessionHealthSummary struct {
	TotalObjects          int
	BlockingIssues        int
	Warnings              int
	PendingAutofixBatches int
}

type sessionStartBrief struct {
	ActivePlans   []sessionPlanSummary
	PlannedPlans  int
	BacklogCounts map[string]int
	BacklogTotal  int
	Health        *sessionHealthSummary
	DraftCount    int
	ActiveVision  string
	HasData       bool
}

type cachedSystemCheckSummary struct {
	Summary struct {
		TotalObjects          int `json:"total_objects"`
		BlockingIssues        int `json:"blocking_issues"`
		Warnings              int `json:"warnings"`
		PendingAutofixBatches int `json:"pending_autofix_batches"`
	} `json:"summary"`
}

func newSessionStartHookCmd() *cobra.Command {
	var vendor string
	var projectRoot string

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookSessionStartCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, _ []string) error {
			defer flushHookStreamTee()
			proc, err := cli.NewProcessor(cmd)
			if err != nil {
				// Fail open on uninitialized or unreadable workspace.
				return nil
			}
			defer func() {
				if closeErr := proc.Close(); closeErr != nil {
					logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
						Warn("session-start hook failed to close processor").
						WithError(closeErr).
						Log()
				}
			}()

			in, out, v, pr := prepareHookVendorCommand(cmd, vendor, projectRoot)
			resolvedRoot := strings.TrimSpace(pr)
			if resolvedRoot == "" {
				resolvedRoot = proc.ProjectRoot()
			}
			return runSessionStartHookWithDeps(
				proc.OperationContext(),
				procSecurity(proc),
				proc.Storage(),
				resolvedRoot,
				v,
				in,
				out,
			)
		},
	})

	ensureHookVendorAndProjectRootFlags(cmd, &vendor, &projectRoot, "claude_code")
	return cmd
}

func runSessionStartHookWithDeps(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	vendor string,
	in io.Reader,
	out io.Writer,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	boundedCtx, cancel := context.WithTimeout(ctx, sessionStartTimeout)
	defer cancel()

	start := time.Now()
	var (
		brief     sessionStartBrief
		sessionID string
	)
	defer func() {
		var meta map[string]any
		if brief.HasData && observer.IsStreamObserverEnabled(projectRoot) {
			meta = map[string]any{
				"has_data":      brief.HasData,
				"active_plans":  len(brief.ActivePlans),
				"planned_plans": brief.PlannedPlans,
				"backlog_total": brief.BacklogTotal,
				"draft_count":   brief.DraftCount,
			}
		}
		teeHookStreamEvent(projectRoot, observer.StreamEvent{
			StreamEventCommon: observer.StreamEventCommon{
				Hook:     observer.StreamHookSessionStart,
				Vendor:   vendor,
				Decision: "allow",
				Metadata: meta,
			},
			SessionID:   sessionID,
			ProjectRoot: projectRoot,
		}, start)
	}()

	// Drain any optional vendor SessionStart stdin payload without blocking.
	if inputBytes, err := safeDrainInput(in); err == nil && len(bytesTrimSpace(inputBytes)) > 0 {
		var hookIn claudeCodeHookInput
		if json.Unmarshal(inputBytes, &hookIn) == nil {
			sessionID = strings.TrimSpace(hookIn.SessionID)
			if sessionID == "" {
				sessionID = strings.TrimSpace(hookIn.ConversationID)
			}
			if strings.TrimSpace(projectRoot) == "" && strings.TrimSpace(hookIn.Cwd) != "" {
				projectRoot = strings.TrimSpace(hookIn.Cwd)
			}
		}
	}

	if sp == nil {
		// Fail open: uninitialized storage emits empty stdout and exits 0.
		return nil
	}

	brief = collectSessionStartBrief(boundedCtx, sec, sp, projectRoot)
	if !brief.HasData {
		return nil
	}

	rendered := formatSessionStartBrief(vendor, brief)
	if rendered == "" {
		return nil
	}
	_, err := io.WriteString(out, rendered)
	return err
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func collectSessionStartBrief(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
) sessionStartBrief {
	brief := sessionStartBrief{
		BacklogCounts: make(map[string]int),
	}

	// 1. Active/lead priority plans.
	if res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindPriorityPlan}); err == nil {
		brief.HasData = true
		for _, obj := range res.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			title, _ := obj[objects.FieldKeyTitle].(string)
			status, _ := obj[objects.FieldKeyStatus].(string)
			id = strings.TrimSpace(id)
			title = strings.TrimSpace(title)
			status = strings.TrimSpace(status)
			if id == "" {
				continue
			}
			switch status {
			case objects.ObjectStatusInProgress, objects.ObjectStatusActive:
				brief.ActivePlans = append(brief.ActivePlans, sessionPlanSummary{
					ID:     id,
					Title:  title,
					Status: status,
				})
			case objects.ObjectStatusPlanned:
				brief.PlannedPlans++
			}
		}
		sort.Slice(brief.ActivePlans, func(i, j int) bool {
			if brief.ActivePlans[i].Status != brief.ActivePlans[j].Status {
				return brief.ActivePlans[i].Status == objects.ObjectStatusInProgress
			}
			return brief.ActivePlans[i].ID < brief.ActivePlans[j].ID
		})
	}

	// 2. Backlog counts by status.
	if res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindBacklogItem}); err == nil {
		brief.HasData = true
		for _, obj := range res.Objects {
			status, _ := obj[objects.FieldKeyStatus].(string)
			status = strings.TrimSpace(status)
			if status == "" {
				status = "unknown"
			}
			brief.BacklogCounts[status]++
			brief.BacklogTotal++
		}
	}

	// 3. Cached kernel health summary (fast file read only; never triggers a scan).
	if strings.TrimSpace(projectRoot) != "" {
		if health := loadCachedSessionHealth(projectRoot); health != nil {
			brief.Health = health
			brief.HasData = true
		}
		inv := storage.InventoryObjectDraftPlane(projectRoot)
		if inv.Total > 0 {
			brief.DraftCount = inv.Total
			brief.HasData = true
		}
		if vision := loadCachedActiveVision(projectRoot); vision != "" {
			brief.ActiveVision = vision
			brief.HasData = true
		}
	}

	return brief
}

func loadCachedActiveVision(projectRoot string) string {
	path := filepath.Join(projectRoot, paths.ProjectDataDir, whatsnext.AlignLatestRelativePath)
	st, err := fileutil.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	raw, err := fileutil.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	if v, ok := payload["active_vision"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func loadCachedSessionHealth(projectRoot string) *sessionHealthSummary {
	candidates := []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, sessionCheckCacheLogFile),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.PreCommitDir, sessionCheckCacheLogFile),
	}

	var (
		best    *sessionHealthSummary
		bestMod time.Time
	)
	for _, p := range candidates {
		info, err := fileutil.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		raw, err := fileutil.ReadFile(p)
		if err != nil || len(raw) == 0 {
			continue
		}
		var parsed cachedSystemCheckSummary
		if err := json.Unmarshal(raw, &parsed); err != nil {
			continue
		}
		if parsed.Summary.TotalObjects == 0 && parsed.Summary.BlockingIssues == 0 && parsed.Summary.Warnings == 0 {
			continue
		}
		if best == nil || info.ModTime().After(bestMod) {
			bestMod = info.ModTime()
			best = &sessionHealthSummary{
				TotalObjects:          parsed.Summary.TotalObjects,
				BlockingIssues:        parsed.Summary.BlockingIssues,
				Warnings:              parsed.Summary.Warnings,
				PendingAutofixBatches: parsed.Summary.PendingAutofixBatches,
			}
		}
	}
	return best
}

// formatSessionStartBrief adapts the vendor-agnostic kernel brief to the target vendor output format.
func formatSessionStartBrief(vendor string, brief sessionStartBrief) string {
	v := strings.ToLower(strings.TrimSpace(vendor))
	switch v {
	case "", "claude_code", "generic":
		return renderPlainSessionStartBrief(brief)
	default:
		return renderPlainSessionStartBrief(brief)
	}
}

func renderPlainSessionStartBrief(brief sessionStartBrief) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("Kernel brief (%s):", brand.ExecutableName()))

	if brief.ActiveVision != "" {
		lines = append(lines, fmt.Sprintf("- Active vision: %s", brief.ActiveVision))
	}

	// Active plans line.
	if len(brief.ActivePlans) == 0 {
		if brief.PlannedPlans > 0 {
			lines = append(lines, fmt.Sprintf("- Active plans: none (%d planned)", brief.PlannedPlans))
		} else {
			lines = append(lines, "- Active plans: none")
		}
	} else {
		shown := brief.ActivePlans
		extra := 0
		if len(shown) > sessionStartMaxPlans {
			extra = len(shown) - sessionStartMaxPlans
			shown = shown[:sessionStartMaxPlans]
		}
		parts := make([]string, 0, len(shown))
		for _, p := range shown {
			if p.Title != "" {
				parts = append(parts, fmt.Sprintf("%s (%s) [%s]", p.ID, p.Title, p.Status))
			} else {
				parts = append(parts, fmt.Sprintf("%s [%s]", p.ID, p.Status))
			}
		}
		planLine := "- Active plans: " + strings.Join(parts, "; ")
		if extra > 0 {
			planLine += fmt.Sprintf(" (+%d more)", extra)
		}
		lines = append(lines, planLine)
	}

	// Backlog summary line.
	if brief.BacklogTotal == 0 {
		lines = append(lines, "- Backlog: 0 items")
	} else {
		lines = append(lines, fmt.Sprintf("- Backlog: %d total (%s)", brief.BacklogTotal, formatStatusCounts(brief.BacklogCounts)))
	}

	// Cached kernel health line.
	if brief.Health != nil {
		state := "ok"
		if brief.Health.BlockingIssues > 0 || brief.Health.PendingAutofixBatches > 0 {
			state = "attention"
		}
		lines = append(lines, fmt.Sprintf(
			"- Health (cached): %s (objects=%d, blocking=%d, warnings=%d)",
			state,
			brief.Health.TotalObjects,
			brief.Health.BlockingIssues,
			brief.Health.Warnings,
		))
	} else {
		lines = append(lines, "- Health (cached): no cached report")
	}

	// Draft-plane line (only if > 0).
	if brief.DraftCount > 0 {
		lines = append(lines, fmt.Sprintf("- Draft plane: %d item(s) awaiting review", brief.DraftCount))
	}

	return strings.Join(lines, "\n") + "\n"
}

func formatStatusCounts(counts map[string]int) string {
	preferredOrder := []string{
		objects.ObjectStatusInProgress,
		objects.ObjectStatusPlanned,
		objects.ObjectStatusBlocked,
		objects.ObjectStatusCompleted,
	}
	seen := make(map[string]bool, len(preferredOrder))
	parts := make([]string, 0, len(counts))
	for _, st := range preferredOrder {
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", st, n))
			seen[st] = true
		}
	}
	remaining := make([]string, 0, len(counts))
	for st, n := range counts {
		if n > 0 && !seen[st] {
			remaining = append(remaining, st)
		}
	}
	sort.Strings(remaining)
	for _, st := range remaining {
		parts = append(parts, fmt.Sprintf("%s=%d", st, counts[st]))
	}
	return strings.Join(parts, ", ")
}
