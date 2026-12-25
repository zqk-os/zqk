// context_event.go: append a context_events.jsonl line (pkg/contextevents) for matrix/criteria/manual signals.
package system

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/contextevents"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// NewEmitContextEventCmd emits one structured line to .zqk/metrics/context_events.jsonl (POL-OBS-001).
func NewEmitContextEventCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("emit-context-event").WithShort("Emit a structured context event to the context event log").Build(), &cobra.Command{Use: "emit-context-event"})
	cmd.Args = cobra.NoArgs
	cli.BindAsyncProgress(cmd, runEmitContextEvent)
	return cmd
}

func runEmitContextEvent(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveCommandProjectRoot(cmd)
	if err != nil {
		return err
	}

	getString := cmd.Flags().GetString
	eventType := wave6ReadFlag(getString, emitContextEventFlagEventType)
	source := wave6ReadFlag(getString, emitContextEventFlagSource)
	corr := wave6ReadFlag(getString, emitContextEventFlagCorrelation)
	cvs := wave6ReadFlag(getString, emitContextEventFlagCvs)
	jobID := wave6ReadFlag(getString, emitContextEventFlagJob)
	criteria := wave6ReadFlag(getString, emitContextEventFlagCriteriaRefs)
	bli := wave6ReadFlag(getString, emitContextEventFlagBliRefs)
	note := wave6ReadFlag(getString, emitContextEventFlagNote)
	payloadRaw := wave6ReadFlag(getString, emitContextEventFlagPayloadJSON)

	rec := &contextevents.Record{
		EventType:             strings.TrimSpace(eventType),
		Source:                strings.TrimSpace(source),
		CorrelationID:         strings.TrimSpace(corr),
		ConvergenceSessionRef: strings.TrimSpace(cvs),
		JobID:                 strings.TrimSpace(jobID),
		Note:                  note,
		CriteriaRefs:          splitCommaNonEmpty(criteria),
		BacklogItemRefs:       splitCommaNonEmpty(bli),
	}
	if strings.TrimSpace(payloadRaw) != "" {
		pl, err := contextevents.MergePayloadJSON(nil, []byte(payloadRaw))
		if err != nil {
			return err
		}
		rec.Payload = pl
	}

	if err := contextevents.Append(projectRoot, rec); err != nil {
		if err == contextevents.ErrEmptyEventType {
			return errfmt.Errorf("--%s is required", emitContextEventFlagEventType)
		}
		return err
	}

	outPath := contextevents.ContextEventsJSONLPath(projectRoot)
	return cli.WriteOutput(cmd, []byte(outPath+"\n"))
}

func splitCommaNonEmpty(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
