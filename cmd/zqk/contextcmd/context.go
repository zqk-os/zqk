package contextcmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/sessionpaging"
)

// NewContextCmd creates stranger-facing cold episodic snapshot/recall commands.
// TRACK: https://github.com/zqk-os/zqk/pull/1215 — cold episodic CLI surface.
func NewContextCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewContextCommandBuilder(), &cobra.Command{})
	cmd.AddCommand(newSnapshotCmd())
	cmd.AddCommand(newRecallCmd())
	return cmd
}

func markRequiredFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if err := cmd.MarkFlagRequired(name); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func newSnapshotCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewContextSnapshotCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, _ []string) error {
			var flags clipkg.FlagBag
			sessionID := flags.String(cmd, "session-id")
			pageID := flags.String(cmd, "page-id")
			note := flags.String(cmd, "note")
			if err := flags.Err(); err != nil {
				return err
			}
			return runSnapshot(cmd, sessionID, pageID, note)
		},
	})
	markRequiredFlags(cmd, "session-id", "page-id")
	return cmd
}

func newRecallCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewContextRecallCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, _ []string) error {
			var flags clipkg.FlagBag
			sessionID := flags.String(cmd, "session-id")
			episodeID := flags.String(cmd, "episode-id")
			if err := flags.Err(); err != nil {
				return err
			}
			return runRecall(cmd, sessionID, episodeID)
		},
	})
	markRequiredFlags(cmd, "session-id", "episode-id")
	return cmd
}

func sanitizeNote(note string) string {
	cleaned := strings.ReplaceAll(note, "\r\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\r", " ")
	return strings.TrimSpace(cleaned)
}

func runSnapshot(cmd *cobra.Command, sessionID, pageID, note string) error {
	if cmd == nil {
		return fmt.Errorf("context snapshot: command is nil")
	}
	sessionID = strings.TrimSpace(sessionID)
	pageID = strings.TrimSpace(pageID)
	if sessionID == "" || pageID == "" {
		return fmt.Errorf("context snapshot: session-id and page-id are required")
	}
	root := paths.ResolveProjectRoot(".")
	hot, err := sessionpaging.NewStore(root)
	if err != nil {
		return err
	}
	cold, err := sessionpaging.NewColdStore(root)
	if err != nil {
		return err
	}
	payload, err := sessionpaging.EvictHotToCold(hot, cold, sessionID, pageID)
	if err != nil {
		return err
	}
	if cleanNote := sanitizeNote(note); cleanNote != "" {
		annotated := append(append([]byte{}, payload...), []byte("\n# note: "+cleanNote)...)
		if err := cold.Put(sessionID, pageID, annotated); err != nil {
			return err
		}
		payload = annotated
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "snapshot ok session=%s episode=%s bytes=%d\n", sessionID, pageID, len(payload))
	return err
}

func runRecall(cmd *cobra.Command, sessionID, episodeID string) error {
	if cmd == nil {
		return fmt.Errorf("context recall: command is nil")
	}
	sessionID = strings.TrimSpace(sessionID)
	episodeID = strings.TrimSpace(episodeID)
	if sessionID == "" || episodeID == "" {
		return fmt.Errorf("context recall: session-id and episode-id are required")
	}
	root := paths.ResolveProjectRoot(".")
	cold, err := sessionpaging.NewColdStore(root)
	if err != nil {
		return err
	}
	payload, err := cold.Recall(sessionID, episodeID)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if _, err := w.Write(payload); err != nil {
		return err
	}
	if len(payload) == 0 || payload[len(payload)-1] != '\n' {
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	return nil
}
