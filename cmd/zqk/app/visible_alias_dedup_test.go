package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

type visibleAliasPairSpec struct {
	legacyPath    []string
	canonicalPath string
}

var gh3380DeduplicatedPairs = []visibleAliasPairSpec{
	{legacyPath: []string{"object", "new"}, canonicalPath: "new"},
	{legacyPath: []string{"object", "spec"}, canonicalPath: "spec"},
	{legacyPath: []string{"object", "mutate"}, canonicalPath: "mutate"},
	{legacyPath: []string{"workflow", "do"}, canonicalPath: "do"},
	{legacyPath: []string{"system", "init"}, canonicalPath: "init"},
	{legacyPath: []string{"system", "agent-onboard"}, canonicalPath: "onboard"},
}

// knownVisibleErgonomicsShortcuts captures pre-existing non-GH3380 top-level or
// cross-tree shortcuts that intentionally retain DeclareAliasOf (visible) pending
// future deprecation waves, so any new or regressed visible duplicate alias
// (including any of the 6 GH-3380 pairs) fails closed immediately.
var knownVisibleErgonomicsShortcuts = map[string]string{
	"zqk run":                "swarm run",
	"zqk tray":               "service tray",
	"zqk rollback":           "object rollback",
	"zqk service":            "scheduler service",
	"zqk pre-commit":         "system pre-commit",
	"zqk reports":            "system reports",
	"zqk agent swarm-init":   "swarm init",
	"zqk mcp cursor-adapter": "mcp ide-adapter",
	"zqk convergence record-cvs-orchestrate-run": "scheduler record-cvs-orchestrate-run",
}

func findCommandBySpacePath(root *cobra.Command, spacePath string) (*cobra.Command, error) {
	parts := strings.Fields(spacePath)
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty command path")
	}
	cmd, rem, err := root.Find(parts)
	if err != nil {
		return nil, err
	}
	if len(rem) > 0 {
		return nil, fmt.Errorf("unresolved trailing args %v for %q", rem, spacePath)
	}
	return cmd, nil
}

func isPublicCommand(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if cur.GroupID == "admin" {
			return false
		}
	}
	return true
}

func hasOverlappingHelpSurface(aliasCmd, targetCmd *cobra.Command) bool {
	if strings.TrimSpace(aliasCmd.Short) != "" &&
		strings.TrimSpace(aliasCmd.Short) == strings.TrimSpace(targetCmd.Short) {
		return true
	}
	if aliasCmd.Parent() != nil && aliasCmd.Parent() == targetCmd.Parent() {
		return true
	}
	if aliasCmd.GroupID != "" && aliasCmd.GroupID == targetCmd.GroupID && aliasCmd.Parent() == targetCmd.Parent() {
		return true
	}
	return false
}

func findVisibleDuplicateAliasPairs(root *cobra.Command, exemptions map[string]string) []string {
	var violations []string
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd != root {
			if !isPublicCommand(cmd) || !isEffectivelyVisible(cmd) {
				return
			}
			targetPath := clipkg.DeclaredAliasTarget(cmd)
			if targetPath != "" && !cmd.Hidden {
				targetCmd, err := findCommandBySpacePath(root, targetPath)
				if err == nil && isPublicCommand(targetCmd) && isEffectivelyVisible(targetCmd) {
					if hasOverlappingHelpSurface(cmd, targetCmd) {
						cmdPath := cmd.CommandPath()
						if exemptions[cmdPath] != targetPath {
							violations = append(violations, fmt.Sprintf("%s -> %s", cmdPath, targetPath))
						}
					}
				}
			}
		}
		for _, sub := range cmd.Commands() {
			if sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			walk(sub)
		}
	}
	walk(root)
	return violations
}

