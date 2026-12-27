package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// stubLaunchSeating swaps the onboard and seat-account seams for the test's lifetime.
func stubLaunchSeating(t *testing.T,
	onboard func(agentonboard.Options) (*agentonboard.Result, error),
	account func(context.Context, string, storage.ObjectStorageProvider, string, logging.Logger) (string, error),
) {
	t.Helper()
	prevOnboard, prevAccount := launchOnboard, launchEnsureSeatAccount
	if onboard != nil {
		launchOnboard = onboard
	}
	if account != nil {
		launchEnsureSeatAccount = account
	}
	t.Cleanup(func() { launchOnboard, launchEnsureSeatAccount = prevOnboard, prevAccount })
}

func TestAgentLaunch_SeatingFailuresFailClosed(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	blocked := &agentonboard.Result{
		Status: agentonboard.ResultBlocked,
		Stages: map[string]agentonboard.StageResult{
			"vendors": {Status: agentonboard.StageFailed, Error: "boot directive unwritable"},
			"seating": {Status: agentonboard.StageOK},
		},
	}
	cases := []struct {
		name    string
		onboard func(agentonboard.Options) (*agentonboard.Result, error)
		account func(context.Context, string, storage.ObjectStorageProvider, string, logging.Logger) (string, error)
		want    string
	}{
		{"onboard error", func(agentonboard.Options) (*agentonboard.Result, error) {
			return nil, errors.New("onboard exploded")
		}, nil, "onboard exploded"},
		{"onboard blocked", func(agentonboard.Options) (*agentonboard.Result, error) {
			return blocked, nil
		}, nil, "vendors: boot directive unwritable"},
		{"seat account error", nil, func(context.Context, string, storage.ObjectStorageProvider, string, logging.Logger) (string, error) {
			return "", errors.New("account store offline")
		}, "provision seat account"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubLaunchSeating(t, tc.onboard, tc.account)
			_, out, err := fx.launch(t, "--endpoint", ep.URL, "--no-run")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want fail-closed error mentioning %q\n%s", err, tc.want, out)
			}
		})
	}
	if fx.profileExists("oss-ollama") {
		t.Fatal("a failed seating must not leave a seat profile")
	}
}

func TestAgentLaunch_SeatingRequiresPersonaAndWritableProfile(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)

	prevFallbacks := launchPersonaFallbacks
	launchPersonaFallbacks = []string{"PER-LAUNCH-MISSING-001", "PER-LAUNCH-MISSING-002"}
	_, out, err := fx.launch(t, "--endpoint", ep.URL, "--no-run")
	launchPersonaFallbacks = prevFallbacks
	if err == nil || !strings.Contains(err.Error(), "no seat persona found") || !strings.Contains(err.Error(), "PER-LAUNCH-MISSING-002") {
		t.Fatalf("missing persona err = %v\n%s", err, out)
	}

	blocker := filepath.Join(fx.root, paths.ProjectDataDir, paths.StateDir, "agent_harness")
	if err := fileutil.WriteSecureFile(blocker, []byte("blocker\n")); err != nil {
		t.Fatalf("seed profile-dir blocker: %v", err)
	}
	_, out, err = fx.launch(t, "--endpoint", ep.URL, "--no-run")
	if err == nil || !strings.Contains(err.Error(), "harness profile") {
		t.Fatalf("blocked profile dir err = %v\n%s", err, out)
	}
}

func TestAgentLaunch_ExplicitPersonaIsVerifiedAndRecorded(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	res, out, err := fx.launch(t, "--endpoint", ep.URL, "--persona-ref", objects.ConstPersonaDefaultAgent, "--no-run")
	if err != nil || res.Seat == nil || res.Seat.PersonaRef != objects.ConstPersonaDefaultAgent {
		t.Fatalf("explicit persona launch = (%+v, %v)\n%s", res.Seat, err, out)
	}
}

func TestOnboardFailureDetail_SortsFailedStagesElseNextSteps(t *testing.T) {
	res := &agentonboard.Result{
		Stages: map[string]agentonboard.StageResult{
			"zeta":  {Status: agentonboard.StageFailed, Error: "z broke"},
			"alpha": {Status: agentonboard.StageFailed, Error: "a broke"},
			"beta":  {Status: agentonboard.StageOK},
		},
		NextSteps: []string{"ignored while stages failed"},
	}
	if got := onboardFailureDetail(res); got != "alpha: a broke; zeta: z broke" {
		t.Fatalf("failed-stage detail = %q", got)
	}
	res.Stages = map[string]agentonboard.StageResult{"beta": {Status: agentonboard.StageOK}}
	res.NextSteps = []string{"run zqk init", "re-run agent-onboard"}
	if got := onboardFailureDetail(res); got != "run zqk init; re-run agent-onboard" {
		t.Fatalf("next-steps fallback = %q", got)
	}
}
