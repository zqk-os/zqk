package federation

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFederationGlobalsConcurrentRaceSafety(t *testing.T) {
	t.Cleanup(func() {
		RegisterIdentityManagerProvider(func() *IdentityManager { return NewIdentityManager("") })
		SetDefaultTransport(nil)
	})

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("federation", "test-identity-race").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				RegisterIdentityManagerProvider(func() *IdentityManager { return NewIdentityManager("/tmp") })
				_ = GetIdentityManager()
			}
		})
		goroutinelabels.NewGoroutine("federation", "test-transport-race").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				SetDefaultTransport(NewLocalCLITransport("/bin/true"))
				_ = GetDefaultTransport()
			}
		})
	}
	wg.Wait()
}

func TestLocalCLITransportExecuteToolRejectsFlagInjectionAndEmptyArgs(t *testing.T) {
	tr := NewLocalCLITransport("/bin/true")
	ctx := context.Background()

	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"empty kind", "object_list", map[string]any{objects.FieldKeyKind: ""}},
		{"flag kind", "object_list", map[string]any{objects.FieldKeyKind: "--all"}},
		{"flag filter key", "object_list", map[string]any{
			objects.FieldKeyKind: "goal",
			"filters":            map[string]any{"--output": "/tmp/pwn"},
		}},
		{"empty filter key", "object_list", map[string]any{
			objects.FieldKeyKind: "goal",
			"filters":            map[string]any{"   ": "val"},
		}},
		{"empty id", "object_read", map[string]any{objects.FieldKeyID: "  "}},
		{"flag id", "object_read", map[string]any{objects.FieldKeyID: "--format=yaml"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tr.ExecuteTool(ctx, "", tc.tool, tc.args); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
