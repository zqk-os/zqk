package system

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/memgraph"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NewHydrateGraphCmd creates the hydrate-graph command
func NewHydrateGraphCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("hydrate-graph")
	builder.WithShort("Hydrate Graph DB from a compressed snapshot")
	help := clipkg.DynamicHelpBuilder("Hydrate Graph DB from a compressed snapshot")
	help.WithDescriptionLines("Expands a state snapshot (.csnap) and writes it directly to the Neo4j/MemGraph database.")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	cmd.RunE = runHydrateGraph

	cmd.Flags().String("input", filepath.Join(paths.DefaultProjectStateDir, "system-state.csnap"), "Path to read the compressed snapshot")
	cmd.Flags().String("graph-host", "localhost", "Graph DB host")
	cmd.Flags().Int("graph-port", 7687, "Graph DB port")

	return cmd
}

func runHydrateGraph(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		expanded, err := loadSnapshotFromProcessor(cmd, proc)
		if err != nil {
			return err
		}

		graphHost := flagutil.String(cmd, "graph-host")
		graphPort := flagutil.Int(cmd, "graph-port")

		mgConfig := &memgraph.MemGraphConfig{
			Host:     graphHost,
			Port:     graphPort,
			PoolSize: 10,
		}
		mgProvider := memgraph.NewMemGraphProvider(mgConfig)
		pool, err := mgProvider.CreatePool(ctx, provider.ConnectionConfig{
			Host:     graphHost,
			Port:     graphPort,
			MaxConns: 10,
		})
		if err != nil {
			return errfmt.Newf("failed to initialize memgraph pool").Wrap(err)
		}
		defer pool.Close()

		stats, err := processExpandedSnapshotParallel(
			ctx,
			expanded,
			expandedObjectProcessorConfig{
				NumWorkers:   10,
				RoutineLabel: "hydrate_graph",
				Timeout:      30 * time.Minute,
			},
			func(kind, id string, obj map[string]any) error {
				return hydrateGraphNode(ctx, cmd, pool, kind, id, obj)
			},
		)
		if err != nil {
			return errfmt.Newf("failed to write some objects").Wrap(err)
		}

		cmd.Printf(strutil.GlyphSuccessEmoji+" Graph Hydration complete. %d objects written, %d skipped.\n", stats.Written, stats.Skipped)
		return nil
	})(cmd, args)
}

func kindToGraphLabel(k string) string {
	parts := strings.Split(k, "_")
	var labelParts []string
	for _, part := range parts {
		if part != "" {
			labelParts = append(labelParts, strings.ToUpper(part[:1])+strings.ToLower(part[1:]))
		}
	}
	return strings.Join(labelParts, "")
}

func hydrateGraphNode(ctx context.Context, cmd *cobra.Command, pool provider.ConnectionPool, kind, id string, obj map[string]any) error {
	conn, err := pool.GetConnection(ctx)
	if err != nil {
		return err
	}
	defer func() { logging.LogSwallowedError(pool.ReturnConnection(conn)) }()

	labels := []string{kindToGraphLabel(kind), "Entity"}
	node := provider.Node{
		ID:         id,
		Labels:     labels,
		Properties: obj,
	}

	var writeErr error
	for attempt := 0; attempt < 5; attempt++ {
		nodeVal, getErr := conn.GetNode(ctx, id, labels)
		exists := getErr == nil && nodeVal != nil

		if !exists {
			writeErr = conn.CreateNode(ctx, node)
			if writeErr != nil {
				cmd.PrintErrf(strutil.GlyphWarning+"  CreateNode failed for ID=%s Kind=%s: %v\n", id, kind, writeErr)
				// Fallback to update just in case of race
				exists = true
			}
		}

		if exists {
			writeErr = conn.UpdateNode(ctx, id, provider.NodeUpdates{
				Properties: obj,
			})
		}

		if writeErr == nil {
			break
		}

		errMsg := writeErr.Error()
		if strings.Contains(errMsg, "conflicting transactions") ||
			strings.Contains(errMsg, "TransientError") ||
			strings.Contains(errMsg, "ConnectivityError") {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		break
	}

	if writeErr != nil {
		cmd.PrintErrf(strutil.GlyphFailureEmoji+" Failed to update node ID=%s Kind=%s: %v\n", id, kind, writeErr)
		for k := range obj {
			cmd.PrintErrf("   key: %s\n", k)
		}
		return writeErr
	}

	return nil
}
