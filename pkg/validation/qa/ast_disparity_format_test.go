package qa

import (
	"context"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestASTDisparityFormat_StaticFloor(t *testing.T) {
	t.Parallel()

	severityCases := []struct {
		severity string
		want     bool
	}{
		{severity: "high", want: true},
		{severity: "HIGH", want: true},
		{severity: " medium ", want: true},
		{severity: "error", want: true},
		{severity: "ERROR", want: true},
		{severity: "low", want: false},
		{severity: "info", want: false},
		{severity: "warning", want: false},
		{severity: "", want: false},
	}
	for _, tc := range severityCases {
		assert.Equal(t, tc.want, isBlockingASTSeverity(tc.severity), "severity=%q", tc.severity)
	}

	root := t.TempDir()
	absFile := filepath.Join(root, "pkg", "cli", "command_timeouts_config_test.go")
	reason := formatASTViolationDisparityReason(root, []Violation{{
		Pos:      token.Position{Filename: absFile, Line: 319},
		Type:     "duplication_anti_pattern",
		Message:  "Structural duplication\n\tdetected in test helper",
		Severity: "high",
	}})

	want := "Structural Integrity Violation: 1 AST violations detected — pkg/cli/command_timeouts_config_test.go:319 [duplication_anti_pattern]: Structural duplication detected in test helper"
	assert.Equal(t, want, reason)
}

func TestASTDisparityFormat_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		relPath     string
		src         string
		wantLine    string
		wantType    string
		wantMessage string
	}{
		{
			name:        "high_severity_unmanaged_goroutine",
			relPath:     "pkg/sample/worker.go",
			src:         "package sample\n\nfunc spawn() {\n\tgo func() {}()\n}\n",
			wantLine:    "pkg/sample/worker.go:4",
			wantType:    "[concurrency_violation]",
			wantMessage: "Unmanaged goroutine",
		},
		{
			name:        "error_severity_synthetic_const_magic",
			relPath:     "pkg/sample/magic.go",
			src:         "package sample\n\nconst ConstMagicLimit = 42\n",
			wantLine:    "pkg/sample/magic.go:3",
			wantType:    "[code_quality_debt]",
			wantMessage: "Synthetic pseudo-constant",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			target := filepath.Join(root, filepath.FromSlash(tc.relPath))
			require.NoError(t, fileutil.MkdirAll(filepath.Dir(target), fileutil.StandardDirPerm))
			require.NoError(t, fileutil.WriteFile(target, []byte(tc.src), fileutil.StandardFilePerm))

			emitter := NewInterruptEmitter(root)
			svc := NewAuditorService(nil, nil, nil, emitter, NewGuidanceEngine(), nil)
			itemID := "BLI-AST-DIAG-" + tc.name
			ctx := context.Background()
			logger := logging.NewEventLogger(ctx)

			passed := svc.runStructuralASTAudit(ctx, logger, itemID, objects.KindBacklogItem, map[string]any{}, []string{target})
			assert.False(t, passed)

			reason, ok := emitter.LastDisparity(itemID)
			require.True(t, ok, "expected disparity to be recorded")
			assert.Contains(t, reason, "AST violations")
			assert.Contains(t, reason, tc.wantLine)
			assert.Contains(t, reason, tc.wantType)
			assert.Contains(t, reason, tc.wantMessage)

			acks, err := policyinterrupt.LoadAcksIncremental(root)
			require.NoError(t, err)
			latest, err := policyinterrupt.LoadLatestCriticalUnacked(root, acks)
			require.NoError(t, err)
			require.NotNil(t, latest)
			assert.Contains(t, latest.Message, tc.wantLine)
			assert.Contains(t, latest.Message, tc.wantType)
		})
	}
}

func TestASTDisparityFormat_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	t.Run("empty_violations_returns_safe_fallback", func(t *testing.T) {
		reason := formatASTViolationDisparityReason(t.TempDir(), nil)
		assert.Contains(t, reason, "Structural Integrity Violation: 0 AST violations detected")
	})

	t.Run("multiple_violations_and_oversized_message_are_bounded", func(t *testing.T) {
		root := t.TempDir()
		oversized := strings.Repeat("αβγδε ", 80) + "\nsecond line"
		violations := []Violation{
			{
				Pos:      token.Position{Filename: filepath.Join(root, "pkg", "a.go"), Line: 12},
				Type:     "abstraction_violation",
				Message:  oversized,
				Severity: "high",
			},
			{
				Pos:      token.Position{Filename: filepath.Join(root, "pkg", "b.go"), Line: 24},
				Type:     "error_handling_debt",
				Message:  "ignored error",
				Severity: "medium",
			},
			{
				Pos:      token.Position{Filename: filepath.Join(root, "pkg", "c.go"), Line: 36},
				Type:     "code_quality_debt",
				Message:  "pseudo constant",
				Severity: "error",
			},
		}

		reason := formatASTViolationDisparityReason(root, violations)
		assert.Contains(t, reason, "Structural Integrity Violation: 3 AST violations detected")
		assert.Contains(t, reason, "pkg/a.go:12 [abstraction_violation]: ")
		assert.True(t, strings.HasSuffix(reason, "... (+2 more)"), "got %q", reason)
		assert.NotContains(t, reason, "\n")
		assert.NotContains(t, reason, "pkg/b.go")

		sanitized := sanitizeASTDisparityMessage(oversized, maxASTDisparityMessageRunes)
		assert.LessOrEqual(t, utf8.RuneCountInString(sanitized), maxASTDisparityMessageRunes)
		assert.True(t, strings.HasSuffix(sanitized, astDisparityEllipsis))
	})

	t.Run("external_path_and_missing_metadata_format_cleanly", func(t *testing.T) {
		root := t.TempDir()
		extPath := filepath.Join(t.TempDir(), "outside.go")
		reason := formatASTViolationDisparityReason(root, []Violation{{
			Pos:     token.Position{Filename: extPath, Line: 0},
			Type:    "",
			Message: "outside finding",
		}})
		assert.Contains(t, reason, filepath.ToSlash(extPath))
		assert.Contains(t, reason, ": outside finding")
		assert.NotContains(t, reason, "[]")
		assert.NotContains(t, reason, ":0")
	})
}
