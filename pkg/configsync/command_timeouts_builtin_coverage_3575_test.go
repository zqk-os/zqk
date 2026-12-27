package configsync

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// Issue #3575: the built-in `go` fragment (alias of agent boot) must cover only `zqk go`,
// not every required command whose text contains "go".
func TestIsTimeoutCommandCovered_BuiltinFragmentsMatchTokens_GH3575(t *testing.T) {
	builtins := clipkg.BuiltinCommandTimeoutPatterns()
	for _, sample := range []string{"zqk go ", "zqk agent boot ", "zqk agent prepare-context "} {
		assert.True(t, isTimeoutCommandCovered(sample, nil, builtins), "%q should be covered by a built-in rule", sample)
	}
	for _, sample := range []string{"zqk cargo build ", "zqk algorithm run ", "zqk object list "} {
		assert.False(t, isTimeoutCommandCovered(sample, nil, []string{"go"}), "%q must not be covered by the go fragment", sample)
	}
	assert.True(t, builtinPatternCoversSample("zqk agent feed serve ", "agent feed serve"))
	assert.False(t, builtinPatternCoversSample("zqk ", "go"))
	assert.False(t, builtinPatternCoversSample("zqk agent ", ""))
	assert.Contains(t, DefaultRequiredTimeoutCommands(), "agent boot")
	assert.Contains(t, DefaultRequiredTimeoutCommands(), "agent prepare-context")
}

func TestCommandTimeoutsBuiltinCoverage_GH3575_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"adapter_command_timeouts.go", "command_timeouts_builtin_coverage_3575_test.go"} {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "AuditFile(%s)", file)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
