package state

import (
	"time"

	"github.com/zqk-os/zqk/pkg/tui"
)

type tuiStatePort struct{}

// NewTUIPort returns a StateTelemetryPort adapter backed by cmd/zqk/state.
func NewTUIPort() tui.StateTelemetryPort {
	return tuiStatePort{}
}

func (tuiStatePort) ReadRecentStreamMutations(projectRoot string, limit int, streamKinds ...string) []tui.JournalMutation {
	src := ReadRecentStreamMutations(projectRoot, limit, streamKinds...)
	if len(src) == 0 {
		return nil
	}
	out := make([]tui.JournalMutation, 0, len(src))
	for _, m := range src {
		out = append(out, tui.JournalMutation{
			ID:              m.ID,
			ChangeType:      m.ChangeType,
			ObjectRef:       m.ObjectRef,
			DiffSummary:     m.DiffSummary,
			CreatedAt:       m.CreatedAt,
			CreatedBy:       m.CreatedBy,
			StreamKind:      m.StreamKind,
			Actor:           m.Actor,
			AccountID:       m.AccountID,
			Roles:           m.Roles,
			PersonaID:       m.PersonaID,
			AgentID:         m.AgentID,
			SessionID:       m.SessionID,
			HostSessionID:   m.HostSessionID,
			ParentSessionID: m.ParentSessionID,
			OldPersonaID:    m.OldPersonaID,
			NewPersonaID:    m.NewPersonaID,
			Operation:       m.Operation,
			EntryHash:       m.EntryHash,
			PrevHash:        m.PrevHash,
			Signer:          m.Signer,
		})
	}
	return out
}

func (tuiStatePort) ReadTSDBTelemetry(projectRoot string, since time.Duration, recentLimit int) *tui.TSDBTelemetry {
	src := ReadTSDBTelemetry(projectRoot, since, recentLimit)
	if src == nil {
		return nil
	}
	out := &tui.TSDBTelemetry{
		TotalPoints:   src.TotalPoints,
		TotalFiles:    src.TotalFiles,
		DiskSizeBytes: src.DiskSizeBytes,
		DiskSizeStr:   src.DiskSizeStr,
		Measurements:  src.Measurements,
		ChunkStats: tui.TSDBChunkStats{
			TotalChunks: src.ChunkStats.TotalChunks,
			DiskBytes:   src.ChunkStats.DiskBytes,
			DiskSizeStr: src.ChunkStats.DiskSizeStr,
			SeriesNames: src.ChunkStats.SeriesNames,
		},
		HygieneStats: tui.TSDBHygieneStats{
			OpenFileDescriptors: src.HygieneStats.OpenFileDescriptors,
			MaxFileDescriptors:  src.HygieneStats.MaxFileDescriptors,
			FDUsagePercent:      src.HygieneStats.FDUsagePercent,
			TotalStorageFiles:   src.HygieneStats.TotalStorageFiles,
			TotalStorageBytes:   src.HygieneStats.TotalStorageBytes,
			StorageSizeStr:      src.HygieneStats.StorageSizeStr,
			StaleLocksCount:     src.HygieneStats.StaleLocksCount,
			OrphanedTempCount:   src.HygieneStats.OrphanedTempCount,
			DraftObjectsCount:   src.HygieneStats.DraftObjectsCount,
			Status:              src.HygieneStats.Status,
		},
	}
	for _, j := range src.JobSummaries {
		out.JobSummaries = append(out.JobSummaries, tui.TSDBJobSummary{
			JobID:          j.JobID,
			JobType:        j.JobType,
			Executions:     j.Executions,
			Successes:      j.Successes,
			Failures:       j.Failures,
			SuccessRate:    j.SuccessRate,
			AvgDurationMs:  j.AvgDurationMs,
			MinDurationMs:  j.MinDurationMs,
			MaxDurationMs:  j.MaxDurationMs,
			LastDurationMs: j.LastDurationMs,
			LastRunAt:      j.LastRunAt,
			Sparkline:      j.Sparkline,
		})
	}
	for _, p := range src.RecentPoints {
		out.RecentPoints = append(out.RecentPoints, tui.TSDBPointView{
			Timestamp:   p.Timestamp,
			Measurement: p.Measurement,
			Tags:        p.Tags,
			Fields:      p.Fields,
			Summary:     p.Summary,
		})
	}
	for _, cm := range src.TopCommands {
		out.TopCommands = append(out.TopCommands, tui.TSDBCommandMetric{
			Command:      cm.Command,
			Invocations:  cm.Invocations,
			Successes:    cm.Successes,
			Failures:     cm.Failures,
			AvgLatencyMs: cm.AvgLatencyMs,
			LastSeen:     cm.LastSeen,
		})
	}
	for _, kv := range src.KindVolumes {
		out.KindVolumes = append(out.KindVolumes, tui.TSDBKindVolume{
			Kind:         kv.Kind,
			CurrentCount: kv.CurrentCount,
		})
	}
	for _, sr := range src.StreamRates {
		out.StreamRates = append(out.StreamRates, tui.TSDBStreamRate{
			StreamName: sr.StreamName,
			TotalFiles: sr.TotalFiles,
		})
	}
	return out
}

func (tuiStatePort) FormatEventBadge(changeType string) string {
	return FormatEventBadge(changeType)
}
