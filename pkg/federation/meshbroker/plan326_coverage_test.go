package meshbroker

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
)

type failingCloseConn struct {
	net.Conn
}

func (failingCloseConn) Close() error {
	return errors.New("simulated conn close failure")
}

func TestPlan326_PooledClientCloseHandlesProcessAndConnErrors(t *testing.T) {
	t.Parallel()

	cmd := managedcmd.ManagedCommand(t, context.Background(), "sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run short-lived command: %v", err)
	}
	if cmd.Process == nil {
		t.Fatal("expected completed command to retain Process handle")
	}

	pc := &pooledClient{
		cmd:  cmd,
		conn: failingCloseConn{},
	}
	pc.close()
}

func TestPlan326_EnsureSkillHandlesLeaseTokenMintError(t *testing.T) {
	origRandRead := federationLeaseRandRead
	federationLeaseRandRead = func(_ []byte) (int, error) {
		return 0, errors.New("simulated entropy exhaustion")
	}
	defer func() {
		federationLeaseRandRead = origRandRead
	}()

	store := &brokerStore{
		lists: []*storage.QueryResult{
			{},
			{Objects: []map[string]any{{objects.FieldKeyProviderKernelRef: "KER-1"}}},
		},
		objs: map[string]map[string]any{
			"KER-1": {objects.FieldKeyEndpoint: "tcp://127.0.0.1:9999"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := NewSkillBroker(store, nil, t.TempDir()).EnsureSkill(ctx, "skill-rand-fail")
	if err == nil || !strings.Contains(err.Error(), "failed to mint federation lease token") {
		t.Fatalf("expected mint lease token error, got: %v", err)
	}
}