// TestVisibleAliasDeduplication_GH3380_StaticFloor_AliasesHidden verifies that
// all 6 secondary nested commands are hidden declared aliases pointing to their
// visible canonical top-level commands.
func TestVisibleAliasDeduplication_GH3380_StaticFloor_AliasesHidden(t *testing.T) {
	ensureCommandsRegistered()

	for _, pair := range gh3380DeduplicatedPairs {
		legacyCmd, rem, err := rootCmd.Find(pair.legacyPath)
		require.NoError(t, err, "legacy command %v must resolve", pair.legacyPath)
		require.Empty(t, rem, "legacy command %v must resolve completely", pair.legacyPath)
		require.NotNil(t, legacyCmd)

		assert.True(t, legacyCmd.Hidden, "legacy command %v must be hidden from parent --help", pair.legacyPath)
		assert.Equal(t, pair.canonicalPath, clipkg.DeclaredAliasTarget(legacyCmd),
			"legacy command %v must declare alias target %q", pair.legacyPath, pair.canonicalPath)

		canonicalCmd, err := findCommandBySpacePath(rootCmd, pair.canonicalPath)
		require.NoError(t, err, "canonical command %q must resolve", pair.canonicalPath)
		require.NotNil(t, canonicalCmd)

		assert.False(t, canonicalCmd.Hidden, "canonical command %q must remain visible", pair.canonicalPath)
		assert.Empty(t, clipkg.DeclaredAliasTarget(canonicalCmd),
			"canonical command %q must not itself be annotated as an alias", pair.canonicalPath)
	}
}

// TestVisibleAliasDeduplication_GH3380_OperationalDynamic_AllSixRunnable verifies
// that all 6 hidden legacy nested paths (and representative subcommands) still
// resolve cleanly via root.Find so scripts and automation remain 100% runnable.
func TestVisibleAliasDeduplication_GH3380_OperationalDynamic_AllSixRunnable(t *testing.T) {
	ensureCommandsRegistered()

	runnablePaths := []struct {
		args     []string
		wantName string
	}{
		{args: []string{"object", "new"}, wantName: "new"},
		{args: []string{"object", "new", "goal"}, wantName: "goal"},
		{args: []string{"object", "spec"}, wantName: "spec"},
		{args: []string{"object", "spec", "fields"}, wantName: "fields"},
		{args: []string{"object", "mutate"}, wantName: "mutate"},
		{args: []string{"workflow", "do"}, wantName: "do"},
		{args: []string{"system", "init"}, wantName: "init"},
		{args: []string{"system", "agent-onboard"}, wantName: "agent-onboard"},
	}

	for _, tc := range runnablePaths {
		cmd, rem, err := rootCmd.Find(tc.args)
		require.NoError(t, err, "rootCmd.Find(%v) must succeed", tc.args)
		require.Empty(t, rem, "rootCmd.Find(%v) must consume full path", tc.args)
		require.NotNil(t, cmd)
		assert.Equal(t, tc.wantName, cmd.Name())
	}
}

// TestVisibleAliasDeduplication_GH3380_NegativeBoundary_NoVisibleDuplicateAliasPairs
// walks the entire public Cobra command tree to ensure no un-hidden duplicate
// declared alias pairs exist, and proves via a negative subtest that an
// un-hidden duplicate declared alias is detected.
func TestVisibleAliasDeduplication_GH3380_NegativeBoundary_NoVisibleDuplicateAliasPairs(t *testing.T) {
	ensureCommandsRegistered()

	violations := findVisibleDuplicateAliasPairs(rootCmd, knownVisibleErgonomicsShortcuts)
	assert.Empty(t, violations, "unexpected visible duplicate declared alias pairs found: %v", violations)

	t.Run("detects_unhidden_duplicate_declared_alias", func(t *testing.T) {
		synthRoot := &cobra.Command{Use: "zqk"}
		canonical := &cobra.Command{
			Use:   "mutate",
			Short: "Apply declarative ZQL mutations",
			RunE:  func(_ *cobra.Command, _ []string) error { return nil },
		}
		objectGroup := &cobra.Command{
			Use:   "object",
			Short: "Object operations",
		}
		unhiddenAlias := &cobra.Command{
			Use:    "mutate",
			Short:  "Apply declarative ZQL mutations",
			Hidden: false,
			RunE:   func(_ *cobra.Command, _ []string) error { return nil },
		}
		clipkg.DeclareAliasOf(unhiddenAlias, "mutate")
		objectGroup.AddCommand(unhiddenAlias)
		synthRoot.AddCommand(canonical, objectGroup)

		detected := findVisibleDuplicateAliasPairs(synthRoot, nil)
		require.Len(t, detected, 1)
		assert.Equal(t, "zqk object mutate -> mutate", detected[0])
	})
}
