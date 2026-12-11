package scheduler

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestConvergenceMeasure_SkipRollupGatesReportsSkippedStatus(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	cmd := &cobra.Command{Use: "measure"}
	snap := &schedpkg.TestBundleConvergenceSnapshot{
		ReadyForSessionCompletion: false,
		DeltaAssessment:           "no_data",
	}

	rollup, err := buildRollupStatusCore(cmd, proj.Root, true, "", snap, true)
	if err != nil {
		t.Fatalf("buildRollupStatusCore: %v", err)
	}
	if skipped, _ := rollup["rollup_gates_skipped"].(bool); !skipped {
		t.Fatalf("expected rollup_gates_skipped=true, got %#v", rollup["rollup_gates_skipped"])
	}

	for _, gateKey := range []string{"field_key_literals_gate", "zqk_env_literals_gate", "hardcoded_go_literals_scan"} {
		gate, ok := rollup[gateKey].(map[string]any)
		if !ok {
			t.Fatalf("missing gate map %s in rollup: %#v", gateKey, rollup)
		}
		if gate["status"] != "skipped" {
			t.Errorf("%s: expected status=skipped when --skip-rollup-gates is set, got %#v", gateKey, gate["status"])
		}
		if gate["exit_code"] != nil {
			t.Errorf("%s: expected exit_code=nil when skipped, got %#v", gateKey, gate["exit_code"])
		}
	}
}

func TestConvergencePromotionReadiness_MissingSessionReturnsError(t *testing.T) {
	parent := NewSchedulerConvergenceCmd()
	var promoCmd *cobra.Command
	for _, sub := range parent.Commands() {
		if sub.Name() == "promotion-readiness" {
			promoCmd = sub
			break
		}
	}
	if promoCmd == nil {
		t.Fatalf("promotion-readiness subcommand not found")
	}

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Chdir(proj.Root)

	var outBuf bytes.Buffer
	baseCtx := pkgctx.WithCommandOutputWriter(context.Background(), &outBuf)
	baseCtx = pkgctx.WithSecurityContext(baseCtx, pkgctx.NewSystemSecurityContext())
	promoCmd.SetContext(cli.WithStorageProvider(baseCtx, proj.FileStorage))
	promoCmd.SetOut(&outBuf)
	promoCmd.SetErr(&outBuf)

	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	cctx, err := cli.GetContextFromCommand(promoCmd, initCtx)
	if err != nil {
		t.Fatalf("GetContextFromCommand: %v", err)
	}
	cctx.ProjectRoot = proj.Root
	cli.SetContext(promoCmd, cctx)

	err = runTestFailuresConvergenceFromCmd(promoCmd, []string{"CVS-NOPE-MISSING"})
	if err == nil {
		t.Fatalf("expected non-zero error for missing CVS session, got nil (out: %s)", outBuf.String())
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Errorf("expected 'not found' in error, got: %v", err)
	}
}
