package autopilot

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type stubActivePlanStore struct {
	storage.ObjectStorageProvider
	objects []map[string]any
}

func (s *stubActivePlanStore) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return &storage.QueryResult{
		Objects: s.objects,
	}, nil
}

func setupIsolatedAutopilotProject(t *testing.T) string {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))
		_ = fileutil.RemoveAll(filepath.Join(tmpDir, paths.ProjectDataDir))
	})
	if _, err := testenvroot.Setup(tmpDir); err != nil {
		t.Fatalf("failed to setup test env: %v", err)
	}
	return tmpDir
}

func TestRunAutopilot_CommandExecution_ValidAndFailClosed(t *testing.T) {
	setupIsolatedAutopilotProject(t)

	t.Run("valid intent and explicit model succeeds", func(t *testing.T) {
		cmd := NewAutopilotCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{
			"--intent", "Add deterministic autopilot test",
			"--model", "local:test-model",
			"--budget-tokens", "2500",
			"--verify=true",
			"--dry-run=true",
		})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("expected clean execution, got: %v", err)
		}
	})

	t.Run("non-positive budget fails closed", func(t *testing.T) {
		cmd := NewAutopilotCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{
			"--intent", "Build feature",
			"--model", "local:test-model",
			"--budget-tokens", "0",
		})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "token budget must be positive") {
			t.Fatalf("expected non-positive budget error, got: %v", err)
		}
	})

	t.Run("empty intent and no active plan fails closed", func(t *testing.T) {
		cmd := NewAutopilotCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{
			"--model", "local:test-model",
			"--budget-tokens", "1000",
		})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "neither priority plan nor natural language intent provided") {
			t.Fatalf("expected missing plan/intent error, got: %v", err)
		}
	})
}

func TestExecuteAutopilot_AutoDiscoversActivePlanFromStorage(t *testing.T) {
	store := &stubActivePlanStore{
		objects: []map[string]any{
			{
				objects.FieldKeyID:     "PRI-TEST-ACTIVE-001",
				objects.FieldKeyStatus: "active",
			},
		},
	}

	opts := AutopilotOptions{
		BudgetTokens: 10000,
		Model:        "local:stub",
		DryRun:       true,
	}

	if err := ExecuteAutopilot(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-TEST"}, store, opts, nil); err != nil {
		t.Fatalf("expected auto-discovered active plan to succeed, got: %v", err)
	}
}

func TestExecuteAutopilot_DiscoversLocalModelViaHarvester(t *testing.T) {
	harvester := &llm.LocalEngineHarvester{
		Timeout: 100 * time.Millisecond,
		Client: &http.Client{
			Timeout: 100 * time.Millisecond,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/tags" {
					body := `{"models":[{"name":"llama3:latest"}]}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	opts := AutopilotOptions{
		PlanID:       "PRI-TEST-001",
		BudgetTokens: 5000,
		Harvester:    harvester,
		DryRun:       true,
	}

	if err := ExecuteAutopilot(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-TEST"}, nil, opts, nil); err != nil {
		t.Fatalf("expected harvester discovery to succeed, got: %v", err)
	}
}
