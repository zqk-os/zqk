package agentdelivery

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	covBoundaryVendorCustom = "custom-boundary-host"
	covBoundarySessionID    = "conv-boundary-001"
	covBoundaryPromptBody   = "# Boundary Prompt"
	covBoundaryEndpointURL  = "http://127.0.0.1:18080/deliver"
)

type blankAliasHostAdapter struct {
	vendor string
}

func (a blankAliasHostAdapter) HostVendor() string {
	return a.vendor
}

func (a blankAliasHostAdapter) ResolveModelAlias(router.ModelTier) string {
	return "   "
}

func TestHostModelAdapterAndRegistry_FailClosedDefaults(t *testing.T) {
	t.Parallel()

	adapter := NewStaticHostModelAdapter(
		covBoundaryVendorCustom,
		map[router.ModelTier]string{router.TierFast: "fast-model"},
		"   ",
	)
	if got := adapter.ResolveModelAlias(router.TierHeavy); got != DefaultModelAlias {
		t.Fatalf("empty fallback alias = %q, want %q", got, DefaultModelAlias)
	}

	var nilAdapter *StaticHostModelAdapter
	if got := nilAdapter.ResolveModelAlias(router.TierHeavy); got != DefaultModelAlias {
		t.Fatalf("nil StaticHostModelAdapter resolved %q, want %q", got, DefaultModelAlias)
	}

	var nilRegistry *HostModelAdapterRegistry
	nilRegistry.Register(adapter)
	if got := nilRegistry.Resolve(covBoundaryVendorCustom, router.TierFast); got != DefaultModelAlias {
		t.Fatalf("nil HostModelAdapterRegistry resolved %q, want %q", got, DefaultModelAlias)
	}

	reg := NewHostModelAdapterRegistry()
	reg.Register(nil)
	reg.Register(blankAliasHostAdapter{vendor: covBoundaryVendorCustom})
	if got := reg.Resolve(covBoundaryVendorCustom, router.TierHeavy); got != DefaultModelAlias {
		t.Fatalf("blank adapter alias resolved %q, want %q", got, DefaultModelAlias)
	}
}

func TestSubagentDeliverer_ResolveInvocationModelEmptyDefaultFallback(t *testing.T) {
	t.Parallel()

	var captured SubagentInvocation
	deliverer := &SubagentDeliverer{
		Invoker: SubagentInvokerFunc(func(_ context.Context, inv SubagentInvocation) (Result, error) {
			captured = inv
			return Result{DeliveredTo: "subagent:ok"}, nil
		}),
		DefaultTypeName:  "self",
		DefaultRole:      "Boundary Worker",
		DefaultModel:     "   ",
		DefaultWorkspace: "inherit",
	}

	res, err := deliverer.Deliver(context.Background(), Prompt{
		Markdown:  []byte(covBoundaryPromptBody),
		SessionID: covBoundarySessionID,
	})
	if err != nil {
		t.Fatalf("SubagentDeliverer.Deliver failed: %v", err)
	}
	if res.DeliveredTo != "subagent:ok" {
		t.Fatalf("DeliveredTo = %q, want subagent:ok", res.DeliveredTo)
	}
	if captured.Model != DefaultModelAlias {
		t.Fatalf("captured.Model = %q, want %q", captured.Model, DefaultModelAlias)
	}
}

func TestAppendDeliveryAuditJSONL_FailClosedDirectoryAndLockBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{
			name: "project_data_dir_blocked_by_file",
			setup: func(t *testing.T, root string) {
				t.Helper()
				blocking := filepath.Join(root, paths.ProjectDataDir)
				if err := fileutil.WriteFile(blocking, []byte("blocked"), paths.FilePerm644); err != nil {
					t.Fatalf("write blocking file: %v", err)
				}
			},
		},
		{
			name: "lock_file_path_blocked_by_directory",
			setup: func(t *testing.T, root string) {
				t.Helper()
				lockPath := AgentPromptDeliveriesJSONLPath(root) + paths.LockFileSuffix
				if err := fileutil.MkdirAll(lockPath, paths.DirPerm755); err != nil {
					t.Fatalf("mkdir blocking lock path: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			tc.setup(t, root)
			rec := &DeliveryAuditRecord{
				ConvergenceSessionID: covBoundarySessionID,
				PrimaryDestination:   "file",
				DeliveredTo:          []string{"file:/tmp/out.md"},
			}
			if err := appendDeliveryAuditJSONL(root, rec); err == nil {
				t.Fatalf("expected appendDeliveryAuditJSONL error for case %s", tc.name)
			}
		})
	}
}

func TestHTTPDeliverer_NilContextFailsClosed(t *testing.T) {
	t.Parallel()

	var nilCtx context.Context
	deliverer := HTTPDeliverer{URL: covBoundaryEndpointURL}
	_, err := deliverer.Deliver(nilCtx, Prompt{
		Markdown:  []byte(covBoundaryPromptBody),
		SessionID: covBoundarySessionID,
		Format:    "agent-prompt",
	})
	if err == nil {
		t.Fatal("expected HTTPDeliverer.Deliver with nil context to fail closed")
	}
	if !strings.Contains(err.Error(), "http request") {
		t.Fatalf("unexpected error: %v", err)
	}
}
