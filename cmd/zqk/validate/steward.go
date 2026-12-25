package validate

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

var stewardTickerInterval = 10 * time.Second

// NewStewardCmd creates the agent steward command
func NewStewardCmd() *cobra.Command {
	var c cobra.Command
	cmd := &c
	cmd.Use = "steward"
	cmd.Short = "Run the Roadmap Steward agent loop"
	cmd.Long = "Runs the background agent responsible for grooming, pre-flighting plans, ensuring links, and maintaining roadmap governance before execution."

	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runStewardLoop(cmd)
	})

	cli.AddCommonFlags(cmd)
	return cmd
}

func runStewardLoop(cmd *cobra.Command) error {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return err
	}
	ctx := proc.OperationContext()
	secCtx := proc.SecurityContext()
	sp := proc.Storage()
	if sp == nil {
		return fmt.Errorf("storage provider unavailable")
	}
	eventLog := logging.NewEventLogger(pkgctx.NewSystemContext())
	log := logging.FluentEvent(eventLog)

	writeStewardOutput(cmd, eventLog, "🛡️ Roadmap Steward agent loop started. Monitoring 'grooming' and 'planned' objects...\n")

	interval := stewardTickerInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			// 1. Scan for grooming priority plans
			filter := storage.ListFilter{
				Kind: objects.KindPriorityPlan,
				Filters: map[string]any{
					objects.FieldKeyStatus: objects.ObjectStatusGrooming,
				},
			}
			res, err := sp.List(ctx, secCtx, nil, filter)
			if err != nil {
				log.Error("Failed to list grooming plans", err).Log()
				continue
			}
			if res == nil {
				continue
			}

			for _, obj := range res.Objects {
				planID, _ := obj[objects.FieldKeyID].(string)
				if planID == "" {
					continue
				}

				// Steward Preflight Check
				// A priority plan must have at least one valid backlog item linked to go active.
				var hasBlis bool
				switch blis := obj[objects.FieldKeyBacklogItemRefs].(type) {
				case []any:
					hasBlis = len(blis) > 0
				case []string:
					hasBlis = len(blis) > 0
				}
				if !hasBlis {
					// Child->Parent: query for backlog_items referencing this plan via priority_plan_ref
					bliFilter := storage.ListFilter{
						Kind: objects.KindBacklogItem,
						Filters: map[string]any{
							objects.FieldKeyPriorityPlanRef: planID,
						},
						Limit: 1,
					}
					bliRes, bliErr := sp.List(ctx, secCtx, nil, bliFilter)
					if bliErr == nil && bliRes != nil && len(bliRes.Objects) > 0 {
						hasBlis = true
					}
				}
				if !hasBlis {
					writeStewardOutput(cmd, eventLog, fmt.Sprintf("⏳ Steward: Plan %s is grooming but lacks backlog items. Waiting...\n", planID))
					continue
				}

				writeStewardOutput(cmd, eventLog, fmt.Sprintf("🛡️ Steward: Plan %s has backlog items. Preflight passed. Promoting to active...\n", planID))

				// Promote to active
				promoteCtx := pkgctx.WithLifecycleBreakGlass(ctx, "steward roadmap auto-promotion")
				err = sp.Update(promoteCtx, secCtx, planID, map[string]any{
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				})
				if err != nil {
					log.Error("Steward failed to promote plan", err).Log()
					writeStewardOutput(cmd, eventLog, fmt.Sprintf("❌ Steward: Failed to promote plan %s: %v\n", planID, err))
				} else {
					writeStewardOutput(cmd, eventLog, fmt.Sprintf("✅ Steward: Plan %s successfully promoted to active.\n", planID))
				}
			}
		}
	}
}

func writeStewardOutput(cmd *cobra.Command, eventLog *logging.EventLogger, msg string) {
	if err := cli.WriteOutput(cmd, []byte(msg)); err != nil && eventLog != nil {
		logging.FluentEvent(eventLog).Error("Steward failed to write output", err).Log()
	}
}
