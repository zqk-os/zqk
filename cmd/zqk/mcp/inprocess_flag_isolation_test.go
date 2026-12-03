package mcp

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInProcessCLIRunner_ResetsStickyCobraFlags verifies GH-1403:
// calling an in-process MCP tool with --format table and --filter must NOT leak
// those Cobra flag values into subsequent calls on the shared rootCmd (which
// previously caused zqk_object_count to emit plain-text table output and fail
// with -32012 parse_error: invalid character 'N').
func TestInProcessCLIRunner_ResetsStickyCobraFlags(t *testing.T) {
	tempDir, cleanup := setupMCPTestProject(t)
	defer cleanup()

	rootCmd := &cobra.Command{Use: "zqk"}
	rootCmd.PersistentFlags().String("format", "json", "output format")
	rootCmd.PersistentFlags().String("context", "cli", "execution context")

	objectCmd := &cobra.Command{Use: "object"}
	listCmd := &cobra.Command{
		Use: "list",
		RunE: func(cmd *cobra.Command, _ []string) error {
			formatVal, _ := cmd.Flags().GetString("format")
			filters, _ := cmd.Flags().GetStringArray("filter")
			if formatVal == "table" {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Objects (1):\nID         FILTER\nBLI-14031  %v\n", filters)
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), `{"format":%q,"filter_count":%d}`, formatVal, len(filters))
			return err
		},
	}
	listCmd.Flags().StringArray("filter", nil, "filter expressions")

	countCmd := &cobra.Command{
		Use: "count",
		RunE: func(cmd *cobra.Command, _ []string) error {
			formatVal, _ := cmd.Flags().GetString("format")
			if formatVal == "table" {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "Namespace: default\n1")
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), `{"count":1,"format":%q}`, formatVal)
			return err
		},
	}

	objectCmd.AddCommand(listCmd, countCmd)
	rootCmd.AddCommand(objectCmd)

	runner := newInProcessCLIRunner(rootCmd, tempDir, &sync.Mutex{})
	ctx := context.Background()

	// Call 1: object list with --format table and --filter.
	res1Any, err := runner(ctx, "object list", []string{"object", "list", "--format", "table", "--filter", "status=in_progress", "--context", "mcp"})
	require.NoError(t, err)
	res1, ok := res1Any.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, res1["success"])
	assert.Equal(t, "table", res1["format"])
	assert.NotEqual(t, "parse_error", res1["error_type"])

	// Call 2: object count with NO --format flag must see default "json" (not leaked "table").
	res2Any, err := runner(ctx, "object count", []string{"object", "count", "--context", "mcp"})
	require.NoError(t, err)
	res2, ok := res2Any.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, res2["success"])
	assert.Equal(t, "json", res2["format"])
	assert.NotEqual(t, "parse_error", res2["error_type"])

	// Call 3: object list with NO --filter and NO --format must see empty filter and "json".
	res3Any, err := runner(ctx, "object list", []string{"object", "list", "--context", "mcp"})
	require.NoError(t, err)
	res3, ok := res3Any.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, res3["success"])
	assert.Equal(t, "json", res3["format"])
	assert.Equal(t, float64(0), res3["filter_count"])
}
