package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/ossharness"
)

func TestAgentLaunch_RejectsInvalidOptions(t *testing.T) {
	fx := newLaunchFixture(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown provider", []string{"--provider", "llamafile-9000"}, "llamafile-9000"},
		{"zero probe timeout", []string{"--probe-timeout", "0s"}, "--probe-timeout must be positive"},
		{"negative probe timeout", []string{"--probe-timeout", "-5s"}, "--probe-timeout must be positive"},
		{"negative continuations", []string{"--max-continuations", "-1"}, "--max-continuations must be >= 0"},
		{"seat without letters or digits", []string{"--seat", "!!!"}, "letters, digits and dashes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, out, err := fx.launch(t, append([]string{"--endpoint", dead.URL, "--dry-run"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want option error mentioning %q\n%s", err, tc.want, out)
			}
		})
	}
}

func TestAgentLaunch_TextOutputShowsSeatAndHandoff(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	out, err := executeAgentCommand(t, fx.root, fx.provider, "launch", "--endpoint", ep.URL, "--no-run", "--format", "table")
	if err != nil {
		t.Fatalf("text no-run launch: %v\n%s", err, out)
	}
	for _, want := range []string{"Model:    " + launchTestModel, "Seat:     oss-ollama", "Profile:  ", "Kernel handoff for seat oss-ollama"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output missing %q:\n%s", want, out)
		}
	}
}

func TestRenderLaunchResult(t *testing.T) {
	health := ossharness.HealthReport{
		Endpoint: "http://127.0.0.1:11434", Provider: ossharness.ProviderOllama,
		Model: launchTestModel, Models: []string{launchTestModel, "nomic-embed-text:latest"}, Warmed: true, LatencyMs: 12,
	}
	dry := renderLaunchResult(&launchResult{Health: health})
	for _, want := range []string{"healthy in 12ms", "installed: " + launchTestModel + ", nomic-embed-text:latest", "Dry run:  not seated"} {
		if !strings.Contains(dry, want) {
			t.Fatalf("dry-run render missing %q:\n%s", want, dry)
		}
	}
	if strings.Contains(dry, "Server:") || strings.Contains(dry, "Seat:") {
		t.Fatalf("dry-run render shows server or seat lines:\n%s", dry)
	}

	ran := renderLaunchResult(&launchResult{
		Health:        health,
		ServerStarted: true,
		Seat:          &launchSeat{SeatID: "oss-ollama", PersonaRef: "PER-X", AccountID: "ACC-AGENT-OSS-OLLAMA", Vendor: "ollama", ProfilePath: "/p.json"},
		Warnings:      []string{"feed unavailable"},
		Run: &launchRunReport{
			ExecutionID: "launch-oss-ollama-1", Error: "model gave up", Result: "partial docs",
			PromptTokens: 10, CompletionTokens: 5, HookDenials: 2, DurationMs: 40,
		},
	})
	for _, want := range []string{
		"Server:   started the installed ollama serve",
		"Seat:     oss-ollama as PER-X (account ACC-AGENT-OSS-OLLAMA, boot directive vendor ollama)",
		"Profile:  /p.json",
		"Warning:  feed unavailable",
		"Run launch-oss-ollama-1: 40ms, 10 prompt + 5 completion tokens, 2 hook denial(s)",
		"Error: model gave up",
		"partial docs",
	} {
		if !strings.Contains(ran, want) {
			t.Fatalf("run render missing %q:\n%s", want, ran)
		}
	}
}
